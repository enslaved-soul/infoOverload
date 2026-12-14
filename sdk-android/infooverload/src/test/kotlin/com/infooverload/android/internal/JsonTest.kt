package com.infooverload.android.internal

import org.junit.Assert.assertEquals
import org.junit.Test

class JsonTest {
    @Test
    fun `formats RFC 3339 UTC with milliseconds`() {
        assertEquals("1970-01-01T00:00:00.000Z", formatTimestamp(0))
        assertEquals("2026-12-14T10:16:24.123Z", formatTimestamp(1_797_243_384_123L))
        assertEquals("2024-02-29T23:59:59.999Z", formatTimestamp(1_709_251_199_999L))
        assertEquals("2000-03-01T00:00:00.007Z", formatTimestamp(951_868_800_007L))
    }

    @Test
    fun `escapes strings and round-trips`() {
        val value = linkedMapOf(
            "s" to "quote\" backslash\\ newline\n tab\t ctrl\u0001 sep  é 😀",
            "n" to listOf(1L, -2L, 3.25, 1.0E20, null, true, false),
            "o" to linkedMapOf("empty" to emptyMap<String, Any?>(), "list" to emptyList<Any?>()),
        )
        val text = Json.stringify(value)
        assertEquals(false, text.contains('\n'))
        assertEquals(value, Json.parse(text))
        assertEquals("\"a\\u0001\\u2028\"", Json.stringify("a\u0001 "))
    }

    @Test
    fun `parseObject tolerates garbage`() {
        assertEquals(null, Json.parseObject("{\"a\":"))
        assertEquals(null, Json.parseObject("[1]"))
        assertEquals(null, Json.parseObject(null))
        assertEquals(mapOf("a" to 1L), Json.parseObject(" {\"a\" : 1} "))
    }

    @Test
    fun `corrupt stored segments are skipped`() {
        val storage = MemoryStorage()
        storage.setItem("q:idx", "1,2,3")
        storage.setItem("q:seg:1", "{\"event_id\":\"a\"}\nnot json\n{\"no_id\":1}")
        storage.setItem("q:seg:2", "garbage")
        val store = QueueStore(storage, "q")
        assertEquals(listOf("a"), store.load().map { it.id })
        assertEquals("1", storage.getItem("q:idx"))
        assertEquals(null, storage.getItem("q:seg:2"))
    }
}
