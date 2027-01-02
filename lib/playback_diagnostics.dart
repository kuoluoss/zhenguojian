import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:media_kit/media_kit.dart';
import 'package:path/path.dart' as p;
import 'package:path_provider/path_provider.dart';

import 'app_layout.dart';

/// 日志上传目标：私有收件仓库。令牌只通过构建期 --dart-define 注入，不写进仓库。
const String logUploadRepo = String.fromEnvironment(
  'LOG_UPLOAD_REPO',
  defaultValue: 'kuoluoss/zhenguojian-logs',
);
const String logUploadBranch = String.fromEnvironment(
  'LOG_UPLOAD_BRANCH',
  defaultValue: 'main',
);
const String _logUploadToken = String.fromEnvironment('LOG_UPLOAD_TOKEN');

/// 提交时回看的日志窗口；内存里多留 5 分钟余量，避免用户操作慢一点就滑出窗口。
const Duration diagnosticWindow = Duration(minutes: 10);
const Duration diagnosticRetention = Duration(minutes: 15);

@visibleForTesting
bool? debugLogUploadEnabled;

/// 当前安装包是否带日志上传能力（测试包才有令牌）。
bool get logUploadEnabled =>
    debugLogUploadEnabled ?? _logUploadToken.isNotEmpty;

/// 秒级采样的 mpv 属性（RW-0032 已验证这些属性在随包 libmpv 中存在）。
const List<String> diagnosticSampleProperties = [
  'hwdec-current',
  'current-vo',
  'estimated-vf-fps',
  'container-fps',
  'frame-drop-count',
  'decoder-frame-drop-count',
  'mistimed-frame-count',
  'vo-delayed-frame-count',
  'demuxer-cache-duration',
  'video-codec',
  'audio-codec',
];

final RegExp _urlPattern = RegExp(r'''https?://[^\s"'<>]+''');
final RegExp _secretPattern = RegExp(
  r'''\b(decryption_key|auth_key|access_token|refresh_token|token|password|passwd|secret|signature|sig|spade_a)\b\s*[=:]\s*[^\s,&"'}\]]+''',
  caseSensitive: false,
);
final RegExp _hexPattern = RegExp(r'\b[0-9a-fA-F]{32,}\b');

/// 上传前/入缓冲前统一脱敏：网址只留域名，密钥类字段与长十六进制串打码。
String redactDiagnosticText(String text) {
  var out = text.replaceAllMapped(_urlPattern, (match) {
    final raw = match.group(0)!;
    final uri = Uri.tryParse(raw);
    if (uri == null || uri.host.isEmpty) return '[url]';
    return '${uri.scheme}://${uri.host}/[redacted]';
  });
  out = out.replaceAllMapped(
    _secretPattern,
    (match) => '${match.group(1)}=[redacted]',
  );
  out = out.replaceAll(_hexPattern, '[hex]');
  return out;
}

class DiagnosticEntry {
  DiagnosticEntry({
    required this.time,
    required this.kind,
    required this.session,
    required this.payload,
  });

  final DateTime time;
  final String kind;
  final String session;
  final Map<String, dynamic> payload;

  String toJsonLine() => jsonEncode(<String, dynamic>{
    't': time.toIso8601String(),
    'k': kind,
    if (session.isNotEmpty) 's': session,
    ...payload,
  });
}

class DiagnosticBundle {
  const DiagnosticBundle({
    required this.id,
    required this.path,
    required this.text,
    required this.windowStart,
    required this.windowEnd,
  });

  final String id;
  final String path;
  final String text;
  final DateTime windowStart;
  final DateTime windowEnd;
}

class LogUploadResult {
  const LogUploadResult({
    required this.id,
    required this.path,
    required this.url,
  });

  final String id;
  final String path;
  final String url;
}

class LogUploadException implements Exception {
  const LogUploadException(this.message);
  final String message;

  @override
  String toString() => message;
}

String _two(int value) => value.toString().padLeft(2, '0');

String _fmtDateTime(DateTime time) {
  final t = time.toLocal();
  final offset = t.timeZoneOffset;
  final sign = offset.isNegative ? '-' : '+';
  final hours = _two(offset.inHours.abs());
  final minutes = _two(offset.inMinutes.abs() % 60);
  return '${t.year}-${_two(t.month)}-${_two(t.day)} '
      '${_two(t.hour)}:${_two(t.minute)}:${_two(t.second)} '
      '$sign$hours$minutes';
}

String _fmtClock(DateTime time, {bool millis = false}) {
  final t = time.toLocal();
  final base =
      '${_two(t.hour)}:${_two(t.minute)}:${_two(t.second)}';
  return millis ? '$base.${t.millisecond.toString().padLeft(3, '0')}' : base;
}

String _fmtNumber(num value) {
  if (value is int) return '$value';
  final fixed = value.toStringAsFixed(2);
  return fixed.replaceFirst(RegExp(r'0+$'), '').replaceFirst(RegExp(r'\.$'), '');
}

List<num> _numbers(Iterable<DiagnosticEntry> entries, String key) => [
  for (final entry in entries)
    if (entry.payload[key] is num) entry.payload[key] as num,
];

String _rangeText(List<num> values, {String suffix = ''}) {
  if (values.isEmpty) return '未采集到';
  var low = values.first;
  var high = values.first;
  for (final value in values) {
    if (value < low) low = value;
    if (value > high) high = value;
  }
  return '${_fmtNumber(low)} ~ ${_fmtNumber(high)}$suffix（${values.length} 次采样）';
}

String _counterText(List<num> values) {
  if (values.isEmpty) return '未采集到';
  final delta = values.last - values.first;
  final sign = delta >= 0 ? '+' : '';
  return '首 ${_fmtNumber(values.first)} → 末 ${_fmtNumber(values.last)}'
      '（变化 $sign${_fmtNumber(delta)}）';
}

String makeDiagnosticLogId(DateTime at, {Random? random, String? suffix}) {
  final r = random ?? Random.secure();
  final tail =
      suffix ?? r.nextInt(0x10000).toRadixString(16).padLeft(4, '0');
  final t = at.toLocal();
  return 'L${t.year}${_two(t.month)}${_two(t.day)}-'
      '${_two(t.hour)}${_two(t.minute)}${_two(t.second)}-$tail';
}

/// 把 `L20270102-201533-ab12` 映射成 `2027-01-02/201533-<slug>-ab12.txt`。
String diagnosticLogPath(String id, String slug) {
  final body = id.startsWith('L') ? id.substring(1) : id;
  final parts = body.split('-');
  if (parts.length != 3 || parts[0].length != 8 || parts[1].length != 6) {
    return 'unsorted/$id.txt';
  }
  final date = parts[0];
  return '${date.substring(0, 4)}-${date.substring(4, 6)}-${date.substring(6, 8)}/'
      '${parts[1]}-$slug-${parts[2]}.txt';
}

/// 全局诊断日志缓冲：常驻内存、按时间回看；提交时取「最近 N 分钟」。
class DiagnosticLog {
  DiagnosticLog({
    this.retention = diagnosticRetention,
    this.window = diagnosticWindow,
    this.maxEntries = 20000,
  });

  final Duration retention;
  final Duration window;
  final int maxEntries;
  final List<DiagnosticEntry> _entries = [];
  final Map<String, dynamic> _context = {};
  int _sessionCounter = 0;

  @visibleForTesting
  List<DiagnosticEntry> get entries => List.unmodifiable(_entries);

  Map<String, dynamic> get context => Map.unmodifiable(_context);

  String newSession(String label) {
    _sessionCounter++;
    final id = 'S$_sessionCounter';
    addEvent('session', {'label': label}, session: id);
    return id;
  }

  void updateContext(Map<String, dynamic> patch, {String session = ''}) {
    _context
      ..clear()
      ..addAll(patch);
    addEvent('context', Map<String, dynamic>.from(patch), session: session);
  }

  void addEvent(
    String kind,
    Map<String, dynamic> payload, {
    String session = '',
    DateTime? at,
  }) {
    _append(
      DiagnosticEntry(
        time: at ?? DateTime.now(),
        kind: kind,
        session: session,
        payload: Map<String, dynamic>.from(payload),
      ),
    );
  }

  void recordMpv(PlayerLog log, {String session = '', DateTime? at}) {
    final text = log.text.trim();
    if (text.isEmpty) return;
    _append(
      DiagnosticEntry(
        time: at ?? DateTime.now(),
        kind: 'mpv',
        session: session,
        payload: {
          'lvl': log.level.trim(),
          'pfx': log.prefix.trim(),
          'x': redactDiagnosticText(text),
        },
      ),
    );
  }

  void recordSample(
    Map<String, dynamic> values, {
    String session = '',
    DateTime? at,
  }) {
    if (values.isEmpty) return;
    _append(
      DiagnosticEntry(
        time: at ?? DateTime.now(),
        kind: 'sample',
        session: session,
        payload: Map<String, dynamic>.from(values),
      ),
    );
  }

  void _append(DiagnosticEntry entry) {
    _entries.add(entry);
    final cutoff = entry.time.subtract(retention);
    var firstKept = 0;
    while (firstKept < _entries.length && _entries[firstKept].time.isBefore(cutoff)) {
      firstKept++;
    }
    if (firstKept > 0) _entries.removeRange(0, firstKept);
    if (_entries.length > maxEntries) {
      _entries.removeRange(0, _entries.length - maxEntries);
    }
  }

  /// 组装一份给人看的纯文本诊断包。`now` 决定时间窗口与文件名。
  String buildText({
    required DateTime now,
    required Map<String, dynamic> device,
    String nativeLog = '',
    String id = '',
    String packageName = '',
  }) {
    final cutoff = now.subtract(window);
    final picked = _entries
        .where((entry) => !entry.time.isBefore(cutoff))
        .toList()
      ..sort((a, b) => a.time.compareTo(b.time));
    final samples =
        picked.where((entry) => entry.kind == 'sample').toList(growable: false);
    final events = picked
        .where((entry) => entry.kind != 'sample' && entry.kind != 'mpv')
        .toList(growable: false);
    final mpv =
        picked.where((entry) => entry.kind == 'mpv').toList(growable: false);

    final hwdecCounts = <String, int>{};
    for (final sample in samples) {
      final value = sample.payload['hwdec-current'];
      if (value is String && value.isNotEmpty) {
        hwdecCounts[value] = (hwdecCounts[value] ?? 0) + 1;
      }
    }
    final hwdecText = hwdecCounts.isEmpty
        ? '未采集到'
        : hwdecCounts.entries
            .map((entry) => '${entry.key}（${entry.value} 次）')
            .join('、');
    final mpvErrors =
        mpv.where((entry) => entry.payload['lvl'] == 'error').length;

    final buffer = StringBuffer()
      ..writeln('$appName 诊断日志')
      ..writeln('提交编号：${id.isEmpty ? '未生成' : id}')
      ..writeln('提交时间：${_fmtDateTime(now)}')
      ..writeln(
        '日志区间：${_fmtDateTime(cutoff)} ~ ${_fmtDateTime(now)}'
        '（最近 ${window.inMinutes} 分钟）',
      )
      ..writeln('应用：$appName（$appSlug） $appVersion'
          '${packageName.isEmpty ? '' : ' · $packageName'}')
      ..writeln('=' * 60)
      ..writeln()
      ..writeln('【设备信息】')
      ..writeln(const JsonEncoder.withIndent('  ').convert(device))
      ..writeln()
      ..writeln('【最新播放上下文】')
      ..writeln(
        _context.isEmpty
            ? '（暂无）'
            : const JsonEncoder.withIndent('  ').convert(_context),
      )
      ..writeln()
      ..writeln('【摘要】')
      ..writeln('实际解码（hwdec-current）：$hwdecText')
      ..writeln(
        '输出帧率（estimated-vf-fps）：'
        '${_rangeText(_numbers(samples, 'estimated-vf-fps'), suffix: ' fps')}',
      )
      ..writeln(
        '源帧率（container-fps）：'
        '${_rangeText(_numbers(samples, 'container-fps'), suffix: ' fps')}',
      )
      ..writeln(
        '输出丢帧（frame-drop-count）：'
        '${_counterText(_numbers(samples, 'frame-drop-count'))}',
      )
      ..writeln(
        '解码丢帧（decoder-frame-drop-count）：'
        '${_counterText(_numbers(samples, 'decoder-frame-drop-count'))}',
      )
      ..writeln('mpv error 行：$mpvErrors 条')
      ..writeln('采样：${samples.length} 条 · mpv 日志：${mpv.length} 条')
      ..writeln()
      ..writeln('【每秒采样】（JSON 行：t=本地时间，k=sample，s=会话，其余为播放器状态与 mpv 指标）');
    if (samples.isEmpty) {
      buffer.writeln('（无采样）');
    } else {
      for (final sample in samples) {
        buffer.writeln(sample.toJsonLine());
      }
    }
    buffer
      ..writeln()
      ..writeln('【事件】');

    if (events.isEmpty) {
      buffer.writeln('（暂无）');
    } else {
      for (final event in events) {
        buffer.writeln(
          '[${_fmtClock(event.time)}] '
          '${event.session.isEmpty ? '' : '${event.session} '}'
          '${event.kind} '
          '${jsonEncode(event.payload)}',
        );
      }
    }
    buffer
      ..writeln()
      ..writeln('【mpv 日志】（[时间] [级别][来源] 内容）');
    if (mpv.isEmpty) {
      buffer.writeln('（窗口内无 mpv 日志）');
    } else {
      const maxMpvChars = 400000;
      const maxMpvLines = 8000;
      final kept = <String>[];
      var chars = 0;
      for (var i = mpv.length - 1; i >= 0; i--) {
        final entry = mpv[i];
        final line = '[${_fmtClock(entry.time, millis: true)}] '
            '[${entry.payload['lvl'] ?? ''}][${entry.payload['pfx'] ?? ''}] '
            '${entry.payload['x'] ?? ''}';
        if (kept.isNotEmpty &&
            (kept.length >= maxMpvLines || chars + line.length > maxMpvChars)) {
          break;
        }
        kept.add(line);
        chars += line.length + 1;
      }
      if (kept.length < mpv.length) {
        kept.add('…（更早的 mpv 日志已省略）');
      }
      for (final line in kept.reversed) {
        buffer.writeln(line);
      }
    }
    if (nativeLog.trim().isNotEmpty) {
      buffer
        ..writeln()
        ..writeln('【原生核心 app.log（窗口内）】')
        ..writeln(nativeLog.trim());
    }
    buffer
      ..writeln()
      ..writeln('（完）本日志由用户手动提交；已去除播放地址与密钥。');

    var text = buffer.toString();
    const maxBundleChars = 900000;
    if (text.length > maxBundleChars) {
      text = '${text.substring(0, maxBundleChars)}\n…（日志过长，已截断）';
    }
    return text;
  }
}

/// 全局单例 + 与 media_kit / 平台通道交互的部分。
class PlaybackDiagnostics {
  PlaybackDiagnostics._();

  static final PlaybackDiagnostics instance = PlaybackDiagnostics._();

  final DiagnosticLog log = DiagnosticLog();
  bool _sampling = false;

  Future<void> probeSession(Player player, {required String session}) async {
    final platform = player.platform;
    if (platform is! NativePlayer) return;
    for (final property in ['mpv-version', 'ffmpeg-version']) {
      try {
        final value = await platform
            .getProperty(property)
            .timeout(const Duration(milliseconds: 800));
        if (value.trim().isNotEmpty) {
          log.addEvent('player_info', {property: value.trim()}, session: session);
        }
      } catch (_) {
        // 诊断专用：读不到不影响播放。
      }
    }
  }

  Future<void> sample(Player player, {required String session}) async {
    final platform = player.platform;
    if (platform is! NativePlayer || _sampling) return;
    _sampling = true;
    try {
      final results = await Future.wait(
        diagnosticSampleProperties.map((name) async {
          try {
            final value = await platform
                .getProperty(name)
                .timeout(const Duration(milliseconds: 800));
            return MapEntry<String, String>(name, value);
          } catch (_) {
            return MapEntry<String, String>(name, '');
          }
        }).toList(growable: false),
      );
      final values = <String, dynamic>{};
      for (final entry in results) {
        final raw = entry.value.trim();
        if (raw.isEmpty) continue;
        values[entry.key] = num.tryParse(raw) ?? raw;
      }
      final state = player.state;
      values['playing'] = state.playing;
      values['buffering'] = state.buffering;
      values['positionMs'] = state.position.inMilliseconds;
      values['durationMs'] = state.duration.inMilliseconds;
      values['bufferMs'] = state.buffer.inMilliseconds;
      values['videoWidth'] = state.width;
      values['videoHeight'] = state.height;
      values['rate'] = state.rate;
      log.recordSample(values, session: session);
    } catch (_) {
      // 诊断采集失败绝不向上抛：不能影响正常播放。
    } finally {
      _sampling = false;
    }
  }

  Future<Map<String, dynamic>> collectDeviceInfo() async {
    final info = <String, dynamic>{
      'app': appName,
      'edition': appSlug,
      'appVersion': appVersion,
      'os': Platform.operatingSystem,
      'osVersion': Platform.operatingSystemVersion,
    };
    try {
      final data = await const MethodChannel(
        'duanju/device',
      ).invokeMapMethod<String, dynamic>('deviceInfo');
      if (data != null) info.addAll(data);
    } catch (_) {
      // 桌面/测试环境没有该通道，保留基础信息即可。
    }
    return info;
  }

  Future<String> readNativeAppLogTail(DateTime cutoff, {int maxLines = 400}) async {
    try {
      final directory = await getApplicationSupportDirectory();
      final file = File(p.join(directory.path, 'logs', 'app.log'));
      if (!await file.exists()) return '';
      final lines = await file.readAsLines();
      final kept = <String>[];
      for (final line in lines) {
        if (line.trim().isEmpty) continue;
        var include = true;
        try {
          final decoded = jsonDecode(line);
          if (decoded is Map && decoded['time'] is String) {
            final time = DateTime.tryParse(decoded['time'] as String)?.toLocal();
            if (time != null && time.isBefore(cutoff)) include = false;
          }
        } catch (_) {
          // 非 JSON 行保留。
        }
        if (include) kept.add(redactDiagnosticText(line));
      }
      if (kept.length > maxLines) {
        kept.removeRange(0, kept.length - maxLines);
      }
      return kept.join('\n');
    } catch (_) {
      return '';
    }
  }

  Future<DiagnosticBundle> prepareBundle({DateTime? now}) async {
    final at = now ?? DateTime.now();
    final cutoff = at.subtract(diagnosticWindow);
    final id = makeDiagnosticLogId(at);
    final device = await collectDeviceInfo();
    final nativeLog = await readNativeAppLogTail(cutoff);
    final text = log.buildText(
      now: at,
      device: device,
      nativeLog: nativeLog,
      id: id,
      packageName: 'com.zhenguojian.app',
    );
    return DiagnosticBundle(
      id: id,
      path: diagnosticLogPath(id, appSlug),
      text: text,
      windowStart: cutoff,
      windowEnd: at,
    );
  }

  Future<LogUploadResult> submit({DateTime? now}) async {
    if (!logUploadEnabled) {
      throw const LogUploadException('当前安装包未开启日志上传');
    }
    final bundle = await prepareBundle(now: now);
    final url = await uploadLogBundle(bundle);
    return LogUploadResult(id: bundle.id, path: bundle.path, url: url);
  }
}

/// 上传一个诊断包到 GitHub 私有收件仓库，返回可打开的网页地址。
/// 参数留出注入点，便于用本机假服务做单测。
Future<String> uploadLogBundle(
  DiagnosticBundle bundle, {
  String? token,
  String? repo,
  String? branch,
  String? apiBase,
}) async {
  final useToken = token ?? _logUploadToken;
  if (useToken.isEmpty) {
    throw const LogUploadException('当前安装包未开启日志上传');
  }
  final useRepo = repo ?? logUploadRepo;
  final useBranch = branch ?? logUploadBranch;
  final base = Uri.parse(apiBase ?? 'https://api.github.com');
  final encodedPath = bundle.path.split('/').map(Uri.encodeComponent).join('/');
  final uri = base.replace(path: '/repos/$useRepo/contents/$encodedPath');
  final client = HttpClient()
    ..connectionTimeout = const Duration(seconds: 10);
  try {
    final request = await client
        .putUrl(uri)
        .timeout(const Duration(seconds: 15));
    request.headers.set(HttpHeaders.authorizationHeader, 'Bearer $useToken');
    request.headers.set(HttpHeaders.acceptHeader, 'application/vnd.github+json');
    request.headers.set('X-GitHub-Api-Version', '2022-11-28');
    request.headers.set(HttpHeaders.userAgentHeader, 'zhenguojian-app/$appVersion');
    request.headers.contentType = ContentType.json;
    final body = jsonEncode(<String, dynamic>{
      'message': 'log: ${bundle.id}',
      'content': base64Encode(utf8.encode(bundle.text)),
      'branch': useBranch,
    });
    request.add(utf8.encode(body));
    final response = await request.close().timeout(const Duration(seconds: 30));
    final responseText = await response
        .transform(utf8.decoder)
        .join()
        .timeout(const Duration(seconds: 15));
    if (response.statusCode != 200 && response.statusCode != 201) {
      String detail = '';
      try {
        final decoded = jsonDecode(responseText);
        if (decoded is Map && decoded['message'] is String) {
          detail = decoded['message'] as String;
        }
      } catch (_) {
        // 忽略非 JSON 错误体。
      }
      final status = response.statusCode;
      final message = switch (status) {
        401 || 403 => '上传凭证无效或已过期（HTTP $status）',
        404 => '日志仓库不可用（HTTP 404）',
        409 => '日志路径冲突，请重试（HTTP 409）',
        422 => '上传被拒绝（HTTP 422）',
        _ => '上传失败（HTTP $status）',
      };
      throw LogUploadException(
        detail.isEmpty ? message : '$message：$detail',
      );
    }
    String htmlUrl = '';
    try {
      final decoded = jsonDecode(responseText);
      if (decoded is Map && decoded['content'] is Map) {
        final content = decoded['content'] as Map;
        if (content['html_url'] is String) htmlUrl = content['html_url'] as String;
      }
    } catch (_) {
      // 响应体异常不影响“已上传成功”的判定。
    }
    if (htmlUrl.isEmpty) {
      htmlUrl = 'https://github.com/$useRepo/blob/$useBranch/${bundle.path}';
    }
    return htmlUrl;
  } on LogUploadException {
    rethrow;
  } on TimeoutException {
    throw const LogUploadException('上传超时，请检查网络后重试');
  } on IOException {
    throw const LogUploadException('网络不可用，请稍后重试');
  } catch (_) {
    throw const LogUploadException('上传失败，请稍后重试');
  } finally {
    client.close(force: true);
  }
}
