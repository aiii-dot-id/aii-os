package id.aiii.shell

import android.content.BroadcastReceiver

internal object ShellRuntimeSeam {
    fun start(home: String): mobile.Runtime? =
        mobile.Mobile.start("$home/config.json", home, DeviceKeystore)

    fun restart(from: mobile.Runtime): mobile.Runtime =
        from.restart()

    fun hasRuntime(state: AppRuntime.State): Boolean =
        state.runtime != null

    fun timeWake(rt: mobile.Runtime?) {
        rt?.timeWake()
    }

    fun onScheduleWake(atUnixMs: Long) {}

    fun onReceiveEntered() {}

    fun onReceiveReturned() {}

    fun finishBroadcast(result: BroadcastReceiver.PendingResult) {
        result.finish()
    }
}
