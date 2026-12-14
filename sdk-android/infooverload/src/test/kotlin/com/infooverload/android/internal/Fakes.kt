package com.infooverload.android.internal

import java.util.concurrent.Executor

/** Single-threaded scheduler on a virtual clock: tasks run on the test thread, timers fire on [advance]. */
internal class FakeScheduler(var now: Long = 1_765_000_000_000L) : Scheduler, Clock {
    private class Timed(val at: Long, val seq: Long, val task: Runnable) {
        var cancelled = false
    }

    private val ready = ArrayDeque<Runnable>()
    private val timers = ArrayList<Timed>()
    private var seq = 0L
    private var draining = false

    override fun nowMs(): Long = now

    override fun execute(task: Runnable) {
        ready.addLast(task)
        drain()
    }

    override fun schedule(delayMs: Long, task: Runnable): Cancellable {
        val t = Timed(now + delayMs, seq++, task)
        timers.add(t)
        return Cancellable { t.cancelled = true }
    }

    override fun isSchedulerThread(): Boolean = draining

    fun drain() {
        if (draining) return
        draining = true
        try {
            while (ready.isNotEmpty()) ready.removeFirst().run()
        } finally {
            draining = false
        }
    }

    /** Moves the clock forward by [ms], firing due timers in order. */
    fun advance(ms: Long) {
        val end = now + ms
        while (true) {
            timers.removeAll { it.cancelled }
            val next = timers.filter { it.at <= end }.minWithOrNull(compareBy<Timed>({ it.at }, { it.seq })) ?: break
            timers.remove(next)
            if (next.at > now) now = next.at
            execute(next.task)
        }
        now = end
    }

    /** Pending timer due times, relative to now (for asserting backoff). */
    fun pendingDelays(): List<Long> = timers.filter { !it.cancelled }.map { it.at - now }.sorted()
}

/** Records every batch and answers from a script (default: accept). */
internal class FakeTransport : Transport {
    val batches = ArrayList<List<Map<String, Any?>>>()
    val bodies = ArrayList<String>()
    private val script = ArrayDeque<SendResult>()
    var default: SendResult = SendResult.Ok

    fun then(vararg results: SendResult) = apply { script.addAll(results) }

    @Suppress("UNCHECKED_CAST")
    override fun send(body: String): SendResult {
        bodies.add(body)
        batches.add(Json.parse(body) as List<Map<String, Any?>>)
        return script.removeFirstOrNull() ?: default
    }

    val events: List<Map<String, Any?>> get() = batches.flatten()
}

internal class FakeProbe : Probe {
    var calls = 0
    var up = false
    override fun check(): Boolean {
        calls++
        return up
    }
}

internal class FakeConnectivity : Connectivity {
    var online: Boolean? = null
    private val listeners = ArrayList<(Boolean) -> Unit>()
    override fun isOnline(): Boolean? = online
    override fun subscribe(listener: (Boolean) -> Unit): () -> Unit {
        listeners.add(listener)
        return { listeners.remove(listener) }
    }
    fun emit(value: Boolean) {
        online = value
        listeners.toList().forEach { it(value) }
    }
}

internal class RecordingLogger : Logger {
    val debugs = ArrayList<String>()
    val warns = ArrayList<String>()
    override fun debug(message: String) {
        debugs.add(message)
    }
    override fun warn(message: String) {
        warns.add(message)
    }
}

/** Everything a test needs, wired the way InfoOverload.setup wires the real thing. */
internal class Harness(
    val storage: MemoryStorage = MemoryStorage(),
    val scheduler: FakeScheduler = FakeScheduler(),
    val transport: FakeTransport = FakeTransport(),
    val probe: FakeProbe = FakeProbe(),
    val connectivity: FakeConnectivity? = null,
    batchSize: Int = 20,
    maxQueueSize: Int = 1000,
    sessionTimeoutMs: Long = 30 * 60_000L,
    trackLifecycle: Boolean = true,
    deepLinkParams: List<String> = emptyList(),
    attribution: Boolean = true,
    idPrefix: String = "id",
) {
    val logger = RecordingLogger()
    private var ids = 0
    internal val client = Client(
        ClientConfig(
            batchSize = batchSize,
            flushIntervalMs = 5_000,
            maxQueueSize = maxQueueSize,
            sessionTimeoutMs = sessionTimeoutMs,
            trackLifecycle = trackLifecycle,
            deepLinkParams = deepLinkParams,
            attribution = attribution,
        ),
        ClientDeps(
            storage = storage,
            transport = transport,
            probe = probe,
            clock = scheduler,
            scheduler = scheduler,
            network = Executor { it.run() },
            connectivity = connectivity,
            context = EventContext("android", "2.4.0", "Android 14", "Google Pixel 8"),
            logger = logger,
            random = { 0.5 }, // retry delay x0.75, probe delay x1.0
            newId = { "$idPrefix-${++ids}" },
        ),
    )

    val events get() = transport.events
    internal fun queued(): List<QueuedEvent> = client.withQueue { it.events() }!!
    internal fun isOffline(): Boolean = client.withQueue { it.isOffline }!!
}
