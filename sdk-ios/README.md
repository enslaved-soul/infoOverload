# InfoOverload (iOS / macOS)

Native Swift SDK for infoOverload, for iOS 14+ and macOS 12+ (UIKit, SwiftUI and AppKit apps). Same event model as the web and React Native SDKs, so native, web and React Native apps show up side by side in one project (break down by `platform`). No third-party dependencies.

**Install with Swift Package Manager.** The package lives in the `sdk-ios/` folder of [the infoOverload repository](https://github.com/enslaved-soul/infoOverload), not at its root. Swift Package Manager only resolves a remote package whose `Package.swift` is at the root of the repository, so adding `https://github.com/enslaved-soul/infoOverload` as a package URL does **not** work. Use the package from a local checkout instead:

```sh
git clone https://github.com/enslaved-soul/infoOverload.git   # or add it as a git submodule of your app
```

- **Xcode:** File → Add Package Dependencies… → Add Local… → choose `infoOverload/sdk-ios`, then add the `InfoOverload` library to your app target.
- **Package.swift:**

  ```swift
  dependencies: [.package(path: "../infoOverload/sdk-ios")],
  targets: [.target(name: "MyApp", dependencies: [.product(name: "InfoOverload", package: "InfoOverload")])]
  ```

```swift
import InfoOverload

InfoOverload.setup(
    writeKey: "wk_...",                      // Dashboard → Settings → API keys
    endpoint: "https://ingest.example.com"   // your nginx gateway
)

InfoOverload.track("checkout_started", props: ["items": 3])
InfoOverload.screen("Checkout")                       // event `screen_view`, property `screen_name`
InfoOverload.identify("user-42", traits: ["plan": "pro"]) // after login: your user id, plus any properties you like
InfoOverload.setUserProperties(["plan": "team"])      // later changes to the person (NSNull() clears a key)
InfoOverload.group("company", key: "acme", traits: ["name": "Acme Inc"])
InfoOverload.reset()                                  // on logout
```

Call `setup` once, as early as possible: in your SwiftUI `App`'s `init()` or in `application(_:didFinishLaunchingWithOptions:)`. It returns at once (saved identity and unsent events load in the background); everything else can be called from any thread. `track` and friends only append to an in-memory queue and return; they never block, throw or crash on bad input. Calls made before `setup` are ignored with a log message.

**Identifying people is up to you.** Use whatever id your system already has (database id, a hash of the email). The traits are free-form: send the keys that matter to your product (`plan`, `company`, `role`, `country`...) and each one shows up in the dashboard as a person property (`user.<key>`) for filters, breakdowns, cohorts and the People page.

Properties are `[String: Any]` of JSON values: `String`, `Bool`, integers, `Double`/`Float`, `NSNull`, arrays and dictionaries of those. `Date` is sent as an ISO 8601 string and `URL`/`UUID` as strings. Anything else (and NaN or infinity) is left out of the event; with `debug: true` the SDK logs which keys it dropped.

`flush()` sends what's queued now: `await InfoOverload.flush()` or `InfoOverload.flush { ... }` (the completion runs on a background queue). You rarely need it; the SDK sends on its own and when the app goes to the background.

SwiftUI screen tracking:

```swift
CheckoutView()
    .onAppear { InfoOverload.screen("Checkout") }
```

UIKit: call `InfoOverload.screen(...)` from each view controller's `viewDidAppear(_:)`.

## Groups (accounts, teams, workspaces)

```swift
InfoOverload.group("company", key: "acme", traits: ["name": "Acme Inc", "plan": "enterprise"])
InfoOverload.group("workspace", key: "ws_81")
InfoOverload.removeGroup("workspace")   // e.g. the user left the workspace
```

- `group(type, key:, traits:)` puts the user in a group. Every later event carries all of the user's groups in its `groups` field (`{"company": "acme"}`), so reports can count companies and break down by company. Calling it again with a new key replaces the old one for that type.
- `traits` are properties of the group itself (`group.company.plan` in reports). The call records one event (`event_type` "group", `event_name` "$group") carrying the traits and that one group.
- The type is a short lowercase identifier (`^[a-z][a-z0-9_]{0,31}$`) and the key 1–200 bytes; anything else is ignored with a log message. At most 5 group types are kept; a sixth is ignored with a log message.
- Groups are saved on the device. `reset()` clears them along with the user id, anonymous id and session.

## What it does for you

- **App lifecycle events** (disable with `trackLifecycle: false`): `app_opened` on launch and on every return to the foreground (`from_background: true|false`), and `app_backgrounded`. On macOS, "background" means another app became frontmost.
- **Offline-safe** (details below). Events are batched (20 events / 5 s by default) and sent in the background; when there's no network they are stored on the device and sent when it returns.
- **Survives being killed.** When the app goes to the background the unsent queue is saved and a last send is attempted inside an iOS background task, so it can finish after the app leaves the screen. While offline, the queue is saved as events happen (at most once a second). A crash while *online* can lose events from the last few seconds (they were only in memory).
- **Context:** `platform` (`ios`/`macos`), `os_version` (`iOS 18.2`, `macOS 15.1`), `app_version` (your bundle's `CFBundleShortVersionString` unless you set `appVersion`), `device_model` (the hardware identifier, e.g. `iPhone15,2`, `iPad13,1`, `Mac14,2`; on the Simulator, the simulated device's).
- **Deep links** (details below): `deep_link_opened` for each link you pass on, and the link's utm tags as the session's source.
- Sessions start after 30 minutes of inactivity (`sessionTimeout`).

## Deep links and traffic sources

iOS hands links to your app's code rather than to libraries, and the SDK doesn't swizzle your app delegate, so pass links on with one line:

```swift
// SwiftUI (custom schemes and universal links)
WindowGroup { ContentView() }
    .onOpenURL { url in InfoOverload.trackDeepLink(url) }

// UIKit scenes
func scene(_ scene: UIScene, openURLContexts contexts: Set<UIOpenURLContext>) {
    contexts.forEach { InfoOverload.trackDeepLink($0.url) }
}
func scene(_ scene: UIScene, continue activity: NSUserActivity) {
    if let url = activity.webpageURL { InfoOverload.trackDeepLink(url) }   // universal links
}
```

Apps without scenes that call `setup` in `application(_:didFinishLaunchingWithOptions:)` get the launch link recorded automatically (`cold_start: true`; turn off with `trackDeepLinks: false`). In scene-based and SwiftUI apps, also pass the launch link from `scene(_:willConnectTo:options:)` (`connectionOptions.urlContexts` / `userActivities`); `onOpenURL` already covers it in SwiftUI.

- **`deep_link_opened`** carries `deep_link` (the link without its query string, fragment or credentials, e.g. `myapp://product/42`) and the link's `utm_source`, `utm_medium`, `utm_campaign`, `utm_term` and `utm_content`, plus any `props` you pass.
- **The rest of the query string is dropped**, because links often carry sign-in or password reset tokens. Name the parameters you do want with `deepLinkParams: ["ref", "promo"]`.
- **Session source.** A link with utm tags makes them the source of the current session: every later event in it carries them. Break any report down by `utm_source` or `utm_campaign`, or use the Sessions report's "Source" view. Unlike React Native, `app_opened` for a cold start is recorded before your code sees the link, so it doesn't carry the source; the link's own event and everything after do.
- **First source.** `initial_utm_source`, `initial_utm_medium` and `initial_utm_campaign` are kept on the device from a link in its first session and added to every event, for "which campaign brought this user".
- **Links the OS doesn't open the app with**: push notifications, and deferred deep links (installed from a link, then opened from the App Store) from Branch, AppsFlyer or Firebase. Pass them on yourself: `InfoOverload.trackDeepLink(url, props: ["provider": "branch"])`. A string works too, including a bare query string (`"?utm_source=..."`). One that arrives in the first session also sets the first source.
- `attribution: false` stops adding sources to events (`deep_link_opened` is still recorded).

```swift
func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
    if let link = response.notification.request.content.userInfo["link"] as? String {
        InfoOverload.trackDeepLink(link, props: ["from": "push"])
    }
}
```

## Offline

- **Going offline** is detected instantly from `NWPathMonitor`, or from a send that gets no response (no network, DNS failure, timeout, server down). From that moment events are written to disk (at most once a second) and the SDK stops trying to send.
- **Checking for the network.** While offline the SDK probes `GET <endpoint>/healthz` at 10 s, then 15 s, 22 s … up to once a minute, so it costs almost nothing. It also checks right away when `NWPathMonitor` reports a network, when the app returns to the foreground, and when you call `flush()`.
- **Coming back.** As soon as the probe or `NWPathMonitor` says the network is back, stored events are sent, oldest first, in requests of up to 500. If the network turns out not to work (a captive portal), it goes straight back to offline mode.
- **Server trouble.** HTTP 429 and 5xx keep the events and retry with exponential backoff (10 s, 20 s, 40 s, up to 60 s, with jitter), or after the server's `Retry-After`. 400, 401, 403 and 413 mean the batch can never be accepted (bad write key, malformed, too large): it is dropped and logged. 2xx (including 202 while a project is paused) is success.
- **No duplicates.** Each event gets its `event_id` once, when it's recorded, and keeps it through every retry and restart; the server ignores ids it has already stored.
- **Limit.** The queue holds `maxQueueSize` events (1000 by default); beyond that the oldest are dropped. Raise it if users can be offline for long stretches.
- Event timestamps are set when you call `track`, so events delivered hours later still land at the right time.

## Performance

`track()` converts the properties to JSON values on your thread (a few microseconds) and hands the event to the SDK's own serial queue; no I/O, no locks shared with your code. The disk is touched only while offline or after a failed send (coalesced writes), when the app goes to the background, and for the session timestamp at most every 15 s. Sending is batched, asynchronous and off the main thread. No timer runs while the app is online with nothing queued.

## Options

```swift
InfoOverload.setup(writeKey: "wk_...", endpoint: "https://ingest.example.com", options: InfoOverloadOptions(
    batchSize: 20, flushInterval: 5, debug: true
))
```

| Option | Default | |
| --- | --- | --- |
| `batchSize` | 20 | Send once this many events are queued (1–500). |
| `flushInterval` | 5 (seconds) | Send what's queued at least this often. |
| `maxQueueSize` | 1000 | Oldest events are dropped beyond this. |
| `sessionTimeout` | 1800 (seconds) | A new session starts after this much inactivity. |
| `appVersion` | `CFBundleShortVersionString` | Sent as `context.app_version`. |
| `trackLifecycle` | true | `app_opened` / `app_backgrounded` events. |
| `trackDeepLinks` | true | Record the launch link of app-delegate apps automatically (iOS). |
| `deepLinkParams` | `[]` | Query parameters to keep from deep links besides utm_*. |
| `attribution` | true | Add `utm_*` and `initial_utm_*` to events. |
| `debug` | false | Log SDK activity (os_log subsystem `com.infooverload.sdk`, visible in Xcode and Console.app). Errors such as a rejected batch or an invalid `group` call are logged either way. |

Other API: `InfoOverload.anonymousId`, `InfoOverload.userId`, `InfoOverload.groups`, and `InfoOverload.shared` (the `InfoOverloadClient` instance; every static call has an instance equivalent).

## Privacy

- **What's collected** is what you send, plus the context above, a random anonymous id, a session id, and the user id you pass to `identify`. The SDK reads no advertising identifier (IDFA), IDFV, location, contacts or other personal data, and makes no request besides those to your own `endpoint`, so it needs no App Tracking Transparency prompt.
- **Deep links** are stripped to scheme, host and path plus utm_* (and the parameters you list), so tokens in links aren't recorded.
- **On the device** the SDK keeps two small JSON files in `Application Support/infoOverload/` (on macOS `Application Support/<bundle id>/infoOverload/`; excluded from iCloud/iTunes backup; on iOS readable after first unlock so background sends work): identity, session, groups and first source, and the unsent queue.
- **App Store privacy labels:** declare what your events contain. Typically "Product Interaction" and "Other Usage Data" (analytics, linked to the user if you call `identify`), and "Device ID" is *not* collected (the anonymous id is random, per install, and reset by `reset()`).
- Call `reset()` on logout so the next person on the device gets a new anonymous identity.

## Status

Covered by unit tests (`swift test`, also run on the iOS Simulator): the exact JSON sent, batching, retry and backoff, Retry-After, rejected batches, offline storage and probing, restarts, the queue cap, sessions, identify/reset, groups, deep links and attribution, and lifecycle events. Builds for iOS, the iOS Simulator, Mac Catalyst and macOS. It has **not yet been run against a live gateway inside a shipping app**, so try it in a dev build before relying on it.
