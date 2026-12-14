package com.infooverload.android

import android.Manifest
import android.app.Application
import android.content.Context
import android.net.Uri
import android.util.Log
import com.infooverload.android.internal.Client
import com.infooverload.android.internal.ClientConfig
import com.infooverload.android.internal.ClientDeps
import com.infooverload.android.internal.ExecutorScheduler
import com.infooverload.android.internal.HttpProbe
import com.infooverload.android.internal.HttpTransport
import com.infooverload.android.internal.MAX_EVENTS_PER_REQUEST
import com.infooverload.android.internal.WallClock
import com.infooverload.android.internal.networkExecutor

/**
 * SDK settings. Kotlin: `Options(debug = true)`. Java: `new Options.Builder().debug(true).build()`.
 */
public data class Options(
    /** Send once this many events are queued. Default 20 (at most 500). */
    val batchSize: Int = 20,
    /** Send queued events at least this often. Default 5000 ms. */
    val flushIntervalMs: Long = 5_000,
    /** Oldest events are dropped beyond this. Default 1000. */
    val maxQueueSize: Int = 1_000,
    /** A new session starts after this much inactivity. Default 30 minutes. */
    val sessionTimeoutMs: Long = 30 * 60_000L,
    /** Stored as context.app_version. Default: the app's versionName. */
    val appVersion: String? = null,
    /** Record `app_opened` (with `from_background`) and `app_backgrounded`. Default true. */
    val trackLifecycle: Boolean = true,
    /** Record `deep_link_opened` for ACTION_VIEW intents that open an activity, and credit the session to their utm_* tags. Default true. */
    val trackDeepLinks: Boolean = true,
    /** Query parameters of deep links to record besides utm_* (e.g. listOf("ref")). The rest is dropped. */
    val deepLinkParams: List<String> = emptyList(),
    /** Add the session's utm_* source and the device's first one (initial_utm_*) to events. Default true. */
    val attribution: Boolean = true,
    /** Log SDK activity to Logcat (tag "infoOverload"). Default false. */
    val debug: Boolean = false,
) {
    /** Builder for Java callers. */
    public class Builder {
        private var o = Options()
        public fun batchSize(v: Int): Builder = apply { o = o.copy(batchSize = v) }
        public fun flushIntervalMs(v: Long): Builder = apply { o = o.copy(flushIntervalMs = v) }
        public fun maxQueueSize(v: Int): Builder = apply { o = o.copy(maxQueueSize = v) }
        public fun sessionTimeoutMs(v: Long): Builder = apply { o = o.copy(sessionTimeoutMs = v) }
        public fun appVersion(v: String?): Builder = apply { o = o.copy(appVersion = v) }
        public fun trackLifecycle(v: Boolean): Builder = apply { o = o.copy(trackLifecycle = v) }
        public fun trackDeepLinks(v: Boolean): Builder = apply { o = o.copy(trackDeepLinks = v) }
        public fun deepLinkParams(v: List<String>): Builder = apply { o = o.copy(deepLinkParams = v) }
        public fun attribution(v: Boolean): Builder = apply { o = o.copy(attribution = v) }
        public fun debug(v: Boolean): Builder = apply { o = o.copy(debug = v) }
        public fun build(): Options = o
    }
}

/**
 * infoOverload for Android. Call [setup] once in `Application.onCreate`, then the other methods from any thread.
 * None of them throw or do I/O on the calling thread; events are sent in batches from a background thread.
 */
public object InfoOverload {
    private const val MAX_PENDING = 100

    @Volatile private var client: Client? = null
    private val pending = ArrayList<(Client) -> Unit>()

    /**
     * Starts the SDK. [writeKey] comes from Dashboard → Settings → API keys; [endpoint] is your ingest URL
     * (e.g. https://ingest.example.com). Calls made before setup are kept (up to 100) and replayed.
     */
    @JvmStatic
    @JvmOverloads
    public fun setup(context: Context, writeKey: String, endpoint: String, options: Options = Options()) {
        try {
            synchronized(this) {
                if (client != null) {
                    Log.w(TAG, "setup() called more than once; keeping the first configuration")
                    return
                }
                if (writeKey.isBlank() || endpoint.isBlank()) {
                    Log.e(TAG, "setup() needs a writeKey and an endpoint; the SDK is disabled")
                    return
                }
                val app = context.applicationContext ?: context
                val clock = WallClock
                val logger = AndroidLogger(options.debug)
                val connectivity = if (hasPermission(app, Manifest.permission.ACCESS_NETWORK_STATE)) AndroidConnectivity(app) else null
                val c = Client(
                    ClientConfig(
                        batchSize = options.batchSize.coerceIn(1, MAX_EVENTS_PER_REQUEST),
                        flushIntervalMs = options.flushIntervalMs.coerceAtLeast(250L),
                        maxQueueSize = options.maxQueueSize.coerceAtLeast(1),
                        sessionTimeoutMs = options.sessionTimeoutMs.coerceAtLeast(1_000L),
                        trackLifecycle = options.trackLifecycle,
                        attribution = options.attribution,
                        deepLinkParams = options.deepLinkParams.toList(),
                    ),
                    ClientDeps(
                        storage = AndroidStorage(app),
                        transport = HttpTransport(endpoint, writeKey.trim(), clock),
                        probe = HttpProbe(endpoint),
                        clock = clock,
                        scheduler = ExecutorScheduler(),
                        network = networkExecutor(),
                        connectivity = connectivity,
                        context = deviceContext(app, options.appVersion),
                        logger = logger,
                    ),
                )
                (app as? Application)?.registerActivityLifecycleCallbacks(LifecycleTracker(c, options.trackDeepLinks))
                    ?: Log.w(TAG, "setup() without an Application context: lifecycle events and background flushes are off")
                client = c
                pending.forEach { it(c) }
                pending.clear()
            }
        } catch (t: Throwable) {
            Log.e(TAG, "setup() failed; the SDK is disabled", t)
        }
    }

    /** Records an event. [props] values may be strings, numbers, booleans, null, lists, maps or dates. */
    @JvmStatic
    @JvmOverloads
    public fun track(eventName: String, props: Map<String, Any?> = emptyMap()) {
        call { it.track(eventName, props) }
    }

    /** Records a screen view: event `screen_view` with property `screen_name`. */
    @JvmStatic
    @JvmOverloads
    public fun screen(name: String, props: Map<String, Any?> = emptyMap()) {
        call { it.screen(name, props) }
    }

    /**
     * Associates this and later events with a known user, e.g. after login. [traits] are properties of the person
     * (plan, company, ...), shown as `user.<key>` in the dashboard.
     */
    @JvmStatic
    @JvmOverloads
    public fun identify(userId: String, traits: Map<String, Any?> = emptyMap()) {
        call { it.identify(userId, traits) }
    }

    /** Sets or updates properties of the current person without changing who they are. A null value clears one. */
    @JvmStatic
    public fun setUserProperties(props: Map<String, Any?>) {
        call { it.setUserProperties(props) }
    }

    /**
     * Ties this and every later event to a group, e.g. `group("company", "acme", mapOf("plan" to "pro"))`.
     * [type] must match `[a-z][a-z0-9_]{0,31}`, [key] is 1–200 characters; at most 5 group types at once.
     */
    @JvmStatic
    @JvmOverloads
    public fun group(type: String, key: String, traits: Map<String, Any?> = emptyMap()) {
        call { it.group(type, key, traits) }
    }

    /** Stops adding the group of this type to later events. */
    @JvmStatic
    public fun removeGroup(type: String) {
        call { it.removeGroup(type) }
    }

    /**
     * Records a deep link the SDK doesn't see by itself: a push notification's link, or a deferred deep link
     * (Branch, AppsFlyer, the Play Install Referrer as `"?" + referrer`). Its utm_* tags become the session's source.
     */
    @JvmStatic
    @JvmOverloads
    public fun trackDeepLink(uri: Uri, props: Map<String, Any?> = emptyMap()) {
        call { it.trackDeepLink(uri.toString(), props) }
    }

    /** Same as [trackDeepLink] with a URL string. */
    @JvmStatic
    @JvmOverloads
    public fun trackDeepLink(url: String, props: Map<String, Any?> = emptyMap()) {
        call { it.trackDeepLink(url, props) }
    }

    /** Clears the user and groups and starts a new anonymous id and session, e.g. on logout. */
    @JvmStatic
    public fun reset() {
        call { it.reset() }
    }

    /** Sends queued events now (in the background). */
    @JvmStatic
    public fun flush() {
        call { it.flush() }
    }

    /** The device's anonymous id. "" before setup. May wait briefly for saved state right after setup. */
    @JvmStatic
    public fun anonymousId(): String = client?.anonymousId() ?: ""

    /** The id passed to [identify], or "" when anonymous. */
    @JvmStatic
    public fun userId(): String = client?.userId() ?: ""

    private fun call(fn: (Client) -> Unit) {
        try {
            val c = client ?: synchronized(this) {
                client ?: run {
                    if (pending.size < MAX_PENDING) pending.add(fn)
                    return
                }
            }
            fn(c)
        } catch (t: Throwable) {
            Log.w(TAG, "call failed: $t")
        }
    }
}
