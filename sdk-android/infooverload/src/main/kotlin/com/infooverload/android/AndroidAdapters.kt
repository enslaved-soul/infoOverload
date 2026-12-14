package com.infooverload.android

import android.app.Activity
import android.app.Application
import android.content.Context
import android.content.Intent
import android.content.SharedPreferences
import android.content.pm.PackageManager
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.os.Build
import android.os.Bundle
import android.util.Log
import com.infooverload.android.internal.Client
import com.infooverload.android.internal.Connectivity
import com.infooverload.android.internal.EventContext
import com.infooverload.android.internal.Keys
import com.infooverload.android.internal.Logger
import com.infooverload.android.internal.Storage
import java.io.File
import java.util.WeakHashMap

internal const val TAG = "infoOverload"

internal class AndroidLogger(private val debug: Boolean) : Logger {
    override fun debug(message: String) {
        if (debug) Log.d(TAG, message)
    }

    override fun warn(message: String) {
        Log.w(TAG, message)
    }
}

/**
 * Identity, session and groups live in SharedPreferences; the queue's segments are files in noBackupFilesDir
 * (they can be up to ~100 events each and change often, which suits files better than one prefs XML).
 * Only used on the SDK's background thread, and opened lazily there so setup() does no disk I/O.
 */
internal class AndroidStorage(context: Context) : Storage {
    private val app = context.applicationContext ?: context
    private val prefs: SharedPreferences by lazy { app.getSharedPreferences("com.infooverload.android", Context.MODE_PRIVATE) }
    private val dir: File by lazy { File(app.noBackupFilesDir, "infooverload").apply { mkdirs() } }

    private fun isFile(key: String) = key.startsWith("${Keys.QUEUE}:")
    private fun file(key: String) = File(dir, key.replace(':', '_'))

    override fun getItem(key: String): String? {
        if (!isFile(key)) return prefs.getString(key, null)
        val f = file(key)
        return try {
            if (f.exists()) f.readText(Charsets.UTF_8) else null
        } catch (e: Exception) {
            null
        }
    }

    override fun setItem(key: String, value: String) {
        if (!isFile(key)) {
            prefs.edit().putString(key, value).apply()
            return
        }
        try {
            // Write then rename, so a kill mid-write leaves the old segment rather than half a file.
            val f = file(key)
            val tmp = File(dir, f.name + ".tmp")
            tmp.writeText(value, Charsets.UTF_8)
            if (!tmp.renameTo(f)) {
                f.delete()
                tmp.renameTo(f)
            }
        } catch (e: Exception) {
            Log.w(TAG, "could not save queued events: $e")
        }
    }

    override fun removeItem(key: String) {
        if (!isFile(key)) {
            prefs.edit().remove(key).apply()
            return
        }
        file(key).delete()
    }
}

/** ConnectivityManager as the SDK's online/offline hint. Requires ACCESS_NETWORK_STATE (in the library manifest). */
internal class AndroidConnectivity(context: Context) : Connectivity {
    private val cm = context.applicationContext.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager?

    @Suppress("DEPRECATION")
    override fun isOnline(): Boolean? {
        val cm = cm ?: return null
        return try {
            if (Build.VERSION.SDK_INT >= 23) {
                val caps = cm.getNetworkCapabilities(cm.activeNetwork ?: return false) ?: return false
                caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            } else {
                cm.activeNetworkInfo?.isConnected == true
            }
        } catch (e: Exception) {
            null // missing permission or a vendor bug: unknown, let sends decide
        }
    }

    override fun subscribe(listener: (Boolean) -> Unit): () -> Unit {
        val cm = cm ?: return {}
        val callback = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) = listener(true)
            override fun onLost(network: Network) = listener(isOnline() ?: false)
        }
        try {
            if (Build.VERSION.SDK_INT >= 24) {
                cm.registerDefaultNetworkCallback(callback)
            } else {
                val request = NetworkRequest.Builder().addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET).build()
                cm.registerNetworkCallback(request, callback)
            }
        } catch (e: Exception) {
            Log.w(TAG, "can't watch connectivity ($e); offline is still detected from failed sends")
            return {}
        }
        val unsubscribe: () -> Unit = {
            try {
                cm.unregisterNetworkCallback(callback)
            } catch (e: Exception) {
                // already unregistered
            }
        }
        return unsubscribe
    }
}

internal fun hasPermission(context: Context, permission: String): Boolean = try {
    context.checkCallingOrSelfPermission(permission) == PackageManager.PERMISSION_GRANTED
} catch (e: Exception) {
    false
}

internal fun deviceContext(context: Context, appVersion: String?): EventContext {
    val version = appVersion ?: try {
        @Suppress("DEPRECATION")
        context.packageManager.getPackageInfo(context.packageName, 0).versionName
    } catch (e: Exception) {
        null
    }
    return EventContext(
        platform = "android",
        appVersion = version.orEmpty(),
        // "Android 14", as the React Native SDK reports it, so both group together in breakdowns.
        osVersion = Build.VERSION.RELEASE?.takeIf { it.isNotEmpty() }?.let { "Android $it" } ?: "Android API ${Build.VERSION.SDK_INT}",
        deviceModel = "${Build.MANUFACTURER.orEmpty()} ${Build.MODEL.orEmpty()}".trim(),
    )
}

/**
 * Foreground/background from started-activity counts (no androidx.lifecycle), plus deep links from activity intents.
 * All callbacks arrive on the main thread, so this state needs no locking.
 */
internal class LifecycleTracker(
    private val client: Client,
    private val trackDeepLinks: Boolean,
) : Application.ActivityLifecycleCallbacks {
    private var started = 0
    private var everForeground = false
    private var changingConfig = false
    private var pendingLink: String? = null
    /** The intent each live activity was last checked with, so a link is recorded once per delivery. */
    private val seen = WeakHashMap<Activity, Intent?>()

    override fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?) {
        val intent = activity.intent
        seen[activity] = intent
        // Recreated (rotation, process restore): the link was recorded when the activity was first created.
        if (savedInstanceState != null || !trackDeepLinks) return
        val link = linkOf(intent) ?: return
        if (started == 0) pendingLink = link else client.deepLinkOpened(link)
    }

    override fun onActivityStarted(activity: Activity) {
        if (started++ > 0) return
        if (changingConfig) {
            changingConfig = false // the same screen again after a rotation: not a new visit
            return
        }
        val link = pendingLink
        pendingLink = null
        client.appForegrounded(fromBackground = everForeground, linkUrl = link, coldStart = !everForeground)
        everForeground = true
    }

    override fun onActivityResumed(activity: Activity) {
        if (!trackDeepLinks) return
        // An activity that called setIntent() from onNewIntent(): a link delivered while it was already running.
        val intent = activity.intent
        if (seen.containsKey(activity) && seen[activity] === intent) return
        seen[activity] = intent
        linkOf(intent)?.let { client.deepLinkOpened(it) }
    }

    override fun onActivityStopped(activity: Activity) {
        if (started > 0) started--
        if (started > 0) return
        if (activity.isChangingConfigurations) {
            changingConfig = true
            return
        }
        client.appBackgrounded()
    }

    override fun onActivityDestroyed(activity: Activity) {
        seen.remove(activity)
    }

    override fun onActivityPaused(activity: Activity) = Unit
    override fun onActivitySaveInstanceState(activity: Activity, outState: Bundle) = Unit

    private fun linkOf(intent: Intent?): String? {
        if (intent == null || intent.action != Intent.ACTION_VIEW) return null
        // Reopened from Recents: Android hands back the original intent, which isn't a new link.
        if (intent.flags and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY != 0) return null
        return intent.dataString?.takeIf { it.isNotEmpty() }
    }
}
