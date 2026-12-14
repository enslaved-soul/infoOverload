import Foundation

/// Settings for `InfoOverload.setup`. Every field has the same default as the other infoOverload SDKs.
public struct InfoOverloadOptions: Sendable {
    /// Send once this many events are queued. Default 20 (at most 500 go in one request).
    public var batchSize: Int
    /// Send queued events at least this often, in seconds. Default 5.
    public var flushInterval: TimeInterval
    /// Oldest events are dropped beyond this. Default 1000.
    public var maxQueueSize: Int
    /// A new session starts after this much inactivity, in seconds. Default 30 minutes.
    public var sessionTimeout: TimeInterval
    /// Stored as `context.app_version`. Default: the bundle's `CFBundleShortVersionString`.
    public var appVersion: String?
    /// Record `app_opened` (launch and each return to the foreground) and `app_backgrounded`. Default true.
    public var trackLifecycle: Bool
    /// Record the URL an app-delegate app was launched with. Scene and SwiftUI apps call `trackDeepLink` from
    /// `onOpenURL` / `scene(_:openURLContexts:)`, which works whatever this is set to. Default true.
    public var trackDeepLinks: Bool
    /// Query parameters of deep links to record besides utm_* (e.g. `["ref", "promo"]`). Default none.
    public var deepLinkParams: [String]
    /// Add the session's source (utm_*) and the device's first source (initial_utm_*) to events. Default true.
    public var attribution: Bool
    /// Log SDK activity to the console (os_log, subsystem `com.infooverload.sdk`). Default false.
    public var debug: Bool

    public init(
        batchSize: Int = 20,
        flushInterval: TimeInterval = 5,
        maxQueueSize: Int = 1000,
        sessionTimeout: TimeInterval = 30 * 60,
        appVersion: String? = nil,
        trackLifecycle: Bool = true,
        trackDeepLinks: Bool = true,
        deepLinkParams: [String] = [],
        attribution: Bool = true,
        debug: Bool = false
    ) {
        self.batchSize = batchSize
        self.flushInterval = flushInterval
        self.maxQueueSize = maxQueueSize
        self.sessionTimeout = sessionTimeout
        self.appVersion = appVersion
        self.trackLifecycle = trackLifecycle
        self.trackDeepLinks = trackDeepLinks
        self.deepLinkParams = deepLinkParams
        self.attribution = attribution
        self.debug = debug
    }

    /// Out-of-range values replaced by something usable, so a typo can't stall or flood the queue.
    var sanitized: InfoOverloadOptions {
        var o = self
        o.batchSize = min(max(batchSize, 1), maxEventsPerRequest)
        o.flushInterval = flushInterval.isFinite ? max(flushInterval, 0.1) : 5
        o.maxQueueSize = max(maxQueueSize, 1)
        o.sessionTimeout = sessionTimeout.isFinite ? max(sessionTimeout, 0) : 30 * 60
        return o
    }
}
