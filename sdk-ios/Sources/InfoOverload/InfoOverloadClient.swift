import Foundation
import os

/// One infoOverload client. Most apps use the static `InfoOverload` API, which wraps a shared instance.
///
/// Thread-safe: every public method may be called from any thread. Recording methods (`track`, `screen`, ...)
/// convert the properties on the caller's thread, then hand the event to a private serial queue and return at
/// once; they never block on I/O and never throw.
public final class InfoOverloadClient: @unchecked Sendable {
    /// Everything that can be swapped out in tests.
    struct Dependencies {
        var storage: Storage?
        var transport: Transport?
        var clock: Clock = SystemClock()
        var queue: DispatchQueue?
        var scheduler: Scheduler?
        var random: () -> Double = { Double.random(in: 0 ..< 1) }
        var lifecycle: LifecycleSource?? = .none
        var connectivity: ConnectivitySource?? = .none
        var context: EventContext?
        var logSink: ((String) -> Void)?
    }

    let options: InfoOverloadOptions
    let context: EventContext
    let core: DispatchQueue
    private let coreKey = DispatchSpecificKey<ObjectIdentifier>()
    private let clock: Clock
    private let logger = Logger(subsystem: "com.infooverload.sdk", category: "InfoOverload")
    private let logSink: ((String) -> Void)?
    private let lifecycle: LifecycleSource?
    private let connectivity: ConnectivitySource?

    // State below is only touched on `core`.
    private let storage: Storage
    private var queue: EventQueue!
    private var session: SessionManager!
    private var anonId = ""
    private var currentUserId = ""
    private var groupMap: [String: String] = [:]
    private var touch: Touch?
    private var first: Touch?
    private var backgrounded = false

    static let maxGroupTypes = 5
    private static let groupTypePattern = try! NSRegularExpression(pattern: "^[a-z][a-z0-9_]{0,31}$")

    /// Creates a client. Returns nil (and logs why) when the write key is empty or the endpoint isn't an http(s) URL.
    public convenience init?(writeKey: String, endpoint: String, options: InfoOverloadOptions = InfoOverloadOptions()) {
        self.init(writeKey: writeKey, endpoint: endpoint, options: options, dependencies: Dependencies())
    }

    init?(writeKey: String, endpoint: String, options: InfoOverloadOptions, dependencies deps: Dependencies) {
        let opts = options.sanitized
        let logger = Logger(subsystem: "com.infooverload.sdk", category: "InfoOverload")
        guard !writeKey.isEmpty else {
            logger.error("infoOverload: writeKey is required")
            return nil
        }
        guard let url = URL(string: endpoint.trimmingCharacters(in: .whitespacesAndNewlines)),
              let scheme = url.scheme?.lowercased(), scheme == "http" || scheme == "https", url.host != nil
        else {
            logger.error("infoOverload: endpoint must be an http(s) URL, got \(endpoint, privacy: .public)")
            return nil
        }

        self.options = opts
        clock = deps.clock
        logSink = deps.logSink
        context = deps.context ?? DeviceContext.current(appVersion: opts.appVersion)
        let core = deps.queue ?? DispatchQueue(label: "com.infooverload.sdk", qos: .utility)
        self.core = core
        core.setSpecific(key: coreKey, value: ObjectIdentifier(core))
        let scheduler = deps.scheduler ?? DispatchScheduler(queue: core)
        lifecycle = deps.lifecycle ?? SystemLifecycle()
        connectivity = deps.connectivity ?? PathMonitorConnectivity()

        let transport = deps.transport ?? URLSessionTransport(endpoint: url, writeKey: writeKey)
        let random = deps.random
        let debug = opts.debug
        let sink = deps.logSink
        let storage = deps.storage ?? FileStorage(directory: FileStorage.defaultDirectory()) { msg in
            logger.error("infoOverload: \(msg, privacy: .public)")
            sink?(msg)
        }
        self.storage = storage

        // Load state off the caller's thread; everything else queued on `core` runs after this.
        core.async { [self] in
            load()
            queue = EventQueue(
                options: .init(batchSize: opts.batchSize, flushInterval: opts.flushInterval, maxQueueSize: opts.maxQueueSize),
                transport: transport, storage: storage, scheduler: scheduler, clock: clock, random: random,
                log: { [weak self] in self?.log($0) },
                warn: { [weak self] in self?.warn($0) },
                onQueue: { [weak self] block in self?.onCore(block) }
            )
            queue.start()
            log("ready (anon id \(anonId), \(debug ? "debug" : ""))")
        }

        if opts.trackLifecycle {
            track("app_opened", props: ["from_background": false])
        }
        // Registered on the caller's thread so the launch notification isn't missed.
        lifecycle?.start { [weak self] event in self?.handleLifecycle(event) }
        connectivity?.start { [weak self] online in
            self?.onCore { self?.queue.connectivityChanged(online: online) }
        }
    }

    deinit {
        lifecycle?.stop()
        connectivity?.stop()
    }

    // MARK: - Public API

    /// Records an event. Returns immediately; properties that can't be encoded as JSON are dropped (logged in debug).
    public func track(_ name: String, props: [String: Any] = [:]) {
        guard !name.isEmpty else { return warn("track called without an event name, ignoring") }
        let stamp = Stamp(clock)
        let (p, dropped) = JSONValue.object(from: props)
        core.async { [self] in
            logDropped(dropped, in: name)
            enqueue(EventType.track, name, p, stamp)
        }
    }

    /// Records a screen view: event `screen_view` with a `screen_name` property.
    public func screen(_ name: String, props: [String: Any] = [:]) {
        guard !name.isEmpty else { return warn("screen called without a name, ignoring") }
        let stamp = Stamp(clock)
        let (own, dropped) = JSONValue.object(from: props)
        let p = (["screen_name": .string(name)] as JSONObject).merging(own) { _, mine in mine }
        core.async { [self] in
            logDropped(dropped, in: "screen_view")
            enqueue(EventType.screen, "screen_view", p, stamp)
        }
    }

    /// Associates this and later events with a known user (e.g. after login). `traits` become person properties
    /// (`user.<key>` in reports).
    public func identify(_ userId: String, traits: [String: Any] = [:]) {
        guard !userId.isEmpty else { return warn("identify called without a user id, ignoring") }
        let stamp = Stamp(clock)
        let (p, dropped) = JSONValue.object(from: traits)
        core.async { [self] in
            logDropped(dropped, in: "identify")
            currentUserId = userId
            saveState()
            enqueue(EventType.identify, "identify", p, stamp)
        }
    }

    /// Sets or updates properties of the current person without changing who they are. `NSNull()` clears a key.
    public func setUserProperties(_ props: [String: Any]) {
        guard !props.isEmpty else { return warn("setUserProperties called without properties, ignoring") }
        let stamp = Stamp(clock)
        let (p, dropped) = JSONValue.object(from: props)
        core.async { [self] in
            logDropped(dropped, in: "identify")
            enqueue(EventType.identify, "identify", p, stamp)
        }
    }

    /// Puts the user in a group (company, team, workspace...). Every later event carries all of the user's groups
    /// in `groups`; `traits` become properties of the group. At most 5 group types.
    public func group(_ type: String, key: String, traits: [String: Any] = [:]) {
        let range = NSRange(type.startIndex..., in: type)
        guard Self.groupTypePattern.firstMatch(in: type, range: range) != nil else {
            return warn("group type \"\(type)\" must match ^[a-z][a-z0-9_]{0,31}$, ignoring")
        }
        guard !key.isEmpty, key.utf8.count <= 200 else { // the ingestor counts bytes
            return warn("group key for \"\(type)\" must be 1-200 bytes (UTF-8), ignoring")
        }
        let stamp = Stamp(clock)
        let (p, dropped) = JSONValue.object(from: traits)
        core.async { [self] in
            if groupMap[type] == nil, groupMap.count >= Self.maxGroupTypes {
                return warn("at most \(Self.maxGroupTypes) group types are kept, ignoring \"\(type)\"")
            }
            logDropped(dropped, in: "$group")
            groupMap[type] = key
            saveState()
            enqueue(EventType.group, "$group", p, stamp, groups: [type: key])
        }
    }

    /// Takes the user out of a group type; later events no longer carry it.
    public func removeGroup(_ type: String) {
        core.async { [self] in
            if groupMap.removeValue(forKey: type) != nil { saveState() }
        }
    }

    /// Records `deep_link_opened` for a link that opened the app (custom scheme or universal link), and credits the
    /// session to its utm_* tags. Only utm_* (and `deepLinkParams`) are read from the query string.
    public func trackDeepLink(_ url: URL, props: [String: Any] = [:]) {
        trackDeepLink(url.absoluteString, props: props)
    }

    /// The same for a link held as a string, or a bare query string (e.g. `"?" + installReferrer`).
    public func trackDeepLink(_ url: String, props: [String: Any] = [:]) {
        guard let link = DeepLink.parse(url, keep: options.deepLinkParams) else {
            return warn("trackDeepLink called without a URL, ignoring")
        }
        let stamp = Stamp(clock)
        let (p, dropped) = JSONValue.object(from: props)
        core.async { [self] in
            logDropped(dropped, in: "deep_link_opened")
            credit(link, stamp)
            recordLink(link, p, stamp)
        }
    }

    /// Clears the user id and groups, and starts a fresh anonymous id and session (e.g. on logout).
    public func reset() {
        core.async { [self] in
            currentUserId = ""
            anonId = IDs.uuid()
            groupMap = [:]
            touch = nil
            session.reset()
            saveState()
        }
    }

    /// Sends queued events now. `completion` runs on a background queue once the queue is drained or a send failed
    /// (when offline it runs at once, after starting a connectivity check).
    public func flush(completion: (@Sendable () -> Void)? = nil) {
        core.async { [self] in
            queue.flush {
                if let completion { DispatchQueue.global(qos: .utility).async(execute: completion) }
            }
        }
    }

    /// Sends queued events now and waits for the attempt to finish.
    public func flush() async {
        await withCheckedContinuation { (c: CheckedContinuation<Void, Never>) in
            flush { c.resume() }
        }
    }

    /// The random id this device's events carry until `identify` (kept across launches; new after `reset`).
    public var anonymousId: String { onCoreSync { anonId } }

    /// The id passed to `identify`, or "" before that and after `reset`.
    public var userId: String { onCoreSync { currentUserId } }

    /// The user's groups (group type -> key), as carried by every event.
    public var groups: [String: String] { onCoreSync { groupMap } }

    // MARK: - Events

    /// Id and time of an event, taken on the caller's thread when it happens.
    struct Stamp {
        let id: String
        let date: Date
        init(_ clock: Clock) {
            id = IDs.uuid()
            date = clock.now()
        }
    }

    private func enqueue(_ type: String, _ name: String, _ props: JSONObject, _ stamp: Stamp, groups override: [String: String]? = nil) {
        let nowMs = Int64((stamp.date.timeIntervalSince1970 * 1000).rounded(.down))
        let (sessionId, saveSession) = session.touch(nowMs: nowMs)
        var dirty = saveSession
        var merged = props
        if type != EventType.identify, type != EventType.group {
            let extra = sessionProps(sessionId, dirty: &dirty)
            if !extra.isEmpty { merged = extra.merging(props) { _, own in own } } // the event's own properties win
        }
        let event = Event(
            event_id: stamp.id, event_type: type, event_name: name, time_stamp: Timestamp.format(stamp.date),
            user_id: currentUserId, anon_id: anonId, session_id: sessionId, context: context, props: merged,
            groups: override ?? (groupMap.isEmpty ? nil : groupMap)
        )
        if dirty { saveState() }
        log("queued \(type) \(name)")
        queue.enqueue(event)
    }

    private func recordLink(_ link: DeepLink, _ props: JSONObject, _ stamp: Stamp) {
        var p: JSONObject = ["deep_link": .string(link.link)]
        for (k, v) in link.params { p[k] = .string(v) }
        p.merge(props) { _, own in own }
        enqueue(EventType.track, "deep_link_opened", p, stamp)
    }

    /// A link with utm_* tags becomes the current session's source, and the device's first source while that is
    /// still unset in its first session.
    private func credit(_ link: DeepLink, _ stamp: Stamp) {
        let utm = DeepLink.utm(of: link.params)
        guard options.attribution, !utm.isEmpty else { return }
        let (sid, _) = session.touch(nowMs: Int64((stamp.date.timeIntervalSince1970 * 1000).rounded(.down)))
        touch = Touch(session: sid, props: utm)
        if first == nil || (first?.session == sid && first?.props.isEmpty == true) {
            first = Touch(session: sid, props: DeepLink.firstTouch(utm))
        }
        saveState()
    }

    /// The session's source and the device's first one (initial_*), added to every event but identify/group.
    private func sessionProps(_ sessionId: String, dirty: inout Bool) -> JSONObject {
        guard options.attribution else { return [:] }
        if touch?.session != sessionId { touch = Touch(session: sessionId, props: [:]) }
        if first == nil {
            first = Touch(session: sessionId, props: DeepLink.firstTouch(touch?.props ?? [:]))
            dirty = true
        }
        return (first?.props ?? [:]).merging(touch?.props ?? [:]) { _, session in session }
    }

    // MARK: - Lifecycle

    private func handleLifecycle(_ event: LifecycleEvent) {
        switch event {
        case .foreground:
            let stamp = Stamp(clock)
            core.async { [self] in
                guard backgrounded else { return }
                backgrounded = false
                if options.trackLifecycle { enqueue(EventType.track, "app_opened", ["from_background": .bool(true)], stamp) }
                queue.resetBackoff() // we may have been offline a while; don't wait out the retry timer
                queue.checkConnection() // nor the probe timer
                queue.flush {}
            }
        case let .background(done):
            let stamp = Stamp(clock)
            core.async { [self] in
                if !backgrounded {
                    backgrounded = true
                    if options.trackLifecycle { enqueue(EventType.track, "app_backgrounded", [:], stamp) }
                }
                queue.persist() // survives being killed while suspended
                queue.flush { done() }
            }
        case .terminate:
            onCoreSync { queue?.persist() }
        case let .launchURL(url):
            guard options.trackDeepLinks, let link = DeepLink.parse(url.absoluteString, keep: options.deepLinkParams) else { return }
            let stamp = Stamp(clock)
            core.async { [self] in
                credit(link, stamp)
                recordLink(link, ["cold_start": .bool(true)], stamp)
            }
        }
    }

    /// Test hook: simulate app lifecycle notifications.
    func simulate(_ event: LifecycleEvent) { handleLifecycle(event) }

    // MARK: - State

    private func load() {
        var state = PersistedState()
        if let data = storage.read(StorageFile.state) {
            if let s = try? JSON.decode(PersistedState.self, from: data) { state = s } else { warn("stored state was unreadable, starting fresh") }
        }
        anonId = state.anonId ?? ""
        currentUserId = state.userId ?? ""
        groupMap = state.groups ?? [:]
        touch = state.touch
        first = state.firstTouch
        session = SessionManager(stored: state.session, timeout: options.sessionTimeout)
        if anonId.isEmpty {
            anonId = IDs.uuid()
            saveState()
        }
    }

    private func saveState() {
        let state = PersistedState(
            anonId: anonId, userId: currentUserId.isEmpty ? nil : currentUserId, session: session?.current,
            groups: groupMap.isEmpty ? nil : groupMap, touch: touch, firstTouch: first
        )
        if let data = try? JSON.encode(state) { storage.write(StorageFile.state, data) }
    }

    // MARK: - Threading

    private var isOnCore: Bool { DispatchQueue.getSpecific(key: coreKey) == ObjectIdentifier(core) }

    private func onCore(_ block: @escaping () -> Void) {
        if isOnCore { block() } else { core.async(execute: block) }
    }

    private func onCoreSync<T>(_ block: () -> T) -> T {
        isOnCore ? block() : core.sync(execute: block)
    }

    /// Test hook: waits until everything queued so far has run.
    func drain() { core.sync {} }

    /// Test hook: the queued events.
    var pendingEvents: [Event] { onCoreSync { queue.events } }
    var isOffline: Bool { onCoreSync { queue.isOffline } }

    // MARK: - Logging

    private func log(_ message: String) {
        guard options.debug else { return }
        logger.log("infoOverload: \(message, privacy: .public)")
        logSink?(message)
    }

    /// Misuse and rejected batches are logged even without `debug`.
    private func warn(_ message: String) {
        logger.error("infoOverload: \(message, privacy: .public)")
        logSink?(message)
    }

    private func logDropped(_ paths: [String], in event: String) {
        guard !paths.isEmpty else { return }
        log("\(event): dropped properties that aren't JSON values: \(paths.sorted().joined(separator: ", "))")
    }
}
