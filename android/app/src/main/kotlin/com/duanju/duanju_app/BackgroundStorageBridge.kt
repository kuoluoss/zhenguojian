package com.duanju.duanju_app

import android.content.Context
import com.pravera.flutter_foreground_task.FlutterForegroundTaskLifecycleListener
import com.pravera.flutter_foreground_task.FlutterForegroundTaskPlugin
import com.pravera.flutter_foreground_task.FlutterForegroundTaskStarter
import io.flutter.embedding.engine.FlutterEngine

/**
 * 把 duanju/storage 通道注册到 flutter_foreground_task 的后台服务引擎。
 * 后台 isolate 的成品化、缺件检测、Emby 自动导出都依赖该通道读取公共 Download 目录。
 */
class BackgroundStorageListener(context: Context) : FlutterForegroundTaskLifecycleListener {
    private val appContext = context.applicationContext

    override fun onEngineCreate(flutterEngine: FlutterEngine?) {
        if (flutterEngine != null) {
            StorageChannel.register(flutterEngine.dartExecutor.binaryMessenger, appContext)
        }
    }

    override fun onTaskStart(starter: FlutterForegroundTaskStarter) {}
    override fun onTaskRepeatEvent() {}
    override fun onTaskDestroy() {}
    override fun onEngineWillDestroy() {}

    companion object {
        @Volatile
        private var registered = false

        fun ensureRegistered(context: Context) {
            if (registered) return
            synchronized(this) {
                if (registered) return
                FlutterForegroundTaskPlugin.addTaskLifecycleListener(BackgroundStorageListener(context))
                registered = true
            }
        }
    }
}
