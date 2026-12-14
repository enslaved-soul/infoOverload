package com.infooverload.android.internal

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.concurrent.Executor

private const val T0 = 1_797_243_384_123L // 2026-12-14T10:16:24.123Z
private const val MIN = 60_000L

class ClientTest {
    private fun byName(events: List<Map<String, Any?>>, name: String) = events.filter { it["event_name"] == name }

    @Test
    fun `event JSON has the exact wire shape`() {
        val h = Harness(scheduler = FakeScheduler(T0))
        h.client.track(
            "checkout",
            mapOf("items" to 3, "price" to 9.5, "ok" to true, "tags" to listOf("a", "b"), "nested" to mapOf("x" to null)),
        )
        h.client.flush()

        val body = h.transport.bodies.single()
        assertTrue(body, body.startsWith("[{\"event_id\":\""))
        val e = h.events.single()
        assertEquals(
            listOf("event_id", "event_type", "event_name", "time_stamp", "user_id", "anon_id", "session_id", "context", "props"),
            e.keys.toList(),
        )
        assertEquals("track", e["event_type"])
        assertEquals("checkout", e["event_name"])
        assertEquals("2026-12-14T10:16:24.123Z", e["time_stamp"])
        assertEquals("", e["user_id"])
        assertEquals(h.client.anonymousId(), e["anon_id"])
        assertTrue((e["session_id"] as String).isNotEmpty())
        assertEquals(
            linkedMapOf("platform" to "android", "app_version" to "2.4.0", "os_version" to "Android 14", "device_model" to "Google Pixel 8"),
            e["context"],
        )
        assertEquals(
            mapOf("items" to 3L, "price" to 9.5, "ok" to true, "tags" to listOf("a", "b"), "nested" to mapOf("x" to null)),
            e["props"],
        )
    }

    @Test
    fun `ids are random UUID v4 by default`() {
        val s = FakeScheduler()
        val t = FakeTransport()
        val c = Client(
            ClientConfig(),
            ClientDeps(MemoryStorage(), t, null, s, s, Executor { it.run() }, null, EventContext("android", "", "", ""), RecordingLogger()),
        )
        c.track("x", null)
        c.flush()
        val uuid = Regex("^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")
        val e = t.events.single()
        for (k in listOf("event_id", "anon_id", "session_id")) assertTrue("$k=${e[k]}", uuid.matches(e[k] as String))
    }

    @Test
    fun `groups are on every later event, and the group event carries only its own group`() {
        val h = Harness(scheduler = FakeScheduler(T0))
        h.client.track("before", null)
        h.client.group("company", "acme", mapOf("plan" to "pro", "seats" to 12))
        h.client.group("team", "growth", null)
        h.client.screen("Home", mapOf("tab" to "feed"))
        h.client.identify("u1", mapOf("role" to "admin"))
        h.client.flush()

        val (before, company, team, screen, identify) = h.events
        assertFalse(before.containsKey("groups"))
        assertEquals("group", company["event_type"])
        assertEquals("\$group", company["event_name"])
        assertEquals(mapOf("plan" to "pro", "seats" to 12L), company["props"])
        assertEquals(mapOf("company" to "acme"), company["groups"])
        assertEquals(mapOf("team" to "growth"), team["groups"])
        assertEquals(mapOf("company" to "acme", "team" to "growth"), screen["groups"])
        assertEquals(listOf("company", "team"), (screen["groups"] as Map<*, *>).keys.toList())
        assertEquals(mapOf("company" to "acme", "team" to "growth"), identify["groups"])
        assertEquals("groups is the last field", "groups", screen.keys.last())
        assertTrue(h.transport.bodies.single().contains("\"groups\":{\"company\":\"acme\",\"team\":\"growth\"}}"))
    }

    @Test
    fun `screen and identify events`() {
        val h = Harness()
        h.client.screen("Checkout", mapOf("step" to 2))
        h.client.identify("user-42", mapOf("plan" to "pro"))
        h.client.setUserProperties(mapOf("plan" to "team", "old" to null))
        h.client.setUserProperties(emptyMap())
        h.client.identify("", null)
        h.client.track("", null)
        h.client.flush()

        val (screen, identify, props) = h.events
        assertEquals(3, h.events.size)
        assertEquals("screen", screen["event_type"])
        assertEquals("screen_view", screen["event_name"])
        assertEquals(mapOf("screen_name" to "Checkout", "step" to 2L), screen["props"])
        assertEquals("identify", identify["event_type"])
        assertEquals("identify", identify["event_name"])
        assertEquals("user-42", identify["user_id"])
        assertEquals(mapOf("plan" to "pro"), identify["props"])
        assertEquals(mapOf("plan" to "team", "old" to null), props["props"])
        assertEquals("user-42", h.client.userId())
    }

    @Test
    fun `batches by size and by interval`() {
        val h = Harness(batchSize = 3)
        h.client.track("a", null)
        h.client.track("b", null)
        assertEquals(0, h.transport.batches.size)
        h.client.track("c", null)
        assertEquals(1, h.transport.batches.size)
        assertEquals(listOf("a", "b", "c"), h.transport.batches[0].map { it["event_name"] })

        h.client.track("d", null)
        h.scheduler.advance(4_999)
        assertEquals(1, h.transport.batches.size)
        h.scheduler.advance(1)
        assertEquals(2, h.transport.batches.size)
        assertEquals(listOf("d"), h.transport.batches[1].map { it["event_name"] })
        assertEquals(0, h.queued().size)
    }

    @Test
    fun `5xx retries with backoff and keeps event ids and timestamps`() {
        val h = Harness(batchSize = 2, scheduler = FakeScheduler(T0))
        h.transport.then(SendResult.Retry(), SendResult.Retry())
        h.client.track("a", null)
        h.scheduler.advance(1_000)
        h.client.track("b", null)
        assertEquals(1, h.transport.batches.size)

        // attempt 1: min(5s * 2^1, 60s) * 0.75 = 7.5s; the 5s tick is too early
        h.scheduler.advance(5_000)
        assertEquals(1, h.transport.batches.size)
        h.scheduler.advance(5_000)
        assertEquals(2, h.transport.batches.size)
        // attempt 2: 20s * 0.75 = 15s
        h.scheduler.advance(10_000)
        assertEquals(2, h.transport.batches.size)
        h.scheduler.advance(10_000)
        assertEquals(3, h.transport.batches.size)

        val first = h.transport.batches[0]
        for (b in h.transport.batches) {
            assertEquals(first.map { it["event_id"] }, b.map { it["event_id"] })
            assertEquals(listOf("2026-12-14T10:16:24.123Z", "2026-12-14T10:16:25.123Z"), b.map { it["time_stamp"] })
        }
        assertEquals(0, h.queued().size)
        // the backoff persisted the queue; delivery cleared it
        assertNull(h.storage.getItem("infooverload:queue:idx"))
    }

    @Test
    fun `429 honours Retry-After`() {
        val h = Harness(batchSize = 1)
        h.transport.then(SendResult.Retry(retryAfterMs = 120_000))
        h.client.track("a", null)
        assertEquals(1, h.transport.batches.size)
        h.scheduler.advance(115_000)
        assertEquals(1, h.transport.batches.size)
        h.scheduler.advance(10_000)
        assertEquals(2, h.transport.batches.size)
        assertEquals(h.transport.batches[0][0]["event_id"], h.transport.batches[1][0]["event_id"])
    }

    @Test
    fun `HTTP status mapping`() {
        assertEquals(SendResult.Ok, resultFor(200, null, 0))
        assertEquals(SendResult.Ok, resultFor(202, null, 0))
        for (s in listOf(400, 401, 403, 413)) assertEquals(SendResult.Drop(s), resultFor(s, null, 0))
        assertEquals(SendResult.Retry(30_000), resultFor(429, "30", 0))
        assertEquals(SendResult.Retry(null), resultFor(503, null, 0))
        assertEquals(SendResult.Retry(null), resultFor(500, "soon", 0))
        assertEquals(60_000L, parseRetryAfter("Wed, 21 Oct 2015 07:29:00 GMT", 1_445_412_480_000L))
    }

    @Test
    fun `400 and 401 drop the batch for good`() {
        val h = Harness(batchSize = 1)
        h.transport.then(SendResult.Drop(400), SendResult.Drop(401))
        h.client.track("bad", null)
        h.client.track("unauthorized", null)
        h.client.track("fine", null)
        h.scheduler.advance(10 * MIN)
        assertEquals(listOf("bad", "unauthorized", "fine"), h.events.map { it["event_name"] })
        assertEquals(0, h.queued().size)
        assertEquals(2, h.logger.warns.count { it.contains("rejected") })
    }

    @Test
    fun `offline persists the queue, probes on a backoff, and resends with original timestamps`() {
        val h = Harness(batchSize = 2, scheduler = FakeScheduler(T0))
        h.transport.then(SendResult.Offline)
        h.client.track("a", null)
        h.client.track("b", null)
        assertTrue(h.isOffline())
        assertEquals(1, h.transport.batches.size)
        assertEquals("1", h.storage.getItem("infooverload:queue:idx"))

        h.scheduler.advance(1_000)
        h.client.track("c", null) // stored, not sent
        assertEquals(1, h.transport.batches.size)
        assertEquals("1,2", h.storage.getItem("infooverload:queue:idx"))

        // probes at 10s, then 15s, then 22.5s (x1.5 each, jitter fixed at 1.0)
        h.scheduler.advance(9_000)
        assertEquals(1, h.probe.calls)
        h.scheduler.advance(14_999)
        assertEquals(1, h.probe.calls)
        h.scheduler.advance(1)
        assertEquals(2, h.probe.calls)
        h.probe.up = true
        h.scheduler.advance(22_500)
        assertEquals(3, h.probe.calls)
        assertFalse(h.isOffline())

        assertEquals(2, h.transport.batches.size)
        val resent = h.transport.batches[1]
        assertEquals(listOf("a", "b", "c"), resent.map { it["event_name"] })
        assertEquals(h.transport.batches[0].map { it["event_id"] }, resent.take(2).map { it["event_id"] })
        assertEquals(
            listOf("2026-12-14T10:16:24.123Z", "2026-12-14T10:16:24.123Z", "2026-12-14T10:16:25.123Z"),
            resent.map { it["time_stamp"] },
        )
        assertTrue(h.storage.data.keys.none { it.startsWith("infooverload:queue") })
    }

    @Test
    fun `events stored offline survive a restart`() {
        val storage = MemoryStorage()
        val a = Harness(storage = storage, batchSize = 1, scheduler = FakeScheduler(T0))
        a.transport.default = SendResult.Offline
        a.client.track("a", mapOf("n" to 1))
        a.client.group("company", "acme", null)
        a.client.track("b", null)
        val sentIds = a.queued().map { it.id }
        val anon = a.client.anonymousId()
        // the app is killed here; a new process starts with the same storage, online, an hour later
        val b = Harness(storage = storage, scheduler = FakeScheduler(T0 + 60 * MIN), idPrefix = "b")
        assertEquals(anon, b.client.anonymousId())
        assertEquals(sentIds, b.events.map { it["event_id"] })
        assertEquals("2026-12-14T10:16:24.123Z", b.events[0]["time_stamp"])
        assertEquals(mapOf("n" to 1L), b.events[0]["props"])
        assertEquals(mapOf("company" to "acme"), b.events[2]["groups"])
        // groups persisted too
        b.client.track("later", null)
        b.client.flush()
        assertEquals(mapOf("company" to "acme"), byName(b.events, "later").single()["groups"])
    }

    @Test
    fun `a burst of events while offline is written once`() {
        val h = Harness(batchSize = 1)
        h.transport.default = SendResult.Offline
        h.client.track("first", null)
        assertTrue(h.isOffline())
        val before = h.storage.data.keys.count { it.startsWith("infooverload:queue:seg") }
        // 50 calls queued on the SDK thread at once, as happens when the app tracks faster than the thread runs
        h.scheduler.execute { repeat(50) { h.client.track("e$it", null) } }
        val after = h.storage.data.keys.count { it.startsWith("infooverload:queue:seg") }
        assertEquals(before + 1, after)
        assertEquals(51, h.queued().size)
    }

    @Test
    fun `connectivity signal pauses and resumes sending`() {
        val net = FakeConnectivity().apply { online = false }
        val h = Harness(connectivity = net, batchSize = 1)
        assertTrue(h.isOffline())
        h.client.track("a", null)
        assertEquals(0, h.transport.batches.size)
        net.emit(true)
        assertEquals(listOf("a"), h.events.map { it["event_name"] })
        net.emit(false)
        h.client.track("b", null)
        assertEquals(1, h.transport.batches.size)
        h.probe.up = true
        h.client.flush() // flush while offline probes at once
        assertEquals(listOf("a", "b"), h.events.map { it["event_name"] })
    }

    @Test
    fun `queue cap drops the oldest events`() {
        val h = Harness(maxQueueSize = 5, batchSize = 100)
        repeat(8) { h.client.track("e$it", null) }
        assertEquals(5, h.queued().size)
        h.client.flush()
        assertEquals(listOf("e3", "e4", "e5", "e6", "e7"), h.events.map { it["event_name"] })
    }

    @Test
    fun `session rolls over after the inactivity timeout`() {
        val h = Harness()
        h.client.track("a", null)
        h.scheduler.advance(29 * MIN)
        h.client.track("b", null)
        h.scheduler.advance(29 * MIN)
        h.client.track("c", null)
        h.scheduler.advance(31 * MIN)
        h.client.track("d", null)
        h.client.flush()
        val sessions = h.events.map { it["session_id"] }
        assertEquals(sessions[0], sessions[1])
        assertEquals(sessions[1], sessions[2])
        assertNotEquals(sessions[2], sessions[3])
    }

    @Test
    fun `identify then reset clears user, anon id, session and groups`() {
        val h = Harness()
        h.client.track("anon", null)
        h.client.identify("u1", null)
        h.client.group("company", "acme", null)
        h.client.track("known", null)
        val anon = h.client.anonymousId()
        assertEquals("u1", h.client.userId())
        h.client.reset()
        assertEquals("", h.client.userId())
        assertNotEquals(anon, h.client.anonymousId())
        h.client.track("after", null)
        h.client.flush()

        val (first, _, _, known, after) = h.events
        assertEquals("", first["user_id"])
        assertEquals("u1", known["user_id"])
        assertEquals(anon, known["anon_id"])
        assertEquals("", after["user_id"])
        assertEquals(h.client.anonymousId(), after["anon_id"])
        assertNotEquals(known["session_id"], after["session_id"])
        assertFalse(after.containsKey("groups"))
        assertNull(h.storage.getItem(Keys.USER_ID))
        assertNull(h.storage.getItem(Keys.GROUPS))
    }

    @Test
    fun `group validation, removeGroup and the five-type limit`() {
        val h = Harness()
        h.client.group("Company", "acme", null) // uppercase
        h.client.group("1team", "x", null) // starts with a digit
        h.client.group("a".repeat(33), "x", null) // too long
        h.client.group("company", "", null) // empty key
        h.client.group("company", "k".repeat(201), null) // key too long
        assertEquals(5, h.logger.warns.size)

        for (t in listOf("company", "team", "workspace", "project", "org")) h.client.group(t, "$t-1", null)
        h.client.group("sixth", "x", null)
        assertTrue(h.logger.warns.last().contains("at most 5"))
        h.client.group("company", "acme-2", null) // changing an existing type is fine at the limit
        h.client.removeGroup("team")
        h.client.removeGroup("never_set")
        h.client.track("x", null)
        h.client.flush()

        assertEquals(6, byName(h.events, "\$group").size)
        assertEquals(
            mapOf("company" to "acme-2", "workspace" to "workspace-1", "project" to "project-1", "org" to "org-1"),
            byName(h.events, "x").single()["groups"],
        )
        val warns = h.logger.warns.size
        h.client.group("a".repeat(32), "é".repeat(100), null) // limits are inclusive (200 UTF-8 bytes); 4 types in use
        h.client.flush()
        assertEquals(warns, h.logger.warns.size)
        assertEquals(mapOf("a".repeat(32) to "é".repeat(100)), h.events.last()["groups"])
    }

    @Test
    fun `unencodable property values are dropped with a debug log`() {
        val h = Harness()
        val cyclic = HashMap<String, Any?>()
        cyclic["self"] = cyclic
        h.client.track(
            "x",
            mapOf(
                "ok" to 1,
                "nan" to Double.NaN,
                "obj" to Any(),
                "list" to listOf(1, Any(), 2.5f),
                "cyc" to cyclic,
                "chars" to StringBuilder("sb"),
                "arr" to intArrayOf(1, 2),
            ),
        )
        h.client.flush()
        val props = h.events.single()["props"] as Map<*, *>
        assertEquals(setOf("ok", "list", "cyc", "chars", "arr"), props.keys)
        assertEquals(listOf(1L, 2.5), props["list"])
        assertEquals("sb", props["chars"])
        assertEquals(listOf(1L, 2L), props["arr"])
        assertTrue(h.logger.debugs.any { it.contains("\"nan\"") })
        assertTrue(h.logger.debugs.any { it.contains("\"obj\"") })
        assertTrue(h.logger.debugs.any { it.contains("\"list[1]\"") })
    }

    @Test
    fun `the caller may change its map after track`() {
        val h = Harness()
        val props = HashMap<String, Any?>(mapOf("n" to 1))
        h.client.track("x", props)
        props["n"] = 2
        h.client.flush()
        assertEquals(mapOf("n" to 1L), h.events.single()["props"])
    }

    @Test
    fun `app lifecycle events, and a return from the background flushes`() {
        val h = Harness(batchSize = 100)
        h.client.appForegrounded(fromBackground = false, linkUrl = null, coldStart = true)
        h.client.track("work", null)
        h.client.appBackgrounded()
        assertEquals(listOf("app_opened", "work", "app_backgrounded"), h.events.map { it["event_name"] })
        assertEquals(mapOf("from_background" to false), h.events[0]["props"])
        h.client.appForegrounded(fromBackground = true, linkUrl = null, coldStart = false)
        assertEquals(mapOf("from_background" to true), h.events.last()["props"])

        val quiet = Harness(batchSize = 100, trackLifecycle = false)
        quiet.client.appForegrounded(false, null, true)
        quiet.client.track("work", null)
        quiet.client.appBackgrounded()
        assertEquals(listOf("work"), quiet.events.map { it["event_name"] })
    }
}
