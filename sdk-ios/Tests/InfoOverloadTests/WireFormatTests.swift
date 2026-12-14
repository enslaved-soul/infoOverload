import Foundation
import XCTest
@testable import InfoOverload

/// Intercepts URLSession requests so the real HTTP transport can be tested without a server.
final class StubURLProtocol: URLProtocol {
    struct Captured {
        let request: URLRequest
        let body: Data
    }

    enum Reply {
        case http(status: Int, headers: [String: String])
        case failure(URLError.Code)
    }

    private static let lock = NSLock()
    nonisolated(unsafe) private static var _replies: [Reply] = []
    nonisolated(unsafe) private static var _captured: [Captured] = []
    nonisolated(unsafe) static var onRequest: ((Captured) -> Void)?

    static func reset(_ replies: [Reply] = []) {
        lock.lock(); defer { lock.unlock() }
        _replies = replies
        _captured = []
        onRequest = nil
    }

    static var captured: [Captured] { lock.lock(); defer { lock.unlock() }; return _captured }

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        var body = request.httpBody ?? Data()
        if body.isEmpty, let stream = request.httpBodyStream {
            stream.open()
            var buf = [UInt8](repeating: 0, count: 64 * 1024)
            while stream.hasBytesAvailable {
                let n = stream.read(&buf, maxLength: buf.count)
                if n <= 0 { break }
                body.append(buf, count: n)
            }
            stream.close()
        }
        let cap = Captured(request: request, body: body)
        Self.lock.lock()
        Self._captured.append(cap)
        let reply = Self._replies.isEmpty ? .http(status: 202, headers: [:]) : Self._replies.removeFirst()
        let hook = Self.onRequest
        Self.lock.unlock()

        switch reply {
        case let .http(status, headers):
            let res = HTTPURLResponse(url: request.url!, statusCode: status, httpVersion: "HTTP/1.1", headerFields: headers)!
            client?.urlProtocol(self, didReceive: res, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: Data())
            client?.urlProtocolDidFinishLoading(self)
        case let .failure(code):
            client?.urlProtocol(self, didFailWithError: URLError(code))
        }
        hook?(cap)
    }

    override func stopLoading() {}

    static func session() -> URLSessionConfiguration {
        let c = URLSessionConfiguration.ephemeral
        c.protocolClasses = [StubURLProtocol.self]
        return c
    }
}

final class WireFormatTests: XCTestCase {
    override func setUp() { StubURLProtocol.reset() }

    func testBatchRequestAndExactEventShape() throws {
        let transport = URLSessionTransport(
            endpoint: URL(string: "https://ingest.example.com/")!, writeKey: "wk_secret", configuration: StubURLProtocol.session()
        )
        let clock = ManualClock(Date(timeIntervalSince1970: 1_800_000_000.125))
        let queue = DispatchQueue(label: "wire")
        var deps = InfoOverloadClient.Dependencies()
        deps.storage = MemoryStorage()
        deps.transport = transport
        deps.clock = clock
        deps.queue = queue
        deps.scheduler = ManualScheduler(clock: clock, queue: queue)
        deps.lifecycle = .some(nil)
        deps.connectivity = .some(nil)
        deps.context = testContext
        let client = try XCTUnwrap(InfoOverloadClient(
            writeKey: "wk_secret", endpoint: "https://ingest.example.com/",
            options: InfoOverloadOptions(batchSize: 3, trackLifecycle: false), dependencies: deps
        ))

        let sent = expectation(description: "batch sent")
        StubURLProtocol.onRequest = { _ in sent.fulfill() }

        client.group("company", key: "acme", traits: ["plan": "pro", "seats": 12])
        client.track("checkout_started", props: [
            "items": 3, "price": 9.99, "gift": true, "coupon": NSNull(), "tags": ["a", "b"],
            "nested": ["k": 1], "bad": NSObject(), "nan": Double.nan,
        ])
        client.screen("Cart")
        wait(for: [sent], timeout: 5)

        let req = try XCTUnwrap(StubURLProtocol.captured.first)
        XCTAssertEqual(req.request.url?.absoluteString, "https://ingest.example.com/v1/batch")
        XCTAssertEqual(req.request.httpMethod, "POST")
        XCTAssertEqual(req.request.value(forHTTPHeaderField: "Content-Type"), "application/json")
        XCTAssertEqual(req.request.value(forHTTPHeaderField: "X-Write-Key"), "wk_secret")

        let arr = try XCTUnwrap(JSONSerialization.jsonObject(with: req.body) as? [[String: Any]])
        XCTAssertEqual(arr.count, 3)
        let expectedKeys: Set = ["event_id", "event_type", "event_name", "time_stamp", "user_id", "anon_id", "session_id", "context", "props", "groups"]
        for e in arr { XCTAssertEqual(Set(e.keys), expectedKeys) }

        let (g, t, s) = (arr[0], arr[1], arr[2])
        XCTAssertEqual(g["event_type"] as? String, "group")
        XCTAssertEqual(g["event_name"] as? String, "$group")
        XCTAssertEqual(g["props"] as? NSDictionary, ["plan": "pro", "seats": 12])
        XCTAssertEqual(g["groups"] as? [String: String], ["company": "acme"])

        XCTAssertEqual(t["event_type"] as? String, "track")
        XCTAssertEqual(t["event_name"] as? String, "checkout_started")
        XCTAssertEqual(t["time_stamp"] as? String, "2027-01-15T08:00:00.125Z")
        XCTAssertEqual(t["user_id"] as? String, "")
        XCTAssertEqual(t["groups"] as? [String: String], ["company": "acme"])
        XCTAssertEqual(t["context"] as? [String: String], [
            "platform": "ios", "app_version": "1.2.3", "os_version": "iOS 18.2", "device_model": "iPhone15,2",
        ])
        let props = try XCTUnwrap(t["props"] as? [String: Any])
        XCTAssertEqual(Set(props.keys), ["items", "price", "gift", "coupon", "tags", "nested"]) // bad + nan dropped
        XCTAssertEqual(props["items"] as? Int, 3)
        XCTAssertEqual(props["price"] as? Double, 9.99)
        XCTAssertTrue((props["gift"] as? NSNumber).map { CFGetTypeID($0) == CFBooleanGetTypeID() } ?? false, "true stays a JSON boolean")
        XCTAssertTrue(props["coupon"] is NSNull)
        XCTAssertEqual(props["tags"] as? [String], ["a", "b"])

        XCTAssertEqual(s["event_type"] as? String, "screen")
        XCTAssertEqual(s["event_name"] as? String, "screen_view")
        XCTAssertEqual(s["props"] as? [String: String], ["screen_name": "Cart"])

        let uuidV4 = try NSRegularExpression(pattern: "^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")
        let ts = try NSRegularExpression(pattern: "^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}\\.\\d{3}Z$")
        for e in arr {
            for key in ["event_id", "anon_id", "session_id"] {
                let v = e[key] as? String ?? ""
                XCTAssertNotNil(uuidV4.firstMatch(in: v, range: NSRange(v.startIndex..., in: v)), "\(key) \(v)")
            }
            let stamp = e["time_stamp"] as? String ?? ""
            XCTAssertNotNil(ts.firstMatch(in: stamp, range: NSRange(stamp.startIndex..., in: stamp)))
        }
        XCTAssertEqual(Set(arr.map { $0["anon_id"] as! String }).count, 1)
        XCTAssertEqual(Set(arr.map { $0["session_id"] as! String }).count, 1)
    }

    func testGroupsLeftOutWhenEmpty() throws {
        let h = Harness()
        h.client.track("a")
        h.flush()
        let raw = try XCTUnwrap(h.transport.rawBatches.first?.first)
        XCTAssertNil(raw["groups"])
    }

    func testStatusMapping() {
        XCTAssertEqual(URLSessionTransport.result(status: 200, retryAfter: nil), .ok)
        XCTAssertEqual(URLSessionTransport.result(status: 202, retryAfter: nil), .ok)
        for s in [400, 401, 403, 413] { XCTAssertEqual(URLSessionTransport.result(status: s, retryAfter: nil), .drop(status: s)) }
        XCTAssertEqual(URLSessionTransport.result(status: 429, retryAfter: "7"), .retry(retryAfter: 7))
        XCTAssertEqual(URLSessionTransport.result(status: 500, retryAfter: nil), .retry(retryAfter: nil))
        XCTAssertEqual(URLSessionTransport.result(status: 503, retryAfter: "99999"), .retry(retryAfter: 600))
        let now = Date(timeIntervalSince1970: 1_800_000_000)
        XCTAssertEqual(URLSessionTransport.parseRetryAfter("Fri, 15 Jan 2027 08:00:30 GMT", now: now), 30)
        XCTAssertNil(URLSessionTransport.parseRetryAfter("soon"))
    }

    func testTransportOverHTTP() {
        StubURLProtocol.reset([
            .http(status: 202, headers: [:]),
            .http(status: 401, headers: [:]),
            .http(status: 429, headers: ["Retry-After": "12"]),
            .http(status: 503, headers: [:]),
            .failure(.notConnectedToInternet),
            .http(status: 500, headers: [:]), // probe: any response means reachable
            .failure(.timedOut), // probe: silence means offline
        ])
        let t = URLSessionTransport(endpoint: URL(string: "https://ingest.example.com")!, writeKey: "k", configuration: StubURLProtocol.session())
        var results: [SendResult] = []
        for _ in 0 ..< 5 {
            let e = expectation(description: "send")
            t.send(Data("[]".utf8)) { r in results.append(r); e.fulfill() }
            wait(for: [e], timeout: 5)
        }
        XCTAssertEqual(results, [.ok, .drop(status: 401), .retry(retryAfter: 12), .retry(retryAfter: nil), .offline])

        var probes: [Bool] = []
        for _ in 0 ..< 2 {
            let e = expectation(description: "probe")
            t.probe { ok in probes.append(ok); e.fulfill() }
            wait(for: [e], timeout: 5)
        }
        XCTAssertEqual(probes, [true, false])
        XCTAssertEqual(StubURLProtocol.captured.last?.request.url?.absoluteString, "https://ingest.example.com/healthz")
        XCTAssertEqual(StubURLProtocol.captured.last?.request.httpMethod, "GET")
    }

    func testTimestampFormat() {
        XCTAssertEqual(Timestamp.format(Date(timeIntervalSince1970: 0)), "1970-01-01T00:00:00.000Z")
        XCTAssertEqual(Timestamp.format(Date(timeIntervalSince1970: 1_700_000_000.9999)), "2023-11-14T22:13:20.999Z")
    }

    func testPropertyConversion() {
        let (v, dropped) = JSONValue.object(from: [
            "s": "x", "i": 1, "u": UInt64.max, "f": Float(1.5), "b": false, "ns": NSNumber(value: 2), "nsb": NSNumber(value: true),
            "date": Date(timeIntervalSince1970: 0), "url": URL(string: "https://a.b/c")!, "opt": String?.none as Any,
            "arr": [1, "two", NSObject()], "inf": Double.infinity,
        ])
        XCTAssertEqual(v["s"], .string("x"))
        XCTAssertEqual(v["i"], .int(1))
        XCTAssertEqual(v["u"], .double(Double(UInt64.max)))
        XCTAssertEqual(v["f"], .double(1.5))
        XCTAssertEqual(v["b"], .bool(false))
        XCTAssertEqual(v["ns"], .int(2))
        XCTAssertEqual(v["nsb"], .bool(true))
        XCTAssertEqual(v["date"], .string("1970-01-01T00:00:00.000Z"))
        XCTAssertEqual(v["url"], .string("https://a.b/c"))
        XCTAssertEqual(v["opt"], .null)
        XCTAssertEqual(v["arr"], .array([.int(1), .string("two")]))
        XCTAssertNil(v["inf"])
        XCTAssertEqual(Set(dropped), ["arr[2]", "inf"])
    }
}
