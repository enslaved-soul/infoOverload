import Foundation

/// The ingestor rejects batches larger than this.
let maxEventsPerRequest = 500

/// Batching, retry and offline handling; a port of sdk-core's `EventQueue`. Every method runs on the SDK's serial
/// queue (the client guarantees it), so there are no locks here.
///
/// Online: events are batched in memory and sent; nothing touches the disk on the hot path.
/// Offline: entered when a send gets no response or the device reports no network. The queue is written to disk
/// at once and then coalesced (at most once a second), sending pauses, and `GET /healthz` is probed on a backoff
/// schedule (10 s, 15 s, 22 s ... up to 60 s) until the ingestor answers or the device reports a network.
final class EventQueue: @unchecked Sendable { // confined to the SDK queue
    struct Options {
        var batchSize: Int
        var flushInterval: TimeInterval
        var maxQueueSize: Int
        var probeInterval: TimeInterval = 10
        var maxProbeDelay: TimeInterval = 60
        var maxRetryDelay: TimeInterval = 60
        /// Window in which offline writes are merged into one.
        var persistDelay: TimeInterval = 1
    }

    private(set) var events: [Event] = []
    private(set) var isOffline = false

    private let opts: Options
    private let transport: Transport
    private let storage: Storage
    private let scheduler: Scheduler
    private let clock: Clock
    private let random: () -> Double
    private let log: (String) -> Void
    private let warn: (String) -> Void
    /// Runs a block on the SDK queue (inline when already there).
    private let onQueue: (@escaping () -> Void) -> Void

    private var inFlight = 0
    private var sending: Bool { inFlight > 0 }
    private var retryAttempt = 0
    private var nextAttemptAt: Date?
    private var flushTimer: Cancellable?
    private var probeTimer: Cancellable?
    private var probeAttempt = 0
    private var probing = false
    private var persistTimer: Cancellable?
    /// Whether queue.json may hold events, so it is rewritten once they are sent.
    private var storedOnDisk = false
    private var flushWaiters: [() -> Void] = []

    init(
        options: Options, transport: Transport, storage: Storage, scheduler: Scheduler, clock: Clock,
        random: @escaping () -> Double, log: @escaping (String) -> Void, warn: @escaping (String) -> Void,
        onQueue: @escaping (@escaping () -> Void) -> Void
    ) {
        opts = options
        self.transport = transport
        self.storage = storage
        self.scheduler = scheduler
        self.clock = clock
        self.random = random
        self.log = log
        self.warn = warn
        self.onQueue = onQueue
        load()
    }

    private func load() {
        guard let data = storage.read(StorageFile.queue) else { return }
        storedOnDisk = true
        guard let loaded = try? JSON.decode([Event].self, from: data) else {
            warn("stored events were unreadable, discarding them")
            storage.remove(StorageFile.queue)
            storedOnDisk = false
            return
        }
        events = loaded.count > opts.maxQueueSize ? Array(loaded.suffix(opts.maxQueueSize)) : loaded
        if !events.isEmpty { log("loaded \(events.count) unsent events") }
    }

    func start() {
        if !events.isEmpty { sendBatch() }
    }

    func stop() {
        flushTimer?.cancel(); flushTimer = nil
        probeTimer?.cancel(); probeTimer = nil
        persistTimer?.cancel(); persistTimer = nil
    }

    func enqueue(_ event: Event) {
        events.append(event)
        if events.count > opts.maxQueueSize {
            let n = events.count - opts.maxQueueSize
            events.removeFirst(n)
            log("queue full, dropped \(n) oldest events")
        }
        if isOffline {
            schedulePersist()
            return
        }
        if events.count - inFlight >= opts.batchSize {
            sendBatch()
        } else {
            ensureFlushTimer()
        }
    }

    /// Sends everything queued now (several requests if needed); if offline, probes for the network now instead.
    /// `completion` runs on the SDK queue once the queue is drained or a send fails.
    func flush(_ completion: @escaping () -> Void) {
        if isOffline {
            runProbe()
            completion()
            return
        }
        flushWaiters.append(completion)
        if sending { return } // completes when the request in flight (and any follow-up) finishes
        if !sendBatch() { completeWaiters() }
    }

    /// Looks for the network now instead of waiting for the next scheduled probe (e.g. back in the foreground).
    func checkConnection() {
        if isOffline { runProbe() }
    }

    /// Lets the next send run now, e.g. when the app returns to the foreground after a failed send.
    func resetBackoff() {
        retryAttempt = 0
        nextAttemptAt = nil
        if flushTimer != nil {
            flushTimer?.cancel()
            flushTimer = nil
            ensureFlushTimer()
        }
    }

    /// Writes the queue to disk now (app going to the background or terminating).
    func persist() {
        persistNow()
    }

    /// Device connectivity changed. "Online" is a hint only (a captive portal also says online): a failed send
    /// puts the queue straight back offline.
    func connectivityChanged(online: Bool) {
        if online {
            resetBackoff()
            if isOffline { goOnline() } else { sendBatch() }
        } else {
            enterOffline()
        }
    }

    // MARK: - Sending

    /// Returns false when nothing was sent (offline, busy, backing off or empty).
    @discardableResult
    private func sendBatch() -> Bool {
        guard !isOffline, !sending, !events.isEmpty else { return false }
        if let next = nextAttemptAt, clock.now() < next {
            ensureFlushTimer()
            return false
        }
        flushTimer?.cancel()
        flushTimer = nil

        let batch = Array(events.prefix(maxEventsPerRequest))
        let ids = Set(batch.map(\.event_id))
        let body: Data
        do {
            body = try JSON.encode(batch)
        } catch {
            warn("could not encode \(batch.count) events, dropping them: \(error)")
            events.removeAll { ids.contains($0.event_id) }
            return false
        }
        inFlight = batch.count
        log("sending \(batch.count) events")
        transport.send(body) { [weak self] result in
            guard let self else { return }
            self.onQueue { self.handle(result, ids: ids) }
        }
        return true
    }

    private func handle(_ result: SendResult, ids: Set<String>) {
        inFlight = 0
        switch result {
        case .offline:
            enterOffline()
            completeWaiters()
            return

        case let .retry(retryAfter):
            retryAttempt += 1
            let delay: TimeInterval
            if let retryAfter {
                delay = retryAfter
            } else {
                let backoff = min(opts.flushInterval * pow(2, Double(retryAttempt)), opts.maxRetryDelay)
                delay = backoff * (0.5 + random() * 0.5)
            }
            nextAttemptAt = clock.now().addingTimeInterval(delay)
            log("send failed, retrying in ~\(Int(delay.rounded())) s")
            persistNow() // the server is struggling; make sure what we hold survives a restart
            ensureFlushTimer()
            completeWaiters()
            return

        case let .drop(status):
            warn("ingestor rejected \(ids.count) events with HTTP \(status), dropping them")

        case .ok:
            log("sent \(ids.count) events")
        }

        // Remove by id rather than by position: the queue may have been trimmed while the request was in flight.
        events.removeAll { ids.contains($0.event_id) }
        retryAttempt = 0
        nextAttemptAt = nil
        probeAttempt = 0
        if storedOnDisk { persistNow() }

        if !events.isEmpty, events.count >= opts.batchSize || !flushWaiters.isEmpty {
            if sendBatch() { return }
        }
        completeWaiters()
        ensureFlushTimer()
    }

    /// Sends what's queued at most `flushInterval` after it arrived. No timer runs while the queue is empty.
    private func ensureFlushTimer() {
        guard flushTimer == nil, !isOffline, !sending, !events.isEmpty else { return }
        var delay = opts.flushInterval
        if let next = nextAttemptAt { delay = max(next.timeIntervalSince(clock.now()), 0) }
        flushTimer = scheduler.schedule(after: delay) { [weak self] in
            guard let self else { return }
            self.flushTimer = nil
            self.sendBatch()
        }
    }

    private func completeWaiters() {
        guard !flushWaiters.isEmpty else { return }
        let waiters = flushWaiters
        flushWaiters.removeAll()
        waiters.forEach { $0() }
    }

    // MARK: - Offline

    private func enterOffline() {
        guard !isOffline else { return }
        isOffline = true
        log("offline: storing events and waiting for connectivity")
        flushTimer?.cancel()
        flushTimer = nil
        persistNow()
        scheduleProbe(after: probeDelay())
    }

    private func goOnline() {
        guard isOffline else { return }
        isOffline = false
        probeTimer?.cancel()
        probeTimer = nil
        retryAttempt = 0
        nextAttemptAt = nil
        log("online: sending stored events")
        if !sendBatch() { ensureFlushTimer() }
    }

    private func scheduleProbe(after delay: TimeInterval) {
        probeTimer?.cancel()
        probeTimer = scheduler.schedule(after: delay) { [weak self] in
            guard let self else { return }
            self.probeTimer = nil
            self.runProbe()
        }
    }

    private func probeDelay() -> TimeInterval {
        let d = min(opts.probeInterval * pow(1.5, Double(probeAttempt)), opts.maxProbeDelay)
        return d * (0.8 + random() * 0.4)
    }

    private func runProbe() {
        guard isOffline, !probing else { return }
        probing = true
        probeTimer?.cancel()
        probeTimer = nil
        transport.probe { [weak self] ok in
            guard let self else { return }
            self.onQueue {
                self.probing = false
                guard self.isOffline else { return } // a connectivity change got there first
                if ok {
                    self.goOnline()
                } else {
                    self.probeAttempt += 1
                    self.scheduleProbe(after: self.probeDelay())
                }
            }
        }
    }

    // MARK: - Persistence

    /// While offline, one write for a burst of events rather than one each.
    private func schedulePersist() {
        guard persistTimer == nil else { return }
        persistTimer = scheduler.schedule(after: opts.persistDelay) { [weak self] in
            guard let self else { return }
            self.persistTimer = nil
            self.persistNow()
        }
    }

    private func persistNow() {
        persistTimer?.cancel()
        persistTimer = nil
        if events.isEmpty {
            if storedOnDisk {
                storage.remove(StorageFile.queue)
                storedOnDisk = false
            }
            return
        }
        guard let data = try? JSON.encode(events) else { return }
        storage.write(StorageFile.queue, data)
        storedOnDisk = true
    }
}
