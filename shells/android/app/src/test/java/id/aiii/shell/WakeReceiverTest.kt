package id.aiii.shell

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import android.content.ContextWrapper
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference

class WakeReceiverTest {
    private class FakeTimer {
        var scheduledDelayMs: Long = -1L
        var cancelled = false
        private var callback: (() -> Unit)? = null

        val scheduler: (Long, () -> Unit) -> () -> Unit = { delayMs, onTimeout ->
            scheduledDelayMs = delayMs
            callback = onTimeout
            { cancelled = true }
        }

        fun fire() {
            val cb = callback
            assertNotNull("timeout was never scheduled", cb)
            if (!cancelled) cb!!.invoke()
        }

        fun fireIgnoringCancel() {
            callback?.invoke()
        }
    }

    @Test fun earlyCallbackFinishesImmediatelyCancelsTimerAndNeverFinishesTwice() {
        val timer = FakeTimer()
        val finishes = AtomicInteger(0)
        lateinit var wakeDone: () -> Unit

        runBoundedWake(
            scheduleTimeout = timer.scheduler,
            wake = { done -> wakeDone = done },
            finish = { finishes.incrementAndGet() },
        )

        assertEquals(WAKE_LEASE_BOUND_MS, timer.scheduledDelayMs)
        assertEquals(0, finishes.get())
        assertFalse(timer.cancelled)

        wakeDone()
        assertEquals(1, finishes.get())
        assertTrue(timer.cancelled)

        // Neither a duplicate callback nor a racing timeout can finish twice.
        wakeDone()
        timer.fireIgnoringCancel()
        assertEquals(1, finishes.get())
    }

    @Test fun lateCallbackFinishesWithinBoundAndDoesNotFinishAgain() {
        val timer = FakeTimer()
        val finishes = AtomicInteger(0)
        lateinit var delayedWakeDone: () -> Unit

        runBoundedWake(
            scheduleTimeout = timer.scheduler,
            wake = { done -> delayedWakeDone = done },
            finish = { finishes.incrementAndGet() },
        )

        assertEquals(WAKE_LEASE_BOUND_MS, timer.scheduledDelayMs)
        assertEquals(0, finishes.get())

        // The 8s bound expires while startup is still blocked.
        timer.fire()
        assertEquals(1, finishes.get())

        // Startup finishes later: no second finish() occurs.
        delayedWakeDone()
        assertEquals(1, finishes.get())
    }

    @Test fun missingCallbackFinishesWithinBoundOnce() {
        val timer = FakeTimer()
        val finishes = AtomicInteger(0)

        runBoundedWake(
            scheduleTimeout = timer.scheduler,
            wake = { _ -> /* never calls back */ },
            finish = { finishes.incrementAndGet() },
        )

        assertEquals(0, finishes.get())
        timer.fire()
        assertEquals(1, finishes.get())
        timer.fireIgnoringCancel()
        assertEquals(1, finishes.get())
    }

    @Test fun wakeWithRuntimeRunsOffMainLooperAndFinishesOnceWhileHeldAcrossBound() {
        val mainLooper = Executors.newSingleThreadScheduledExecutor { r ->
            Thread(r, "fake-main-looper").apply { isDaemon = true }
        }
        val holdWork = CountDownLatch(1)
        try {
            val mainThread = mainLooper.submit<Thread> { Thread.currentThread() }.get(5, TimeUnit.SECONDS)
            val lockField = AppRuntime::class.java.getDeclaredField("lock").apply { isAccessible = true }
            val startingField = AppRuntime::class.java.getDeclaredField("starting").apply { isAccessible = true }
            val pendingField = AppRuntime::class.java.getDeclaredField("pending").apply { isAccessible = true }
            val completeMethod = AppRuntime::class.java.getDeclaredMethod("complete", AppRuntime.State::class.java).apply {
                isAccessible = true
            }
            synchronized(lockField.get(AppRuntime)!!) {
                startingField.setBoolean(AppRuntime, true)
                (pendingField.get(AppRuntime) as MutableList<*>).clear()
            }

            val boundMs = 80L
            val finishes = AtomicInteger(0)
            val workEntered = CountDownLatch(1)
            val workEnded = CountDownLatch(1)
            val workThread = AtomicReference<Thread>()
            val stubContext = object : ContextWrapper(null) {
                override fun getApplicationContext() = this
            }

            // 1. onReceive runs on the main looper and returns promptly.
            mainLooper.submit {
                runBoundedWake(
                    boundMs = boundMs,
                    scheduleTimeout = { delayMs, onTimeout ->
                        val f = mainLooper.schedule(onTimeout, delayMs, TimeUnit.MILLISECONDS)
                        return@runBoundedWake { f.cancel(false) }
                    },
                    wake = { finishOnce ->
                        AppRuntime.wakeWithRuntime(stubContext) {
                            workThread.set(Thread.currentThread())
                            workEntered.countDown()
                            assertTrue("held catch-up timed out", holdWork.await(5, TimeUnit.SECONDS))
                            finishOnce()
                            workEnded.countDown()
                        }
                    },
                    finish = { finishes.incrementAndGet() },
                )
            }.get(500, TimeUnit.MILLISECONDS)

            // 2. Startup completes on the main looper (AppRuntime.launch -> main.post { complete(result) }).
            // It must return promptly on the main looper so the 80ms timeout can fire while catch-up is held.
            val completeFuture = mainLooper.submit {
                completeMethod.invoke(AppRuntime, AppRuntime.State())
            }
            assertTrue("catch-up never started", workEntered.await(1, TimeUnit.SECONDS))
            completeFuture.get(200, TimeUnit.MILLISECONDS)
            assertNotEquals("catch-up ran on the main looper", mainThread, workThread.get())

            // 3. While catch-up is still held past boundMs, PendingResult.finish fires once inside the bound.
            Thread.sleep(boundMs * 2)
            assertEquals("PendingResult.finish did not fire once while catch-up was held", 1, finishes.get())
            assertEquals("catch-up ended before hold was released", 1L, workEnded.count)

            // 4. Releasing the held catch-up causes no second finish().
            holdWork.countDown()
            assertTrue("catch-up did not finish after release", workEnded.await(1, TimeUnit.SECONDS))
            Thread.sleep(50)
            assertEquals("duplicate PendingResult.finish after held catch-up ended", 1, finishes.get())
        } finally {
            holdWork.countDown()
            mainLooper.shutdownNow()
        }
    }

    @Test fun warmInlineEnsureReturnsPromptlyAndFinishesOnceWhileCatchUpHeld() {
        val mainLooper = Executors.newSingleThreadScheduledExecutor { r ->
            Thread(r, "fake-main-looper-warm").apply { isDaemon = true }
        }
        val holdCatchUp = CountDownLatch(1)
        try {
            val mainThread = mainLooper.submit<Thread> { Thread.currentThread() }.get(5, TimeUnit.SECONDS)
            val boundMs = 80L
            val finishes = AtomicInteger(0)
            val catchUpEntered = CountDownLatch(1)
            val catchUpEnded = CountDownLatch(1)
            val catchUpThread = AtomicReference<Thread>()

            // Warm path: ensure invokes its callback inline on onReceive's main looper thread.
            mainLooper.submit {
                runBoundedWake(
                    boundMs = boundMs,
                    scheduleTimeout = { delayMs, onTimeout ->
                        val f = mainLooper.schedule(onTimeout, delayMs, TimeUnit.MILLISECONDS)
                        return@runBoundedWake { f.cancel(false) }
                    },
                    wake = { finishOnce ->
                        AppRuntime.dispatchWakeCatchUp(
                            ensure = { ready -> ready("http://127.0.0.1:8180", null) },
                            onError = {},
                            catchUp = {
                                catchUpThread.set(Thread.currentThread())
                                catchUpEntered.countDown()
                                assertTrue("warm held catch-up timed out", holdCatchUp.await(5, TimeUnit.SECONDS))
                                catchUpEnded.countDown()
                            },
                            done = finishOnce,
                        )
                    },
                    finish = { finishes.incrementAndGet() },
                )
            }.get(200, TimeUnit.MILLISECONDS)

            assertTrue("warm catch-up never started", catchUpEntered.await(1, TimeUnit.SECONDS))
            assertNotEquals("warm catch-up ran on the main looper", mainThread, catchUpThread.get())

            Thread.sleep(boundMs * 2)
            assertEquals("warm PendingResult.finish did not fire once while catch-up was held", 1, finishes.get())
            assertEquals("warm catch-up ended before hold was released", 1L, catchUpEnded.count)

            holdCatchUp.countDown()
            assertTrue("warm catch-up did not finish after release", catchUpEnded.await(1, TimeUnit.SECONDS))
            Thread.sleep(50)
            assertEquals("duplicate warm PendingResult.finish after catch-up ended", 1, finishes.get())
        } finally {
            holdCatchUp.countDown()
            mainLooper.shutdownNow()
        }
    }
}
