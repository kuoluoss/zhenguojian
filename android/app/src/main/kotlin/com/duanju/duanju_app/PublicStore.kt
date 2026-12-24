package com.duanju.duanju_app

import android.Manifest
import android.content.Context
import android.content.ContentValues
import android.content.pm.PackageManager
import android.media.MediaMetadataRetriever
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.os.Handler
import android.os.Looper
import android.provider.MediaStore
import io.flutter.plugin.common.BinaryMessenger
import io.flutter.plugin.common.MethodCall
import io.flutter.plugin.common.MethodChannel
import java.io.File
import java.io.FileInputStream
import java.io.FileOutputStream
import java.util.concurrent.Executors

/** 公共成品区：Download/<应用名>/<剧名>/第01集.mkv，MediaStore.Downloads 写入，无需目录授权。 */
class PublicStore(context: Context) : MethodChannel.MethodCallHandler {
    private val appContext: Context = context.applicationContext
    private val mainHandler = Handler(Looper.getMainLooper())
    private val io = Executors.newSingleThreadExecutor()

    override fun onMethodCall(call: MethodCall, result: MethodChannel.Result) {
        when (call.method) {
            "ensurePublicStoragePermission" -> result.success(legacyReady())
            "publicPublish" -> run(call, result) { publish(call) }
            "publicDelete" -> run(call, result) { delete(call) }
            "publicCopyOut" -> run(call, result) { copyOut(call) }
            "publicProbe" -> run(call, result) { probe(call) }
            else -> result.notImplemented()
        }
    }

    private fun run(call: MethodCall, result: MethodChannel.Result, block: () -> Any?) {
        io.execute {
            try {
                val value = block()
                mainHandler.post { result.success(value) }
            } catch (error: Exception) {
                mainHandler.post { result.error("public_store", error.message ?: error.javaClass.simpleName, null) }
            }
        }
    }

    private fun legacyReady(): Boolean {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) return true
        return appContext.checkSelfPermission(Manifest.permission.WRITE_EXTERNAL_STORAGE) == PackageManager.PERMISSION_GRANTED
    }

    private fun legacyRoot(): File {
        @Suppress("DEPRECATION")
        val downloads = Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS)
        return File(downloads, appName())
    }

    private fun appName(): String = appContext.applicationInfo.loadLabel(appContext.packageManager).toString()

    private fun publish(call: MethodCall): Map<String, Any?> {
        val folder = call.argument<String>("folder") ?: throw IllegalArgumentException("缺少目录名")
        val name = call.argument<String>("name") ?: throw IllegalArgumentException("缺少文件名")
        val source = call.argument<String>("source") ?: throw IllegalArgumentException("缺少成品文件")
        val mime = call.argument<String>("mime") ?: "video/x-matroska"
        if (folder.contains('/') || folder.contains('\\') || folder == ".." || name.contains('/') || name.contains('\\')) {
            throw IllegalArgumentException("成品文件名无效")
        }
        val file = File(source)
        if (!file.isFile || file.length() <= 0) throw IllegalStateException("成品文件尚未生成")
        // 公共路径：Download/<应用名>/<剧名>/<第NN集.mkv>，应用名同时隔离「真果鉴 / 蓝果鉴」。
        val relativeDir = "${Environment.DIRECTORY_DOWNLOADS}/${appName()}/$folder"
        val relative = "$relativeDir/$name"
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            val resolver = appContext.contentResolver
            val collection = MediaStore.Downloads.getContentUri(MediaStore.VOLUME_EXTERNAL_PRIMARY)
            val existing = resolver.query(
                collection,
                arrayOf(MediaStore.Downloads._ID, MediaStore.Downloads.RELATIVE_PATH, MediaStore.Downloads.DISPLAY_NAME),
                "${MediaStore.Downloads.RELATIVE_PATH}=? AND ${MediaStore.Downloads.DISPLAY_NAME}=?",
                arrayOf("$relativeDir/", name),
                null
            )
            var target: Uri? = null
            existing?.use { cursor ->
                if (cursor.moveToFirst()) {
                    val id = cursor.getLong(0)
                    target = android.content.ContentUris.withAppendedId(collection, id)
                }
            }
            if (target == null) {
                val values = ContentValues().apply {
                    put(MediaStore.Downloads.DISPLAY_NAME, name)
                    put(MediaStore.Downloads.RELATIVE_PATH, "$relativeDir/")
                    put(MediaStore.Downloads.MIME_TYPE, mime)
                    put(MediaStore.Downloads.IS_PENDING, 1)
                }
                target = resolver.insert(collection, values) ?: throw IllegalStateException("无法在公共下载目录创建文件")
            } else {
                val values = ContentValues().apply {
                    put(MediaStore.Downloads.MIME_TYPE, mime)
                    put(MediaStore.Downloads.IS_PENDING, 1)
                }
                resolver.update(target!!, values, null, null)
            }
            val uri = target!!
            try {
                resolver.openOutputStream(uri, "wt")?.use { output -> FileInputStream(file).use { input -> input.copyTo(output, 1 shl 20) } }
                    ?: throw IllegalStateException("无法写入公共下载目录")
                val done = ContentValues().apply { put(MediaStore.Downloads.IS_PENDING, 0) }
                resolver.update(uri, done, null, null)
            } catch (error: Exception) {
                try { resolver.delete(uri, null, null) } catch (_: Exception) {}
                throw error
            }
            return mapOf("uri" to uri.toString(), "size" to file.length(), "modified" to file.lastModified())
        }
        if (!legacyReady()) throw SecurityException("需要存储权限才能写入公共下载目录")
        val dir = File(legacyRoot(), folder)
        if (!dir.isDirectory && !dir.mkdirs()) throw IllegalStateException("无法创建公共下载目录")
        val temp = File(dir, ".$name.part")
        FileInputStream(file).use { input -> FileOutputStream(temp).use { output -> input.copyTo(output, 1 shl 20) } }
        val target = File(dir, name)
        if (target.exists()) target.delete()
        if (!temp.renameTo(target)) { temp.delete(); throw IllegalStateException("无法保存成品到公共下载目录") }
        @Suppress("DEPRECATION")
        android.media.MediaScannerConnection.scanFile(appContext, arrayOf(target.absolutePath), arrayOf(mime), null)
        return mapOf("uri" to Uri.fromFile(target).toString(), "size" to target.length(), "modified" to target.lastModified())
    }

    private fun delete(call: MethodCall): Boolean {
        val uri = call.argument<String>("uri") ?: return false
        val publicPath = call.argument<String>("path") ?: return false
        if (uri.startsWith("content://")) {
            return try {
                val parsed = Uri.parse(uri)
                val collection = MediaStore.Downloads.getContentUri(MediaStore.VOLUME_EXTERNAL_PRIMARY)
                if (parsed.authority != collection.authority) return false
                appContext.contentResolver.delete(parsed, null, null) > 0
            } catch (_: Exception) { false }
        }
        if (uri.startsWith("file://")) {
            val file = File(Uri.parse(uri).path ?: return false)
            val root = legacyRoot().canonicalFile
            if (!file.canonicalFile.path.startsWith(root.path + File.separator)) return false
            val removed = file.delete()
            @Suppress("DEPRECATION")
            android.media.MediaScannerConnection.scanFile(appContext, arrayOf(file.absolutePath), null, null)
            return removed
        }
        return false
    }

    private fun copyOut(call: MethodCall): String {
        val uri = Uri.parse(call.argument<String>("uri") ?: throw IllegalArgumentException("缺少成品位置"))
        val target = File(call.argument<String>("target") ?: throw IllegalArgumentException("缺少缓存位置"))
        target.parentFile?.mkdirs()
        val input = if (uri.scheme == "file") FileInputStream(uri.path!!) else appContext.contentResolver.openInputStream(uri) ?: throw IllegalStateException("公共目录成品不可读")
        input.use { source -> FileOutputStream(target).use { output -> source.copyTo(output, 1 shl 20) } }
        return "ok"
    }

    private fun probe(call: MethodCall): Map<String, Any?>? {
        val uri = Uri.parse(call.argument<String>("uri") ?: return null)
        val retriever = MediaMetadataRetriever()
        try {
            if (uri.scheme == "file") retriever.setDataSource(uri.path!!) else retriever.setDataSource(appContext, uri)
            val duration = retriever.extractMetadata(MediaMetadataRetriever.METADATA_KEY_DURATION)?.toLongOrNull() ?: 0L
            val mime = retriever.extractMetadata(MediaMetadataRetriever.METADATA_KEY_MIMETYPE) ?: ""
            val hasVideo = retriever.extractMetadata(MediaMetadataRetriever.METADATA_KEY_HAS_VIDEO) == "yes"
            val width = retriever.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_WIDTH)?.toIntOrNull() ?: 0
            val height = retriever.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_HEIGHT)?.toIntOrNull() ?: 0
            if (!hasVideo || duration <= 0 || width <= 0) throw IllegalStateException("成品不是可播放的视频")
            return mapOf("durationMs" to duration, "mime" to mime, "width" to width, "height" to height)
        } finally {
            try { retriever.release() } catch (_: Exception) {}
        }
    }
}

object StorageChannel {
    fun register(messenger: BinaryMessenger, context: Context) {
        MethodChannel(messenger, "duanju/storage")
            .setMethodCallHandler(PublicStore(context.applicationContext))
    }
}
