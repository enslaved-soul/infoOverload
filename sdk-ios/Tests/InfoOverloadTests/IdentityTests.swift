import Foundation
import XCTest
@testable import InfoOverload

final class IdentityTests: XCTestCase {
    func testSessionRollsOverAfterInactivity() {
        let h = Harness()
        h.client.track("a")
        h.advance(29 * 60)
        h.client.track("b") // within 30 min of "a"
        h.advance(30 * 60 + 1)
        h.client.track("c") // more than 30 min after "b"
        h.flush()
        let s = h.transport.sent
        XCTAssertEqual(names(s), ["a", "b", "c"])
        XCTAssertEqual(s[0].session_id, s[1].session_id)
        XCTAssertNotEqual(s[1].session_id, s[2].session_id)
    }

    func testSessionSurvivesRestartWithinTimeout() {
        let storage = MemoryStorage()
        let clock = ManualClock()
        let h1 = Harness(storage: storage, clock: clock)
        h1.client.track("a")
        h1.flush()
        clock.set(clock.now().addingTimeInterval(60))
        let h2 = Harness(storage: storage, clock: clock)
        h2.client.track("b")
        h2.flush()
        XCTAssertEqual(h1.transport.sent[0].session_id, h2.transport.sent[0].session_id)
        XCTAssertEqual(h1.client.anonymousId, h2.client.anonymousId)
    }

    func testIdentifyAndReset() {
        let storage = MemoryStorage()
        let h = Harness(storage: storage)
        let anon = h.client.anonymousId
        XCTAssertFalse(anon.isEmpty)
        XCTAssertEqual(h.client.userId, "")

        h.client.track("before")
        h.client.identify("user-42", traits: ["plan": "pro"])
        h.client.setUserProperties(["plan": "team", "old": NSNull()])
        h.client.setUserProperties([:]) // ignored
        h.client.identify("") // ignored
        h.client.track("after")
        h.flush()
        let s = h.transport.sent
        XCTAssertEqual(names(s), ["before", "identify", "identify", "after"])
        XCTAssertEqual(s.map(\.user_id), ["", "user-42", "user-42", "user-42"])
        XCTAssertEqual(s.map(\.event_type), ["track", "identify", "identify", "track"])
        XCTAssertEqual(s[1].props, ["plan": .string("pro")])
        XCTAssertEqual(s[2].props, ["plan": .string("team"), "old": .null])
        XCTAssertEqual(Set(s.map(\.anon_id)), [anon])
        XCTAssertEqual(h.client.userId, "user-42")
        XCTAssertTrue(h.logs.contains("setUserProperties called without properties"))

        // Persisted across launches.
        XCTAssertEqual(Harness(storage: storage).client.userId, "user-42")

        h.client.group("company", key: "acme")
        h.client.reset()
        h.client.track("logged_out")
        h.flush()
        let out = h.transport.sent.last!
        XCTAssertEqual(out.user_id, "")
        XCTAssertNotEqual(out.anon_id, anon)
        XCTAssertNotEqual(out.session_id, s[3].session_id)
        XCTAssertNil(out.groups)
        XCTAssertEqual(h.client.userId, "")
        XCTAssertEqual(h.client.anonymousId, out.anon_id)

        let relaunched = Harness(storage: storage)
        XCTAssertEqual(relaunched.client.anonymousId, out.anon_id)
        XCTAssertEqual(relaunched.client.userId, "")
        XCTAssertEqual(relaunched.client.groups, [:])
    }

    func testGroups() {
        let storage = MemoryStorage()
        let h = Harness(storage: storage)
        h.client.group("company", key: "acme", traits: ["plan": "enterprise"])
        h.client.group("team", key: "t-1")
        h.client.track("a")
        h.client.removeGroup("company")
        h.client.removeGroup("nonexistent")
        h.client.track("b")
        h.client.identify("u")
        h.flush()
        let s = h.transport.sent
        XCTAssertEqual(names(s), ["$group", "$group", "a", "b", "identify"])
        XCTAssertEqual(s[0].event_type, "group")
        XCTAssertEqual(s[0].props, ["plan": .string("enterprise")])
        XCTAssertEqual(s[0].groups, ["company": "acme"])
        XCTAssertEqual(s[1].groups, ["team": "t-1"], "a group event carries only its own group")
        XCTAssertEqual(s[2].groups, ["company": "acme", "team": "t-1"])
        XCTAssertEqual(s[3].groups, ["team": "t-1"])
        XCTAssertEqual(s[4].groups, ["team": "t-1"])
        XCTAssertEqual(Harness(storage: storage).client.groups, ["team": "t-1"], "persisted")
    }

    func testGroupValidationAndLimit() {
        let h = Harness()
        for bad in ["Company", "1abc", "a-b", "", "_x", String(repeating: "a", count: 33)] {
            h.client.group(bad, key: "k")
        }
        h.client.group("company", key: "")
        h.client.group("company", key: String(repeating: "k", count: 201))
        h.client.drain()
        XCTAssertEqual(h.client.groups, [:])
        XCTAssertTrue(h.logs.contains("must match"))
        XCTAssertTrue(h.logs.contains("1-200 bytes"))

        h.client.group(String(repeating: "a", count: 32), key: String(repeating: "k", count: 200))
        for t in ["b", "c", "d", "e"] { h.client.group(t, key: "1") }
        h.client.group("f", key: "1") // sixth type
        h.client.group("b", key: "2") // changing an existing type is fine
        h.client.drain()
        XCTAssertEqual(h.client.groups.count, 5)
        XCTAssertNil(h.client.groups["f"])
        XCTAssertEqual(h.client.groups["b"], "2")
        XCTAssertTrue(h.logs.contains("at most 5 group types"))
        h.flush()
        XCTAssertEqual(h.transport.sent.count, 6, "the ignored sixth type records no event")
    }

    func testLifecycleEvents() {
        let h = Harness(options: InfoOverloadOptions(batchSize: 100))
        h.lifecycle.send(.foreground) // the launch's first activation: no second app_opened
        h.client.track("x")
        let done = expectation(description: "background task ended")
        h.lifecycle.send(.background(done: { done.fulfill() }))
        wait(for: [done], timeout: 5)
        XCTAssertEqual(names(h.transport.sent), ["app_opened", "x", "app_backgrounded"], "backgrounding flushes")
        XCTAssertEqual(h.transport.sent[0].props, ["from_background": .bool(false)])

        h.lifecycle.send(.foreground)
        h.lifecycle.send(.foreground)
        h.flush()
        XCTAssertEqual(names(h.transport.sent), ["app_opened", "x", "app_backgrounded", "app_opened"])
        XCTAssertEqual(h.transport.sent[3].props, ["from_background": .bool(true)])
    }

    func testBackgroundPersistsQueueEvenIfSendFails() {
        let t = FakeTransport()
        t.results = [.offline]
        let h = Harness(transport: t)
        h.client.track("x")
        let done = expectation(description: "done")
        h.lifecycle.send(.background(done: { done.fulfill() }))
        wait(for: [done], timeout: 5)
        XCTAssertEqual(names(h.storedQueue()), ["x"])
        h.lifecycle.send(.terminate)
        XCTAssertEqual(names(h.storedQueue()), ["x"])
    }
}
