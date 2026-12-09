package id.aiii.shell

import android.content.Context
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test

/**
 * CL-L2 baseline contract checks that compile and run directly against unmodified
 * main as well as the repaired implementation, failing on main for each defect:
 * 1. Go runtime has no foreground OS outcome reporting surface.
 * 2. ForegroundService.onStartCommand lets a startForeground failure escape uncaught.
 * 3. ForegroundService does not override onTimeout(startId, fgsType) / onTimeout(startId).
 */
class ForegroundServiceContractTest {
    @Test fun mobileRuntimeExposesForegroundStateReporting() {
        val methods = mobile.Runtime::class.java.methods.map { it.name }.toSet()
        assertTrue(
            "mobile.Runtime must expose reportForegroundState to report grant/refusal/release/timeout",
            "reportForegroundState" in methods,
        )
        assertTrue(
            "mobile.Runtime must expose foregroundOSState to observe the reported OS outcome",
            "foregroundOSState" in methods,
        )
        // The need's number crosses the boundary both ways.
        assertTrue(
            "mobile.Runtime.reportForegroundState must take the need's number back: (String, String, long)",
            mobile.Runtime::class.java.methods.any {
                it.name == "reportForegroundState" &&
                    it.parameterTypes.contentEquals(arrayOf(String::class.java, String::class.java, Long::class.javaPrimitiveType))
            },
        )
        assertTrue(
            "mobile.ForegroundNeedListener.need must carry the need's number: (boolean, String, long)",
            mobile.ForegroundNeedListener::class.java.methods.any {
                it.name == "need" &&
                    it.parameterTypes.contentEquals(arrayOf(Boolean::class.javaPrimitiveType, String::class.java, Long::class.javaPrimitiveType))
            },
        )
        val bridgeMethods = ForegroundBridge::class.java.methods.map { it.name }.toSet()
        assertTrue(
            "ForegroundBridge must expose attach(Context, Runtime) so OS outcomes reach Go",
            "attach" in bridgeMethods,
        )
    }

    @Test fun startForegroundFailureInsideOnStartCommandIsCaughtNotFatal() {
        val svc = ForegroundService()
        try {
            svc.onStartCommand(null, 0, 1)
        } catch (t: Throwable) {
            fail("ForegroundService.onStartCommand let failure escape uncaught: $t")
        }
    }

    @Test fun foregroundServiceDeclaresDataSyncTimeoutCallbacks() {
        val declared = ForegroundService::class.java.declaredMethods
        val hasApi35 = declared.any {
            it.name == "onTimeout" &&
                it.parameterTypes.contentEquals(arrayOf(Int::class.javaPrimitiveType, Int::class.javaPrimitiveType))
        }
        val hasApi34 = declared.any {
            it.name == "onTimeout" &&
                it.parameterTypes.contentEquals(arrayOf(Int::class.javaPrimitiveType))
        }
        assertTrue("ForegroundService must declare onTimeout(Int, Int) for API 35+ dataSync timeout", hasApi35)
        assertTrue("ForegroundService must declare onTimeout(Int) for API 34 dataSync timeout", hasApi34)
    }
}
