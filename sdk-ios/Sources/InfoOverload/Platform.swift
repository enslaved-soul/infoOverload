import Foundation
import Network

#if canImport(UIKit)
    import UIKit
#elseif canImport(AppKit)
    import AppKit
#endif

// MARK: - App lifecycle

enum LifecycleEvent {
    /// The app became active.
    case foreground
    /// The app went to the background. Call `done` once the last send has finished, so the OS can suspend the app.
    case background(done: @Sendable () -> Void)
    /// The app is about to exit: save synchronously.
    case terminate
    /// The app was launched from a URL (app-delegate apps without scenes; scene and SwiftUI apps pass links on themselves).
    case launchURL(URL)
}

protocol LifecycleSource: AnyObject {
    /// `handler` is called on the main thread.
    func start(_ handler: @escaping @Sendable (LifecycleEvent) -> Void)
    func stop()
}

/// Observes UIApplication (iOS) or NSApplication (macOS) notifications. Uses only the notifications' objects, never
/// `UIApplication.shared`, so the package also builds for app extensions.
final class SystemLifecycle: LifecycleSource {
    private var tokens: [NSObjectProtocol] = []

    func start(_ handler: @escaping @Sendable (LifecycleEvent) -> Void) {
        let nc = NotificationCenter.default
        func observe(_ name: Notification.Name, _ block: @escaping @Sendable (Notification) -> Void) {
            tokens.append(nc.addObserver(forName: name, object: nil, queue: .main, using: block))
        }
        #if canImport(UIKit)
            observe(UIApplication.didBecomeActiveNotification) { _ in handler(.foreground) }
            observe(UIApplication.didEnterBackgroundNotification) { note in
                handler(.background(done: BackgroundTask.begin(note.object as? UIApplication)))
            }
            observe(UIApplication.willTerminateNotification) { _ in handler(.terminate) }
            observe(UIApplication.didFinishLaunchingNotification) { note in
                if let url = note.userInfo?[UIApplication.LaunchOptionsKey.url] as? URL { handler(.launchURL(url)) }
            }
        #elseif canImport(AppKit)
            // A Mac app is "in the background" when another app is frontmost.
            observe(NSApplication.didBecomeActiveNotification) { _ in handler(.foreground) }
            observe(NSApplication.didResignActiveNotification) { _ in handler(.background(done: {})) }
            observe(NSApplication.willTerminateNotification) { _ in handler(.terminate) }
        #endif
    }

    func stop() {
        tokens.forEach { NotificationCenter.default.removeObserver($0) }
        tokens.removeAll()
    }

    deinit { stop() }
}

#if canImport(UIKit)
    /// Keeps the app running after it is backgrounded until the last send finishes (or iOS says time is up).
    private final class BackgroundTask: @unchecked Sendable {
        // Touched only on the main thread.
        private var id: UIBackgroundTaskIdentifier = .invalid
        private let app: UIApplication?

        private init(app: UIApplication?) { self.app = app }

        /// Called on the main thread (from the notification). Returns the closure that ends the task.
        static func begin(_ app: UIApplication?) -> @Sendable () -> Void {
            let task = BackgroundTask(app: app)
            if let app {
                MainActor.assumeIsolated {
                    task.id = app.beginBackgroundTask(withName: "infoOverload.flush") { task.end() }
                }
            }
            return { DispatchQueue.main.async { task.end() } }
        }

        private func end() {
            guard let app, id != .invalid else { return }
            let current = id
            id = .invalid
            MainActor.assumeIsolated { app.endBackgroundTask(current) }
        }
    }
#endif

// MARK: - Connectivity

protocol ConnectivitySource: AnyObject {
    /// `handler(true)` when the device has a usable network path, `false` when it has none. Called on any thread,
    /// with the current state right after starting and then on each change.
    func start(_ handler: @escaping @Sendable (Bool) -> Void)
    func stop()
}

/// NWPathMonitor-backed connectivity. "Satisfied" is only a hint (captive portals): sending or probing confirms it.
final class PathMonitorConnectivity: ConnectivitySource {
    private let monitor = NWPathMonitor()
    private let queue = DispatchQueue(label: "com.infooverload.sdk.network", qos: .utility)

    func start(_ handler: @escaping @Sendable (Bool) -> Void) {
        let last = LastValue()
        monitor.pathUpdateHandler = { path in
            let online: Bool
            switch path.status {
            case .satisfied: online = true
            case .unsatisfied: online = false
            default: return // requiresConnection: could connect on demand, so don't call it offline
            }
            // Only transitions: interface switches (wifi -> cellular) shouldn't reset the retry backoff each time.
            if last.swap(online) != online { handler(online) }
        }
        monitor.start(queue: queue)
    }

    func stop() {
        monitor.cancel()
    }

    deinit { monitor.cancel() }

    private final class LastValue: @unchecked Sendable {
        private let lock = NSLock()
        private var value: Bool?
        func swap(_ new: Bool) -> Bool? {
            lock.lock(); defer { lock.unlock() }
            let old = value
            value = new
            return old
        }
    }
}
