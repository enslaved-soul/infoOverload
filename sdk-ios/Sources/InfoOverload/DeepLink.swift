import Foundation

/// A deep link reduced to what is safe to record. Mirrors sdk-react-native/src/deeplink.ts.
struct DeepLink: Equatable {
    /// The link without its query string, fragment or credentials, e.g. `myapp://product/42`.
    var link: String
    /// utm_* tags, plus any parameters the app chose to keep (`deepLinkParams`).
    var params: [String: String]

    static let utmKeys = ["utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content"]
    /// Kept as initial_* for the device's first session: enough to attribute an install without copying every tag.
    static let firstTouchKeys = ["utm_source", "utm_medium", "utm_campaign"]

    private static let credentials = try! NSRegularExpression(pattern: "^([a-z][a-z0-9+.-]*://)[^/?#]*@", options: [.caseInsensitive])

    /// Reads a deep link (custom scheme or universal link), or a bare query string such as an install referrer.
    /// Only utm_* and the `keep` parameters are read: links often carry sign-in or reset tokens that must not end
    /// up in analytics, so the rest of the query is dropped.
    static func parse(_ raw: String, keep: [String] = []) -> DeepLink? {
        let s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !s.isEmpty else { return nil }
        let noHash = s.firstIndex(of: "#").map { String(s[..<$0]) } ?? s
        let q = noHash.firstIndex(of: "?")
        var base = q.map { String(noHash[..<$0]) } ?? noHash
        base = credentials.stringByReplacingMatches(
            in: base, range: NSRange(base.startIndex..., in: base), withTemplate: "$1"
        )
        var params: [String: String] = [:]
        if let q {
            let query = noHash[noHash.index(after: q)...]
            for part in query.split(separator: "&", omittingEmptySubsequences: false) {
                guard let eq = part.firstIndex(of: "="), eq != part.startIndex else { continue }
                let key = decode(part[..<eq]).trimmingCharacters(in: .whitespacesAndNewlines)
                let value = decode(part[part.index(after: eq)...]).trimmingCharacters(in: .whitespacesAndNewlines)
                let wanted = utmKeys.contains(key) || keep.contains(key)
                if wanted, !value.isEmpty, params[key] == nil { params[key] = String(value.prefix(200)) }
            }
        }
        return DeepLink(link: String(base.prefix(500)), params: params)
    }

    /// The utm_* tags of a link: what makes it a traffic source.
    static func utm(of params: [String: String]) -> JSONObject {
        var out: JSONObject = [:]
        for k in utmKeys { if let v = params[k], !v.isEmpty { out[k] = .string(v) } }
        return out
    }

    /// The first-touch properties (initial_*) for a session's source.
    static func firstTouch(_ touch: JSONObject) -> JSONObject {
        var out: JSONObject = [:]
        for k in firstTouchKeys {
            if case let .string(v)? = touch[k], !v.isEmpty { out["initial_\(k)"] = .string(v) }
        }
        return out
    }

    private static func decode(_ s: Substring) -> String {
        let spaced = s.replacingOccurrences(of: "+", with: " ")
        return spaced.removingPercentEncoding ?? String(s) // malformed escapes: keep the raw text, as JS does
    }
}
