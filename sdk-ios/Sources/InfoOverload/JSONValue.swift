import Foundation

/// A JSON value. Event properties are converted to this on the caller's thread, so nothing mutable or
/// non-encodable ever reaches the SDK's queue.
enum JSONValue: Equatable, Sendable {
    case null
    case bool(Bool)
    case int(Int64)
    case double(Double)
    case string(String)
    case array([JSONValue])
    case object([String: JSONValue])

    /// Converts a property dictionary. Values that can't be represented in JSON are left out; their key paths
    /// are returned in `dropped` so the caller can log them.
    static func object(from dict: [String: Any]) -> (value: [String: JSONValue], dropped: [String]) {
        var dropped: [String] = []
        var out: [String: JSONValue] = [:]
        out.reserveCapacity(dict.count)
        for (k, v) in dict {
            if let j = convert(v, path: k, dropped: &dropped) { out[k] = j }
        }
        return (out, dropped)
    }

    private static func convert(_ value: Any, path: String, dropped: inout [String], depth: Int = 0) -> JSONValue? {
        if depth > 32 {
            dropped.append(path)
            return nil
        }
        // Unwrap Optional<T> hidden inside Any: nil becomes JSON null.
        let mirror = Mirror(reflecting: value)
        if mirror.displayStyle == .optional {
            guard let child = mirror.children.first else { return .null }
            return convert(child.value, path: path, dropped: &dropped, depth: depth)
        }

        // Objective-C numbers (from NSDictionary, JSONSerialization...): CF knows whether each is a bool, int or float.
        if type(of: value) is NSNumber.Type, let n = value as? NSNumber {
            return number(n, path: path, dropped: &dropped)
        }

        switch value {
        case let v as String: return .string(v)
        case let v as Substring: return .string(String(v))
        case let v as Character: return .string(String(v))
        case let v as Bool: return .bool(v)
        case let v as Int: return .int(Int64(v))
        case let v as Int8: return .int(Int64(v))
        case let v as Int16: return .int(Int64(v))
        case let v as Int32: return .int(Int64(v))
        case let v as Int64: return .int(v)
        case let v as UInt8: return .int(Int64(v))
        case let v as UInt16: return .int(Int64(v))
        case let v as UInt32: return .int(Int64(v))
        case let v as UInt:
            if let i = Int64(exactly: v) { return .int(i) }
            return .double(Double(v))
        case let v as UInt64:
            if let i = Int64(exactly: v) { return .int(i) }
            return .double(Double(v))
        case let v as Double: return finite(v, path: path, dropped: &dropped)
        case let v as Float: return finite(Double(v), path: path, dropped: &dropped)
        case let v as Decimal: return finite(NSDecimalNumber(decimal: v).doubleValue, path: path, dropped: &dropped)
        case is NSNull: return .null
        case let v as Date: return .string(Timestamp.format(v))
        case let v as URL: return .string(v.absoluteString)
        case let v as UUID: return .string(v.uuidString.lowercased())
        case let v as JSONValue: return v
        case let v as [String: Any]:
            var out: [String: JSONValue] = [:]
            for (k, item) in v {
                if let j = convert(item, path: "\(path).\(k)", dropped: &dropped, depth: depth + 1) { out[k] = j }
            }
            return .object(out)
        case let v as [Any]:
            var out: [JSONValue] = []
            out.reserveCapacity(v.count)
            for (i, item) in v.enumerated() {
                if let j = convert(item, path: "\(path)[\(i)]", dropped: &dropped, depth: depth + 1) { out.append(j) }
            }
            return .array(out)
        default:
            dropped.append(path)
            return nil
        }
    }

    private static func number(_ n: NSNumber, path: String, dropped: inout [String]) -> JSONValue? {
        if CFGetTypeID(n) == CFBooleanGetTypeID() { return .bool(n.boolValue) }
        if CFNumberIsFloatType(n) { return finite(n.doubleValue, path: path, dropped: &dropped) }
        return .int(n.int64Value)
    }

    private static func finite(_ d: Double, path: String, dropped: inout [String]) -> JSONValue? {
        guard d.isFinite else {
            dropped.append(path)
            return nil
        }
        return .double(d)
    }
}

extension JSONValue: Codable {
    init(from decoder: Decoder) throws {
        let c = try decoder.singleValueContainer()
        if c.decodeNil() {
            self = .null
        } else if let b = try? c.decode(Bool.self) {
            self = .bool(b)
        } else if let i = try? c.decode(Int64.self) {
            self = .int(i)
        } else if let d = try? c.decode(Double.self) {
            self = .double(d)
        } else if let s = try? c.decode(String.self) {
            self = .string(s)
        } else if let a = try? c.decode([JSONValue].self) {
            self = .array(a)
        } else {
            self = .object(try c.decode([String: JSONValue].self))
        }
    }

    func encode(to encoder: Encoder) throws {
        var c = encoder.singleValueContainer()
        switch self {
        case .null: try c.encodeNil()
        case let .bool(b): try c.encode(b)
        case let .int(i): try c.encode(i)
        case let .double(d): try c.encode(d)
        case let .string(s): try c.encode(s)
        case let .array(a): try c.encode(a)
        case let .object(o): try c.encode(o)
        }
    }
}

typealias JSONObject = [String: JSONValue]
