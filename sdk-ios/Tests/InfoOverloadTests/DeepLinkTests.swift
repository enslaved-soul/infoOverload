import Foundation
import XCTest
@testable import InfoOverload

/// Mirrors sdk-react-native/test/deeplink.test.ts.
final class DeepLinkTests: XCTestCase {
    func testKeepsUtmTagsAndChosenParametersAndDropsTheRest() {
        XCTAssertEqual(
            DeepLink.parse("myapp://product/42?utm_source=newsletter&utm_campaign=spring%20sale&token=secret&ref=abc#frag", keep: ["ref"]),
            DeepLink(link: "myapp://product/42", params: ["utm_source": "newsletter", "utm_campaign": "spring sale", "ref": "abc"])
        )
    }

    func testUniversalLinksCredentialsPlusSignsBadEncodingAndEmptyValues() {
        XCTAssertEqual(
            DeepLink.parse("https://user:pw@example.com/p?utm_source=a+b&utm_medium=&utm_term=%E0%A4%A&x"),
            DeepLink(link: "https://example.com/p", params: ["utm_source": "a b", "utm_term": "%E0%A4%A"])
        )
        XCTAssertEqual(DeepLink.parse("myapp://home"), DeepLink(link: "myapp://home", params: [:]))
        XCTAssertEqual(DeepLink.parse("?utm_source=google-play&utm_medium=organic")?.params, ["utm_source": "google-play", "utm_medium": "organic"])
        XCTAssertNil(DeepLink.parse(""))
        XCTAssertNil(DeepLink.parse("   "))
        XCTAssertEqual(DeepLink.parse("myapp://x?utm_source=a&utm_source=b")?.params, ["utm_source": "a"], "first value wins")
        XCTAssertEqual(DeepLink.parse("myapp://x?utm_source=" + String(repeating: "s", count: 300))?.params["utm_source"]?.count, 200)
    }

    func testLaunchLinkIsRecordedAndCreditsTheSession() {
        let h = Harness()
        h.lifecycle.send(.launchURL(URL(string: "myapp://offer/9?utm_source=email&utm_campaign=winback&code=XYZ")!))
        h.client.track("purchase")
        h.flush()
        let src: JSONObject = [
            "utm_source": .string("email"), "utm_campaign": .string("winback"),
            "initial_utm_source": .string("email"), "initial_utm_campaign": .string("winback"),
        ]
        XCTAssertEqual(names(h.transport.sent), ["deep_link_opened", "purchase"])
        XCTAssertEqual(h.transport.sent[0].props, src.merging(["deep_link": .string("myapp://offer/9"), "cold_start": .bool(true)]) { $1 })
        XCTAssertEqual(h.transport.sent[1].props, src)
        XCTAssertFalse(String(decoding: h.transport.bodies[0], as: UTF8.self).contains("XYZ"))
    }

    func testLinksWhileRunningAndALaterSessionKeepsOnlyTheFirstSource() {
        let h = Harness(options: InfoOverloadOptions(sessionTimeout: 60, trackLifecycle: false))
        h.client.track("opened")
        h.client.trackDeepLink(URL(string: "https://example.com/promo?utm_source=twitter")!)
        h.client.track("viewed")
        h.flush()
        let src: JSONObject = ["utm_source": .string("twitter"), "initial_utm_source": .string("twitter")]
        let sent = h.transport.sent
        XCTAssertEqual(sent[0].props, [:])
        XCTAssertEqual(sent[1].props, src.merging(["deep_link": .string("https://example.com/promo")]) { $1 })
        XCTAssertEqual(sent[2].props, src)

        // A new session has no source until a link brings one; the first source stays.
        h.advance(61)
        h.client.track("later")
        h.client.trackDeepLink("myapp://x?utm_source=push")
        h.client.track("again")
        h.flush()
        let byName = Dictionary(h.transport.sent.map { ($0.event_name, $0) }) { $1 }
        XCTAssertEqual(byName["later"]?.props, ["initial_utm_source": .string("twitter")])
        XCTAssertEqual(byName["again"]?.props, ["utm_source": .string("push"), "initial_utm_source": .string("twitter")])
    }

    func testDeferredLinkEarlyInFirstSessionSetsFirstSource() {
        let h = Harness()
        h.client.track("first")
        h.client.trackDeepLink("?utm_source=google-play&utm_medium=cpc", props: ["provider": "install_referrer"])
        h.client.track("second")
        h.flush()
        let byName = Dictionary(h.transport.sent.map { ($0.event_name, $0) }) { $1 }
        XCTAssertEqual(byName["first"]?.props, [:])
        XCTAssertEqual(byName["deep_link_opened"]?.props["provider"], .string("install_referrer"))
        XCTAssertEqual(byName["deep_link_opened"]?.props["utm_medium"], .string("cpc"))
        XCTAssertEqual(byName["second"]?.props, [
            "utm_source": .string("google-play"), "utm_medium": .string("cpc"),
            "initial_utm_source": .string("google-play"), "initial_utm_medium": .string("cpc"),
        ])
    }

    func testFirstSourceSurvivesRestart() {
        let storage = MemoryStorage()
        let h1 = Harness(storage: storage)
        h1.client.trackDeepLink("myapp://x?utm_source=ads")
        h1.flush()
        let later = ManualClock(Date(timeIntervalSince1970: 1_800_100_000))
        let h2 = Harness(storage: storage, clock: later)
        h2.client.track("back")
        h2.flush()
        XCTAssertEqual(h2.transport.sent[0].props, ["initial_utm_source": .string("ads")])
    }

    func testCanBeTurnedOff() {
        let h = Harness(options: InfoOverloadOptions(trackLifecycle: false, trackDeepLinks: false, attribution: false))
        h.lifecycle.send(.launchURL(URL(string: "myapp://x?utm_source=ads")!))
        h.client.trackDeepLink("myapp://y?utm_source=ads") // still recorded, without attribution
        h.client.track("e")
        h.flush()
        XCTAssertEqual(names(h.transport.sent), ["deep_link_opened", "e"])
        XCTAssertEqual(h.transport.sent[1].props, [:])
    }

    func testIdentifyAndGroupEventsCarryNoSource() {
        let h = Harness()
        h.client.trackDeepLink("myapp://x?utm_source=ads")
        h.client.identify("u")
        h.client.group("company", key: "acme")
        h.flush()
        XCTAssertEqual(h.transport.sent[1].props, [:])
        XCTAssertEqual(h.transport.sent[2].props, [:])
    }
}
