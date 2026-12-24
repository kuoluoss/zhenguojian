import 'dart:io';

import 'package:flutter/services.dart';
import 'package:path/path.dart' as path;
import 'package:path_provider/path_provider.dart';

import 'app_build.dart';
import 'models.dart';

class PublicStoreFile {
  PublicStoreFile({
    required this.uri,
    required this.relative,
    required this.size,
    required this.modified,
  });
  final String uri;
  final String relative;
  final int size;
  final int modified;
}

class PublicStoreError implements Exception {
  PublicStoreError(this.message);
  final String message;
  @override
  String toString() => message;
}

/// 公共成品区：Download/<应用名>/<剧名>/第01集.mkv（直链为 .mp4）。
/// Android 10+ 走 MediaStore.Downloads（无需权限）；Android 8–9 走旧存储权限。
class PublicStore {
  PublicStore._();
  static const _channel = MethodChannel('duanju/storage');
  static bool get supported => Platform.isAndroid;
  static String get rootName => appName;

  static Future<bool> ensurePermission() async {
    if (!supported) return false;
    try {
      final granted = await _channel.invokeMethod<bool>('ensurePublicStoragePermission');
      return granted == true;
    } on PlatformException {
      return false;
    } on MissingPluginException {
      return false;
    }
  }

  static Future<Map<String, dynamic>?> probe(PublicStoreFile file) async {
    try {
      final info = await _channel.invokeMapMethod<Object?, Object?>('publicProbe', {'uri': file.uri});
      if (info == null) return null;
      return info.map((key, value) => MapEntry('$key', value));
    } on PlatformException {
      return null;
    } on MissingPluginException {
      return null;
    }
  }

  static Future<Map<Object?, Object?>?> _invokeMap(String method, Map<String, Object?> args) async {
    try {
      return await _channel.invokeMapMethod<Object?, Object?>(method, args);
    } on PlatformException catch (error) {
      throw PublicStoreError(error.message ?? '写入公共下载目录失败');
    } on MissingPluginException {
      throw PublicStoreError('当前安装包不支持公共下载目录');
    }
  }

  static String _segment(String name) {
    var result = name.replaceAll(RegExp(r'[<>:"/\\|?*\x00-\x1F]'), '_').trim().replaceAll(RegExp(r'[. ]+$'), '');
    if (result.isEmpty) result = '未命名';
    return String.fromCharCodes(result.runes.take(40));
  }

  static String folderFor(Drama drama) => _segment(drama.title);

  static String fileName(int episode, String extension) => '第${episode.toString().padLeft(2, '0')}集.$extension';

  static Future<PublicStoreFile> publish(
    String folder,
    String name,
    String localFile, {
    required String mime,
  }) async {
    final source = File(localFile);
    if (!await source.exists() || await source.length() <= 0) {
      throw PublicStoreError('待发布的成品文件不存在');
    }
    final result = await _invokeMap('publicPublish', {
      'folder': folder,
      'name': name,
      'source': source.path,
      'mime': mime,
    });
    if (result == null) throw PublicStoreError('写入公共下载目录失败');
    return PublicStoreFile(
      uri: result['uri'] as String? ?? '',
      relative: '$folder/$name',
      size: int.tryParse('${result['size']}') ?? 0,
      modified: int.tryParse('${result['modified']}') ?? 0,
    );
  }

  static Future<bool> remove(String uri, String publicPath) async {
    if (!supported) return false;
    try {
      final done = await _channel.invokeMethod<bool>('publicDelete', {'uri': uri, 'path': publicPath});
      return done == true;
    } on PlatformException {
      return false;
    } on MissingPluginException {
      return false;
    }
  }

  static Future<String> copyOut(String uri, String targetPath) async {
    try {
      final result = await _channel.invokeMethod<String>('publicCopyOut', {'uri': uri, 'target': targetPath});
      return result ?? 'failed';
    } on PlatformException catch (error) {
      throw PublicStoreError(error.message ?? '读取公共目录成品失败');
    } on MissingPluginException {
      throw PublicStoreError('当前安装包不支持公共下载目录');
    }
  }

  /// 把公共目录成品取回私有缓存，供 FFmpeg 合并/导出读取。
  static Future<String> materialize(PublicStoreFile file) async {
    final support = await getApplicationSupportDirectory();
    final directory = Directory(path.join(support.path, 'public-cache'));
    await directory.create(recursive: true);
    final safe = file.relative.replaceAll(RegExp(r'[^0-9A-Za-z\u4e00-\u9fff]+'), '_');
    final target = path.join(directory.path, '$safe.${file.modified}.mkv');
    final existing = File(target);
    if (await existing.exists() && await existing.length() == file.size) return target;
    final partial = File('$target.part');
    if (await partial.exists()) await partial.delete();
    try {
      final result = await _channel.invokeMethod<String>('publicCopyOut', {
        'uri': file.uri,
        'target': partial.path,
      });
      if (result != 'ok') throw PublicStoreError('读取公共目录成品失败');
    } on PlatformException catch (error) {
      throw PublicStoreError(error.message ?? '读取公共目录成品失败');
    } on MissingPluginException {
      throw PublicStoreError('当前安装包不支持公共下载目录');
    }
    if (!await partial.exists() || await partial.length() != file.size) {
      throw PublicStoreError('公共目录成品不完整');
    }
    if (await existing.exists()) await existing.delete();
    await partial.rename(target);
    return target;
  }
}
