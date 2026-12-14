import Foundation

/// Static device and app details stamped on every event.
struct EventContext: Codable, Equatable, Sendable {
    var platform: String
    var app_version: String
    var os_version: String
    var device_model: String
}

/// Wire format accepted by the ingestor's `POST /v1/batch`. `event_id` and `time_stamp` are set once, when
/// the event is recorded, and survive retries, offline storage and app restarts unchanged.
struct Event: Codable, Equatable, Sendable {
    var event_id: String
    var event_type: String
    var event_name: String
    var time_stamp: String
    var user_id: String
    var anon_id: String
    var session_id: String
    var context: EventContext
    var props: JSONObject
    /// Group type -> group key. Left out of the JSON when empty.
    var groups: [String: String]?

    enum CodingKeys: String, CodingKey {
        case event_id, event_type, event_name, time_stamp, user_id, anon_id, session_id, context, props, groups
    }

    func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(event_id, forKey: .event_id)
        try c.encode(event_type, forKey: .event_type)
        try c.encode(event_name, forKey: .event_name)
        try c.encode(time_stamp, forKey: .time_stamp)
        try c.encode(user_id, forKey: .user_id)
        try c.encode(anon_id, forKey: .anon_id)
        try c.encode(session_id, forKey: .session_id)
        try c.encode(context, forKey: .context)
        try c.encode(props, forKey: .props)
        if let groups, !groups.isEmpty { try c.encode(groups, forKey: .groups) }
    }
}

enum EventType {
    static let track = "track"
    static let screen = "screen"
    static let identify = "identify"
    static let group = "group"
}

/// RFC 3339 UTC with milliseconds, the same as JavaScript's `Date.toISOString()`: `2026-12-14T09:30:00.123Z`.
enum Timestamp {
    static func format(_ date: Date) -> String {
        let ms = Int64((date.timeIntervalSince1970 * 1000).rounded(.down))
        var secs = time_t(ms >= 0 ? ms / 1000 : (ms - 999) / 1000)
        let milli = Int(ms - Int64(secs) * 1000)
        var t = tm()
        gmtime_r(&secs, &t)
        return String(
            format: "%04d-%02d-%02dT%02d:%02d:%02d.%03dZ",
            Int(t.tm_year) + 1900, Int(t.tm_mon) + 1, Int(t.tm_mday), Int(t.tm_hour), Int(t.tm_min), Int(t.tm_sec), milli
        )
    }
}

enum IDs {
    /// Random (version 4) UUID, lowercase like the JavaScript SDKs.
    static func uuid() -> String { UUID().uuidString.lowercased() }
}

enum JSON {
    static let encoder: JSONEncoder = {
        let e = JSONEncoder()
        e.outputFormatting = [.withoutEscapingSlashes]
        return e
    }()

    static func encode<T: Encodable>(_ value: T) throws -> Data {
        // JSONEncoder is safe to share across threads, but each call here comes from the SDK's serial queue anyway.
        try encoder.encode(value)
    }

    static func decode<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        try JSONDecoder().decode(type, from: data)
    }
}
