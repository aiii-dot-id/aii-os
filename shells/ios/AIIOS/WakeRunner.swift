import Foundation

protocol WakeTask: AnyObject {
    var expirationHandler: (() -> Void)? { get set }
    func setTaskCompleted(success: Bool)
}

protocol WakeRuntime: AnyObject {
    func timeWake()
}

struct WakeSeams {
    var enqueue: (@escaping () -> Void) -> Void
    var start: () -> WakeRuntime?
    var target: () -> Date?
    var submit: (Date?) -> Void
    var now: () -> Date = { Date() }
}

enum WakeRunner {
    static func handle(_ task: WakeTask, resubmitRefresh: Bool, seams: WakeSeams) {
        let done = NSLock()
        var completed = false
        let complete: (Bool) -> Void = { ok in
            done.lock(); defer { done.unlock() }
            if !completed { completed = true; task.setTaskCompleted(success: ok) }
        }
        let ended: () -> Bool = {
            done.lock(); defer { done.unlock() }
            return completed
        }
        let whileLive: (() -> Void) -> Void = { ask in
            done.lock(); defer { done.unlock() }
            if !completed { ask() }
        }
        task.expirationHandler = { complete(false) }
        seams.enqueue {
            if ended() { return }
            let runtime = seams.start()
            if ended() { return }
            runtime?.timeWake()
            if resubmitRefresh && runtime == nil {
                let t = seams.target()
                let earliest: Date? = (t.map { $0 > seams.now() } ?? false) ? t : nil
                whileLive { seams.submit(earliest) }
            }
            complete(runtime != nil)
        }
    }
}
