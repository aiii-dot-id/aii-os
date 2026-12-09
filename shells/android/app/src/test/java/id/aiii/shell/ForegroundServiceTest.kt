package id.aiii.shell

import android.content.pm.ServiceInfo
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ForegroundServiceTest {
    private class PendingStop {
        var delayMs: Long = -1L
        var cancelled = false
        private var callback: (() -> Unit)? = null

        val scheduler: (Long, () -> Unit) -> () -> Unit = { d, cb ->
            delayMs = d
            cancelled = false
            callback = cb
            { cancelled = true }
        }

        fun fire() {
            if (!cancelled) callback?.invoke()
        }
    }

    @After fun cleanup() {
        ForegroundService.instance = null
        ForegroundBridge.reportHook = null
        ForegroundBridge.holdState = HoldState.RELEASED
    }

    @Test fun denialInStartForegroundServiceReportsRefusedAndPreservesStateAcrossDebounce() {
        val reports = mutableListOf<Pair<String, String>>()
        val timer = PendingStop()

        ForegroundBridge.dispatchNeed(
            active = true,
            reason = "turn",
            need = 1L,
            startService = { _, _ -> throw SecurityException("background start denied") },
            scheduleStop = timer.scheduler,
            reportState = { k, d, _ -> reports.add(k to d) },
        )

        assertEquals(listOf("refused" to "start refused: background start denied"), reports)

        // Subsequent false edge + debounce must not overwrite refusal with "released" when never promoted.
        ForegroundBridge.dispatchNeed(
            active = false,
            reason = "",
            need = 1L,
            startService = { _, _ -> },
            scheduleStop = timer.scheduler,
            stopServiceNow = { ForegroundService.stopNow { k, d, _ -> reports.add(k to d) } },
            reportState = { k, d, _ -> reports.add(k to d) },
        )
        timer.fire()
        assertEquals(listOf("refused" to "start refused: background start denied"), reports)
    }

    @Test fun failureInsideStartForegroundCatchesStopsSelfAndReportsRefused() {
        val reports = mutableListOf<Pair<String, String>>()
        var stoppedSelf = 0
        val svc = ForegroundService()
        svc.onCreate()

        svc.promote(
            startFg = { throw IllegalStateException("fgs type quota denied") },
            stopSelfNow = { stoppedSelf++ },
            reportState = { k, d, _ -> reports.add(k to d) },
        )

        assertFalse(svc.promoted)
        assertEquals(1, stoppedSelf)
        assertEquals(listOf("refused" to "startForeground refused: fgs type quota denied"), reports)
    }

    @Test fun promotionAndVoluntaryReleaseReportDistinctReasonsAndCancelDebounceOnReacquire() {
        val reports = mutableListOf<Pair<String, String>>()
        val timer = PendingStop()
        var stoppedFg = 0
        var stoppedSelf = 0
        val svc = ForegroundService()
        svc.onCreate()

        ForegroundBridge.dispatchNeed(
            active = true,
            reason = "turn",
            need = 1L,
            startService = { _, _ ->
                svc.promote(
                    startFg = {},
                    stopSelfNow = { stoppedSelf++ },
                    reportState = { k, d, _ -> reports.add(k to d) },
                )
            },
            scheduleStop = timer.scheduler,
            reportState = { k, d, _ -> reports.add(k to d) },
        )
        assertTrue(svc.promoted)
        assertEquals(listOf("granted" to "dataSync"), reports)

        // False edge arms 5s debounce without immediately stopping; re-acquiring cancels it.
        ForegroundBridge.dispatchNeed(
            active = false,
            reason = "",
            need = 1L,
            startService = { _, _ -> },
            scheduleStop = timer.scheduler,
            stopServiceNow = {
                svc.releaseVoluntarily(
                    stopFg = { stoppedFg++ },
                    stopSelfNow = { stoppedSelf++ },
                    reportState = { k, d, _ -> reports.add(k to d) },
                )
            },
            reportState = { k, d, _ -> reports.add(k to d) },
        )
        assertEquals(FG_RELEASE_DEBOUNCE_MS, timer.delayMs)
        assertFalse(timer.cancelled)

        ForegroundBridge.dispatchNeed(
            active = true,
            reason = "work: alarm.rhythm",
            need = 1L,
            startService = { _, _ -> },
            scheduleStop = timer.scheduler,
            reportState = { k, d, _ -> reports.add(k to d) },
        )
        assertTrue("re-acquiring must cancel pending stop", timer.cancelled)
        assertEquals(0, stoppedSelf)

        // Final false edge + debounce releases voluntarily and reports "released" (never "refused").
        ForegroundBridge.dispatchNeed(
            active = false,
            reason = "",
            need = 1L,
            startService = { _, _ -> },
            scheduleStop = timer.scheduler,
            stopServiceNow = {
                svc.releaseVoluntarily(
                    stopFg = { stoppedFg++ },
                    stopSelfNow = { stoppedSelf++ },
                    reportState = { k, d, _ -> reports.add(k to d) },
                )
            },
            reportState = { k, d, _ -> reports.add(k to d) },
        )
        timer.fire()
        assertFalse(svc.promoted)
        assertEquals(1, stoppedFg)
        assertEquals(1, stoppedSelf)
        assertEquals(
            listOf("granted" to "dataSync", "released" to ""),
            reports,
        )
    }

    @Test fun timeoutStopsServiceReportsTimeoutAndIsNotOverwrittenByLaterDebounce() {
        val reports = mutableListOf<Pair<String, String>>()
        val timer = PendingStop()
        var stoppedFg = 0
        var stoppedSelf = 0
        val svc = ForegroundService()
        svc.onCreate()
        ForegroundBridge.holdState = HoldState.ACTIVE

        svc.promote(
            startFg = {},
            stopSelfNow = { stoppedSelf++ },
            reportState = { k, d, _ -> reports.add(k to d) },
        )
        assertTrue(svc.promoted)

        svc.handleTimeout(
            fgsType = ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC,
            stopFg = { stoppedFg++ },
            stopSelfNow = { stoppedSelf++ },
            reportState = { k, d, _ -> reports.add(k to d) },
        )
        assertFalse(svc.promoted)
        assertEquals(1, stoppedFg)
        assertEquals(1, stoppedSelf)
        assertEquals(
            listOf("granted" to "dataSync", "timeout" to "dataSync"),
            reports,
        )

        // When Go later releases the hold after the turn ends, the 5s debounce must not clobber "timeout".
        ForegroundBridge.dispatchNeed(
            active = false,
            reason = "",
            need = 1L,
            startService = { _, _ -> },
            scheduleStop = timer.scheduler,
            stopServiceNow = { ForegroundService.stopNow { k, d, _ -> reports.add(k to d) } },
            reportState = { k, d, _ -> reports.add(k to d) },
        )
        timer.fire()
        assertEquals(1, stoppedFg)
        assertEquals(1, stoppedSelf)
        assertEquals(
            listOf("granted" to "dataSync", "timeout" to "dataSync"),
            reports,
        )
    }

    @Test fun androidOnTimeoutOverridesReportTimeoutAndClearActiveInstance() {
        val reports = mutableListOf<Pair<String, String>>()
        ForegroundBridge.reportHook = { k, d, _ -> reports.add(k to d) }
        ForegroundBridge.holdState = HoldState.ACTIVE

        val svc35 = ForegroundService()
        svc35.onCreate()
        svc35.promote(startFg = {})
        assertTrue(svc35.promoted)
        svc35.onTimeout(1, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        assertFalse(svc35.promoted)
        assertEquals(null, ForegroundService.instance)

        val svc34 = ForegroundService()
        svc34.onCreate()
        ForegroundBridge.holdState = HoldState.ACTIVE
        svc34.promote(startFg = {})
        assertTrue(svc34.promoted)
        svc34.onTimeout(2)
        assertFalse(svc34.promoted)
        assertEquals(null, ForegroundService.instance)

        assertEquals(
            listOf(
                "granted" to "dataSync",
                "timeout" to "dataSync",
                "granted" to "dataSync",
                "timeout" to "dataSync",
            ),
            reports,
        )
    }

    // a start accepted now and delivered asynchronously AFTER
    // the last hold's debounce already fired must not leave a foreground
    // service running or report "granted"; a subsequent genuine reacquisition
    // must still obtain foreground service normally.
    @Test fun delayedStartDeliveredAfterDebounceStopsStaleServiceAndAllowsReacquire() {
        val reports = mutableListOf<Pair<String, String>>()
        val timer = PendingStop()
        var pendingStart: (() -> Unit)? = null
        var staleStartFg = 0
        var staleStopSelf = 0
        val staleSvc = ForegroundService()

        // 1. Hold acquired: Android accepts startForegroundService, delivery is delayed.
        ForegroundBridge.dispatchNeed(
            active = true,
            reason = "turn",
            need = 1L,
            startService = { _, _ ->
                pendingStart = {
                    staleSvc.onCreate()
                    staleSvc.promote(
                        startFg = { staleStartFg++ },
                        stopSelfNow = { staleStopSelf++ },
                        reportState = { k, d, _ -> reports.add(k to d) },
                    )
                }
            },
            scheduleStop = timer.scheduler,
            reportState = { k, d, _ -> reports.add(k to d) },
        )

        // 2. Hold ends and 5s debounce fires BEFORE Android delivers onStartCommand.
        ForegroundBridge.dispatchNeed(
            active = false,
            reason = "",
            need = 1L,
            startService = { _, _ -> },
            scheduleStop = timer.scheduler,
            stopServiceNow = { ForegroundService.stopNow { k, d, _ -> reports.add(k to d) } },
            reportState = { k, d, _ -> reports.add(k to d) },
        )
        timer.fire()

        // 3. Stale start arrives late: must honor startForeground, immediately stop,
        //    leave no promoted service, and never leave Go believing "granted".
        pendingStart!!.invoke()
        assertEquals(1, staleStartFg)
        assertEquals(1, staleStopSelf)
        assertFalse("stale service must not remain promoted", staleSvc.promoted)
        assertEquals(null, ForegroundService.instance)
        assertEquals(listOf("released" to ""), reports)

        // 4. Genuine reacquisition obtains foreground service normally.
        var freshStartFg = 0
        var freshStopSelf = 0
        val freshSvc = ForegroundService()
        ForegroundBridge.dispatchNeed(
            active = true,
            reason = "turn-2",
            need = 1L,
            startService = { _, _ ->
                freshSvc.onCreate()
                freshSvc.promote(
                    startFg = { freshStartFg++ },
                    stopSelfNow = { freshStopSelf++ },
                    reportState = { k, d, _ -> reports.add(k to d) },
                )
            },
            scheduleStop = timer.scheduler,
            reportState = { k, d, _ -> reports.add(k to d) },
        )
        assertEquals(1, freshStartFg)
        assertEquals(0, freshStopSelf)
        assertTrue("reacquired hold must promote service", freshSvc.promoted)
        assertEquals(freshSvc, ForegroundService.instance)
        assertEquals(listOf("released" to "", "granted" to "dataSync"), reports)
    }

    // if A's start stays queued past A's debounce, then B's
    // acquisition is refused by Android, and A is finally delivered after B's
    // refusal, A must tear down without overwriting B's "refused" outcome.
    @Test fun staleStartDeliveredAfterSubsequentRefusalStopsWithoutClobberingRefusal() {
        val reports = mutableListOf<Pair<String, String>>()
        val timer = PendingStop()
        var pendingStartA: (() -> Unit)? = null
        var aStartFg = 0
        var aStopSelf = 0
        val svcA = ForegroundService()

        // 1. Hold A acquired; start delivery is delayed.
        ForegroundBridge.dispatchNeed(
            active = true,
            reason = "turn-A",
            need = 1L,
            startService = { _, _ ->
                pendingStartA = {
                    svcA.onCreate()
                    svcA.promote(
                        startFg = { aStartFg++ },
                        stopSelfNow = { aStopSelf++ },
                        reportState = { k, d, _ -> reports.add(k to d) },
                    )
                }
            },
            scheduleStop = timer.scheduler,
            reportState = { k, d, _ -> reports.add(k to d) },
        )

        // 2. Hold A ends and its 5s debounce fires before A is delivered.
        ForegroundBridge.dispatchNeed(
            active = false,
            reason = "",
            need = 1L,
            startService = { _, _ -> },
            scheduleStop = timer.scheduler,
            stopServiceNow = { ForegroundService.stopNow { k, d, _ -> reports.add(k to d) } },
            reportState = { k, d, _ -> reports.add(k to d) },
        )
        timer.fire()

        // 3. Hold B acquires and Android refuses B's startForegroundService.
        ForegroundBridge.dispatchNeed(
            active = true,
            reason = "turn-B",
            need = 1L,
            startService = { _, _ -> throw SecurityException("background start denied for B") },
            scheduleStop = timer.scheduler,
            reportState = { k, d, _ -> reports.add(k to d) },
        )
        assertEquals(listOf("refused" to "start refused: background start denied for B"), reports)

        // 4. Stale start A arrives after B's refusal: must stop itself cleanly
        //    and MUST NOT overwrite B's refusal with "released".
        pendingStartA!!.invoke()
        assertEquals(1, aStartFg)
        assertEquals(1, aStopSelf)
        assertFalse("stale service A must not remain promoted", svcA.promoted)
        assertEquals(null, ForegroundService.instance)
        assertEquals(listOf("refused" to "start refused: background start denied for B"), reports)
    }

    // Android may deliver a timeout
    // late, for an earlier start, after a later start began serving a later
    // need. The timeout is recorded as the answer to the need of the start it
    // names; and since a timeout stops the one shared service, the need it now
    // serves has lost its grant too, and that loss is reported for that need.
    // Each overload is its own arm, so each fails on its own.
    private fun lateTimeoutFor(timeout: (ForegroundService) -> Unit): Pair<ForegroundService, List<Triple<String, String, Long>>> {
        val reports = mutableListOf<Triple<String, String, Long>>()
        ForegroundBridge.reportHook = { k, d, n -> reports.add(Triple(k, d, n)) }
        ForegroundBridge.holdState = HoldState.ACTIVE
        val svc = ForegroundService()
        svc.onCreate()
        svc.started(1, 1L)
        svc.promote(startFg = {}, need = 1L)
        svc.started(2, 2L)
        svc.promote(startFg = {}, need = 2L)
        reports.clear()
        timeout(svc)
        return svc to reports
    }

    @Test fun aLateTimeoutOnTheApi35OverloadAnswersItsStartAndTheNeedItEnds() {
        val (svc, reports) = lateTimeoutFor { it.onTimeout(1, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC) }
        assertEquals(listOf(Triple("timeout", "dataSync", 1L), Triple("timeout", "dataSync", 2L)), reports)
        assertFalse("the timeout stopped the shared service", svc.promoted)
        assertEquals(null, ForegroundService.instance)
        assertEquals(HoldState.TIMED_OUT, ForegroundBridge.holdState)
    }

    @Test fun aLateTimeoutOnTheApi34OverloadAnswersItsStartAndTheNeedItEnds() {
        val (svc, reports) = lateTimeoutFor { it.onTimeout(1) }
        assertEquals(listOf(Triple("timeout", "dataSync", 1L), Triple("timeout", "dataSync", 2L)), reports)
        assertFalse("the timeout stopped the shared service", svc.promoted)
        assertEquals(null, ForegroundService.instance)
        assertEquals(HoldState.TIMED_OUT, ForegroundBridge.holdState)
    }

    // A later start that Android refused had no grant to lose.
    // Start 1 granted, start 2 refused, then a late timeout for start 1: the
    // timeout is need 1's, and need 2 stays refused.
    @Test fun aLateTimeoutAfterARefusedLaterStartTakesNothingFromTheRefusedNeed() {
        val reports = mutableListOf<Triple<String, String, Long>>()
        ForegroundBridge.reportHook = { k, d, n -> reports.add(Triple(k, d, n)) }
        ForegroundBridge.holdState = HoldState.ACTIVE
        val svc = ForegroundService()
        svc.onCreate()
        svc.started(1, 1L)
        svc.promote(startFg = {}, need = 1L)
        svc.started(2, 2L)
        svc.promote(startFg = { throw IllegalStateException("fgs type quota denied") }, stopSelfNow = {}, need = 2L)
        reports.clear()
        svc.onTimeout(1, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        assertEquals(listOf(Triple("timeout", "dataSync", 1L)), reports)
    }

    // A timeout for the start the service serves now is one report, for its need.
    @Test fun aTimeoutForTheCurrentStartAnswersItsNeedOnce() {
        val (_, reports) = lateTimeoutFor { it.onTimeout(2, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC) }
        assertEquals(listOf(Triple("timeout", "dataSync", 2L)), reports)
    }

    // A start Android refuses answers the need it was started for.
    @Test fun aRefusedStartAnswersItsOwnNeed() {
        val reports = mutableListOf<Triple<String, String, Long>>()
        ForegroundBridge.dispatchNeed(
            active = true,
            reason = "turn",
            need = 7L,
            startService = { _, _ -> throw SecurityException("background start denied") },
            scheduleStop = PendingStop().scheduler,
            reportState = { k, d, n -> reports.add(Triple(k, d, n)) },
        )
        assertEquals(listOf(Triple("refused", "start refused: background start denied", 7L)), reports)
    }
}
