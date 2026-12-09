import XCTest

final class FakeTask: WakeTask {
    var expirationHandler: (() -> Void)?
    var completions: [Bool] = []
    func setTaskCompleted(success: Bool) { completions.append(success) }
    func expire() { expirationHandler?() }
}

final class FakeRuntime: WakeRuntime {
    var wakes = 0
    var duringWake: () -> Void = {}
    func timeWake() { wakes += 1; duringWake() }
}

final class FakeSlot {
    var target: Date?
    var asks: [String] = []
    func schedule(_ at: Date) { target = at; asks.append("schedule \(at.timeIntervalSince1970)") }
    func cancel() { target = nil; asks.append("cancel") }
    func submit(_ earliest: Date?) { asks.append("submit \(earliest.map { "\($0.timeIntervalSince1970)" } ?? "any")") }
}

final class ManualQueue {
    var jobs: [() -> Void] = []
    func enqueue(_ job: @escaping () -> Void) { jobs.append(job) }
    func drain() { while !jobs.isEmpty { jobs.removeFirst()() } }
}

final class WakeRunnerTests: XCTestCase {
    let now = Date(timeIntervalSince1970: 1_000_000)
    var queue = ManualQueue()
    var slot = FakeSlot()
    var starts = 0

    override func setUp() {
        queue = ManualQueue()
        slot = FakeSlot()
        starts = 0
    }

    func seams(start: @escaping () -> WakeRuntime?, target: (() -> Date?)? = nil) -> WakeSeams {
        WakeSeams(
            enqueue: { self.queue.enqueue($0) },
            start: { self.starts += 1; return start() },
            target: target ?? { self.slot.target },
            submit: { self.slot.submit($0) },
            now: { self.now })
    }

    func testAnExpiryBeforeAdmissionCompletesOnceAndAsksNothingAfter() {
        let task = FakeTask(), runtime = FakeRuntime()
        slot.target = now.addingTimeInterval(600)
        WakeRunner.handle(task, resubmitRefresh: true, seams: seams(start: { runtime }))
        task.expire()
        queue.drain()
        XCTAssertEqual(task.completions, [false], "one completion, the expiry's")
        XCTAssertEqual(starts, 0, "a runtime was started for a task that had already ended")
        XCTAssertEqual(runtime.wakes, 0, "TIME was woken after the task reported failure")
        XCTAssertEqual(slot.asks, [], "a refresh was asked for after the task reported failure")
    }

    func testAnExpiryWhileStartUpIsBlockedCompletesOnceAndAsksNothingAfter() {
        let task = FakeTask(), runtime = FakeRuntime()
        slot.target = now.addingTimeInterval(600)
        WakeRunner.handle(task, resubmitRefresh: true, seams: seams(start: {
            task.expire()
            return runtime
        }))
        queue.drain()
        XCTAssertEqual(task.completions, [false], "one completion, the expiry's")
        XCTAssertEqual(runtime.wakes, 0, "TIME was woken after the task reported failure")
        XCTAssertEqual(slot.asks, [], "a refresh was asked for after the task reported failure")
    }

    func testANewerDeadlineSetDuringTheWakeIsKept() {
        let task = FakeTask(), runtime = FakeRuntime()
        let earlier = now.addingTimeInterval(600), newer = now.addingTimeInterval(1200)
        slot.target = earlier
        runtime.duringWake = { self.slot.schedule(newer) }
        WakeRunner.handle(task, resubmitRefresh: true, seams: seams(start: { runtime }))
        queue.drain()
        XCTAssertEqual(task.completions, [true])
        XCTAssertEqual(slot.asks.last, "schedule \(newer.timeIntervalSince1970)", "the newer deadline was overwritten: \(slot.asks)")
        XCTAssertFalse(slot.asks.contains { $0.hasPrefix("submit") }, "the shell resubmitted beside Go's own re-arm: \(slot.asks)")
    }

    func testAClearMadeDuringTheWakeIsKept() {
        let task = FakeTask(), runtime = FakeRuntime()
        slot.target = now.addingTimeInterval(600)
        runtime.duringWake = { self.slot.cancel() }
        WakeRunner.handle(task, resubmitRefresh: true, seams: seams(start: { runtime }))
        queue.drain()
        XCTAssertEqual(task.completions, [true])
        XCTAssertEqual(slot.asks, ["cancel"], "the cleared request came back: \(slot.asks)")
    }

    func testWithARuntimeTheShellAsksNothingOfTheSlot() {
        let task = FakeTask(), runtime = FakeRuntime()
        slot.target = now.addingTimeInterval(600)
        WakeRunner.handle(task, resubmitRefresh: true, seams: seams(start: { runtime }))
        queue.drain()
        XCTAssertEqual(runtime.wakes, 1)
        XCTAssertEqual(slot.asks, [], "the shell asked for the slot beside a running TIME: \(slot.asks)")
    }

    func testAnExpiryDuringTheRetrysTargetReadAsksNothingAfter() {
        let task = FakeTask()
        let ahead = now.addingTimeInterval(600)
        WakeRunner.handle(task, resubmitRefresh: true, seams: seams(start: { nil }, target: {
            task.expire()
            return ahead
        }))
        queue.drain()
        XCTAssertEqual(task.completions, [false], "one completion, the expiry's")
        XCTAssertEqual(slot.asks, [], "a refresh was asked for after the task reported failure")
    }

    func testAColdStartFailureStillGetsItsRetry() {
        let task = FakeTask()
        let ahead = now.addingTimeInterval(600)
        slot.target = ahead
        WakeRunner.handle(task, resubmitRefresh: true, seams: seams(start: { nil }))
        queue.drain()
        XCTAssertEqual(task.completions, [false], "a failed start is not a success")
        XCTAssertEqual(slot.asks, ["submit \(ahead.timeIntervalSince1970)"], "the failed start's retry")
    }

    func testAColdStartFailureWithNoTargetAheadRetriesWhenever() {
        let task = FakeTask()
        slot.target = now.addingTimeInterval(-60)
        WakeRunner.handle(task, resubmitRefresh: true, seams: seams(start: { nil }))
        queue.drain()
        XCTAssertEqual(slot.asks, ["submit any"])
    }
}
