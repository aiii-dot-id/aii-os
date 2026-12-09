package id.aiii.shell

import android.app.Activity
import android.app.Instrumentation
import android.content.Intent
import android.database.sqlite.SQLiteDatabase
import android.os.Bundle
import android.os.Looper
import android.os.SystemClock
import java.io.BufferedReader
import java.io.Closeable
import java.io.File
import java.io.InputStreamReader
import java.net.InetAddress
import java.net.ServerSocket
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicLong

private class LocalRing5Server(
    private val pubkeyBundle: ByteArray,
    private val bundle: ByteArray,
    private val manifest: ByteArray,
) : Closeable {
    private val serverSocket = ServerSocket(0, 16, InetAddress.getByName("127.0.0.1"))
    val url: String = "http://127.0.0.1:${serverSocket.localPort}"

    init {
        Thread({
            while (!serverSocket.isClosed) {
                val sock = try {
                    serverSocket.accept()
                } catch (_: Throwable) {
                    break
                }
                Thread({
                    sock.use { s ->
                        val reader = BufferedReader(InputStreamReader(s.getInputStream(), Charsets.UTF_8))
                        val reqLine = reader.readLine() ?: return@use
                        while (true) {
                            val hdr = reader.readLine() ?: break
                            if (hdr.isEmpty()) break
                        }
                        val parts = reqLine.split(' ')
                        val method = parts.getOrNull(0) ?: ""
                        val path = parts.getOrNull(1) ?: ""
                        val out = s.getOutputStream()
                        if (method != "GET") {
                            out.write("HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\nConnection: close\r\n\r\n".toByteArray())
                            out.flush()
                            return@use
                        }
                        val body = when (path) {
                            "/v1/ring5/pubkey.bundle" -> pubkeyBundle
                            "/v1/ring5/bundle" -> bundle
                            "/v1/ring5/manifest" -> manifest
                            else -> null
                        }
                        if (body == null) {
                            out.write("HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n".toByteArray())
                        } else {
                            val head = "HTTP/1.1 200 OK\r\nContent-Type: application/octet-stream\r\nContent-Length: ${body.size}\r\nConnection: close\r\n\r\n"
                            out.write(head.toByteArray())
                            out.write(body)
                        }
                        out.flush()
                    }
                }, "cll1-ring5-conn").apply { isDaemon = true }.start()
            }
        }, "cll1-ring5-accept").apply { isDaemon = true }.start()
    }

    override fun close() {
        try {
            serverSocket.close()
        } catch (_: Throwable) {
        }
    }
}

class WakeContractInstrumentation : Instrumentation() {
    private var useRealRuntime = false

    override fun onCreate(arguments: Bundle?) {
        super.onCreate(arguments)
        useRealRuntime = arguments?.getString("useRealRuntime") == "true"
        start()
    }

    private fun readSeedAssetBytes(assetRel: String): ByteArray =
        context.assets.open("seed/$assetRel").use { it.readBytes() }

    private fun copySeedAsset(assetRel: String, dst: File) {
        dst.parentFile?.mkdirs()
        context.assets.open("seed/$assetRel").use { input ->
            dst.outputStream().use { out -> input.copyTo(out) }
        }
    }

    private fun seedRealContainerAndAlarms(
        ring5Url: String,
        coldPeriodMs: Long,
        warmPeriodMs: Long,
    ): Pair<Long, Long> {
        val home = targetContext.filesDir
        File(home, "data").deleteRecursively()
        File(home, "config.json").delete()
        File(home, "providers.json").delete()
        for (rel in listOf(
            "providers.json",
            "data/ledger.jsonl",
            "data/identity.sec",
            "data/aii.db",
        )) {
            copySeedAsset(rel, File(home, rel))
        }
        val cfgJson = """{"llm":{"provider":"test","model":"m"},"dashboard":{"port":0},"logs":{"dir":"logs"},"genesis":{"firewall_url":"$ring5Url"},"witness_server":{"url":""},"certificate":{"server_url":"none"}}"""
        File(home, "config.json").writeText(cfgJson)

        val baseWallMs = System.currentTimeMillis()
        val coldDueWallMs = baseWallMs + 4_500L
        val warmDueWallMs = baseWallMs + 14_500L
        val dbFile = File(home, "data/aii.db")
        val db = SQLiteDatabase.openDatabase(
            dbFile.absolutePath,
            null,
            SQLiteDatabase.OPEN_READWRITE or SQLiteDatabase.NO_LOCALIZED_COLLATORS,
        )
        try {
            db.execSQL("DELETE FROM alarms")
            db.execSQL(
                "INSERT INTO alarms(alarm_id, owner_name, clock, deadline, repeat_every, payload) VALUES ('cll1_due_cold', 'schedule', 'wall', ?, ?, '')",
                arrayOf<Any>(coldDueWallMs, coldPeriodMs),
            )
            db.execSQL(
                "INSERT INTO alarms(alarm_id, owner_name, clock, deadline, repeat_every, payload) VALUES ('cll1_due_warm', 'schedule', 'wall', ?, ?, '')",
                arrayOf<Any>(warmDueWallMs, warmPeriodMs),
            )
            db.execSQL("DROP TABLE IF EXISTS android_metadata")
            db.rawQuery("PRAGMA wal_checkpoint(TRUNCATE)", null).use { c ->
                check(c.moveToFirst() && c.getInt(0) == 0) {
                    "wal_checkpoint(TRUNCATE) incomplete: busy=${if (c.count > 0) c.getInt(0) else -1}"
                }
            }
        } finally {
            db.close()
        }
        AppRuntime.setForeground(false)
        return coldDueWallMs to warmDueWallMs
    }

    private fun readPersistedDeadlineAfterShutdown(alarmId: String): Long {
        val dbFile = File(targetContext.filesDir, "data/aii.db")
        val db = SQLiteDatabase.openDatabase(
            dbFile.absolutePath,
            null,
            SQLiteDatabase.OPEN_READONLY or SQLiteDatabase.NO_LOCALIZED_COLLATORS,
        )
        try {
            db.rawQuery("SELECT deadline FROM alarms WHERE alarm_id = ?", arrayOf(alarmId)).use { c ->
                return if (c.moveToFirst()) c.getLong(0) else -1L
            }
        } finally {
            db.close()
        }
    }

    private fun readMinWallDeadlineAfterShutdown(): Long {
        val dbFile = File(targetContext.filesDir, "data/aii.db")
        val db = SQLiteDatabase.openDatabase(
            dbFile.absolutePath,
            null,
            SQLiteDatabase.OPEN_READONLY or SQLiteDatabase.NO_LOCALIZED_COLLATORS,
        )
        try {
            db.rawQuery("SELECT MIN(deadline) FROM alarms WHERE clock = 'wall'", null).use { c ->
                return if (c.moveToFirst() && !c.isNull(0)) c.getLong(0) else -1L
            }
        } finally {
            db.close()
        }
    }

    override fun onStart() {
        val lines = mutableListOf<String>()
        var allGreen = true
        val coldPeriodMs = 7_200_000L
        val warmPeriodMs = 60_000L
        var coldDueWallMs = System.currentTimeMillis() + 4_500L
        var warmDueWallMs = System.currentTimeMillis() + 14_500L
        val coldWakeWallAt = AtomicLong(-1L)
        val warmWakeWallAt = AtomicLong(-1L)
        val warmPostWakeSlotAt = AtomicLong(-1L)
        var ring5Server: LocalRing5Server? = null

        fun runLeg(
            name: String,
            resetCold: Boolean,
            coldStartDelayMs: Long,
            dueWallMs: Long,
            expectedMinPostWakeSlotMs: () -> Long,
            wakeWallRecord: AtomicLong,
        ): Boolean {
            val slotBeforeTimeWake = AtomicLong(-1L)
            val slotAfterTimeWake = AtomicLong(-1L)
            lateinit var probe: WakeHoldProbe
            probe = ShellRuntimeSeam.installProbe(
                resetCold = resetCold,
                useRealRuntime = useRealRuntime,
                coldStartDelayMs = coldStartDelayMs,
                beforeRealTimeWake = {
                    val waitUntil = dueWallMs + 300L
                    while (System.currentTimeMillis() < waitUntil) {
                        Thread.sleep(25)
                    }
                    wakeWallRecord.set(System.currentTimeMillis())
                    slotBeforeTimeWake.set(probe.scheduledWakeMs.lastOrNull() ?: -1L)
                },
                afterRealTimeWake = {
                    val minWant = expectedMinPostWakeSlotMs()
                    val deadline = SystemClock.elapsedRealtime() + 2_000L
                    var last = probe.scheduledWakeMs.lastOrNull() ?: -1L
                    while (last < minWant && SystemClock.elapsedRealtime() < deadline) {
                        Thread.sleep(20)
                        last = probe.scheduledWakeMs.lastOrNull() ?: -1L
                    }
                    slotAfterTimeWake.set(last)
                },
            )

            try {
                var deliverySource = "explicit_broadcast"
                if (useRealRuntime) {
                    AppRuntime.setForeground(false)
                }

                val mainThreadName = Looper.getMainLooper().thread.name
                var sendAtMs = SystemClock.elapsedRealtime()
                if (resetCold || !useRealRuntime) {
                    targetContext.sendBroadcast(
                        Intent(targetContext, WakeReceiver::class.java)
                            .addFlags(Intent.FLAG_RECEIVER_FOREGROUND)
                    )
                } else {
                    val waitMs = (dueWallMs + 2_000L - System.currentTimeMillis()).coerceAtLeast(500L)
                    if (probe.onReceiveEntered.await(waitMs, TimeUnit.MILLISECONDS)) {
                        deliverySource = "alarm_manager"
                    } else {
                        sendAtMs = SystemClock.elapsedRealtime()
                        targetContext.sendBroadcast(
                            Intent(targetContext, WakeReceiver::class.java)
                                .addFlags(Intent.FLAG_RECEIVER_FOREGROUND)
                        )
                    }
                }

                val entered = probe.onReceiveEntered.await(5, TimeUnit.SECONDS)
                val returnedPromptly = entered && probe.onReceiveReturned.await(1, TimeUnit.SECONDS)
                val enteredAt = probe.onReceiveEnteredAtMs.get()
                val returnedAt = probe.onReceiveReturnedAtMs.get()
                val returnDeltaMs = if (enteredAt > 0 && returnedAt >= enteredAt) returnedAt - enteredAt else -1L

                val catchUpStarted = probe.catchUpEntered.await(10, TimeUnit.SECONDS)
                if (useRealRuntime && catchUpStarted) {
                    probe.realTimeWakeDone.await(8, TimeUnit.SECONDS)
                }

                // Wait past WAKE_LEASE_BOUND_MS (8,000ms) while the catch-up hold remains in force.
                val checkTargetAt = (if (enteredAt > 0) enteredAt else sendAtMs) + WAKE_LEASE_BOUND_MS + 600L
                while (SystemClock.elapsedRealtime() < checkTargetAt) {
                    Thread.sleep(50)
                }

                val holdStillInForce = probe.catchUpExited.count == 1L
                val finishesWhileHeld = probe.finishCount.get()
                val firstFinishAt = probe.firstFinishAtMs.get()
                val firstFinishDeltaMs = if (enteredAt > 0 && firstFinishAt >= enteredAt) firstFinishAt - enteredAt else -1L
                val catchUpThread = probe.catchUpThreadName.get()
                val dispatchSite = probe.catchUpDispatchSite.get()

                // Release the held catch-up and confirm finish count stays 1 afterward.
                probe.releaseCatchUp.countDown()
                val catchUpEnded = probe.catchUpExited.await(5, TimeUnit.SECONDS)
                val lateReturnedAt = probe.onReceiveReturnedAtMs.get()
                val finalReturnDeltaMs = if (enteredAt > 0 && lateReturnedAt >= enteredAt) lateReturnedAt - enteredAt else returnDeltaMs
                Thread.sleep(400)
                val finishesAfterRelease = probe.finishCount.get()

                val minSlot = expectedMinPostWakeSlotMs()
                if (!resetCold) {
                    warmPostWakeSlotAt.set(slotAfterTimeWake.get())
                }
                val appErr = AppRuntime.state.error ?: ""
                val beforeSlotOk = !useRealRuntime || (
                    if (resetCold) slotBeforeTimeWake.get() == dueWallMs else slotBeforeTimeWake.get() == -1L
                    )
                val realSlotMoved = !useRealRuntime || (
                    appErr.isEmpty() &&
                        probe.realTimeWakeError.get().isEmpty() &&
                        beforeSlotOk &&
                        slotAfterTimeWake.get() >= minSlot
                    )

                val legOk = entered &&
                    (!useRealRuntime || resetCold || deliverySource == "alarm_manager") &&
                    probe.timeWakeInvocations.get() == 1 &&
                    returnedPromptly &&
                    returnDeltaMs in 0..500 &&
                    catchUpStarted &&
                    catchUpThread != mainThreadName &&
                    holdStillInForce &&
                    finishesWhileHeld == 1 &&
                    firstFinishDeltaMs in (WAKE_LEASE_BOUND_MS - 250)..(WAKE_LEASE_BOUND_MS + 600) &&
                    catchUpEnded &&
                    finishesAfterRelease == 1 &&
                    realSlotMoved

                lines += "WAKE_CONTRACT[$name]: pass=$legOk delivery=$deliverySource useRealRuntime=$useRealRuntime " +
                    "dispatch_site=$dispatchSite timeWake_calls=${probe.timeWakeInvocations.get()} " +
                    "entered=$entered returned_while_held=$returnedPromptly return_while_held_ms=$returnDeltaMs final_return_ms=$finalReturnDeltaMs " +
                    "catchup_started=$catchUpStarted catchup_thread=$catchUpThread main_thread=$mainThreadName " +
                    "hold_in_force_at_bound=$holdStillInForce finishes_while_held=$finishesWhileHeld " +
                    "first_finish_ms=$firstFinishDeltaMs catchup_ended_after_release=$catchUpEnded " +
                    "finishes_after_release=$finishesAfterRelease " +
                    "seeded_due_ms=$dueWallMs slot_before_rt_timeWake=${slotBeforeTimeWake.get()} " +
                    "slot_after_rt_timeWake=${slotAfterTimeWake.get()} app_err='$appErr' rt_error='${probe.realTimeWakeError.get()}'"
                return legOk
            } finally {
                probe.releaseCatchUp.countDown()
            }
        }

        try {
            if (useRealRuntime) {
                ring5Server = LocalRing5Server(
                    pubkeyBundle = readSeedAssetBytes("ring5_pubkey.bundle"),
                    bundle = readSeedAssetBytes("ring5_bundle"),
                    manifest = readSeedAssetBytes("ring5_manifest"),
                )
                val seeded = seedRealContainerAndAlarms(
                    ring5Url = ring5Server.url,
                    coldPeriodMs = coldPeriodMs,
                    warmPeriodMs = warmPeriodMs,
                )
                coldDueWallMs = seeded.first
                warmDueWallMs = seeded.second
            }
            val coldOk = runLeg(
                name = "cold",
                resetCold = true,
                coldStartDelayMs = 150L,
                dueWallMs = coldDueWallMs,
                expectedMinPostWakeSlotMs = { warmDueWallMs },
                wakeWallRecord = coldWakeWallAt,
            )
            val warmOk = runLeg(
                name = "warm",
                resetCold = false,
                coldStartDelayMs = 0L,
                dueWallMs = warmDueWallMs,
                expectedMinPostWakeSlotMs = { warmWakeWallAt.get() + 1_000L },
                wakeWallRecord = warmWakeWallAt,
            )
            if (!coldOk || !warmOk) allGreen = false
        } catch (t: Throwable) {
            allGreen = false
            lines += "WAKE_CONTRACT[exception]: ${t::class.java.name}: ${t.message}"
        } finally {
            ShellRuntimeSeam.clearProbe(shutdownExisting = useRealRuntime)
            ring5Server?.close()
        }

        if (useRealRuntime) {
            try {
                val persistedColdNext = readPersistedDeadlineAfterShutdown("cll1_due_cold")
                val persistedWarmNext = readPersistedDeadlineAfterShutdown("cll1_due_warm")
                val persistedMinWallNext = readMinWallDeadlineAfterShutdown()
                val coldMinNext = coldWakeWallAt.get() + coldPeriodMs - 5_000L
                val warmMinNext = warmWakeWallAt.get() + warmPeriodMs - 1_500L
                val dbOk = coldWakeWallAt.get() > 0 &&
                    warmWakeWallAt.get() > 0 &&
                    persistedColdNext >= coldMinNext &&
                    persistedWarmNext >= warmMinNext &&
                    persistedMinWallNext > warmWakeWallAt.get() &&
                    warmPostWakeSlotAt.get() == persistedMinWallNext
                if (!dbOk) allGreen = false
                lines += "WAKE_CONTRACT[persisted_next_due]: pass=$dbOk " +
                    "cold_wake_wall_ms=${coldWakeWallAt.get()} cold_next_due_ms=$persistedColdNext cold_min_want_ms=$coldMinNext " +
                    "warm_wake_wall_ms=${warmWakeWallAt.get()} warm_next_due_ms=$persistedWarmNext warm_min_want_ms=$warmMinNext " +
                    "min_wall_next_due_ms=$persistedMinWallNext warm_slot_after_ms=${warmPostWakeSlotAt.get()}"
            } catch (t: Throwable) {
                allGreen = false
                lines += "WAKE_CONTRACT[persisted_next_due_exception]: ${t::class.java.name}: ${t.message}"
            }
        }

        val summary = lines.joinToString(separator = "\n", postfix = "\nWAKE_CONTRACT_OVERALL: ${if (allGreen) "PASS" else "FAIL"}\n")
        sendStatus(0, Bundle().apply {
            putString(REPORT_KEY_STREAMRESULT, "\n$summary")
        })
        finish(
            if (allGreen) Activity.RESULT_OK else Activity.RESULT_CANCELED,
            Bundle().apply {
                putString(REPORT_KEY_STREAMRESULT, summary)
            },
        )
    }
}
