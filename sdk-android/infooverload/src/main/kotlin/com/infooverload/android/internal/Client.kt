package com.infooverload.android.internal

import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit

/** Every key the SDK persists (same names as sdk-core and sdk-react-native). */
internal object Keys {
    private const val PREFIX = "infooverload:"
    const val ANON_ID = "${PREFIX}anon_id"
    const val USER_ID = "${PREFIX}user_id"
    const val SESSION = "${PREFIX}session"
    const val QUEUE = "${PREFIX}queue"
    const val GROUPS = "${PREFIX}groups"
    const val TOUCH = "${PREFIX}touch"
    const val FIRST_TOUCH = "${PREFIX}first_touch"
}

internal const val MAX_GROUPS = 5
internal const val MAX_GROUP_KEY_BYTES = 200
private val GROUP_TYPE = Regex("^[a-z][a-z0-9_]{0,31}$")

/**
 * The whole SDK minus Android: identity, groups, sessions, attribution and the queue.
 *
 * Thread-safe: every public method may be called from any thread. It reads the clock and copies the properties
 * on the caller's thread (so the event keeps the time it happened and the caller may reuse its map), then hands
 * the rest to the scheduler thread, which owns all state. Nothing here throws into the caller.
 */
internal class Client(private val config: ClientConfig, private val deps: ClientDeps) {
    private val log = deps.logger
    private val storage = deps.storage
    private val scheduler = deps.scheduler
    private val clock = deps.clock

    // Owned by the scheduler thread.
    private lateinit var queue: EventQueue
    private lateinit var session: SessionManager
    private var anonId = ""
    private var userId = ""
    private val groups = LinkedHashMap<String, String>()
    private var touch: Touch? = null
    private var first: Touch? = null
    private val contextJson: String = Json.stringify(
        linkedMapOf(
            "platform" to deps.context.platform,
            "app_version" to deps.context.appVersion,
            "os_version" to deps.context.osVersion,
            "device_model" to deps.context.deviceModel,
        ),
    )

    private class Touch(val session: String, val props: Map<String, Any?>)

    init {
        post("start") { start() }
    }

    private fun start() {
        // A device that already has an identity but no first source predates attribution: its first source is unknown.
        val existingInstall = storage.getItem(Keys.ANON_ID) != null
        anonId = storage.getItem(Keys.ANON_ID) ?: newAnonId()
        userId = storage.getItem(Keys.USER_ID) ?: ""
        Json.parseObject(storage.getItem(Keys.GROUPS))?.forEach { (k, v) ->
            if (GROUP_TYPE.matches(k) && v is String && v.isNotEmpty() && groups.size < MAX_GROUPS) groups[k] = v
        }
        session = SessionManager(storage, Keys.SESSION, config.sessionTimeoutMs, deps.newId)
        queue = EventQueue(
            transport = deps.transport,
            probe = deps.probe,
            connectivity = deps.connectivity,
            scheduler = scheduler,
            network = deps.network,
            clock = clock,
            random = deps.random,
            store = QueueStore(storage, Keys.QUEUE),
            log = log,
            batchSize = config.batchSize,
            flushIntervalMs = config.flushIntervalMs,
            maxQueueSize = config.maxQueueSize,
            probeIntervalMs = deps.probeIntervalMs,
        )
        if (existingInstall && storage.getItem(Keys.FIRST_TOUCH) == null) saveFirst(Touch("", emptyMap()))
        queue.start()
    }

    // ---- public API (any thread) ----

    fun track(eventName: String?, props: Map<String, Any?>?) = guard("track") {
        if (eventName.isNullOrEmpty()) {
            log.debug("track called without an event name, ignoring")
            return@guard
        }
        val t = clock.nowMs()
        val p = clean(props, eventName)
        post("track") { enqueue("track", eventName, p, t) }
    }

    /** Stored as event `screen_view` with a `screen_name` property, like the React Native SDK. */
    fun screen(name: String?, props: Map<String, Any?>?) = guard("screen") {
        if (name.isNullOrEmpty()) {
            log.debug("screen called without a name, ignoring")
            return@guard
        }
        val t = clock.nowMs()
        val p = LinkedHashMap<String, Any?>().apply {
            put("screen_name", name)
            putAll(clean(props, "screen_view"))
        }
        post("screen") { enqueue("screen", "screen_view", p, t) }
    }

    fun identify(id: String?, traits: Map<String, Any?>?) = guard("identify") {
        if (id.isNullOrEmpty()) {
            log.debug("identify called without a user id, ignoring")
            return@guard
        }
        val t = clock.nowMs()
        val p = clean(traits, "identify")
        post("identify") {
            userId = id
            storage.setItem(Keys.USER_ID, id)
            enqueue("identify", "identify", p, t)
        }
    }

    fun setUserProperties(props: Map<String, Any?>?) = guard("setUserProperties") {
        if (props.isNullOrEmpty()) {
            log.debug("setUserProperties called without properties, ignoring")
            return@guard
        }
        val t = clock.nowMs()
        val p = clean(props, "identify")
        post("setUserProperties") { enqueue("identify", "identify", p, t) }
    }

    /**
     * Ties this and every later event to a group (company, team, workspace...). Records one `$group` event carrying
     * the group's [traits] and only this group.
     */
    fun group(type: String?, key: String?, traits: Map<String, Any?>?) = guard("group") {
        if (type == null || !GROUP_TYPE.matches(type)) {
            log.warn("group: type \"$type\" must match [a-z][a-z0-9_]{0,31}, ignoring")
            return@guard
        }
        if (key.isNullOrEmpty() || key.toByteArray(Charsets.UTF_8).size > MAX_GROUP_KEY_BYTES) {
            log.warn("group: key for \"$type\" must be 1-$MAX_GROUP_KEY_BYTES characters, ignoring")
            return@guard
        }
        val t = clock.nowMs()
        val p = clean(traits, "\$group")
        post("group") {
            if (!groups.containsKey(type) && groups.size >= MAX_GROUPS) {
                log.warn("group: at most $MAX_GROUPS group types; remove one first. Ignoring \"$type\"")
                return@post
            }
            groups[type] = key
            saveGroups()
            enqueue("group", "\$group", p, t, mapOf(type to key))
        }
    }

    fun removeGroup(type: String?) = guard("removeGroup") {
        if (type.isNullOrEmpty()) return@guard
        post("removeGroup") {
            if (groups.remove(type) != null) saveGroups()
        }
    }

    /** Clears the user and groups and starts a fresh anonymous identity and session, e.g. on logout. */
    fun reset() = guard("reset") {
        post("reset") {
            userId = ""
            storage.removeItem(Keys.USER_ID)
            anonId = newAnonId()
            session.reset()
            groups.clear()
            storage.removeItem(Keys.GROUPS)
        }
    }

    fun flush() = guard("flush") { post("flush") { queue.flush() } }

    /**
     * Records a deep link the SDK can't see by itself (push notification, deferred deep link). Its utm_* tags become
     * the session's source, and the device's first source when it is still the first session.
     */
    fun trackDeepLink(url: String?, props: Map<String, Any?>?) = guard("trackDeepLink") {
        val link = parseDeepLink(url, config.deepLinkParams)
        if (link == null) {
            log.debug("trackDeepLink called without a URL, ignoring")
            return@guard
        }
        val t = clock.nowMs()
        val p = clean(props, "deep_link_opened")
        post("trackDeepLink") {
            credit(link, t)
            recordLink(link, p, t)
        }
    }

    fun anonymousId(): String = query("") { anonId }
    fun userId(): String = query("") { userId }

    // ---- lifecycle (called by the Android adapter, on the main thread) ----

    /**
     * The app came to the foreground. A link that opened it is credited first, so `app_opened` carries its source,
     * then recorded with cold_start.
     */
    fun appForegrounded(fromBackground: Boolean, linkUrl: String?, coldStart: Boolean) = guard("foreground") {
        val t = clock.nowMs()
        val link = linkUrl?.let { parseDeepLink(it, config.deepLinkParams) }
        post("foreground") {
            if (link != null) credit(link, t)
            if (config.trackLifecycle) {
                enqueue("track", "app_opened", mapOf("from_background" to fromBackground), t)
            }
            if (link != null) recordLink(link, mapOf("cold_start" to coldStart), t)
            if (fromBackground) {
                queue.resetBackoff() // we may have been offline a while; don't wait out the retry timer
                queue.checkConnection() // and don't wait out the probe timer either
                queue.flush()
            }
        }
    }

    /** A link opened while the app is in the foreground. */
    fun deepLinkOpened(linkUrl: String) = guard("deepLink") {
        val link = parseDeepLink(linkUrl, config.deepLinkParams) ?: return@guard
        val t = clock.nowMs()
        post("deepLink") {
            credit(link, t)
            recordLink(link, mapOf("cold_start" to false), t)
        }
    }

    /** Apps are frozen or killed soon after backgrounding: persist the queue (survives a kill) and try a last send. */
    fun appBackgrounded() = guard("background") {
        val t = clock.nowMs()
        post("background") {
            if (config.trackLifecycle) enqueue("track", "app_backgrounded", emptyMap(), t)
            queue.persist()
            queue.flush()
        }
    }

    /** Stops timers and listeners; queued events are persisted and sent on the next launch. */
    fun shutdown() = guard("shutdown") {
        post("shutdown") {
            queue.stop()
            queue.persist()
        }
    }

    /** For tests: run [block] on the scheduler thread with the queue. */
    internal fun <T> withQueue(block: (EventQueue) -> T): T? = query(null) { block(queue) }

    // ---- scheduler thread ----

    private fun enqueue(
        type: String,
        name: String,
        props: Map<String, Any?>,
        timeMs: Long,
        groupsOverride: Map<String, String>? = null,
    ) {
        val sessionId = session.touch(timeMs)
        // Identify and group events describe the person or the group, so they don't get the session's source.
        val extra = if (type == "identify" || type == "group") emptyMap() else sessionProps(sessionId)
        val merged = if (extra.isEmpty()) props else LinkedHashMap(extra).apply { putAll(props) }
        val g = groupsOverride ?: groups
        val id = deps.newId()

        val sb = StringBuilder(256 + contextJson.length)
        sb.append("{\"event_id\":")
        Json.quote(sb, id)
        sb.append(",\"event_type\":")
        Json.quote(sb, type)
        sb.append(",\"event_name\":")
        Json.quote(sb, name)
        sb.append(",\"time_stamp\":")
        Json.quote(sb, formatTimestamp(timeMs))
        sb.append(",\"user_id\":")
        Json.quote(sb, userId)
        sb.append(",\"anon_id\":")
        Json.quote(sb, anonId)
        sb.append(",\"session_id\":")
        Json.quote(sb, sessionId)
        sb.append(",\"context\":").append(contextJson)
        sb.append(",\"props\":")
        Json.write(sb, merged)
        if (g.isNotEmpty()) {
            sb.append(",\"groups\":")
            Json.write(sb, g)
        }
        sb.append('}')
        val json = sb.toString()
        log.debug("queued $json")
        queue.enqueue(QueuedEvent(id, json))
    }

    private fun recordLink(link: DeepLink, props: Map<String, Any?>, t: Long) {
        val p = LinkedHashMap<String, Any?>()
        p["deep_link"] = link.link
        p.putAll(link.params)
        p.putAll(props)
        enqueue("track", "deep_link_opened", p, t)
    }

    /** A link with utm_* tags becomes the current session's source. */
    private fun credit(link: DeepLink, t: Long) {
        val utm = utmOf(link.params)
        if (!config.attribution || utm.isEmpty()) return
        val sessionId = session.touch(t)
        val tch = Touch(sessionId, utm)
        touch = tch
        storage.setItem(Keys.TOUCH, encodeTouch(tch))
        // Still the device's first session, with no source yet (e.g. a deferred link reported after launch).
        val f = loadFirst()
        if (f == null || (f.session == sessionId && f.props.isEmpty())) saveFirst(Touch(sessionId, firstTouch(utm)))
    }

    /** The session's source (utm_* of the link that opened it) and the device's first one (initial_*). */
    private fun sessionProps(sessionId: String): Map<String, Any?> {
        if (!config.attribution) return emptyMap()
        var tch = touch
        if (tch == null || tch.session != sessionId) {
            val stored = decodeTouch(storage.getItem(Keys.TOUCH))
            tch = Touch(sessionId, if (stored != null && stored.session == sessionId) stored.props else emptyMap())
            touch = tch
        }
        val f = loadFirst() ?: saveFirst(Touch(sessionId, firstTouch(tch.props)))
        if (f.props.isEmpty() && tch.props.isEmpty()) return emptyMap()
        return LinkedHashMap(f.props).apply { putAll(tch.props) }
    }

    private fun loadFirst(): Touch? {
        if (first == null) first = decodeTouch(storage.getItem(Keys.FIRST_TOUCH))
        return first
    }

    private fun saveFirst(t: Touch): Touch {
        first = t
        storage.setItem(Keys.FIRST_TOUCH, encodeTouch(t))
        return t
    }

    private fun encodeTouch(t: Touch) = Json.stringify(linkedMapOf("session" to t.session, "props" to t.props))

    @Suppress("UNCHECKED_CAST")
    private fun decodeTouch(raw: String?): Touch? {
        val obj = Json.parseObject(raw) ?: return null
        val props = obj["props"] as? Map<String, Any?> ?: return null
        return Touch(obj["session"] as? String ?: "", props)
    }

    private fun saveGroups() {
        if (groups.isEmpty()) storage.removeItem(Keys.GROUPS) else storage.setItem(Keys.GROUPS, Json.stringify(groups))
    }

    private fun newAnonId(): String {
        val id = deps.newId()
        storage.setItem(Keys.ANON_ID, id)
        return id
    }

    // ---- plumbing ----

    private fun clean(props: Map<String, Any?>?, event: String): Map<String, Any?> =
        sanitizeProps(props) { path -> log.debug("$event: dropped property \"$path\", its value can't be sent as JSON") }

    private inline fun guard(what: String, block: () -> Unit) {
        try {
            block()
        } catch (t: Throwable) {
            log.warn("$what failed: $t")
        }
    }

    private fun post(what: String, block: () -> Unit) {
        try {
            scheduler.execute {
                try {
                    block()
                } catch (t: Throwable) {
                    log.warn("$what failed: $t")
                }
            }
        } catch (t: Throwable) {
            log.warn("$what not scheduled: $t") // executor shut down
        }
    }

    /** Runs [block] on the scheduler thread and waits for it (briefly), so reads see every earlier call. */
    private fun <T> query(fallback: T, block: () -> T): T {
        return try {
            if (scheduler.isSchedulerThread()) return block()
            val task = FutureTask(block)
            scheduler.execute(task)
            task.get(2, TimeUnit.SECONDS)
        } catch (t: Throwable) {
            fallback
        }
    }
}
