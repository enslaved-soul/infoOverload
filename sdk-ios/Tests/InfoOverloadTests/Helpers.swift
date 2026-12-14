import Foundation
import XCTest
@testable import InfoOverload

final class ManualClock: Clock, @unchecked Sendable {
    private let lock = NSLock()
    private var current: Date

    init(_ start: Date = Date(timeIntervalSince1970: 1_800_000_000.125)) { current = start }

    func now() -> Date {
        lock.lock(); defer { lock.unlock() }
        return current
    }

    func set(_ d: Date) {
        lock.lock(); defer { lock.unlock() }
        current = d
    }
}

/// Virtual-time scheduler: work runs (on the SDK queue) only when the test advances the clock.
final class ManualScheduler: Scheduler, @unchecked Sendable {
    private final class Task: Cancellable {
        let due: Date
        let seq: Int
        let work: () -> Void
        var cancelled = false
        init(due: Date, seq: Int, work: @escaping () -> Void) { self.due = due; self.seq = seq; self.work = work }
        func cancel() { cancelled = true }
    }

    private let lock = NSLock()
    private var tasks: [Task] = []
    private var seq = 0
    let clock: ManualClock
    let queue: DispatchQueue

    init(clock: ManualClock, queue: DispatchQueue) {
        self.clock = clock
        self.queue = queue
    }

    func schedule(after delay: TimeInterval, _ work: @escaping () -> Void) -> Cancellable {
        lock.lock(); defer { lock.unlock() }
        seq += 1
        let t = Task(due: clock.now().addingTimeInterval(max(delay, 0)), seq: seq, work: work)
        tasks.append(t)
        return t
    }

    /// Delays of live timers, relative to now (for asserting backoff schedules).
    var pendingDelays: [TimeInterval] {
        lock.lock(); defer { lock.unlock() }
        let now = clock.now()
        return tasks.filter { !$0.cancelled }.map { $0.due.timeIntervalSince(now) }.sorted()
    }

    func advance(by seconds: TimeInterval) {
        let target = clock.now().addingTimeInterval(seconds)
        while true {
            queue.sync {} // let queued work run (it may schedule more)
            lock.lock()
            tasks.removeAll { $0.cancelled }
            let next = tasks.filter { $0.due <= target }.min { ($0.due, $0.seq) < ($1.due, $1.seq) }
            if let next { tasks.removeAll { $0 === next } }
            lock.unlock()
            guard let next else { break }
            clock.set(max(next.due, clock.now()))
            queue.sync { if !next.cancelled { next.work() } }
        }
        clock.set(target)
        queue.sync {}
    }
}

/// Scripted transport that answers synchronously and records every batch.
final class FakeTransport: Transport, @unchecked Sendable {
    private let lock = NSLock()
    private var _bodies: [Data] = []
    private var _probes = 0
    /// Answers for the next sends, in order; `.ok` once they run out.
    var results: [SendResult] = []
    /// Answers for the next probes, in order; `probeDefault` once they run out.
    var probeResults: [Bool] = []
    var probeDefault = false

    var bodies: [Data] { lock.lock(); defer { lock.unlock() }; return _bodies }
    var probes: Int { lock.lock(); defer { lock.unlock() }; return _probes }
    var batches: [[Event]] { bodies.map { try! JSONDecoder().decode([Event].self, from: $0) } }
    var sent: [Event] { batches.flatMap { $0 } }
    var rawBatches: [[[String: Any]]] { bodies.map { try! JSONSerialization.jsonObject(with: $0) as! [[String: Any]] } }

    func send(_ body: Data, completion: @escaping @Sendable (SendResult) -> Void) {
        lock.lock()
        _bodies.append(body)
        let r = results.isEmpty ? SendResult.ok : results.removeFirst()
        lock.unlock()
        completion(r)
    }

    func probe(completion: @escaping @Sendable (Bool) -> Void) {
        lock.lock()
        _probes += 1
        let r = probeResults.isEmpty ? probeDefault : probeResults.removeFirst()
        lock.unlock()
        completion(r)
    }
}

final class FakeLifecycle: LifecycleSource {
    var handler: (@Sendable (LifecycleEvent) -> Void)?
    func start(_ handler: @escaping @Sendable (LifecycleEvent) -> Void) { self.handler = handler }
    func stop() { handler = nil }
    func send(_ e: LifecycleEvent) { handler?(e) }
}

final class FakeConnectivity: ConnectivitySource {
    var handler: (@Sendable (Bool) -> Void)?
    func start(_ handler: @escaping @Sendable (Bool) -> Void) { self.handler = handler }
    func stop() { handler = nil }
    func set(_ online: Bool) { handler?(online) }
}

final class LogCapture: @unchecked Sendable {
    private let lock = NSLock()
    private var _lines: [String] = []
    var lines: [String] { lock.lock(); defer { lock.unlock() }; return _lines }
    func add(_ s: String) { lock.lock(); _lines.append(s); lock.unlock() }
    func contains(_ s: String) -> Bool { lines.contains { $0.contains(s) } }
}

let testContext = EventContext(platform: "ios", app_version: "1.2.3", os_version: "iOS 18.2", device_model: "iPhone15,2")

/// A client wired to fakes: virtual time, scripted transport, in-memory (or given) storage.
struct Harness {
    let client: InfoOverloadClient
    let transport: FakeTransport
    let clock: ManualClock
    let scheduler: ManualScheduler
    let storage: Storage
    let lifecycle: FakeLifecycle
    let connectivity: FakeConnectivity
    let logs: LogCapture

    init(
        options: InfoOverloadOptions = InfoOverloadOptions(trackLifecycle: false),
        storage: Storage = MemoryStorage(),
        transport: FakeTransport = FakeTransport(),
        clock: ManualClock = ManualClock(),
        writeKey: String = "wk_test"
    ) {
        let queue = DispatchQueue(label: "test.infooverload")
        let scheduler = ManualScheduler(clock: clock, queue: queue)
        let lifecycle = FakeLifecycle()
        let connectivity = FakeConnectivity()
        let logs = LogCapture()
        var deps = InfoOverloadClient.Dependencies()
        deps.storage = storage
        deps.transport = transport
        deps.clock = clock
        deps.queue = queue
        deps.scheduler = scheduler
        deps.random = { 0.5 } // retry jitter x0.75, probe jitter x1.0
        deps.lifecycle = .some(lifecycle)
        deps.connectivity = .some(connectivity)
        deps.context = testContext
        deps.logSink = { logs.add($0) }
        client = InfoOverloadClient(writeKey: writeKey, endpoint: "https://ingest.example.com", options: options, dependencies: deps)!
        self.transport = transport
        self.clock = clock
        self.scheduler = scheduler
        self.storage = storage
        self.lifecycle = lifecycle
        self.connectivity = connectivity
        self.logs = logs
        client.drain()
    }

    /// Sends everything queued and waits for it (synchronous with the fake transport).
    func flush() {
        let done = DispatchSemaphore(value: 0)
        client.flush { done.signal() }
        _ = done.wait(timeout: .now() + 5)
    }

    func advance(_ seconds: TimeInterval) { scheduler.advance(by: seconds) }

    func storedQueue() -> [Event] {
        guard let data = storage.read(StorageFile.queue) else { return [] }
        return (try? JSONDecoder().decode([Event].self, from: data)) ?? []
    }
}

func names(_ events: [Event]) -> [String] { events.map(\.event_name) }
