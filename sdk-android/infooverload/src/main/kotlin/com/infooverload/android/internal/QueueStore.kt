package com.infooverload.android.internal

/** One queued event: its id and its JSON, encoded once at enqueue and reused for every send and save. */
internal class QueuedEvent(val id: String, val json: String) {
    /** The stored segment holding this event, or 0 when it is only in memory. */
    var segment: Int = 0
}

/** Events per stored segment. Small enough that rewriting a partly-sent segment is cheap. */
private const val SEGMENT_SIZE = 100

/**
 * Append-only persistence for the unsent queue, the same design as sdk-core's QueueStore.
 *
 * Each event is written once, in a small numbered segment (one event JSON per line), and an index lists the
 * segments. Saving costs O(new events); acknowledging sent events deletes whole segments. Events that were
 * persisted and then sent are removed; a crash in between just re-sends them, which the server deduplicates
 * by event_id.
 */
internal class QueueStore(private val storage: Storage, private val prefix: String) {
    private val segSize = HashMap<Int, Int>()
    private var idx = ArrayList<Int>()
    private var nextId = 1

    private val idxKey get() = "$prefix:idx"
    private fun segKey(id: Int) = "$prefix:seg:$id"

    /** Reads everything persisted, skipping corrupt segments and lines. */
    fun load(): MutableList<QueuedEvent> {
        val out = ArrayList<QueuedEvent>()
        val ids = parseIdx(storage.getItem(idxKey))
        val live = ArrayList<Int>()
        for (id in ids) {
            val raw = storage.getItem(segKey(id))
            if (raw == null) continue
            val events = raw.split('\n').mapNotNull(::readEvent)
            if (events.isEmpty()) {
                storage.removeItem(segKey(id))
                continue
            }
            live.add(id)
            segSize[id] = events.size
            for (e in events) {
                e.segment = id
                out.add(e)
            }
            nextId = maxOf(nextId, id + 1)
        }
        idx = live
        if (live.size != ids.size) writeIdx()
        return out
    }

    /** Writes events that aren't stored yet. Cheap to call repeatedly: already-stored events are skipped. */
    fun save(events: List<QueuedEvent>) {
        val fresh = events.filter { it.segment == 0 }
        if (fresh.isEmpty()) return
        var i = 0
        while (i < fresh.size) {
            val chunk = fresh.subList(i, minOf(i + SEGMENT_SIZE, fresh.size))
            val id = nextId++
            storage.setItem(segKey(id), chunk.joinToString("\n") { it.json })
            segSize[id] = chunk.size
            idx.add(id)
            for (e in chunk) e.segment = id
            i += SEGMENT_SIZE
        }
        writeIdx()
    }

    /** Forgets events that left the queue (sent, rejected, or dropped for size). [remaining] is what's still queued. */
    fun release(removed: Collection<QueuedEvent>, remaining: List<QueuedEvent>) {
        val touched = HashSet<Int>()
        for (e in removed) if (e.segment != 0) touched.add(e.segment)
        if (touched.isEmpty()) return

        val left = HashMap<Int, MutableList<QueuedEvent>>()
        for (e in remaining) {
            if (e.segment != 0 && e.segment in touched) left.getOrPut(e.segment) { ArrayList() }.add(e)
        }
        var idxChanged = false
        for (id in touched) {
            val rest = left[id]
            if (rest == null) {
                storage.removeItem(segKey(id))
                segSize.remove(id)
                idx.remove(id)
                idxChanged = true
            } else if (rest.size != segSize[id]) {
                storage.setItem(segKey(id), rest.joinToString("\n") { it.json })
                segSize[id] = rest.size
            }
        }
        for (e in removed) e.segment = 0
        if (idxChanged) writeIdx()
    }

    private fun writeIdx() {
        if (idx.isEmpty()) storage.removeItem(idxKey) else storage.setItem(idxKey, idx.joinToString(","))
    }

    private fun parseIdx(raw: String?): List<Int> =
        raw?.split(',')?.mapNotNull { it.trim().toIntOrNull() }?.filter { it > 0 } ?: emptyList()

    private fun readEvent(line: String): QueuedEvent? {
        if (line.isBlank()) return null
        val obj = Json.parseObject(line) ?: return null
        val id = obj["event_id"] as? String ?: return null
        return QueuedEvent(id, line)
    }
}
