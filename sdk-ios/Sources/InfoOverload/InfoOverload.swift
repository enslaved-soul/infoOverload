import Foundation
import os

/// The infoOverload SDK. Call `setup` once (e.g. in `application(_:didFinishLaunchingWithOptions:)` or your
/// SwiftUI `App`'s `init`), then record events from anywhere, on any thread.
///
/// ```swift
/// InfoOverload.setup(writeKey: "wk_...", endpoint: "https://ingest.example.com")
/// InfoOverload.track("checkout_started", props: ["items": 3])
/// ```
public enum InfoOverload {
    private final class Holder: @unchecked Sendable {
        let lock = NSLock()
        var client: InfoOverloadClient?
    }

    private static let holder = Holder()
    private static let logger = Logger(subsystem: "com.infooverload.sdk", category: "InfoOverload")

    /// The client created by `setup`, or nil before it.
    public static var shared: InfoOverloadClient? {
        holder.lock.lock(); defer { holder.lock.unlock() }
        return holder.client
    }

    /// Starts the SDK. Returns the client, or nil (with a log message) when the write key or endpoint is invalid.
    /// Calling it again returns the existing client.
    @discardableResult
    public static func setup(writeKey: String, endpoint: String, options: InfoOverloadOptions = InfoOverloadOptions()) -> InfoOverloadClient? {
        holder.lock.lock(); defer { holder.lock.unlock() }
        if let existing = holder.client {
            logger.error("infoOverload: setup() called more than once; keeping the existing client")
            return existing
        }
        holder.client = InfoOverloadClient(writeKey: writeKey, endpoint: endpoint, options: options)
        return holder.client
    }

    @discardableResult
    public static func setup(writeKey: String, endpoint: URL, options: InfoOverloadOptions = InfoOverloadOptions()) -> InfoOverloadClient? {
        setup(writeKey: writeKey, endpoint: endpoint.absoluteString, options: options)
    }

    private static func client(_ call: String) -> InfoOverloadClient? {
        if let c = shared { return c }
        logger.error("infoOverload: \(call, privacy: .public) called before setup(), ignoring")
        return nil
    }

    /// Records an event. Returns immediately.
    public static func track(_ name: String, props: [String: Any] = [:]) {
        client("track")?.track(name, props: props)
    }

    /// Records a screen view (event `screen_view`, property `screen_name`).
    public static func screen(_ name: String, props: [String: Any] = [:]) {
        client("screen")?.screen(name, props: props)
    }

    /// Associates this and later events with your user id; `traits` become person properties.
    public static func identify(_ userId: String, traits: [String: Any] = [:]) {
        client("identify")?.identify(userId, traits: traits)
    }

    /// Updates person properties without changing who the user is. `NSNull()` clears a key.
    public static func setUserProperties(_ props: [String: Any]) {
        client("setUserProperties")?.setUserProperties(props)
    }

    /// Puts the user in a group (e.g. `group("company", key: "acme")`); later events carry it in `groups`.
    public static func group(_ type: String, key: String, traits: [String: Any] = [:]) {
        client("group")?.group(type, key: key, traits: traits)
    }

    /// Takes the user out of a group type.
    public static func removeGroup(_ type: String) {
        client("removeGroup")?.removeGroup(type)
    }

    /// Records `deep_link_opened` and credits the session to the link's utm_* tags.
    public static func trackDeepLink(_ url: URL, props: [String: Any] = [:]) {
        client("trackDeepLink")?.trackDeepLink(url, props: props)
    }

    /// The same for a link held as a string, or a bare query string (`"?utm_source=..."`).
    public static func trackDeepLink(_ url: String, props: [String: Any] = [:]) {
        client("trackDeepLink")?.trackDeepLink(url, props: props)
    }

    /// Clears the user id and groups and starts a new anonymous id and session (on logout).
    public static func reset() {
        client("reset")?.reset()
    }

    /// Sends queued events now; `completion` runs on a background queue when the attempt finishes.
    public static func flush(completion: (@Sendable () -> Void)? = nil) {
        guard let c = client("flush") else {
            completion?()
            return
        }
        c.flush(completion: completion)
    }

    /// Sends queued events now and waits for the attempt to finish.
    public static func flush() async {
        await client("flush")?.flush()
    }

    /// The device's anonymous id, or nil before `setup`.
    public static var anonymousId: String? { shared?.anonymousId }

    /// The identified user id ("" when anonymous), or nil before `setup`.
    public static var userId: String? { shared?.userId }

    /// The user's groups (group type -> key), or nil before `setup`.
    public static var groups: [String: String]? { shared?.groups }
}
