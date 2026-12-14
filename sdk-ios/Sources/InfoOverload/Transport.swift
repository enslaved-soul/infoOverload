import Foundation

/// What happened to a batch.
enum SendResult: Equatable, Sendable {
    /// 2xx: accepted (also 202 while the project is paused).
    case ok
    /// Rejected for good (400, 401, 403, 413, other 4xx): sending it again won't help.
    case drop(status: Int)
    /// Reachable but not accepted right now (429, 5xx): back off, honouring Retry-After (seconds) when given.
    case retry(retryAfter: TimeInterval?)
    /// No HTTP response at all (no network, DNS failure, timeout, server down): store events and wait for connectivity.
    case offline
}

protocol Transport: AnyObject, Sendable {
    /// Sends a JSON array of events. `completion` may be called on any thread.
    func send(_ body: Data, completion: @escaping @Sendable (SendResult) -> Void)
    /// Cheap reachability check used while offline: true once the ingestor answers at all.
    func probe(completion: @escaping @Sendable (Bool) -> Void)
}

/// `POST {endpoint}/v1/batch` with the write key in `X-Write-Key`, and `GET {endpoint}/healthz` as the probe.
final class URLSessionTransport: Transport, @unchecked Sendable {
    let batchURL: URL
    let healthURL: URL
    private let writeKey: String
    private let session: URLSession
    private let probeTimeout: TimeInterval

    init(endpoint: URL, writeKey: String, configuration: URLSessionConfiguration? = nil, probeTimeout: TimeInterval = 5) {
        let base = endpoint.absoluteString.replacingOccurrences(of: "/+$", with: "", options: .regularExpression)
        batchURL = URL(string: base + "/v1/batch") ?? endpoint.appendingPathComponent("v1/batch")
        healthURL = URL(string: base + "/healthz") ?? endpoint.appendingPathComponent("healthz")
        self.writeKey = writeKey
        self.probeTimeout = probeTimeout
        let config = configuration ?? URLSessionConfiguration.ephemeral
        if configuration == nil {
            config.timeoutIntervalForRequest = 30
            config.waitsForConnectivity = false // fail fast and let the offline probe take over
            config.urlCache = nil
            config.httpCookieStorage = nil
            config.httpShouldSetCookies = false
        }
        session = URLSession(configuration: config)
    }

    deinit {
        session.finishTasksAndInvalidate()
    }

    func send(_ body: Data, completion: @escaping @Sendable (SendResult) -> Void) {
        var req = URLRequest(url: batchURL)
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.setValue(writeKey, forHTTPHeaderField: "X-Write-Key")
        req.httpBody = body
        session.dataTask(with: req) { _, response, error in
            guard let http = response as? HTTPURLResponse else {
                _ = error
                completion(.offline)
                return
            }
            completion(Self.result(status: http.statusCode, retryAfter: http.value(forHTTPHeaderField: "Retry-After")))
        }.resume()
    }

    func probe(completion: @escaping @Sendable (Bool) -> Void) {
        var req = URLRequest(url: healthURL, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: probeTimeout)
        req.httpMethod = "GET"
        // Any HTTP response means the network and server are reachable; only silence counts as offline.
        session.dataTask(with: req) { _, response, _ in completion(response is HTTPURLResponse) }.resume()
    }

    static func result(status: Int, retryAfter: String?, now: Date = Date()) -> SendResult {
        switch status {
        case 200 ..< 300: return .ok
        case 429, 500 ..< 600: return .retry(retryAfter: parseRetryAfter(retryAfter, now: now))
        default: return .drop(status: status)
        }
    }

    /// Retry-After is either delay-seconds or an HTTP date. Capped at 10 minutes so a bad header can't stall the queue.
    static func parseRetryAfter(_ raw: String?, now: Date = Date()) -> TimeInterval? {
        guard let raw = raw?.trimmingCharacters(in: .whitespaces), !raw.isEmpty else { return nil }
        let maxDelay: TimeInterval = 600
        if let secs = Double(raw), secs.isFinite {
            return min(max(secs, 0), maxDelay)
        }
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.timeZone = TimeZone(identifier: "GMT")
        f.dateFormat = "EEE, dd MMM yyyy HH:mm:ss zzz"
        guard let date = f.date(from: raw) else { return nil }
        return min(max(date.timeIntervalSince(now), 0), maxDelay)
    }
}
