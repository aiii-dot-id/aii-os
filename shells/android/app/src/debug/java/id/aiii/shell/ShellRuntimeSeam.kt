package id.aiii.shell

import android.content.BroadcastReceiver
import android.os.SystemClock
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference

internal class WakeHoldProbe(
    val useRealRuntime: Boolean,
    val coldStartDelayMs: Long,
    val beforeRealTimeWake: (() -> Unit)? = null,
    val afterRealTimeWake: (() -> Unit)? = null,
) {
    val onReceiveEntered = CountDownLatch(1)
    val onReceiveReturned = CountDownLatch(1)
    val catchUpEntered = CountDownLatch(1)
    val realTimeWakeDone = CountDownLatch(1)
    val releaseCatchUp = CountDownLatch(1)
    val catchUpExited = CountDownLatch(1)
    val firstFinish = CountDownLatch(1)

    val onReceiveEnteredAtMs = AtomicLong(-1L)
    val onReceiveReturnedAtMs = AtomicLong(-1L)
    val catchUpEnteredAtMs = AtomicLong(-1L)
    val catchUpExitedAtMs = AtomicLong(-1L)
    val firstFinishAtMs = AtomicLong(-1L)
    val finishCount = AtomicInteger(0)
    val timeWakeInvocations = AtomicInteger(0)
    val catchUpThreadName = AtomicReference<String>("")
    val catchUpDispatchSite = AtomicReference<String>("")
    val realTimeWakeError = AtomicReference<String>("")
    val scheduledWakeMs = CopyOnWriteArrayList<Long>()
}

internal object ShellRuntimeSeam {
    @Volatile private var activeProbe: WakeHoldProbe? = null
    private val syntheticWarm = AtomicBoolean(false)

    fun installProbe(
        resetCold: Boolean,
        useRealRuntime: Boolean,
        coldStartDelayMs: Long,
        beforeRealTimeWake: (() -> Unit)? = null,
        afterRealTimeWake: (() -> Unit)? = null,
    ): WakeHoldProbe {
        if (resetCold) {
            syntheticWarm.set(false)
            resetAppRuntimeForTest(shutdownExisting = useRealRuntime)
        }
        val probe = WakeHoldProbe(
            useRealRuntime = useRealRuntime,
            coldStartDelayMs = coldStartDelayMs,
            beforeRealTimeWake = beforeRealTimeWake,
            afterRealTimeWake = afterRealTimeWake,
        )
        activeProbe = probe
        return probe
    }

    fun clearProbe(shutdownExisting: Boolean) {
        activeProbe?.releaseCatchUp?.countDown()
        activeProbe = null
        syntheticWarm.set(false)
        resetAppRuntimeForTest(shutdownExisting = shutdownExisting)
    }

    private fun resetAppRuntimeForTest(shutdownExisting: Boolean) {
        val cls = AppRuntime::class.java
        val lockField = cls.getDeclaredField("lock").apply { isAccessible = true }
        val stateField = cls.getDeclaredField("state").apply { isAccessible = true }
        val startingField = cls.getDeclaredField("starting").apply { isAccessible = true }
        val pendingField = cls.getDeclaredField("pending").apply { isAccessible = true }
        val retryFromField = cls.getDeclaredField("retryFrom").apply { isAccessible = true }
        val lock = lockField.get(AppRuntime)!!
        val oldRt: mobile.Runtime?
        synchronized(lock) {
            oldRt = (stateField.get(AppRuntime) as? AppRuntime.State)?.runtime
            stateField.set(AppRuntime, AppRuntime.State())
            startingField.setBoolean(AppRuntime, false)
            (pendingField.get(AppRuntime) as MutableList<*>).clear()
            retryFromField.set(AppRuntime, null)
        }
        if (shutdownExisting && oldRt != null) {
            try {
                oldRt.shutdown()
            } catch (_: Throwable) {
            }
        }
    }

    fun start(home: String): mobile.Runtime? {
        val probe = activeProbe
        if (probe != null && !probe.useRealRuntime) {
            if (probe.coldStartDelayMs > 0) {
                Thread.sleep(probe.coldStartDelayMs)
            }
            syntheticWarm.set(true)
            return null
        }
        return mobile.Mobile.start("$home/config.json", home, DeviceKeystore)
    }

    fun restart(from: mobile.Runtime): mobile.Runtime =
        from.restart()

    fun hasRuntime(state: AppRuntime.State): Boolean =
        state.runtime != null || (activeProbe != null && !activeProbe!!.useRealRuntime && syntheticWarm.get())

    fun timeWake(rt: mobile.Runtime?) {
        val probe = activeProbe
        if (probe != null) {
            probe.timeWakeInvocations.incrementAndGet()
            probe.catchUpEnteredAtMs.compareAndSet(-1L, SystemClock.elapsedRealtime())
            probe.catchUpThreadName.set(Thread.currentThread().name)
            val caller = Throwable().stackTrace
                .drop(1)
                .take(4)
                .joinToString("<-") { "${it.className.substringAfterLast('.')}.${it.methodName}:${it.lineNumber}" }
            probe.catchUpDispatchSite.set(caller)
            probe.catchUpEntered.countDown()
            try {
                if (probe.useRealRuntime) {
                    try {
                        probe.beforeRealTimeWake?.invoke()
                        rt?.timeWake()
                        probe.afterRealTimeWake?.invoke()
                    } catch (t: Throwable) {
                        probe.realTimeWakeError.set("${t::class.java.name}: ${t.message}")
                    } finally {
                        probe.realTimeWakeDone.countDown()
                    }
                }
                probe.releaseCatchUp.await(30, TimeUnit.SECONDS)
            } finally {
                probe.catchUpExitedAtMs.compareAndSet(-1L, SystemClock.elapsedRealtime())
                probe.catchUpExited.countDown()
            }
            return
        }
        rt?.timeWake()
    }

    fun onScheduleWake(atUnixMs: Long) {
        activeProbe?.scheduledWakeMs?.add(atUnixMs)
    }

    fun onReceiveEntered() {
        val probe = activeProbe ?: return
        probe.onReceiveEnteredAtMs.compareAndSet(-1L, SystemClock.elapsedRealtime())
        probe.onReceiveEntered.countDown()
    }

    fun onReceiveReturned() {
        val probe = activeProbe ?: return
        probe.onReceiveReturnedAtMs.compareAndSet(-1L, SystemClock.elapsedRealtime())
        probe.onReceiveReturned.countDown()
    }

    fun finishBroadcast(result: BroadcastReceiver.PendingResult) {
        val probe = activeProbe
        if (probe != null) {
            val now = SystemClock.elapsedRealtime()
            probe.firstFinishAtMs.compareAndSet(-1L, now)
            probe.finishCount.incrementAndGet()
            probe.firstFinish.countDown()
        }
        result.finish()
    }
}
