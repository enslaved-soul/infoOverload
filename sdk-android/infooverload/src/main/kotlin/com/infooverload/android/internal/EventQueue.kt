package com.infooverload.android.internal

import java.util.IdentityHashMap
import java.util.concurrent.Executor
import kotlin.math.min
import kotlin.math.pow

/** The ingestor rejects batches larger than this. */
internal const val MAX_EVENTS_PER_REQUEST = 500
private const val MAX_RETRY_DELAY_MS = 60_000L
private const val MAX_PROBE_DELAY_MS = 60_000L
/** A server asking for more than this is treated as asking for this. */
private const val MAX_RETRY_AFTER_MS = 10 * 60_000L

/**
 * The event queue, mirroring sdk-core's EventQueue. Only used from the scheduler thread; HTTP runs on the
 * network executor and its result is handed back to the scheduler thread.
 *
 * Online: events are batched in memory and sent (nothing is written to storage on the hot path).
 * Offline: entered when a send gets no response or the device reports no network. Events are written to
 * storage right away (coalesced: one write per burst), sending pauses, and a cheap probe runs on a backoff
 * schedule until the ingestor answers or the device reports the network is back; then the queue flushes.
 */
internal class EventQueue(
    private val transport: Transport,
    private val probe: Probe?,
    private val connectivity: Connectivity?,
    private val scheduler: Scheduler,
    private val network: Executor,
    private val clock: Clock,
    private val random: () -> Double,
    private val store: QueueStore,
    private val log: Logger,
    private val batchSize: Int,
    private val flushIntervalMs: Long,
    private val maxQueueSize: Int,
    private val probeIntervalMs: Long,
) {
    private var queue: MutableList<QueuedEvent> = ArrayList()
    private var inFlight: Set<QueuedEvent> = emptySet()
    private var timer: Cancellable? = null
    private var retryAttempt = 0
    private var nextAttemptAt = 0L

    private var offline = false
    private var probeTimer: Cancellable? = null
    private var probeAttempt = 0
    private var probing = false
    private var persistScheduled = false
    private var unsubscribe: (() -> Unit)? = null
    private var stopped = false

    init {
        val loaded = store.load()
        if (loaded.size > maxQueueSize) {
            val dropped = loaded.subList(0, loaded.size - maxQueueSize).toList()
            queue = ArrayList(loaded.subList(loaded.size - maxQueueSize, loaded.size))
            store.release(dropped, queue)
        } else {
            queue = loaded
        }
    }

    val size: Int get() = queue.size
    val isOffline: Boolean get() = offline
    /** Snapshot for tests. */
    fun events(): List<QueuedEvent> = queue.toList()

    fun start() {
        if (timer != null) return
        stopped = false
        scheduleTick()
        connectivity?.let { c ->
            unsubscribe = c.subscribe { online -> scheduler.execute { if (online) onOnline() else enterOffline() } }
            if (c.isOnline() == false) enterOffline()
        }
        if (queue.isNotEmpty()) sendBatch()
    }

    fun stop() {
        stopped = true
        timer?.cancel()
        timer = null
        unsubscribe?.invoke()
        unsubscribe = null
        probeTimer?.cancel()
        probeTimer = null
    }

    private fun scheduleTick() {
        timer = scheduler.schedule(flushIntervalMs, Runnable {
            if (stopped) return@Runnable
            try {
                sendBatch()
            } finally {
                scheduleTick()
            }
        })
    }

    fun enqueue(event: QueuedEvent) {
        queue.add(event)
        if (queue.size > maxQueueSize) {
            val n = queue.size - maxQueueSize
            val dropped = ArrayList(queue.subList(0, n))
            queue.subList(0, n).clear()
            store.release(dropped, queue)
            log.debug("queue full, dropped $n oldest event(s)")
        }
        if (offline) {
            schedulePersist()
            return
        }
        if (queue.size - inFlight.size >= batchSize) sendBatch()
    }

    /** Public flush: send now, or if offline, look for the network now rather than waiting for the next probe. */
    fun flush() {
        if (offline) runProbe() else sendBatch()
    }

    /** Internal send; does nothing while offline so timers never poke a dead network (the probe schedule owns that). */
    private fun sendBatch() {
        if (offline || stopped) return
        if (inFlight.isNotEmpty() || queue.isEmpty()) return
        if (clock.nowMs() < nextAttemptAt) return

        val batch = queue.subList(0, min(MAX_EVENTS_PER_REQUEST, queue.size)).toList()
        inFlight = newIdentitySet(batch)
        val body = StringBuilder(batch.sumOf { it.json.length } + batch.size + 2).apply {
            append('[')
            batch.forEachIndexed { i, e ->
                if (i > 0) append(',')
                append(e.json)
            }
            append(']')
        }.toString()

        network.execute {
            val result = try {
                transport.send(body)
            } catch (t: Throwable) {
                SendResult.Retry()
            }
            scheduler.execute { onSent(batch, result) }
        }
    }

    private fun onSent(batch: List<QueuedEvent>, result: SendResult) {
        // Filter by identity rather than position: the queue may have been trimmed while the request was in flight.
        val sent = inFlight
        inFlight = emptySet()

        when (result) {
            is SendResult.Offline -> {
                enterOffline()
                return
            }
            is SendResult.Retry -> {
                retryAttempt++
                var delay = min((flushIntervalMs * 2.0.pow(retryAttempt)).toLong(), MAX_RETRY_DELAY_MS)
                delay = (delay * (0.5 + random() * 0.5)).toLong()
                result.retryAfterMs?.let { delay = maxOf(delay, min(it, MAX_RETRY_AFTER_MS)) }
                nextAttemptAt = clock.nowMs() + delay
                log.debug("send failed, retrying in ~${(delay + 500) / 1000}s")
                persistNow() // the server is struggling; make sure what we hold survives a restart
                return
            }
            is SendResult.Drop -> log.warn("ingestor rejected ${batch.size} event(s) with HTTP ${result.status}, dropping them")
            is SendResult.Ok -> log.debug("sent ${batch.size} event(s)")
        }
        queue.removeAll { it in sent }
        store.release(batch, queue)
        retryAttempt = 0
        nextAttemptAt = 0
        probeAttempt = 0

        if (queue.size >= batchSize) sendBatch()
    }

    /** Looks for the network now instead of waiting for the next scheduled probe (app returned to the foreground). */
    fun checkConnection() {
        if (offline) runProbe()
    }

    /** Writes any events not yet in storage. Cheap: only new events are written. */
    fun persist() = persistNow()

    /** Lets the next flush run now, e.g. when the app returns to the foreground after a failed send. */
    fun resetBackoff() {
        retryAttempt = 0
        nextAttemptAt = 0
    }

    // ---- offline handling ----

    private fun enterOffline() {
        if (offline || stopped) return
        offline = true
        log.debug("offline: storing events and waiting for connectivity")
        persistNow()
        scheduleProbe(probeDelay())
    }

    private fun goOnline() {
        if (!offline) return
        offline = false
        probeTimer?.cancel()
        probeTimer = null
        resetBackoff()
        log.debug("online: sending stored events")
        sendBatch()
    }

    /** The device says it has a network. That is a hint only, so a failed send puts us straight back offline. */
    private fun onOnline() {
        resetBackoff()
        if (offline) goOnline() else sendBatch()
    }

    private fun scheduleProbe(delayMs: Long) {
        probeTimer?.cancel()
        probeTimer = scheduler.schedule(delayMs, Runnable { runProbe() })
    }

    private fun probeDelay(): Long {
        val d = min((probeIntervalMs * 1.5.pow(probeAttempt)).toLong(), MAX_PROBE_DELAY_MS)
        return (d * (0.8 + random() * 0.4)).toLong()
    }

    private fun runProbe() {
        if (!offline || probing || stopped) return
        probing = true
        probeTimer?.cancel()
        probeTimer = null
        val p = probe
        network.execute {
            // Without a probe, optimistically try a real send: a failure lands us back here with a longer delay.
            val ok = try {
                p?.check() ?: true
            } catch (t: Throwable) {
                false
            }
            scheduler.execute { onProbed(ok) }
        }
    }

    private fun onProbed(ok: Boolean) {
        probing = false
        if (!offline) return // a connectivity event got there first
        if (ok) {
            goOnline()
        } else {
            probeAttempt++
            scheduleProbe(probeDelay())
        }
    }

    // ---- persistence ----

    /** While offline, write new events once the burst that is queued on the SDK thread has been handled. */
    private fun schedulePersist() {
        if (persistScheduled) return
        persistScheduled = true
        scheduler.execute {
            if (persistScheduled) {
                persistScheduled = false
                store.save(queue)
            }
        }
    }

    private fun persistNow() {
        persistScheduled = false
        store.save(queue)
    }

    private fun newIdentitySet(items: List<QueuedEvent>): Set<QueuedEvent> =
        java.util.Collections.newSetFromMap(IdentityHashMap<QueuedEvent, Boolean>()).apply { addAll(items) }
}
