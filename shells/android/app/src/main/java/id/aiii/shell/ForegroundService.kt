package id.aiii.shell

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.util.Log

internal const val FG_STATE_GRANTED = "granted"
internal const val FG_STATE_REFUSED = "refused"
internal const val FG_STATE_RELEASED = "released"
internal const val FG_STATE_TIMEOUT = "timeout"
internal const val FG_RELEASE_DEBOUNCE_MS = 5_000L

internal enum class HoldState {
    ACTIVE,
    RELEASED,
    REFUSED,
    TIMED_OUT,
}

object ForegroundBridge : mobile.ForegroundNeedListener {
    @Volatile private var ctx: Context? = null
    @Volatile private var runtime: mobile.Runtime? = null
    @Volatile internal var reportHook: ((String, String, Long) -> Unit)? = null
    @Volatile internal var holdState: HoldState = HoldState.RELEASED
    private val main: Handler? by lazy {
        Looper.getMainLooper()?.let { Handler(it) }
    }
    private var cancelPendingStop: (() -> Unit)? = null

    fun attach(context: Context, rt: mobile.Runtime) {
        ctx = context.applicationContext
        runtime = rt
    }

    internal fun report(kind: String, detail: String, need: Long) {
        val hook = reportHook
        if (hook != null) {
            hook(kind, detail, need)
            return
        }
        try {
            runtime?.reportForegroundState(kind, detail, need)
        } catch (e: Exception) {
            Log.w("AIIOS", "foreground state report failed ($kind): $e")
        }
    }

    internal fun dispatchNeed(
        active: Boolean,
        reason: String,
        need: Long,
        startService: (String, Long) -> Unit,
        scheduleStop: (Long, () -> Unit) -> () -> Unit,
        stopServiceNow: () -> Unit = { ForegroundService.stopNow() },
        reportState: (String, String, Long) -> Unit = ::report,
    ) {
        cancelPendingStop?.invoke()
        cancelPendingStop = null
        if (active) {
            holdState = HoldState.ACTIVE
            try {
                startService(reason, need)
            } catch (e: Exception) {
                holdState = HoldState.REFUSED
                Log.w("AIIOS", "foreground hold refused by OS: $e")
                reportState(FG_STATE_REFUSED, "start refused: ${e.message ?: e.javaClass.simpleName}", need)
            }
        } else {
            cancelPendingStop = scheduleStop(FG_RELEASE_DEBOUNCE_MS) {
                cancelPendingStop = null
                if (holdState == HoldState.ACTIVE) {
                    holdState = HoldState.RELEASED
                }
                stopServiceNow()
            }
        }
    }

    override fun need(active: Boolean, reason: String, need: Long) {
        val c = ctx ?: return
        val h = main ?: return
        h.post {
            dispatchNeed(
                active = active,
                reason = reason,
                need = need,
                startService = { why, n ->
                    val i = Intent(c, ForegroundService::class.java).putExtra("reason", why).putExtra("need", n)
                    c.startForegroundService(i)
                },
                scheduleStop = { delayMs, stop ->
                    val r = Runnable { stop() }
                    h.postDelayed(r, delayMs)
                    val cancel: () -> Unit = { h.removeCallbacks(r) }
                    cancel
                },
            )
        }
    }
}

class ForegroundService : Service() {
    companion object {
        @Volatile internal var instance: ForegroundService? = null

        internal fun stopNow(reportState: (String, String, Long) -> Unit = ForegroundBridge::report) {
            instance?.releaseVoluntarily(reportState = reportState)
        }
    }

    @Volatile internal var promoted = false
        private set

    @Volatile internal var serving: Long = 0L
        private set

    private val needs = HashMap<Int, Long>()

    internal fun started(startId: Int, need: Long) {
        synchronized(needs) { needs[startId] = need }
        serving = need
    }

    private fun needOf(startId: Int): Long? = synchronized(needs) { needs[startId] }

    @Volatile private var granted: Long = 0L

    override fun onCreate() {
        super.onCreate()
        instance = this
    }

    override fun onDestroy() {
        promoted = false
        if (instance === this) instance = null
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    internal fun promote(
        startFg: () -> Unit,
        stopFg: () -> Unit = { stopForeground(STOP_FOREGROUND_REMOVE) },
        stopSelfNow: () -> Unit = { stopSelf() },
        reportState: (String, String, Long) -> Unit = ForegroundBridge::report,
        currentHoldState: () -> HoldState = { ForegroundBridge.holdState },
        need: Long = serving,
    ) {
        try {
            startFg()
        } catch (e: Exception) {
            ForegroundBridge.holdState = HoldState.REFUSED
            promoted = false
            if (instance === this) instance = null
            Log.w("AIIOS", "startForeground refused by OS: $e")
            reportState(
                FG_STATE_REFUSED,
                "startForeground refused: ${e.message ?: e.javaClass.simpleName}",
                need,
            )
            stopSelfNow()
            return
        }
        val state = currentHoldState()
        if (state != HoldState.ACTIVE) {
            promoted = false
            if (instance === this) instance = null
            try {
                stopFg()
            } finally {
                stopSelfNow()
            }
            if (state == HoldState.RELEASED) {
                reportState(FG_STATE_RELEASED, "", need)
            }
            return
        }
        promoted = true
        granted = need
        instance = this
        reportState(FG_STATE_GRANTED, "dataSync", need)
    }

    internal fun releaseVoluntarily(
        stopFg: () -> Unit = { stopForeground(STOP_FOREGROUND_REMOVE) },
        stopSelfNow: () -> Unit = { stopSelf() },
        reportState: (String, String, Long) -> Unit = ForegroundBridge::report,
    ) {
        if (!promoted) return
        promoted = false
        if (instance === this) instance = null
        try {
            stopFg()
        } finally {
            stopSelfNow()
        }
        reportState(FG_STATE_RELEASED, "", serving)
    }

    internal fun handleTimeout(
        fgsType: Int,
        need: Long? = null,
        stopFg: () -> Unit = { stopForeground(STOP_FOREGROUND_REMOVE) },
        stopSelfNow: () -> Unit = { stopSelf() },
        reportState: (String, String, Long) -> Unit = ForegroundBridge::report,
    ) {
        Log.w("AIIOS", "foreground dataSync budget exhausted (type $fgsType) — stopping")
        val holding = promoted
        val held = granted
        ForegroundBridge.holdState = HoldState.TIMED_OUT
        promoted = false
        if (instance === this) instance = null
        if (need != null) {
            reportState(FG_STATE_TIMEOUT, "dataSync", need)
        }
        if (holding && held != need) {
            reportState(FG_STATE_TIMEOUT, "dataSync", held)
        }
        try {
            stopFg()
        } finally {
            stopSelfNow()
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val reason = intent?.getStringExtra("reason") ?: "working"
        val need = intent?.getLongExtra("need", 0L) ?: 0L
        started(startId, need)
        promote(
            need = need,
            startFg = {
                val channel = "aiios_fg"
                val nm = getSystemService(NotificationManager::class.java)
                nm.createNotificationChannel(
                    NotificationChannel(channel, "AII OS activity", NotificationManager.IMPORTANCE_LOW)
                )
                val n: Notification = Notification.Builder(this, channel)
                    .setSmallIcon(android.R.drawable.stat_notify_sync)
                    .setContentTitle("AII OS is working")
                    .setContentText(reason)
                    .setOngoing(true)
                    .build()
                if (Build.VERSION.SDK_INT >= 29) {
                    startForeground(1, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
                } else {
                    startForeground(1, n)
                }
            },
            stopSelfNow = { stopSelf() },
        )
        return START_NOT_STICKY
    }

    override fun onTimeout(startId: Int, fgsType: Int) {
        handleTimeout(fgsType, needOf(startId))
    }

    override fun onTimeout(startId: Int) {
        handleTimeout(ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC, needOf(startId))
    }
}
