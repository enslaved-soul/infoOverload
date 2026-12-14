package com.infooverload.android.internal

import java.util.concurrent.Executor

/**
 * Plain-Kotlin seams between the SDK logic and the platform. Android supplies real implementations
 * (SharedPreferences and files, HttpURLConnection, an executor thread, ConnectivityManager); the JVM
 * unit tests supply fakes with a virtual clock.
 */

internal fun interface Clock {
    fun nowMs(): Long
}

internal fun interface Cancellable {
    fun cancel()
}

/**
 * Runs the SDK's work on one serial thread. Everything that touches SDK state runs through [execute],
 * so the state itself needs no locks.
 */
internal interface Scheduler {
    fun execute(task: Runnable)
    fun schedule(delayMs: Long, task: Runnable): Cancellable
    fun isSchedulerThread(): Boolean
}

/** Synchronous key-value storage, only ever used from the scheduler thread. */
internal interface Storage {
    fun getItem(key: String): String?
    fun setItem(key: String, value: String)
    fun removeItem(key: String)
}

internal class MemoryStorage : Storage {
    val data = LinkedHashMap<String, String>()
    override fun getItem(key: String): String? = data[key]
    override fun setItem(key: String, value: String) {
        data[key] = value
    }
    override fun removeItem(key: String) {
        data.remove(key)
    }
}

/**
 * Ok: accepted. Drop: rejected for good (bad key, malformed, too large). Retry: reachable but not accepted
 * right now (5xx, 429), back off. Offline: no HTTP response at all, so store events and wait for connectivity.
 */
internal sealed class SendResult {
    object Ok : SendResult()
    data class Drop(val status: Int) : SendResult()
    data class Retry(val retryAfterMs: Long? = null) : SendResult()
    object Offline : SendResult()
}

/** Sends one JSON array body to POST /v1/batch. Called on the network thread; may block. */
internal fun interface Transport {
    fun send(body: String): SendResult
}

/** Cheap reachability check used while offline; true once the ingestor answers anything. May block. */
internal fun interface Probe {
    fun check(): Boolean
}

/** Device connectivity signal. "Online" is a hint only: sending or probing confirms it. */
internal interface Connectivity {
    /** Current state, or null when not known. */
    fun isOnline(): Boolean?
    /** Calls back on every change, on any thread. Returns an unsubscribe function. */
    fun subscribe(listener: (Boolean) -> Unit): () -> Unit
}

internal interface Logger {
    /** Only shown with Options.debug. */
    fun debug(message: String)
    /** Misuse or rejected data; always shown. */
    fun warn(message: String)
}

internal data class EventContext(
    val platform: String,
    val appVersion: String,
    val osVersion: String,
    val deviceModel: String,
)

internal class ClientConfig(
    val batchSize: Int = 20,
    val flushIntervalMs: Long = 5_000,
    val maxQueueSize: Int = 1_000,
    val sessionTimeoutMs: Long = 30 * 60_000L,
    val trackLifecycle: Boolean = true,
    val attribution: Boolean = true,
    val deepLinkParams: List<String> = emptyList(),
)

internal class ClientDeps(
    val storage: Storage,
    val transport: Transport,
    val probe: Probe?,
    val clock: Clock,
    val scheduler: Scheduler,
    /** Where blocking HTTP calls run, so the scheduler thread never waits on the network. */
    val network: Executor,
    val connectivity: Connectivity?,
    val context: EventContext,
    val logger: Logger,
    val random: () -> Double = { Math.random() },
    val newId: () -> String = { java.util.UUID.randomUUID().toString() },
    val probeIntervalMs: Long = 10_000,
)
