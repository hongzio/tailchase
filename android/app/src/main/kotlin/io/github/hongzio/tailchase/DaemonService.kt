package io.github.hongzio.tailchase

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.os.IBinder
import java.io.File
import java.util.concurrent.Executors
import mobile.Manager
import mobile.Mobile

internal object Tailchase {
    private var manager: Manager? = null
    val daemonJobs = Executors.newSingleThreadExecutor()

    fun directory(context: Context) = File(context.noBackupFilesDir, "tailchase")

    @Synchronized
    fun open(context: Context): Manager {
        manager?.let { return it }
        val previous = context.getSharedPreferences("forward", Context.MODE_PRIVATE)
        return Mobile.openManager(
            directory(context).absolutePath,
            File(context.noBackupFilesDir, "tailcat-client.key").absolutePath,
            previous.getString("address", "").orEmpty(),
            previous.getInt("localPort", 14376).toLong(),
            previous.getInt("remotePort", 4376).toLong(),
        ).also { manager = it }
    }
}

class DaemonService : Service() {
    override fun onBind(intent: Intent): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        getSystemService(NotificationManager::class.java).createNotificationChannel(
            NotificationChannel(CHANNEL, "Tailchase services", NotificationManager.IMPORTANCE_LOW),
        )
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == STOP) {
            stopSelf()
            return START_NOT_STICKY
        }
        startForeground(1, notification())
        Tailchase.daemonJobs.execute {
            runCatching { Tailchase.open(this).startDaemon() }.onFailure { stopSelf(startId) }
        }
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        Tailchase.daemonJobs.execute { runCatching { Tailchase.open(this).stopDaemon() } }
        stopForeground(STOP_FOREGROUND_REMOVE)
        super.onDestroy()
    }

    private fun notification(): Notification {
        val open = PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val stop = PendingIntent.getService(this, 1, intent(this, true), PendingIntent.FLAG_IMMUTABLE)
        return Notification.Builder(this, CHANNEL)
            .setContentTitle(getString(R.string.app_name))
            .setContentText("Managing enabled Tailcat services")
            .setSmallIcon(R.drawable.ic_tailchase)
            .setContentIntent(open)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .addAction(Notification.Action.Builder(null, "Stop daemon", stop).build())
            .build()
    }

    companion object {
        private const val CHANNEL = "services"
        private const val STOP = "io.github.hongzio.tailchase.STOP"
        fun intent(context: Context, stop: Boolean = false): Intent =
            Intent(context, DaemonService::class.java).apply { if (stop) action = STOP }
    }
}
