package id.aiii.shell

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import java.util.concurrent.Executors
import java.util.concurrent.ScheduledExecutorService
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean

internal const val WAKE_LEASE_BOUND_MS = 8_000L

private val wakeLeaseTimer: ScheduledExecutorService =
    Executors.newSingleThreadScheduledExecutor { r ->
        Thread(r, "aiios-wake-lease").apply { isDaemon = true }
    }

internal fun runBoundedWake(
    boundMs: Long = WAKE_LEASE_BOUND_MS,
    scheduleTimeout: (Long, () -> Unit) -> () -> Unit,
    wake: (() -> Unit) -> Unit,
    finish: () -> Unit,
) {
    val finished = AtomicBoolean(false)
    var cancelTimeout: () -> Unit = {}
    val finishOnce = {
        if (finished.compareAndSet(false, true)) {
            cancelTimeout()
            finish()
        }
    }
    cancelTimeout = scheduleTimeout(boundMs) { finishOnce() }
    wake { finishOnce() }
}

class WakeReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        ShellRuntimeSeam.onReceiveEntered()
        try {
            val result = goAsync()
            runBoundedWake(
                scheduleTimeout = { delayMs, onTimeout ->
                    val f = wakeLeaseTimer.schedule(onTimeout, delayMs, TimeUnit.MILLISECONDS)
                    return@runBoundedWake { f.cancel(false) }
                },
                wake = { done -> AppRuntime.wakeWithRuntime(context, done) },
                finish = { ShellRuntimeSeam.finishBroadcast(result) },
            )
        } finally {
            ShellRuntimeSeam.onReceiveReturned()
        }
    }
}
