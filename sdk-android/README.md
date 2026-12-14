# infoOverload for Android

Native Android SDK (Kotlin, works from Java too) for infoOverload. Same event model as the web and React Native SDKs, so Android shows up next to them in one project (break down by `platform`). No third-party dependencies besides the Kotlin standard library; minSdk 21.

## Installation

The SDK is **not on Maven Central yet**. Until it is, build it from this repository in one of two ways.

**Local Maven publish** (works with any Android Gradle Plugin version):

```sh
cd sdk-android
./gradlew :infooverload:publishToMavenLocal   # → ~/.m2/repository/com/infooverload/infooverload-android/0.1.0
```

```kotlin
// settings.gradle.kts of your app
dependencyResolutionManagement {
    repositories {
        google()
        mavenCentral()
        mavenLocal()
    }
}

// app/build.gradle.kts
dependencies {
    implementation("com.infooverload:infooverload-android:0.1.0")
}
```

**Local module** (your app uses Android Gradle Plugin 9 or newer, which compiles Kotlin by itself):

```kotlin
// settings.gradle.kts of your app
include(":infooverload")
project(":infooverload").projectDir = file("../infoOverload/sdk-android/infooverload")

// app/build.gradle.kts
dependencies {
    implementation(project(":infooverload"))
}
```

`./gradlew assembleRelease` in `sdk-android/` also produces `infooverload/build/outputs/aar/infooverload-release.aar` if you prefer to copy the file (then add `org.jetbrains.kotlin:kotlin-stdlib` yourself if your app isn't written in Kotlin).

## Quick start

Set it up once, in your `Application` subclass (register it with `android:name` in the manifest):

```kotlin
import com.infooverload.android.InfoOverload
import com.infooverload.android.Options

class App : Application() {
    override fun onCreate() {
        super.onCreate()
        InfoOverload.setup(
            this,
            writeKey = "wk_...",                      // Dashboard → Settings → API keys
            endpoint = "https://ingest.example.com",  // your nginx gateway
            options = Options(debug = BuildConfig.DEBUG),
        )
    }
}
```

Then from anywhere, on any thread:

```kotlin
InfoOverload.track("checkout_started", mapOf("items" to 3))
InfoOverload.screen("Checkout")                         // event `screen_view`, property `screen_name`
InfoOverload.identify("user-42", mapOf("plan" to "pro")) // after login: your user id, plus any properties you like
InfoOverload.setUserProperties(mapOf("plan" to "team"))  // later changes to the person (null clears a key)
InfoOverload.group("company", "acme", mapOf("name" to "Acme Inc"))
InfoOverload.reset()                                     // on logout
```

From Java: `InfoOverload.setup(this, "wk_...", "https://ingest.example.com", new Options.Builder().debug(true).build());` and `InfoOverload.track("checkout_started", props);`.

**Identifying people is up to you.** Use whatever id your system already has (database id, a hash of the email). The traits are free-form: send the keys that matter to your product (`plan`, `company`, `role`, `country`...) and each one shows up in the dashboard as a person property (`user.<key>`) for filters, breakdowns, cohorts and the People page.

None of the calls throw, block on I/O or wait for the network: they stamp the time, copy the properties and hand the rest to a background thread. Calls made before `setup()` are kept (up to 100) and replayed. `anonymousId()` and `userId()` return the current values; right after `setup()` they may wait a moment for saved state to load.

## Groups

Tie events to accounts, teams or workspaces, for B2B reports by company:

```kotlin
InfoOverload.group("company", "acme", mapOf("plan" to "enterprise", "seats" to 40))
InfoOverload.group("workspace", "ws_123")
InfoOverload.removeGroup("workspace")
```

- Every later event carries all current groups as `groups` (`{"company": "acme"}`), kept on the device across launches.
- Each `group()` call also records one event (`event_type` `group`, name `$group`) whose properties are the group's traits and whose `groups` holds only that group.
- The type must match `[a-z][a-z0-9_]{0,31}`, the key must be 1–200 characters (200 UTF-8 bytes, as the server counts), and at most 5 group types can be set at once. Calls that break these rules are ignored with a Logcat warning.
- `reset()` clears the groups along with the user.

Property values may be strings, numbers, booleans, `null`, lists, arrays, maps, enums (sent by name) and `Date`s (sent as RFC 3339). Anything else (and `NaN`/infinity) is dropped, with a message in Logcat when `debug` is on.

## Screens

Call `screen()` where a screen becomes visible, e.g. in `onResume()` of an activity or fragment, or from your navigation listener:

```kotlin
navController.addOnDestinationChangedListener { _, destination, _ ->
    InfoOverload.screen(destination.label?.toString() ?: "unknown")
}
```

## What it does for you

- **App lifecycle events** (disable with `trackLifecycle = false`): `app_opened` on launch and on every return from the background (`from_background: true|false`), and `app_backgrounded`. Foreground and background come from counting started activities (rotation is not a visit), so no AndroidX dependency is needed.
- **Offline-safe** (details below). Events are batched (20 events / 5 s by default) and sent from a background thread; when there's no network they are stored on the device and sent when it returns.
- **Survives being killed.** The unsent queue is saved when the app goes to the background (and a last send is attempted), while offline, and while the server is asking the SDK to back off. A crash while *online* can lose events from the last few seconds (they were only in memory).
- **Context:** `platform` (`android`), `os_version` (e.g. `Android 14`, as the React Native SDK reports it), `app_version` (your `versionName` unless you set `appVersion`), `device_model` (manufacturer and model, e.g. `Google Pixel 8`).
- **Deep links** (details below): `deep_link_opened` for each link that opens an activity, and the link's utm tags as the session's source.
- Sessions start after 30 minutes of inactivity (`sessionTimeoutMs`).

## Deep links and traffic sources

Nothing to set up: with `trackDeepLinks` on (the default) the SDK reads the `ACTION_VIEW` intent of each activity that opens, which covers custom schemes (`myapp://…`) and Android App Links once your manifest's intent filters are in place.

- **`deep_link_opened`** is recorded for the link that launched the app (`cold_start: true`) and for links that open an activity while the app runs or comes back from the background (`cold_start: false`). It carries `deep_link` (the link without its query string, e.g. `myapp://product/42`) and the link's `utm_source`, `utm_medium`, `utm_campaign`, `utm_term` and `utm_content`.
- **Single-top activities.** A link delivered to an activity that is already running arrives in `onNewIntent()`. Call `setIntent(intent)` there (most apps already do) and the SDK records it when the activity resumes, or pass it on yourself:

  ```kotlin
  override fun onNewIntent(intent: Intent) {
      super.onNewIntent(intent)
      setIntent(intent)   // the SDK picks it up in onResume
  }
  ```

- **The rest of the query string is dropped**, because links often carry sign-in or password reset tokens. Name the parameters you do want with `deepLinkParams = listOf("ref", "promo")`.
- **Session source.** A link with utm tags makes them the source of the current session: every later event in it carries them, including `app_opened` when the link launched the app. Break any report down by `utm_source` or `utm_campaign`, or use the Sessions report's "Source" view.
- **First source.** `initial_utm_source`, `initial_utm_medium` and `initial_utm_campaign` are kept on the device from a link in its first session and added to every event, for "which campaign brought this user".
- **Links the SDK doesn't see**: push notifications that don't open an activity with a VIEW intent, and deferred deep links (installed from a link, then opened from the Play Store) from Branch, AppsFlyer, Firebase or the Play Install Referrer. Pass them on yourself: `InfoOverload.trackDeepLink(uri, mapOf("provider" to "branch"))` (a `Uri` or a `String`). The Play Install Referrer is a bare query string, so pass `"?" + referrer`. One that arrives in the first session also sets the first source.
- `trackDeepLinks = false` stops reading activity intents (`trackDeepLink` still works); `attribution = false` stops adding sources to events.

```kotlin
// Play Install Referrer (com.android.installreferrer), once per install
InfoOverload.trackDeepLink("?" + details.installReferrer, mapOf("provider" to "install_referrer"))
```

## Offline

- **Going offline** is detected at once from `ConnectivityManager` or from a send that gets no response (no network, DNS failure, server down). From that moment events are written to the app's private storage (coalesced: one write per burst of events) and the SDK stops trying to send.
- **Checking for the network.** While offline the SDK probes `GET <endpoint>/healthz` at 10 s, then 15 s, 22 s … up to once a minute, so it costs almost nothing. It also checks right away when `ConnectivityManager` reports a network, when the app returns to the foreground, and when you call `flush()`.
- **Coming back.** As soon as the probe or the system says the network is back, stored events are sent, oldest first, in batches of up to 500. If the network turns out not to work (a captive portal), it goes straight back to offline mode.
- **Server trouble.** A 429 or 5xx answer keeps the events and retries with exponential backoff (up to a minute, or longer if the server sends `Retry-After`). A 400, 401, 403 or 413 answer drops that batch for good and logs a warning, since retrying can't fix it (check the write key).
- **Limit.** The queue holds `maxQueueSize` events (1000 by default); beyond that the oldest are dropped. Raise it if users can be offline for long stretches.
- Event timestamps are set when you call `track`, and each event has an `event_id` created once, so events delivered hours later still land at the right time and a resent batch is never counted twice.

## Options

| Option | Default | |
|---|---|---|
| `batchSize` | `20` | Send once this many events are queued (max 500). |
| `flushIntervalMs` | `5000` | Send queued events at least this often. |
| `maxQueueSize` | `1000` | Oldest events are dropped beyond this. |
| `sessionTimeoutMs` | 30 min | A new session starts after this much inactivity. |
| `appVersion` | your `versionName` | Stored as `context.app_version`. |
| `trackLifecycle` | `true` | `app_opened` / `app_backgrounded`. |
| `trackDeepLinks` | `true` | `deep_link_opened` from activity intents. |
| `deepLinkParams` | `[]` | Query parameters of deep links to keep besides utm_*. |
| `attribution` | `true` | Add the session's source and the first source (`initial_*`) to events. |
| `debug` | `false` | Log SDK activity to Logcat (tag `infoOverload`). |

## Permissions

The library's manifest adds both; nothing to declare yourself:

- `INTERNET`, to send events.
- `ACCESS_NETWORK_STATE`, to notice when the network comes back. If you remove it (`tools:node="remove"`), the SDK still works and finds the network with its probe.

Android 9+ blocks plain `http://` by default. Use an `https://` endpoint, or allow cleartext for your dev host with a network security config; otherwise every send looks like an outage and events stay queued.

## Privacy

- The SDK sends only what you pass it plus the context above. It reads no advertising id, Android id, IMEI, location, contacts or installed apps.
- The anonymous id is a random UUID made on the device and kept in the app's private storage; `reset()` replaces it. It is not shared with other apps and goes away when the app is uninstalled or its data cleared.
- Queued events are stored in the app's `noBackupFilesDir` (excluded from Auto Backup); identity and session live in a private SharedPreferences file named `com.infooverload.android`. If you use Auto Backup and don't want the anonymous id restored on a new device, exclude that file in your backup rules.
- Deep link query strings are dropped except utm_* and the parameters you list.
- `track` only stores what you send: don't put emails, names or other personal data in event properties unless your privacy policy covers it.

## ProGuard / R8

No rules needed: the SDK uses no reflection, serialization library or JNI, and its consumer rules file is empty. Minified apps work as is.

## Status

Covered by JVM unit tests (fake clock, scheduler, storage, network and connectivity) for the wire format, batching, retry and backoff, offline storage and probing, sessions, identity, groups and deep link attribution, plus tests of the HTTP transport against a local server. It has **not yet been run inside a real app on a device or emulator**, so try it in a debug build before relying on it.
