import Foundation
import XCTest
@testable import InfoOverload

final class QueueTests: XCTestCase {
    func testSendsWhenBatchSizeIsReached() {
        let h = Harness()
        for i in 0 ..< 19 { h.client.track("e\(i)") }
        h.client.drain()
        XCTAssertEqual(h.transport.bodies.count, 0)
        h.client.track("e19")
        h.client.drain()
        XCTAssertEqual(h.transport.batches.map(\.count), [20])
        XCTAssertEqual(names(h.transport.sent), (0 ..< 20).map { "e\($0)" })
        XCTAssertTrue(h.client.pendingEvents.isEmpty)
    }

    func testFlushIntervalSendsAPartialBatch() {
        let h = Harness()
        h.client.track("a")
        h.advance(4.9)
        XCTAssertEqual(h.transport.bodies.count, 0)
        h.advance(0.2)
        XCTAssertEqual(names(h.transport.sent), ["a"])
        h.advance(60)
        XCTAssertEqual(h.transport.bodies.count, 1, "no timer runs while the queue is empty")
    }

    func testRetryKeepsEventIdsAndTimestampsAndBacksOff() {
        let t = FakeTransport()
        t.results = [.retry(retryAfter: nil), .retry(retryAfter: nil), .retry(retryAfter: nil)]
        let h = Harness(options: InfoOverloadOptions(batchSize: 2, trackLifecycle: false), transport: t)
        h.client.track("a")
        h.client.track("b")
        h.client.drain()
        XCTAssertEqual(t.bodies.count, 1)
        XCTAssertEqual(h.client.pendingEvents.count, 2)
        XCTAssertEqual(h.storedQueue().count, 2, "a failing server makes the queue persist")

        // flushInterval 5 s: backoff 10 s, 20 s, 40 s (x0.75 jitter with the fake random source)
        XCTAssertEqual(h.scheduler.pendingDelays, [7.5])
        h.advance(7.4)
        XCTAssertEqual(t.bodies.count, 1)
        h.advance(0.1)
        XCTAssertEqual(t.bodies.count, 2)
        XCTAssertEqual(h.scheduler.pendingDelays, [15])
        h.advance(15)
        XCTAssertEqual(t.bodies.count, 3)
        XCTAssertEqual(h.scheduler.pendingDelays, [30])
        h.advance(30)
        XCTAssertEqual(t.bodies.count, 4)

        // Every attempt carried the very same events: same ids, same original timestamps.
        let first = t.batches[0]
        for batch in t.batches { XCTAssertEqual(batch, first) }
        XCTAssertTrue(h.client.pendingEvents.isEmpty)
        XCTAssertTrue(h.storedQueue().isEmpty, "stored copy is removed once sent")
    }

    func testRetryAfterIsHonoured() {
        let t = FakeTransport()
        t.results = [.retry(retryAfter: 30)]
        let h = Harness(transport: t)
        h.client.track("a")
        h.flush()
        XCTAssertEqual(t.bodies.count, 1)
        h.advance(29.9)
        XCTAssertEqual(t.bodies.count, 1)
        h.advance(0.2)
        XCTAssertEqual(t.bodies.count, 2)
        XCTAssertTrue(h.client.pendingEvents.isEmpty)
    }

    func testRejectedBatchIsDroppedForGood() {
        for status in [400, 401, 403, 413] {
            let t = FakeTransport()
            t.results = [.drop(status: status)]
            let h = Harness(transport: t)
            h.client.track("a")
            h.flush()
            XCTAssertTrue(h.client.pendingEvents.isEmpty)
            h.advance(120)
            XCTAssertEqual(t.bodies.count, 1, "HTTP \(status) is not retried")
            XCTAssertTrue(h.logs.contains("HTTP \(status)"))
            h.client.track("b")
            h.flush()
            XCTAssertEqual(names(t.batches.last ?? []), ["b"], "later events still go out")
        }
    }

    func testOfflineStoresProbesAndResendsWithOriginalTimestamps() {
        let t = FakeTransport()
        t.results = [.offline]
        let h = Harness(options: InfoOverloadOptions(batchSize: 2, trackLifecycle: false), transport: t)
        h.client.track("a")
        h.advance(1)
        h.client.track("b") // reaches the batch size; the send finds no network
        h.client.drain()
        XCTAssertTrue(h.client.isOffline)
        let original = t.batches[0]
        XCTAssertEqual(h.storedQueue(), original, "stored at once when going offline")

        h.client.track("c")
        h.client.track("d")
        h.client.track("e")
        h.advance(1)
        XCTAssertEqual(names(h.storedQueue()), ["a", "b", "c", "d", "e"], "offline events are stored (coalesced)")
        XCTAssertEqual(t.bodies.count, 1, "nothing is sent while offline")

        // Probe schedule: 10 s after going offline, then x1.5 up to 60 s.
        h.advance(9) // offline since t=1 s, 1 s already elapsed: first probe at +10 s
        XCTAssertEqual(t.probes, 1)
        XCTAssertEqual(h.scheduler.pendingDelays, [15])
        h.advance(15)
        XCTAssertEqual(t.probes, 2)
        XCTAssertEqual(h.scheduler.pendingDelays, [22.5])
        h.advance(22.5)
        h.advance(33.75)
        h.advance(50.625)
        XCTAssertEqual(t.probes, 5)
        XCTAssertEqual(h.scheduler.pendingDelays, [60], "capped at a minute")
        XCTAssertEqual(t.bodies.count, 1)

        t.probeDefault = true
        h.advance(60)
        XCTAssertFalse(h.client.isOffline)
        XCTAssertEqual(t.bodies.count, 2)
        let resent = t.batches[1]
        XCTAssertEqual(Array(resent.prefix(2)), original, "same ids and the original time stamps")
        XCTAssertEqual(names(resent), ["a", "b", "c", "d", "e"])
        XCTAssertTrue(h.storedQueue().isEmpty)
    }

    func testStoredQueueIsSentAfterRestart() {
        let storage = MemoryStorage()
        let t1 = FakeTransport()
        t1.results = [.offline]
        let h1 = Harness(storage: storage, transport: t1)
        h1.client.track("a", props: ["n": 1])
        h1.client.track("b")
        h1.flush()
        XCTAssertTrue(h1.client.isOffline)
        let stored = h1.storedQueue()
        XCTAssertEqual(names(stored), ["a", "b"])

        // The app is killed and relaunched later; the stored events go out with their original ids and timestamps.
        let later = ManualClock(Date(timeIntervalSince1970: 1_800_090_000))
        let t2 = FakeTransport()
        let h2 = Harness(storage: storage, transport: t2, clock: later)
        h2.client.drain()
        XCTAssertEqual(t2.sent, stored)
        XCTAssertTrue(h2.storedQueue().isEmpty)
    }

    func testFileStoragePersistsQueue() throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("io-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: dir) }
        let t = FakeTransport()
        t.results = [.offline]
        let h1 = Harness(storage: FileStorage(directory: dir), transport: t)
        h1.client.track("persisted")
        h1.flush()
        XCTAssertTrue(FileManager.default.fileExists(atPath: dir.appendingPathComponent("queue.json").path))

        let t2 = FakeTransport()
        let h2 = Harness(storage: FileStorage(directory: dir), transport: t2)
        h2.client.drain()
        XCTAssertEqual(names(t2.sent), ["persisted"])
        XCTAssertFalse(FileManager.default.fileExists(atPath: dir.appendingPathComponent("queue.json").path))
    }

    func testConnectivityChangesSkipTheProbeWait() {
        let h = Harness()
        h.connectivity.set(false)
        h.client.track("a")
        h.client.drain()
        XCTAssertTrue(h.client.isOffline)
        h.advance(5)
        XCTAssertEqual(h.transport.bodies.count, 0)
        h.connectivity.set(true)
        h.client.drain()
        XCTAssertFalse(h.client.isOffline)
        XCTAssertEqual(names(h.transport.sent), ["a"])
        XCTAssertEqual(h.transport.probes, 0)
    }

    func testFlushWhileOfflineProbesNow() {
        let h = Harness()
        h.connectivity.set(false)
        h.client.track("a")
        h.transport.probeDefault = true
        h.flush()
        h.client.drain()
        XCTAssertEqual(h.transport.probes, 1)
        XCTAssertFalse(h.client.isOffline)
        XCTAssertEqual(names(h.transport.sent), ["a"])
    }

    func testQueueCapDropsOldest() {
        let h = Harness(options: InfoOverloadOptions(maxQueueSize: 5, trackLifecycle: false))
        h.connectivity.set(false)
        for i in 0 ..< 8 { h.client.track("e\(i)") }
        h.advance(1)
        XCTAssertEqual(names(h.client.pendingEvents), ["e3", "e4", "e5", "e6", "e7"])
        XCTAssertEqual(names(h.storedQueue()), ["e3", "e4", "e5", "e6", "e7"])
    }

    func testLargeBacklogIsSentIn500EventRequests() {
        let h = Harness(options: InfoOverloadOptions(maxQueueSize: 2000, trackLifecycle: false))
        h.connectivity.set(false)
        for i in 0 ..< 1100 { h.client.track("e\(i)") }
        h.connectivity.set(true)
        h.client.drain()
        h.flush()
        XCTAssertEqual(h.transport.batches.map(\.count), [500, 500, 100])
        XCTAssertEqual(names(h.transport.sent), (0 ..< 1100).map { "e\($0)" })
    }

    func testTrackReturnsImmediately() {
        let h = Harness(options: InfoOverloadOptions(batchSize: 500, maxQueueSize: 20000, trackLifecycle: false))
        let start = Date()
        for i in 0 ..< 10000 { h.client.track("e", props: ["i": i, "s": "x"]) }
        let perCall = Date().timeIntervalSince(start) / 10000
        XCTAssertLessThan(perCall, 0.0005, "track should cost microseconds, took \(perCall * 1e6) µs")
    }

    func testInvalidSetupReturnsNil() {
        XCTAssertNil(InfoOverloadClient(writeKey: "", endpoint: "https://x.example.com"))
        XCTAssertNil(InfoOverloadClient(writeKey: "k", endpoint: "not a url"))
        XCTAssertNil(InfoOverloadClient(writeKey: "k", endpoint: "ftp://x.example.com"))
    }
}
