package com.infooverload.android.internal

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Test

/** Mirrors sdk-react-native/test/deeplink.test.ts. */
class DeepLinkTest {
    private fun byName(events: List<Map<String, Any?>>, name: String) = events.filter { it["event_name"] == name }

    @Test
    fun `keeps utm tags and chosen parameters, and drops the rest of the query`() {
        assertEquals(
            DeepLink(
                "myapp://product/42",
                mapOf("utm_source" to "newsletter", "utm_campaign" to "spring sale", "ref" to "abc"),
            ),
            parseDeepLink("myapp://product/42?utm_source=newsletter&utm_campaign=spring%20sale&token=secret&ref=abc#frag", listOf("ref")),
        )
    }

    @Test
    fun `handles app links, credentials, plus signs, bad encoding and empty values`() {
        assertEquals(
            DeepLink("https://example.com/p", mapOf("utm_source" to "a b", "utm_term" to "%E0%A4%A")),
            parseDeepLink("https://user:pw@example.com/p?utm_source=a+b&utm_medium=&utm_term=%E0%A4%A&x"),
        )
        assertEquals(DeepLink("myapp://home", emptyMap()), parseDeepLink("myapp://home"))
        assertEquals(
            mapOf("utm_source" to "google-play", "utm_medium" to "organic"),
            parseDeepLink("?utm_source=google-play&utm_medium=organic")?.params,
        )
        assertNull(parseDeepLink(""))
        assertNull(parseDeepLink(null))
        // first value wins, values are capped at 200 characters, multibyte UTF-8 decodes
        val link = parseDeepLink("x://y?utm_source=a&utm_source=b&utm_content=${"z".repeat(300)}&utm_term=caf%C3%A9")!!
        assertEquals("a", link.params["utm_source"])
        assertEquals(200, link.params["utm_content"]!!.length)
        assertEquals("café", link.params["utm_term"])
        assertEquals("%C3", decodeComponent("%C3")) // truncated UTF-8 sequence: kept as is, like decodeURIComponent throwing
        assertEquals("50%", decodeComponent("50%"))
    }

    @Test
    fun `first touch keeps source, medium and campaign`() {
        assertEquals(
            mapOf("initial_utm_source" to "a", "initial_utm_campaign" to "c"),
            firstTouch(mapOf("utm_source" to "a", "utm_campaign" to "c", "utm_term" to "t", "utm_medium" to "")),
        )
    }

    @Test
    fun `credits a launch from a link to its source, from app_opened on`() {
        val h = Harness(batchSize = 1000)
        h.client.appForegrounded(false, "myapp://offer/9?utm_source=email&utm_campaign=winback&code=XYZ", coldStart = true)
        h.client.track("purchase", null)
        h.client.flush()

        assertEquals(listOf("app_opened", "deep_link_opened", "purchase"), h.events.map { it["event_name"] })
        val src = mapOf("utm_source" to "email", "utm_campaign" to "winback", "initial_utm_source" to "email", "initial_utm_campaign" to "winback")
        assertEquals(src + mapOf("from_background" to false), h.events[0]["props"])
        assertEquals(src + mapOf("deep_link" to "myapp://offer/9", "cold_start" to true), h.events[1]["props"])
        assertEquals(src, h.events[2]["props"])
        assertFalse(h.transport.bodies.joinToString().contains("XYZ"))
    }

    @Test
    fun `records links that arrive while the app runs, and a later session keeps only the first source`() {
        val h = Harness(batchSize = 1000, sessionTimeoutMs = 1000)
        h.client.appForegrounded(false, null, coldStart = true)
        h.client.deepLinkOpened("https://example.com/promo?utm_source=twitter")
        h.client.track("viewed", null)
        h.client.flush()
        val src = mapOf("utm_source" to "twitter", "initial_utm_source" to "twitter")
        assertEquals(mapOf("from_background" to false), byName(h.events, "app_opened")[0]["props"])
        assertEquals(
            src + mapOf("deep_link" to "https://example.com/promo", "cold_start" to false),
            byName(h.events, "deep_link_opened")[0]["props"],
        )
        assertEquals(src, byName(h.events, "viewed")[0]["props"])

        h.scheduler.advance(1100)
        h.client.track("later", null)
        h.client.flush()
        assertEquals(mapOf("initial_utm_source" to "twitter"), byName(h.events, "later")[0]["props"])
        h.client.deepLinkOpened("myapp://x?utm_source=push")
        h.client.track("again", null)
        h.client.flush()
        assertEquals(mapOf("utm_source" to "push", "initial_utm_source" to "twitter"), byName(h.events, "again")[0]["props"])
    }

    @Test
    fun `lets a deferred link reported early in the first session set the first source`() {
        val h = Harness(batchSize = 1000, trackLifecycle = false)
        h.client.track("first", null)
        h.client.trackDeepLink("?utm_source=google-play&utm_medium=cpc", mapOf("provider" to "install_referrer"))
        h.client.track("second", null)
        h.client.flush()
        assertEquals(emptyMap<String, Any?>(), byName(h.events, "first")[0]["props"])
        val link = byName(h.events, "deep_link_opened")[0]["props"] as Map<*, *>
        assertEquals("install_referrer", link["provider"])
        assertEquals("cpc", link["utm_medium"])
        assertEquals(
            mapOf(
                "utm_source" to "google-play", "utm_medium" to "cpc",
                "initial_utm_source" to "google-play", "initial_utm_medium" to "cpc",
            ),
            byName(h.events, "second")[0]["props"],
        )
    }

    @Test
    fun `keeps the first source across restarts, and gives devices installed before attribution none`() {
        val storage = MemoryStorage()
        val a = Harness(storage = storage, batchSize = 1000, trackLifecycle = false)
        a.client.appForegrounded(false, "myapp://x?utm_source=ads", coldStart = true)
        a.client.shutdown()
        val b = Harness(storage = storage, batchSize = 1000, trackLifecycle = false, sessionTimeoutMs = 0, idPrefix = "b")
        b.scheduler.advance(1)
        b.client.track("back", null)
        b.client.flush()
        assertEquals(mapOf("initial_utm_source" to "ads"), byName(b.events, "back")[0]["props"])

        // An existing install (identity saved, no attribution yet): a link later doesn't become its "first" source.
        val old = MemoryStorage().apply { setItem(Keys.ANON_ID, "anon-old") }
        val c = Harness(storage = old, batchSize = 1000, trackLifecycle = false)
        c.client.appForegrounded(false, "myapp://x?utm_source=ads", coldStart = true)
        c.client.track("e", null)
        c.client.flush()
        assertEquals(mapOf("utm_source" to "ads"), byName(c.events, "e")[0]["props"])
    }

    @Test
    fun `attribution can be turned off`() {
        val h = Harness(batchSize = 1000, attribution = false)
        h.client.appForegrounded(false, "myapp://x?utm_source=ads", coldStart = true)
        h.client.track("e", null)
        h.client.flush()
        assertEquals(listOf("app_opened", "deep_link_opened", "e"), h.events.map { it["event_name"] })
        assertEquals(emptyMap<String, Any?>(), h.events[2]["props"])
        assertEquals(mapOf("deep_link" to "myapp://x", "utm_source" to "ads", "cold_start" to true), h.events[1]["props"])
    }
}
