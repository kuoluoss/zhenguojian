import 'dart:convert';
import 'dart:io';

import 'package:duanju_app/playback_diagnostics.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:media_kit/media_kit.dart';

void main() {
  setUp(() {
    HttpOverrides.global = null;
    debugLogUploadEnabled = null;
  });

  group('redactDiagnosticText', () {
    test('keeps only the host of URLs', () {
      const text =
          'open https://cdn.example.com/a/b?token=abc&x=1 and http://h.test/path';
      final out = redactDiagnosticText(text);
      expect(out, contains('https://cdn.example.com/[redacted]'));
      expect(out, contains('http://h.test/[redacted]'));
      expect(out, isNot(contains('token=abc')));
      expect(out, isNot(contains('/a/b')));
    });

    test('redacts key/value secrets and long hex strings', () {
      const text =
          'decryption_key=deadbeef token: abc123 sig=xyz '
          'key 0123456789abcdef0123456789abcdef0123456789abcdef';
      final out = redactDiagnosticText(text);
      expect(out, isNot(contains('deadbeef')));
      expect(out, isNot(contains('abc123')));
      expect(out, isNot(contains('xyz')));
      expect(out, isNot(contains('0123456789abcdef')));
      expect(out, contains('[redacted]'));
      expect(out, contains('[hex]'));
    });

    test('keeps ordinary diagnostic lines untouched', () {
      const text =
          'Using hardware decoding (mediacodec-copy). '
          'hwdec-current=mediacodec-copy frame-drop-count=12';
      expect(redactDiagnosticText(text), text);
    });
  });

  group('ids and paths', () {
    test('log id is timestamped and path is date-foldered', () {
      final at = DateTime(2027, 1, 2, 20, 15, 33);
      final id = makeDiagnosticLogId(at, suffix: 'ab12');
      expect(id, 'L20270102-201533-ab12');
      expect(
        diagnosticLogPath(id, 'zhenguojian'),
        '2027-01-02/201533-zhenguojian-ab12.txt',
      );
    });
  });

  group('DiagnosticLog.buildText', () {
    test('only includes the recent window and summarizes hwdec/fps/drops', () {
      final now = DateTime(2027, 1, 3, 4, 15, 33);
      final log = DiagnosticLog();
      final session = log.newSession('feed');
      log.addEvent(
        'marker',
        {'message': 'old-window-marker'},
        at: now.subtract(const Duration(minutes: 20)),
      );
      log.addEvent(
        'marker',
        {'message': 'twelve-min-marker'},
        at: now.subtract(const Duration(minutes: 12)),
      );
      log.recordSample(
        {
          'hwdec-current': 'no',
          'estimated-vf-fps': 30,
          'container-fps': 30,
          'frame-drop-count': 1,
          'decoder-frame-drop-count': 0,
        },
        session: session,
        at: now.subtract(const Duration(minutes: 12)),
      );
      log.recordSample(
        {
          'hwdec-current': 'mediacodec-copy',
          'estimated-vf-fps': 12.0,
          'container-fps': 30.0,
          'frame-drop-count': 3,
          'decoder-frame-drop-count': 0,
        },
        session: session,
        at: now.subtract(const Duration(minutes: 9)),
      );
      log.recordSample(
        {
          'hwdec-current': 'mediacodec-copy',
          'estimated-vf-fps': 15.5,
          'container-fps': 30.0,
          'frame-drop-count': 20,
          'decoder-frame-drop-count': 2,
        },
        session: session,
        at: now.subtract(const Duration(minutes: 1)),
      );
      log.updateContext(
        {'dramaTitle': '新剧', 'requestedQuality': 0},
        session: session,
      );
      log.recordMpv(
        const PlayerLog(
          prefix: 'vd',
          level: 'info',
          text: 'Using hardware decoding (mediacodec-copy).',
        ),
        session: session,
        at: now.subtract(const Duration(minutes: 1)),
      );
      log.recordMpv(
        const PlayerLog(
          prefix: 'ffmpeg',
          level: 'error',
          text: 'stream failed https://cdn.example.com/a/b?token=secret',
        ),
        session: session,
        at: now.subtract(const Duration(minutes: 1)),
      );

      final text = log.buildText(
        now: now,
        device: const {'model': 'TEST-MODEL', 'sdkInt': 28},
        nativeLog: '{"event":"source_update"}',
        id: 'L20270103-041533-ab12',
      );

      expect(text, contains('【摘要】'));
      expect(text, contains('mediacodec-copy（2 次）'));
      expect(text, contains('输出帧率（estimated-vf-fps）：12 ~ 15.5 fps（2 次采样）'));
      expect(
        text,
        contains('输出丢帧（frame-drop-count）：首 3 → 末 20（变化 +17）'),
      );
      expect(
        text,
        contains('解码丢帧（decoder-frame-drop-count）：首 0 → 末 2（变化 +2）'),
      );
      expect(text, contains('mpv error 行：1 条'));
      expect(text, contains('Using hardware decoding (mediacodec-copy).'));
      expect(text, isNot(contains('old-window-marker')));
      expect(text, isNot(contains('twelve-min-marker')));
      expect(text, contains('新剧'));
      expect(text, contains('TEST-MODEL'));
      expect(text, contains('{"event":"source_update"}'));
      expect(text, contains('https://cdn.example.com/[redacted]'));
      expect(text, isNot(contains('token=secret')));
      expect(text, contains('"hwdec-current":"mediacodec-copy"'));
      expect(text, isNot(contains('"hwdec-current":"no"')));
    });

    test('handles an empty window without throwing', () {
      final text = DiagnosticLog().buildText(
        now: DateTime(2027, 1, 3),
        device: const {},
        id: 'L20270103-000000-ab12',
      );
      expect(text, contains('（窗口内无 mpv 日志）'));
      expect(text, contains('实际解码（hwdec-current）：未采集到'));
    });
  });

  group('uploadLogBundle', () {
    test('PUTs a base64 JSON payload to the contents API', () async {
      final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      addTearDown(() async {
        await server.close(force: true);
      });
      String? method;
      String? path;
      String? authorization;
      String? userAgent;
      String? requestBody;
      server.listen((request) async {
        method = request.method;
        path = request.uri.path;
        authorization = request.headers.value(HttpHeaders.authorizationHeader);
        userAgent = request.headers.value(HttpHeaders.userAgentHeader);
        requestBody = await utf8.decoder.bind(request).join();
        request.response.statusCode = 201;
        request.response.headers.contentType = ContentType.json;
        request.response.write(
          jsonEncode({
            'content': {
              'html_url': 'https://github.com/o/r/blob/main/x.txt',
            },
          }),
        );
        await request.response.close();
      });

      final bundle = DiagnosticBundle(
        id: 'L20270102-201533-ab12',
        path: '2027-01-02/201533-zhenguojian-ab12.txt',
        text: 'hello 诊断',
        windowStart: DateTime(2027, 1, 2, 20, 5, 33),
        windowEnd: DateTime(2027, 1, 2, 20, 15, 33),
      );
      final url = await uploadLogBundle(
        bundle,
        token: 't0ken',
        repo: 'o/r',
        branch: 'main',
        apiBase: 'http://127.0.0.1:${server.port}',
      );

      expect(url, 'https://github.com/o/r/blob/main/x.txt');
      expect(method, 'PUT');
      expect(
        path,
        '/repos/o/r/contents/2027-01-02/201533-zhenguojian-ab12.txt',
      );
      expect(authorization, 'Bearer t0ken');
      expect(userAgent, startsWith('zhenguojian-app/'));
      final decoded = jsonDecode(requestBody!) as Map<String, dynamic>;
      expect(decoded['message'], contains('L20270102-201533-ab12'));
      expect(decoded['branch'], 'main');
      expect(utf8.decode(base64Decode(decoded['content'] as String)), 'hello 诊断');
    });

    test('maps a rejected token to a readable error', () async {
      final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      addTearDown(() async {
        await server.close(force: true);
      });
      server.listen((request) async {
        await request.drain<void>();
        request.response.statusCode = 401;
        request.response.headers.contentType = ContentType.json;
        request.response.write(jsonEncode({'message': 'Bad credentials'}));
        await request.response.close();
      });

      final bundle = DiagnosticBundle(
        id: 'L20270102-201533-ab12',
        path: '2027-01-02/201533-zhenguojian-ab12.txt',
        text: 'hello',
        windowStart: DateTime(2027, 1, 2, 20, 5, 33),
        windowEnd: DateTime(2027, 1, 2, 20, 15, 33),
      );
      await expectLater(
        uploadLogBundle(
          bundle,
          token: 'bad',
          repo: 'o/r',
          branch: 'main',
          apiBase: 'http://127.0.0.1:${server.port}',
        ),
        throwsA(
          isA<LogUploadException>().having(
            (error) => error.message,
            'message',
            contains('上传凭证无效或已过期（HTTP 401）'),
          ),
        ),
      );
    });
  });
}
