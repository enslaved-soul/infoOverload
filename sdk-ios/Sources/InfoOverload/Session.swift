import Foundation

/// Session ids, as in sdk-core's `SessionManager`: a new session starts when the last activity is older than the
/// timeout. Runs on the SDK queue; activity is kept in memory and saved at most every 15 s (or when the session changes).
final class SessionManager {
    static let activityWriteInterval: Int64 = 15_000

    private(set) var current: StoredSession?
    private let timeoutMs: Int64
    private var lastWrite: Int64 = 0

    init(stored: StoredSession?, timeout: TimeInterval) {
        current = stored
        timeoutMs = Int64(timeout * 1000)
    }

    /// Returns the current session id (starting a new one if the last activity is too old) and whether the
    /// session should be saved now.
    func touch(nowMs: Int64) -> (id: String, save: Bool) {
        if var s = current, nowMs - s.lastActivity <= timeoutMs {
            s.lastActivity = max(s.lastActivity, nowMs)
            current = s
            if nowMs - lastWrite >= Self.activityWriteInterval {
                lastWrite = nowMs
                return (s.id, true)
            }
            return (s.id, false)
        }
        let s = StoredSession(id: IDs.uuid(), lastActivity: nowMs)
        current = s
        lastWrite = nowMs
        return (s.id, true)
    }

    func reset() {
        current = nil
        lastWrite = 0
    }
}
