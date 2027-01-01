import 'package:duanju_app/app_update_version.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('AppVersion parses and compares version name then build number', () {
    final current = AppVersion.tryParse('0.9.6+87')!;
    final next = AppVersion.tryParse('0.9.7+88')!;
    final nextBuild = AppVersion.tryParse('0.9.7+89')!;
    expect(next > current, isTrue);
    expect(current > next, isFalse);
    expect(nextBuild > next, isTrue);
    expect(next > nextBuild, isFalse);
    expect(AppVersion.tryParse('0.9.7'), const AppVersion(0, 9, 7, 0));
    expect(AppVersion.tryParse('bad'), isNull);
    expect(AppVersion.tryParse('0.9.7.1'), isNull);
    expect(const AppVersion(0, 9, 7, 88).toString(), '0.9.7+88');
  });

  test(
    'pickNewestAsset only accepts the current slug and full file format',
    () {
      final names = [
        'zhenguojian-0.9.6+87-arm64-v8a.apk',
        'zhenguojian-0.9.7+88-arm64-v8a.apk',
        'zhenguojian-0.9.7+88-armeabi-v7a.apk',
        'zhenguojian-0.9.10+90-arm64-v8a.apk',
        'languojian-0.9.4+85-arm64-v8a.apk',
        'hongguojian-0.9.1+82-arm64-v8a.apk',
        'zhenguojian-0.9.11+91-windows-x64.zip',
      ];
      final best = pickNewestAsset('zhenguojian', names)!;
      expect(best.fileName, 'zhenguojian-0.9.10+90-arm64-v8a.apk');
      expect(best.version, const AppVersion(0, 9, 10, 90));
      expect(
        pickNewestAsset('languojian', names)!.version,
        const AppVersion(0, 9, 4, 85),
      );
      expect(
        pickNewestAsset('hongguojian', names)!.fileName,
        'hongguojian-0.9.1+82-arm64-v8a.apk',
      );
      expect(pickNewestAsset('unknown', names), isNull);
    },
  );

  test(
    'currentAppVersion strips split-per-abi offset and prefers compiled value',
    () {
      expect(
        currentAppVersion(versionName: '0.9.6', versionCode: 2087),
        const AppVersion(0, 9, 6, 87),
      );
      expect(
        currentAppVersion(versionName: '0.9.1', versionCode: 4081),
        const AppVersion(0, 9, 1, 81),
      );
      // 编译期注入的 APP_VERSION 带构建号，优先于带 ABI 偏移的 versionCode。
      final current = currentAppVersion(
        versionName: '0.9.7',
        versionCode: 2088,
        compiledVersion: '0.9.7+88',
      );
      expect(current, const AppVersion(0, 9, 7, 88));
      expect(AppVersion.tryParse('0.9.7+89')! > current, isTrue);
      expect(AppVersion.tryParse('0.9.7+88')! > current, isFalse);
      expect(
        currentAppVersion(versionName: '', compiledVersion: '0.0.0'),
        const AppVersion(0, 0, 0, 0),
      );
    },
  );

  test('apkFileNamesFromHtml reads percent-encoded expanded assets page', () {
    const html =
        '<a href="/kuoluoss/zhenguojian/releases/download/v0.9.7/zhenguojian-0.9.7%2B88-arm64-v8a.apk">'
        'zhenguojian-0.9.7+88-arm64-v8a.apk</a>'
        '<span>zhenguojian-0.9.7+88-windows-x64.zip</span>';
    final names = apkFileNamesFromHtml(html).toList();
    expect(names, contains('zhenguojian-0.9.7+88-arm64-v8a.apk'));
    final best = pickNewestAsset('zhenguojian', names)!;
    expect(best.version, const AppVersion(0, 9, 7, 88));
  });

  test('three editions in one release keep independent versions', () {
    final names = [
      'zhenguojian-0.9.7+88-arm64-v8a.apk',
      'languojian-0.9.4+85-arm64-v8a.apk',
      'hongguojian-0.9.1+82-arm64-v8a.apk',
    ];
    expect(
      pickNewestAsset('zhenguojian', names)!.version,
      const AppVersion(0, 9, 7, 88),
    );
    expect(
      pickNewestAsset('languojian', names)!.version,
      const AppVersion(0, 9, 4, 85),
    );
    expect(
      pickNewestAsset('hongguojian', names)!.version,
      const AppVersion(0, 9, 1, 82),
    );
  });

  test('updater download tries fast mirrors before GitHub', () {
    const apkUrl =
        'https://github.com/kuoluoss/zhenguojian/releases/download/v0.9.9/zhenguojian-0.9.9+93-arm64-v8a.apk';
    final sources = updaterDownloadSources(apkUrl);
    expect(sources.map((source) => source.name).toList(), [
      'gh-proxy',
      'ghfast',
      'github',
    ]);
    expect(sources[0].url, 'https://gh-proxy.com/$apkUrl');
    expect(sources[1].url, 'https://ghfast.top/$apkUrl');
    expect(sources[2].url, apkUrl);
  });

  test('updater transports try direct before system proxy fallback', () {
    expect(updaterTransports(null), [null]);
    expect(updaterTransports('PROXY 127.0.0.1:7890'), [
      null,
      'PROXY 127.0.0.1:7890',
    ]);
  });
}
