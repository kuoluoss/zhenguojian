import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:path_provider/path_provider.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'app_layout.dart';
import 'app_update_version.dart';
import 'markdown_lite.dart';

/// 应用内更新检查。
///
/// 打开应用时向 GitHub 查询发布仓库的最新 Release 版本号，
/// 若高于当前版本则提示用户，用户点击后下载 APK 并拉起系统安装界面。
///
/// 设计约束（用户明确要求，不扩展）：
/// - 不接第三方推送服务，不做后台保活，不用服务器中转。
/// - 只在打开应用时检查一次。
/// - 网络失败静默跳过，不打扰用户。
/// - 用户选择“稍后”后，当天不再提示。
class AppUpdater {
  AppUpdater._();

  /// 发布仓库（用户自有仓库，README 已标明原作者 Topkill/guoapp3）。
  static const _owner = 'kuoluoss';
  static const _repo = 'zhenguojian';

  /// Release 列表 API（取最近 30 个 Release 的 tag、附件与日志）。
  ///
  /// 不再使用 `/releases/latest`：三个版本版本号各不相同，也不保证每轮都发；
  /// 更新判断按**附件文件名里的版本号**做，因此要遍历最近的 Release。
  static const _apiReleasesUrl =
      'https://api.github.com/repos/$_owner/$_repo/releases?per_page=30';

  /// Release **Atom 订阅源**（不占 API 额度，首选）。
  ///
  /// 为什么优先用它：`api.github.com` 按 IP 限流（未认证 60 次/小时），
  /// VPN 节点是共享 IP，极易返回 **403**。Atom 含最近约 10 个 Release 的
  /// tag 与日志正文；附件名再从 `expanded_assets/<tag>` 页面取。
  static const _atomUrl = 'https://github.com/$_owner/$_repo/releases.atom';

  /// 下载加速镜像前缀（用于 APK 下载兜底，实测可用）。
  static const _mirrorPrefix = 'https://ghfast.top/';

  /// **API 代理**前缀（用于 API 兜底）。
  ///
  /// 注意：`ghfast.top` **只代理文件下载，不支持 GitHub API**
  /// （对 `api.github.com` 返回 403 `Invalid input.`，2026-10-13 实测），
  /// 因此 API 兜底必须用 `gh-proxy.com`（实测对 API 返回 200 且 JSON 可解析）。
  static const _apiProxyPrefix = 'https://gh-proxy.com/';

  /// 上一次检查失败的**用户可见原因**（供 UI 提示，空串表示无）。
  ///
  /// 0.5.1 新增：此前任何失败都被静默忽略，用户只看到"检查失败"，
  /// 无法区分"网络不通"与"GitHub 限流"。现在区分后给出可操作的提示。
  static String lastFailureReason = '';

  /// 上一次检查是否成功拿到了 Release 列表（用于区分“网络失败”和“列表里没有本版的新包”）。
  static bool lastCheckSucceeded = false;

  /// 记录用户点击“稍后”的日期，格式 yyyy-MM-dd。
  static const _snoozeKey = 'appUpdateSnoozedDate';

  /// 每天最多提示一次，避免反复打扰。
  static Future<bool> _shouldPromptToday() async {
    final preferences = await SharedPreferences.getInstance();
    final today = _today();
    return preferences.getString(_snoozeKey) != today;
  }

  static Future<void> _snoozeToday() async {
    final preferences = await SharedPreferences.getInstance();
    await preferences.setString(_snoozeKey, _today());
  }

  static String _today() {
    final now = DateTime.now();
    final month = now.month.toString().padLeft(2, '0');
    final day = now.day.toString().padLeft(2, '0');
    return '${now.year}-$month-$day';
  }

  /// 仅 Android 支持（Windows 版本次不实现更新）。
  static bool get _supported => Platform.isAndroid;

  /// 当前安装版本：versionName（主.次.修）+ Android versionCode（构建号）。
  static AppVersion _currentVersion(BuildContext context) {
    // 构建时注入的 APP_VERSION 就是发布用的「主.次.修+构建号」（如 0.9.7+88）；
    // 未注入时才回退到安装包信息（并修正 --split-per-abi 的 versionCode 偏移）。
    return currentAppVersion(
      versionName: AppLayout.versionOf(context),
      versionCode: AppLayout.buildNumberOf(context),
      compiledVersion: appVersion,
    );
  }

  /// 应用启动时调用。有新版且今天未提示过时弹出更新对话框。
  static Future<void> checkOnStartup(BuildContext context) async {
    if (!_supported) return;
    if (!await _shouldPromptToday()) return;

    final release = await _fetchLatestRelease();
    if (release == null) return; // 网络失败：静默跳过
    if (!context.mounted) return;
    if (!release.isNewerThan(_currentVersion(context))) return;

    await showUpdateDialog(context, release);
  }

  /// 「关于」里手动点「检测新版本」时调用。
  ///
  /// 与启动检查的区别：不读取“今天已提示过”的记录，用户主动触发就必须给结果。
  static Future<void> checkManually(BuildContext context) async {
    if (!_supported) {
      _toast(context, '当前平台暂不支持应用内更新');
      return;
    }
    final progress = ValueNotifier<String>('正在检查更新…');
    if (!context.mounted) return;
    unawaited(
      showDialog<void>(
        context: context,
        barrierDismissible: false,
        builder: (dialogContext) => AlertDialog(
          content: Row(
            children: [
              const SizedBox(
                width: 22,
                height: 22,
                child: CircularProgressIndicator(strokeWidth: 2.5),
              ),
              const SizedBox(width: 16),
              Expanded(
                child: ValueListenableBuilder<String>(
                  valueListenable: progress,
                  builder: (_, value, _) => Text(value),
                ),
              ),
            ],
          ),
        ),
      ),
    );

    final release = await _fetchLatestRelease();
    progress.value = '正在检查更新…';
    if (!context.mounted) return;
    Navigator.of(context, rootNavigator: true).pop(); // 关闭进度框
    if (!context.mounted) return;

    if (release == null) {
      if (lastCheckSucceeded) {
        _toast(context, '当前已是最新版本（${_currentVersion(context)}）');
        return;
      }
      // 0.5.1：区分"限流"与"普通网络失败"，给出可操作的提示。
      _toast(
        context,
        lastFailureReason.isNotEmpty ? lastFailureReason : '检查失败，请检查网络后重试',
      );
      return;
    }
    if (!release.isNewerThan(_currentVersion(context))) {
      _toast(context, '当前已是最新版本（${_currentVersion(context)}）');
      return;
    }
    await showUpdateDialog(context, release);
  }

  static const _checkTimeout = Duration(seconds: 6);
  static const _atomTimeout = Duration(seconds: 10);

  static Future<AppRelease?> _fetchLatestRelease() async {
    lastFailureReason = '';
    lastCheckSucceeded = false;
    final proxy = await _systemProxy();
    debugPrint('[app_update] system proxy: ${proxy ?? 'none'}');
    final transports = updaterTransports(proxy);

    final checks = <Future<_UpdateCheck>>[];
    for (final transport in transports) {
      checks.add(_checkAtom(transport));
      checks.add(_checkApi(_apiReleasesUrl, transport));
      checks.add(_checkApi('$_apiProxyPrefix$_apiReleasesUrl', transport));
    }

    final completer = Completer<_UpdateCheck>();
    var pending = checks.length;
    var anyRateLimited = false;
    for (final check in checks) {
      check.then((result) {
        pending--;
        anyRateLimited = anyRateLimited || result.rateLimited;
        if (result.release != null || result.listOk) {
          if (!completer.isCompleted) completer.complete(result);
        } else if (pending == 0 && !completer.isCompleted) {
          completer.complete(_UpdateCheck(rateLimited: anyRateLimited));
        }
      });
    }
    final result = await completer.future;
    if (result.release != null || result.listOk) {
      lastCheckSucceeded = true;
      return result.release;
    }
    if (result.rateLimited) {
      lastFailureReason = '更新检查失败：网络或 GitHub 访问受限，请切换网络后重试';
    }
    return null;
  }

  static String _expandedAssetsUrl(String tag) =>
      'https://github.com/$_owner/$_repo/releases/expanded_assets/${Uri.encodeComponent(tag)}';

  static String _apkDownloadUrl(String tag, String name) =>
      'https://github.com/$_owner/$_repo/releases/download/${Uri.encodeComponent(tag)}/$name';

  static Future<_UpdateCheck> _checkAtom(String? proxy) async {
    try {
      final atom = await _getResult(_atomUrl, proxy).timeout(_atomTimeout);
      final body = atom.body;
      if (body == null) return const _UpdateCheck();
      final entries = _parseAtomEntries(body);
      for (final entry in entries) {
        final page = await _getResult(_expandedAssetsUrl(entry.tag), proxy);
        final html = page.body;
        if (html == null) continue;
        final asset = pickNewestAsset(appSlug, apkFileNamesFromHtml(html));
        if (asset == null) continue;
        debugPrint(
          '[app_update] check ok atom/${proxy == null ? 'direct' : 'proxy'}',
        );
        return _UpdateCheck(
          release: AppRelease(
            version: asset.version,
            tag: entry.tag,
            apkName: asset.fileName,
            apkUrl: _apkDownloadUrl(entry.tag, asset.fileName),
            notes: entry.notes,
          ),
        );
      }
    } catch (_) {
      // 单路失败不影响其它检查通道。
    }
    return const _UpdateCheck();
  }

  /// 解析 Atom 条目：tag + 更新日志正文。顺序即 Release 由新到旧。
  static List<({String tag, String notes})> _parseAtomEntries(String body) {
    final entries = <({String tag, String notes})>[];
    for (final chunk in body.split('<entry>').skip(1)) {
      final link = RegExp(r'/releases/tag/([^"/?#]+)').firstMatch(chunk);
      if (link == null) continue;
      final tag = Uri.decodeComponent(link.group(1)!);
      final content = RegExp(
        r'<content type="html">([\s\S]*?)</content>',
      ).firstMatch(chunk);
      final notes = content == null
          ? ''
          : _htmlToMarkdown(_unescapeHtml(content.group(1)!.trim()));
      entries.add((tag: tag, notes: notes));
    }
    return entries;
  }

  /// Release 列表 API：一次返回最近若干 Release 的 tag、附件与日志。
  static Future<_UpdateCheck> _checkApi(String url, String? proxy) async {
    try {
      final response = await _getResult(url, proxy);
      final body = response.body;
      if (body == null) {
        return _UpdateCheck(rateLimited: response.status == 403);
      }
      final json = jsonDecode(body);
      if (json is! List) return const _UpdateCheck();
      AppRelease? best;
      for (final item in json) {
        if (item is! Map) continue;
        if (item['draft'] == true || item['prerelease'] == true) continue;
        final tag = item['tag_name']?.toString() ?? '';
        if (tag.isEmpty) continue;
        final names = <String>[];
        final urls = <String, String>{};
        final assets = item['assets'];
        if (assets is List) {
          for (final asset in assets) {
            if (asset is! Map) continue;
            final name = asset['name']?.toString() ?? '';
            if (name.isEmpty) continue;
            names.add(name);
            final download = asset['browser_download_url']?.toString() ?? '';
            if (download.isNotEmpty) urls[name] = download;
          }
        }
        final asset = pickNewestAsset(appSlug, names);
        if (asset == null) continue;
        final release = AppRelease(
          version: asset.version,
          tag: tag,
          apkName: asset.fileName,
          apkUrl: urls[asset.fileName] ?? _apkDownloadUrl(tag, asset.fileName),
          notes: item['body']?.toString() ?? '',
        );
        if (best == null || release.version > best.version) {
          best = release;
        }
      }
      debugPrint(
        '[app_update] check ok api/${proxy == null ? 'direct' : 'proxy'}',
      );
      return _UpdateCheck(release: best, listOk: true);
    } catch (_) {
      return const _UpdateCheck();
    }
  }

  /// 反转义 HTML 实体（`&lt;` → `<` 等）。
  static String _unescapeHtml(String text) => text
      .replaceAll('&lt;', '<')
      .replaceAll('&gt;', '>')
      .replaceAll('&quot;', '"')
      .replaceAll('&#39;', "'")
      .replaceAll('&apos;', "'")
      .replaceAll('&nbsp;', ' ')
      .replaceAll('&amp;', '&');

  /// 把日志 HTML 转成 MarkdownLite 支持的轻量 Markdown（0.6.5 新增）。
  ///
  /// 只处理日志实际会出现的标签：`h1`~`h3`、`li`、`strong`、`code`、`br`、`p`。
  /// 其余标签直接去掉，避免把 HTML 源码暴露给用户。
  static String _htmlToMarkdown(String html) {
    var text = html;
    // 标题（GitHub 的 h1/h2/h3 对应日志里的 # / ## / ###）。
    for (var level = 1; level <= 3; level++) {
      text = text.replaceAllMapped(
        RegExp('<h$level[^>]*>([\\s\\S]*?)</h$level>'),
        (m) => '\n${'#' * level} ${m.group(1)!.trim()}\n',
      );
    }
    // 无序列表项：统一成 `- `（嵌套缩进保留两级）。
    text = text.replaceAllMapped(
      RegExp(r'<li[^>]*>([\s\S]*?)</li>'),
      (m) => '\n- ${m.group(1)!.trim()}',
    );
    // 加粗与等宽。
    text = text
        .replaceAllMapped(
          RegExp(r'<strong[^>]*>([\s\S]*?)</strong>'),
          (m) => '**${m.group(1)!.trim()}**',
        )
        .replaceAllMapped(
          RegExp(r'<code[^>]*>([\s\S]*?)</code>'),
          (m) => '`${m.group(1)!.trim()}`',
        );
    // 换行与段落。
    text = text.replaceAll(RegExp(r'<br\s*/?>'), '\n');
    text = text.replaceAll(RegExp(r'</p>'), '\n');
    // 去掉剩余标签（ul/ol/div/p/span 等）。
    text = text.replaceAll(RegExp(r'<[^>]+>'), '');
    // 折叠多余空行，去掉行尾空白。
    final lines = text.split('\n').map((line) => line.trimRight()).toList();
    final out = <String>[];
    var blanks = 0;
    for (final line in lines) {
      if (line.trim().isEmpty) {
        blanks++;
        if (blanks > 1) continue;
      } else {
        blanks = 0;
      }
      out.add(line);
    }
    return out.join('\n').trim();
  }

  /// 读取系统代理，返回 PAC 形式的 `PROXY host:port`；无代理或失败返回 null。
  static Future<String?> _systemProxy() async {
    if (!_supported) return null;
    try {
      final result = await const MethodChannel(
        'duanju/device',
      ).invokeMapMethod<String, dynamic>('systemProxy');
      if (result == null) return null;
      final address = (result['http'] ?? result['https'])?.toString() ?? '';
      return _pacFrom(address);
    } catch (_) {
      return null;
    }
  }

  /// 把 `http://host:port` 转成 `findProxy` 需要的 `PROXY host:port`。
  static String? _pacFrom(String address) {
    final value = address.trim().replaceFirst(
      RegExp(r'^[a-zA-Z][a-zA-Z0-9+.\-]*://'),
      '',
    );
    return value.isEmpty ? null : 'PROXY $value';
  }

  /// 给客户端挂上系统代理（null 表示直连）。
  static void _applyProxy(HttpClient client, String? proxy) {
    if (proxy == null) return;
    client.findProxy = (_) => proxy;
  }

  static Future<({String? body, int status})> _getResult(
    String url,
    String? proxy,
  ) async {
    final client = HttpClient();
    _applyProxy(client, proxy);
    client.connectionTimeout = const Duration(seconds: 5);
    try {
      final request = await client
          .getUrl(Uri.parse(url))
          .timeout(_checkTimeout);
      request.headers.set(HttpHeaders.userAgentHeader, 'zhenguojian-updater');
      request.headers.set(
        HttpHeaders.acceptHeader,
        'application/vnd.github+json',
      );
      final response = await request.close().timeout(_checkTimeout);
      if (response.statusCode != 200) {
        return (body: null, status: response.statusCode);
      }
      final body = await response
          .transform(utf8.decoder)
          .join()
          .timeout(_checkTimeout);
      return (body: body, status: response.statusCode);
    } catch (_) {
      return (body: null, status: 0);
    } finally {
      client.close(force: true);
    }
  }

  /// 弹出的更新对话框。
  static Future<void> showUpdateDialog(
    BuildContext context,
    AppRelease release,
  ) async {
    final action = await showDialog<String>(
      context: context,
      barrierDismissible: false,
      builder: (dialogContext) => AlertDialog(
        title: const Text('发现新版本'),
        content: SizedBox(
          width: double.maxFinite,
          child: SingleChildScrollView(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: [
                Text('新版本：${release.version}'),
                const SizedBox(height: 6),
                Text('当前版本：${_currentVersion(context)}'),
                // 0.2.27 新增（用户反馈第 3 条）：展示 GitHub Release 的更新日志。
                // 内容来自 GitHub Release 的 body 字段，就是发布时填写的更新说明。
                // 0.3.3 修复（用户反馈）：原来直接把 Markdown 源码当纯文本显示，
                // `#`、`**`、反引号全部外露且排版拥挤；改用 MarkdownLite 渲染
                // 标题/加粗/等宽/列表，并补上分隔线与段间距。
                if (release.notes.trim().isNotEmpty) ...[
                  const SizedBox(height: 14),
                  const Divider(height: 1),
                  const SizedBox(height: 10),
                  const Text(
                    '更新日志（GitHub）',
                    style: TextStyle(fontWeight: FontWeight.bold),
                  ),
                  const SizedBox(height: 8),
                  MarkdownLite(release.notes.trim()),
                ],
              ],
            ),
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(dialogContext).pop('later'),
            child: const Text('稍后'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(dialogContext).pop('update'),
            child: const Text('更新'),
          ),
        ],
      ),
    );

    if (action == 'later') {
      await _snoozeToday();
      return;
    }
    if (action != 'update') return;
    if (!context.mounted) return;

    await _downloadAndInstall(context, release);
  }

  /// 下载 APK 并拉起系统安装界面。
  static Future<void> _downloadAndInstall(
    BuildContext context,
    AppRelease release,
  ) async {
    final progress = ValueNotifier<double?>(null);
    if (!context.mounted) return;

    // 下载进度对话框（不可取消，避免半途残留）。
    unawaited(
      showDialog<void>(
        context: context,
        barrierDismissible: false,
        builder: (dialogContext) => AlertDialog(
          title: const Text('正在下载更新'),
          content: ValueListenableBuilder<double?>(
            valueListenable: progress,
            builder: (_, value, _) => Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                LinearProgressIndicator(value: value),
                const SizedBox(height: 12),
                Text(
                  value == null
                      ? '正在连接…'
                      : '${(value * 100).clamp(0, 100).toStringAsFixed(0)}%',
                ),
              ],
            ),
          ),
        ),
      ),
    );

    try {
      final file = await _download(
        release,
        onProgress: (v) => progress.value = v,
      );
      if (!context.mounted) return;
      Navigator.of(context, rootNavigator: true).pop(); // 关闭进度框

      if (file == null) {
        _toast(context, '下载失败，请稍后重试');
        return;
      }
      final status = await _install(file);
      if (!context.mounted) return;
      if (status == 'ok') return;
      if (status == 'no_permission') {
        await _promptInstallPermission(context);
        return;
      }
      if (status == 'missing') {
        _toast(context, '安装包已失效，请重新下载后重试');
        return;
      }
      _toast(context, '安装未完成（$status），可尝试在文件管理器中手动安装');
    } catch (_) {
      if (context.mounted) {
        Navigator.of(context, rootNavigator: true).pop();
        _toast(context, '下载失败，请稍后重试');
      }
    } finally {
      progress.dispose();
    }
  }

  /// 下载到应用缓存目录。失败返回 null。
  ///
  /// 必须放在应用缓存目录内，否则系统安装器拿不到文件（FileProvider 白名单）。
  static Future<File?> _download(
    AppRelease release, {
    void Function(double?)? onProgress,
  }) async {
    Directory directory;
    try {
      directory = await getTemporaryDirectory();
    } catch (_) {
      directory = Directory.systemTemp;
    }
    final target = File(
      '${directory.path}/zhenguojian-update-${release.apkName}',
    );

    final proxy = await _systemProxy();
    debugPrint('[app_update] system proxy: ${proxy ?? 'none'}');
    final transports = updaterTransports(proxy);
    for (final source in updaterDownloadSources(
      release.apkUrl,
      mirrorPrefix: _apiProxyPrefix,
      backupPrefix: _mirrorPrefix,
    )) {
      for (final transport in transports) {
        final started = DateTime.now();
        final ok = await _downloadFrom(
          source.url,
          target,
          onProgress: onProgress,
          proxy: transport,
        );
        final milliseconds = DateTime.now().difference(started).inMilliseconds;
        debugPrint(
          '[app_update] download ${source.name}/'
          '${transport == null ? 'direct' : 'proxy'}: '
          '${ok ? 'ok' : 'fail'} ${milliseconds}ms',
        );
        if (ok) return target;
      }
    }
    return null;
  }

  static Future<bool> _downloadFrom(
    String url,
    File target, {
    void Function(double?)? onProgress,
    String? proxy,
  }) async {
    final client = HttpClient();
    _applyProxy(client, proxy);
    client.connectionTimeout = const Duration(seconds: 5);
    var succeeded = false;
    try {
      if (onProgress != null) onProgress(null);
      var request = await client
          .getUrl(Uri.parse(url))
          .timeout(const Duration(seconds: 7));
      request.headers.set(HttpHeaders.userAgentHeader, 'zhenguojian-updater');
      var response = await request.close().timeout(const Duration(seconds: 7));

      // GitHub Releases 会 302 到对象存储，镜像站点通常直接返回。
      var redirects = 0;
      while (response.isRedirect && redirects < 5) {
        final location = response.headers.value(HttpHeaders.locationHeader);
        if (location == null) break;
        request = await client
            .getUrl(Uri.parse(location))
            .timeout(const Duration(seconds: 7));
        request.headers.set(HttpHeaders.userAgentHeader, 'zhenguojian-updater');
        response = await request.close().timeout(const Duration(seconds: 7));
        redirects++;
      }

      if (response.statusCode != 200) return false;

      final total = response.contentLength;
      var received = 0;
      final sink = target.openWrite();
      try {
        await for (final chunk in response.timeout(
          const Duration(seconds: 8),
        )) {
          sink.add(chunk);
          received += chunk.length;
          if (onProgress != null && total > 0) {
            onProgress(received / total);
          }
        }
      } finally {
        await sink.close();
      }

      // 基本校验：APK 必须是有效 ZIP（PK 开头），避免把错误页当成安装包。
      if (target.lengthSync() < 1024 * 1024) return false;
      if (total > 0 && received != total) return false;
      final raf = target.openSync();
      final header = raf.readSync(2);
      raf.closeSync();
      if (header.length < 2 || header[0] != 0x50 || header[1] != 0x4B) {
        return false;
      }
      succeeded = true;
      return true;
    } catch (_) {
      return false;
    } finally {
      client.close(force: true);
      if (!succeeded) {
        try {
          if (await target.exists()) await target.delete();
        } catch (_) {
          // 清理失败不影响下一次尝试的覆盖写入。
        }
      }
    }
  }

  /// 拉起系统安装界面。使用 MethodChannel 调用 MainActivity。
  ///
  /// 返回 'ok' / 'missing' / 'no_permission' / 'failed:原因'，
  /// 便于调用方区分“真没权限”和“其它失败”。
  static Future<String> _install(File file) async {
    try {
      const channel = MethodChannel('duanju/updater');
      final result = await channel.invokeMethod<String>('installApk', {
        'path': file.path,
      });
      return result ?? 'failed:无返回';
    } catch (error) {
      return 'failed:$error';
    }
  }

  /// 系统确实没给「安装未知应用」权限时的引导：一键跳到设置页。
  static Future<void> _promptInstallPermission(BuildContext context) async {
    final go = await showDialog<bool>(
      context: context,
      builder: (dialogContext) => AlertDialog(
        title: const Text('需要安装权限'),
        content: const Text(
          '系统尚未允许本应用安装应用。点「去设置」打开「允许来自此来源的应用」，'
          '然后回到软件重新点一次更新即可。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(dialogContext).pop(false),
            child: const Text('稍后'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(dialogContext).pop(true),
            child: const Text('去设置'),
          ),
        ],
      ),
    );
    if (go != true) return;
    try {
      const channel = MethodChannel('duanju/updater');
      final opened = await channel.invokeMethod<bool>('openInstallSettings');
      if (opened == true) return;
    } catch (_) {
      // 忽略：下面统一提示。
    }
    if (context.mounted) {
      _toast(context, '请手动在系统设置中允许本应用安装应用');
    }
  }

  static void _toast(BuildContext context, String message) {
    if (!context.mounted) return;
    ScaffoldMessenger.of(
      context,
    ).showSnackBar(SnackBar(content: Text(message)));
  }
}

/// 一次可用的更新信息。
class AppRelease {
  const AppRelease({
    required this.version,
    required this.tag,
    required this.apkName,
    required this.apkUrl,
    required this.notes,
  });

  final AppVersion version;
  final String tag;
  final String apkName;
  final String apkUrl;
  final String notes;

  /// 与当前版本比较，是否更新（主.次.修 优先，其次构建号）。
  bool isNewerThan(AppVersion current) => version > current;
}

class _UpdateCheck {
  const _UpdateCheck({
    this.release,
    this.listOk = false,
    this.rateLimited = false,
  });

  final AppRelease? release;
  final bool listOk;
  final bool rateLimited;
}
