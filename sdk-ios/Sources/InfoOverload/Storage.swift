import Foundation

/// Where the SDK keeps what must survive a restart. Called only from the SDK's serial queue.
protocol Storage: AnyObject {
    func read(_ name: String) -> Data?
    func write(_ name: String, _ data: Data)
    func remove(_ name: String)
}

enum StorageFile {
    /// Identity, session, groups and attribution (small; rewritten when one of them changes).
    static let state = "state.json"
    /// The unsent events (written only when offline, on retry, on background, and after the stored ones are sent).
    static let queue = "queue.json"
}

/// One file per key in `Application Support/infoOverload/`, written atomically. Disk errors are swallowed: the
/// in-memory state stays correct for this run, and the host app never sees an exception.
final class FileStorage: Storage {
    let directory: URL
    private let log: (String) -> Void
    private var createdDirectory = false

    init(directory: URL, log: @escaping (String) -> Void = { _ in }) {
        self.directory = directory
        self.log = log
    }

    static func defaultDirectory() -> URL {
        let fm = FileManager.default
        let base = (try? fm.url(for: .applicationSupportDirectory, in: .userDomainMask, appropriateFor: nil, create: true))
            ?? fm.temporaryDirectory
        #if os(macOS)
            // Unsandboxed Mac apps share ~/Library/Application Support, so keep a folder per app.
            let app = Bundle.main.bundleIdentifier ?? ProcessInfo.processInfo.processName
            return base.appendingPathComponent(app, isDirectory: true).appendingPathComponent("infoOverload", isDirectory: true)
        #else
            return base.appendingPathComponent("infoOverload", isDirectory: true)
        #endif
    }

    func read(_ name: String) -> Data? {
        try? Data(contentsOf: directory.appendingPathComponent(name))
    }

    func write(_ name: String, _ data: Data) {
        do {
            if !createdDirectory {
                try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
                var dir = directory
                var values = URLResourceValues()
                values.isExcludedFromBackup = true // analytics state shouldn't follow the user to a new device
                try? dir.setResourceValues(values)
                createdDirectory = true
            }
            var options: Data.WritingOptions = [.atomic]
            #if os(iOS)
                // Readable after the first unlock, so a send that finishes in the background can still update the file.
                options.insert(.completeFileProtectionUntilFirstUserAuthentication)
            #endif
            try data.write(to: directory.appendingPathComponent(name), options: options)
        } catch {
            log("could not write \(name): \(error.localizedDescription)")
        }
    }

    func remove(_ name: String) {
        try? FileManager.default.removeItem(at: directory.appendingPathComponent(name))
    }
}

/// For tests and for running without a disk.
final class MemoryStorage: Storage {
    private let lock = NSLock()
    private var data: [String: Data] = [:]
    private(set) var writes = 0

    func read(_ name: String) -> Data? {
        lock.lock(); defer { lock.unlock() }
        return data[name]
    }

    func write(_ name: String, _ value: Data) {
        lock.lock(); defer { lock.unlock() }
        writes += 1
        data[name] = value
    }

    func remove(_ name: String) {
        lock.lock(); defer { lock.unlock() }
        data[name] = nil
    }
}

struct StoredSession: Codable, Equatable {
    var id: String
    /// Milliseconds since 1970.
    var lastActivity: Int64
}

/// A session's traffic source (utm_* of the link that opened it), or the device's first one (initial_*).
struct Touch: Codable, Equatable {
    var session: String
    var props: JSONObject
}

struct PersistedState: Codable, Equatable {
    var anonId: String?
    var userId: String?
    var session: StoredSession?
    var groups: [String: String]?
    var touch: Touch?
    var firstTouch: Touch?
}
