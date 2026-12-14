package com.infooverload.android.internal

/** Activity is persisted at most this often; a restart can see a last-activity time up to this much stale. */
private const val ACTIVITY_WRITE_INTERVAL_MS = 15_000L

/** Sessions, as in sdk-core: a new one starts after [timeoutMs] without events. */
internal class SessionManager(
    private val storage: Storage,
    private val key: String,
    private val timeoutMs: Long,
    private val newId: () -> String,
) {
    private class Stored(val id: String, var lastActivity: Long)

    private var loaded = false
    private var cached: Stored? = null
    private var lastWrite = 0L

    /** Returns the current session id, starting a new session if the last activity is older than the timeout. */
    fun touch(now: Long): String {
        if (!loaded) {
            cached = read()
            loaded = true
        }
        var s = cached
        if (s == null || now - s.lastActivity > timeoutMs) {
            s = Stored(newId(), now)
            cached = s
            write(s, now)
        } else {
            if (now > s.lastActivity) s.lastActivity = now
            if (now - lastWrite >= ACTIVITY_WRITE_INTERVAL_MS) write(s, now)
        }
        return s.id
    }

    fun reset() {
        loaded = false
        cached = null
        storage.removeItem(key)
    }

    private fun write(s: Stored, now: Long) {
        lastWrite = now
        storage.setItem(key, Json.stringify(linkedMapOf("id" to s.id, "lastActivity" to s.lastActivity)))
    }

    private fun read(): Stored? {
        val obj = Json.parseObject(storage.getItem(key)) ?: return null
        val id = obj["id"] as? String ?: return null
        val last = (obj["lastActivity"] as? Number)?.toLong() ?: return null
        return Stored(id, last)
    }
}
