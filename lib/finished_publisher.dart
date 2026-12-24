part of 'media_library.dart';

/// 自动成品化：下载完成的每集先在私有目录转封装/校验为单个成品，
/// 再写入公共 Download/<应用名>/<剧名>/第NN集.mkv（直链为 .mp4）；
/// 公共成品校验成功后才通知 Go 核心删除私有原始下载（m3u8/分片/密钥/直链原件）。
extension FinishedPublishing on MediaLibrary {
  bool get publishing => _pumping || _migrating;

  Future<bool> _ensurePublicStorage() async {
    if (!PublicStore.supported) return false;
    if (!_publicPermissionRequested) {
      _publicPermissionRequested = true;
      final granted = await PublicStore.ensurePermission();
      if (!granted) {
        publicError = '需要存储权限才能把成品保存到公共下载目录';
        return false;
      }
    }
    return true;
  }

  /// 后台轮询入口：把下载完成但尚未成品化的分集做成成品并发布。
  Future<void> pumpFinished() async {
    if (_pumping || _migrating || busy) return;
    _pumping = true;
    try {
      if (!await _ensurePublicStorage()) return;
      if (_migrating || busy) return;
      final jobs = await repository.downloads();
      var missing = false;
      for (final job in jobs.where((job) => job.finished)) {
        final exists = job.publicUri.startsWith('content://')
            ? await PublicStore.probe(PublicStoreFile(uri: job.publicUri, relative: job.publicFile, size: job.publicBytes, modified: 0)) != null
            : await File(job.publicUri.startsWith('file://') ? Uri.parse(job.publicUri).toFilePath() : job.publicUri).exists();
        if (!exists) {
          await repository.requeueFinished(job.id);
          missing = true;
        }
      }
      if (missing) {
        publicError = '公共下载目录中的成品已被移除，正在自动重新下载';
        return;
      }
      final pending = jobs.where((job) => job.completed && job.publicPath.isEmpty).toList();
      if (pending.isNotEmpty) {
        await _publishPending(pending);
      }
      final info = await repository.migrationInfo();
      if (info['done'] != true && !automaticWorker && DateTime.now().isAfter(_migrationRetryAt)) {
        await _runLegacyMigration();
      }
      // 主引擎和后台服务引擎（已注册 duanju/storage 通道）都可触发自动导出；
      // 两边的并发由 _task 的 workLease('media') 互斥。
      if (store.autoExport) {
        unawaited(maybeExport());
      }
    } catch (failure) {
      publicError = failure.toString();
    } finally {
      _pumping = false;
    }
  }

  Future<void> _publishPending(List<DownloadJob> pending) async {
    var consecutive = 0;
    for (final job in pending) {
      if (_disposed) return;
      try {
        await _task(
          '生成成品：${job.drama.title} 第${job.episode.number}集',
          (temporary) => _publishOne(job, temporary),
          sources: {job.drama.source},
        );
        consecutive = 0;
        publicError = '';
      } catch (failure) {
        if (_otherWorkerBusy(failure)) break;
        consecutive++;
        publicError = '第 ${job.episode.number} 集成品生成失败：$failure';
        if (failure.toString().contains('权限')) break;
        if (consecutive >= 3) break;
      }
    }
  }

  Future<void> _publishOne(DownloadJob job, Directory temporary) async {
    _check();
    final plan = await repository.localPlayback(job.drama, job.episode);
    _check();
    if (plan == null || !plan.local) {
      throw AppFailure('第 ${job.episode.number} 集尚未完整下载');
    }
    if (plan.url.isEmpty) throw AppFailure('第 ${job.episode.number} 集原始文件缺失');
    final folder = PublicStore.folderFor(job.drama);
    final isDirect = job.isDirect || path.extension(plan.url).toLowerCase() != '.m3u8';
    final name = PublicStore.fileName(job.episode.number, isDirect ? 'mp4' : 'mkv');
    final String publishSource;
    final String mime;
    if (isDirect) {
      if (!await File(plan.url).exists()) throw AppFailure('第 ${job.episode.number} 集原始直链文件缺失');
      final probe = await executor.probe(plan.url);
      _check();
      verifyMediaDuration(probe, 0);
      if (probe.videoCodec.isEmpty) throw AppFailure('直链文件不是有效视频');
      publishSource = plan.url;
      mime = 'video/mp4';
    } else {
      status = '合成第 ${job.episode.number} 集成品';
      notifyListeners();
      final output = path.join(temporary.path, 'finished.mkv');
      final input = <String>[];
      if (plan.decryptionKey.isNotEmpty) input.addAll(['-decryption_key', plan.decryptionKey]);
      input.addAll(['-allowed_extensions', 'ALL', '-extension_picky', '0']);
      await executor.run([
        ...input,
        '-i',
        plan.url,
        '-map',
        '0:v:0',
        '-map',
        '0:a:0?',
        '-c',
        'copy',
        '-map_metadata',
        '-1',
        '-avoid_negative_ts',
        'make_zero',
        '-f',
        'matroska',
        output,
      ]);
      _check();
      final probe = await executor.probe(output);
      _check();
      verifyMediaDuration(probe, 0);
      publishSource = output;
      mime = 'video/x-matroska';
    }
    _check();
    final published = await PublicStore.publish(folder, name, publishSource, mime: mime);
    final verified = await _verifyPublic(published, await File(publishSource).length(), mime);
    if (!verified) {
      await PublicStore.remove(published.uri, published.relative);
      throw AppFailure('公共目录成品校验失败，原始下载已保留');
    }
    _check();
    await repository.finishDownload(
      job.id,
      uri: published.uri,
      path: published.uri,
      bytes: await File(publishSource).length(),
      mime: mime,
      folder: folder,
      name: name,
    );
  }

  Future<bool> _verifyPublic(PublicStoreFile file, int expectedBytes, String mime) async {
    if (file.uri.startsWith('content://')) {
      if (file.size != expectedBytes) return false;
      final info = await PublicStore.probe(file);
      return info != null && (info['durationMs'] as num? ?? 0) > 0;
    }
    final local = File(file.uri.startsWith('file://') ? Uri.parse(file.uri).toFilePath() : file.uri);
    if (!await local.exists()) return false;
    final length = await local.length();
    if (length <= 0 || length != expectedBytes) return false;
    try {
      final probe = await executor.probe(local.path);
      return probe.videoCodec.isNotEmpty && probe.duration > 0;
    } catch (_) {
      return false;
    }
  }

  /// 自动迁移旧数据：旧目录里已完成但未成品化的分集 → 成品化进公共目录；
  /// 旧 exports/library 成品 → 复制到公共目录；全部校验完整后才删除旧文件并标记完成。
  Future<void> _runLegacyMigration() async {
    if (_migrating || busy) return;
    _migrating = true;
    migrationStatus = '正在把旧下载迁移到公共下载目录…';
    notifyListeners();
    try {
      if (!await _ensurePublicStorage()) {
        migrationStatus = '等待存储权限以迁移旧下载';
        return;
      }
      final jobs = await repository.downloads();
      final pending = jobs.where((job) => job.completed && job.publicPath.isEmpty).toList();
      if (pending.isNotEmpty) {
        await _publishPending(pending);
        final after = await repository.downloads();
        final left = after.where((job) => job.completed && job.publicPath.isEmpty).length;
        if (left > 0) {
          migrationStatus = '旧下载还有 $left 集未迁移，将在后台继续重试';
          return;
        }
      }
      // 只有旧导出/合并成品、没有待处理下载任务时，root 与 _items 尚未加载；先读取再映射。
      await reload();
      final rootDir = root;
      if (rootDir == null) return;
      var copied = 0;
      final exportsDir = Directory(path.join(rootDir, 'exports'));
      if (await exportsDir.exists()) {
        await for (final entry in exportsDir.list(recursive: true, followLinks: false)) {
          if (entry is! File || path.extension(entry.path).toLowerCase() != '.mkv') continue;
          final relative = path.relative(entry.path, from: exportsDir.path);
          final parts = relative.split(Platform.pathSeparator);
          if (parts.length < 2) throw AppFailure('旧导出无法识别，已保留：$relative');
          var show = parts.first;
          final match = RegExp(r'^(.*) \[[^\]]+-[0-9a-f]{12}\]$').firstMatch(show);
          if (match != null) show = match.group(1)!;
          final ep = RegExp(r'S(\d+)E(\d+)').firstMatch(path.basenameWithoutExtension(entry.path));
          if (ep == null) throw AppFailure('旧导出无法识别，已保留：$relative');
          final season = int.tryParse(ep.group(1)!) ?? 0;
          final number = int.tryParse(ep.group(2)!) ?? 0;
          if (number < 1) throw AppFailure('旧导出无法识别，已保留：$relative');
          final folder = PublicStore.folderFor(Drama(id: '', source: '', title: show));
          final name = season == 0 ? '特别篇_${number.toString().padLeft(2, '0')}.mkv' : PublicStore.fileName(number, 'mkv');
          final size = await entry.length();
          if (size <= 0) throw AppFailure('旧导出文件不完整，已保留：$relative');
          final published = await PublicStore.publish(folder, name, entry.path, mime: 'video/x-matroska');
          if (!await _verifyPublic(published, size, 'video/x-matroska')) {
            throw AppFailure('旧导出迁移校验失败：$relative');
          }
          copied++;
        }
      }
      final libraryDir = Directory(path.join(rootDir, 'library'));
      if (await libraryDir.exists()) {
        await for (final entry in libraryDir.list(recursive: true, followLinks: false)) {
          if (entry is! File || path.basename(entry.path) != 'full.mkv') continue;
          final item = _items.where((item) => item.merged && fileFor(item) == entry.path).firstOrNull;
          if (item == null) throw AppFailure('旧合并成品无法识别，已保留：${path.basename(entry.parent.path)}');
          final size = await entry.length();
          if (size <= 0) throw AppFailure('旧合并成品不完整，已保留：${path.basename(entry.parent.path)}');
          final folder = PublicStore.folderFor(item.drama);
          final first = item.episodes.isNotEmpty ? item.episodes.first : 1;
          final last = item.episodes.isNotEmpty ? item.episodes.last : first;
          final name = '合并_第$first-$last集.mkv';
          final published = await PublicStore.publish(folder, name, entry.path, mime: 'video/x-matroska');
          if (!await _verifyPublic(published, size, 'video/x-matroska')) {
            throw AppFailure('旧合并成品迁移校验失败：${path.basename(entry.parent.path)}');
          }
          copied++;
        }
      }
      var reclaimed = 0;
      for (final directory in [exportsDir, libraryDir]) {
        if (await directory.exists()) {
          reclaimed += await _treeBytes(directory);
          await directory.delete(recursive: true);
        }
      }
      final oldLibraryFile = File(path.join(rootDir, 'media-library.json'));
      if (await oldLibraryFile.exists()) await oldLibraryFile.delete();
      final oldQueue = File(path.join(rootDir, 'merge-queue.json'));
      if (await oldQueue.exists()) await oldQueue.delete();
      for (final name in ['.merge-work', '.media-work']) {
        final directory = Directory(path.join(rootDir, name));
        if (await directory.exists()) await directory.delete(recursive: true);
      }
      final info = await repository.migrationInfo();
      await repository.completeMigration(
        reclaimedBytes: reclaimed + ((info['reclaimed'] as num?)?.toInt() ?? 0),
        migratedCount: copied + jobs.where((job) => job.publicPath.isNotEmpty).length,
      );
      migrationStatus = '';
      notifyListeners();
    } catch (failure) {
      if (_otherWorkerBusy(failure)) return;
      _migrationRetryAt = DateTime.now().add(const Duration(minutes: 5));
      migrationStatus = '旧下载迁移未完成：$failure（旧文件已保留，稍后自动重试）';
      notifyListeners();
    } finally {
      _migrating = false;
    }
  }

  /// 另一个 isolate（主引擎 / 后台服务引擎）正持有本地媒体租约时，本轮直接让权，下一轮再试。
  bool _otherWorkerBusy(Object failure) =>
      failure.toString().contains('已有本地任务正在运行') ||
      failure.toString().contains('已有本地媒体任务正在处理');

  Future<int> _treeBytes(Directory directory) async {
    var total = 0;
    try {
      await for (final entry in directory.list(recursive: true, followLinks: false)) {
        if (entry is File) total += await entry.length();
      }
    } catch (_) {}
    return total;
  }
}
