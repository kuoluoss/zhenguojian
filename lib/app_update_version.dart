/// 应用版本号：主.次.修 + 构建号（对应 Android versionName + versionCode）。
class AppVersion implements Comparable<AppVersion> {
  const AppVersion(this.major, this.minor, this.patch, this.build);

  final int major;
  final int minor;
  final int patch;
  final int build;

  static final RegExp _pattern = RegExp(r'^(\d+)\.(\d+)\.(\d+)(?:\+(\d+))?$');

  /// 解析 `0.9.7` 或 `0.9.7+88`；无法解析返回 null。
  static AppVersion? tryParse(String text) {
    final match = _pattern.firstMatch(text.trim());
    if (match == null) return null;
    return AppVersion(
      int.parse(match.group(1)!),
      int.parse(match.group(2)!),
      int.parse(match.group(3)!),
      int.tryParse(match.group(4) ?? '') ?? 0,
    );
  }

  AppVersion withBuild(int value) => AppVersion(major, minor, patch, value);

  @override
  int compareTo(AppVersion other) {
    if (major != other.major) return major.compareTo(other.major);
    if (minor != other.minor) return minor.compareTo(other.minor);
    if (patch != other.patch) return patch.compareTo(other.patch);
    return build.compareTo(other.build);
  }

  bool operator >(AppVersion other) => compareTo(other) > 0;

  @override
  bool operator ==(Object other) =>
      other is AppVersion &&
      major == other.major &&
      minor == other.minor &&
      patch == other.patch &&
      build == other.build;

  @override
  int get hashCode => Object.hash(major, minor, patch, build);

  @override
  String toString() => '$major.$minor.$patch+$build';
}

/// 当前安装版本：优先用构建时注入的完整版本（含构建号），否则用
/// versionName + versionCode。Flutter 的 `--split-per-abi` 会把 versionCode
/// 加上 ABI 偏移（×1000），所以回退分支要先去掉该偏移。
AppVersion currentAppVersion({
  required String versionName,
  int versionCode = 0,
  String compiledVersion = '',
}) {
  final compiled = AppVersion.tryParse(compiledVersion);
  if (compiled != null && compiled.build > 0) return compiled;
  final parsed =
      AppVersion.tryParse(versionName) ?? const AppVersion(0, 0, 0, 0);
  final build = versionCode >= 1000 ? versionCode % 1000 : versionCode;
  return build > 0 ? parsed.withBuild(build) : parsed;
}

/// 一个匹配当前版本 slug 的安装包。
class ReleaseAsset {
  const ReleaseAsset(this.fileName, this.version);

  final String fileName;
  final AppVersion version;
}

/// 从附件文件名里选出当前版本（[slug]）的最新安装包。
///
/// 文件名格式：`<slug>-<major>.<minor>.<patch>+<build>-arm64-v8a.apk`。
/// 版本号取自**文件名**而不是 Release tag：三个版本可以在同一个 Release 里
/// 带各自不同的版本号，也可以某版这一轮不发。
ReleaseAsset? pickNewestAsset(String slug, Iterable<String> fileNames) {
  final pattern = RegExp(
    '^${RegExp.escape(slug)}'
    r'-(\d+)\.(\d+)\.(\d+)\+(\d+)-arm64-v8a\.apk$',
  );
  ReleaseAsset? best;
  for (final raw in fileNames) {
    final name = raw.trim();
    final match = pattern.firstMatch(name);
    if (match == null) continue;
    final version = AppVersion(
      int.parse(match.group(1)!),
      int.parse(match.group(2)!),
      int.parse(match.group(3)!),
      int.parse(match.group(4)!),
    );
    if (best == null || version > best.version) {
      best = ReleaseAsset(name, version);
    }
  }
  return best;
}

/// 从 Release 附件页面 HTML 里提取候选 APK 文件名。
Iterable<String> apkFileNamesFromHtml(String html) {
  final normalized = html.replaceAll('%2B', '+').replaceAll('%2b', '+');
  return RegExp(
    r'[A-Za-z0-9][A-Za-z0-9._+-]*\.apk',
  ).allMatches(normalized).map((match) => match.group(0)!);
}

List<({String name, String url})> updaterDownloadSources(
  String apkUrl, {
  String mirrorPrefix = 'https://gh-proxy.com/',
  String backupPrefix = 'https://ghfast.top/',
}) => [
  (name: 'gh-proxy', url: '$mirrorPrefix$apkUrl'),
  (name: 'ghfast', url: '$backupPrefix$apkUrl'),
  (name: 'github', url: apkUrl),
];

List<String?> updaterTransports(String? proxy) => [null, ?proxy];
