# @infooverload/react-native

React Native SDK (iOS + Android) for infoOverload. Same event model as the web SDK, so web and mobile show up side by side in one project (break down by `platform`).

```sh
npm i @infooverload/react-native @react-native-async-storage/async-storage
# recommended: instant offline/online detection (without it the SDK still works, see "Offline" below)
npm i @react-native-community/netinfo
# recommended: gives event IDs real randomness on Hermes
npm i react-native-get-random-values   # and `import "react-native-get-random-values"` first in index.js
```

```ts
import { init, track, screen, identify, setUserProperties, group, reset, trackDeepLink } from "@infooverload/react-native";

init({
  writeKey: "wk_...",                      // Dashboard → Settings → API keys
  endpoint: "https://ingest.example.com",  // your nginx gateway
  appVersion: "2.4.0",
});

track("checkout_started", { items: 3 });
screen("Checkout");                        // event `screen_view`, property `screen_name`
identify("user-42", { plan: "pro" });      // after login: your user id, plus any properties you like
setUserProperties({ plan: "team" });       // later changes to the person (null clears a key)
group("company", "acme", { name: "Acme Inc" });   // the account they belong to (see below)
reset();                                   // on logout (also clears groups)
```

**Identifying people is up to you.** Use whatever id your system already has (database id, a hash of the email). The traits are free-form: send the keys that matter to your product (`plan`, `company`, `role`, `country`...) and each one shows up in the dashboard as a person property (`user.<key>`) for filters, breakdowns, cohorts and the People page.

**Groups (B2B accounts).** `group(type, key, traits?)` puts the user in a company, team or workspace so the dashboard can count companies instead of people and break down by company properties (`group.company.plan`). Every later event carries the user's groups, and they're saved on the device. A new key replaces the old one for that type, `removeGroup(type)` takes the user out, and `reset()` clears them. Types are lowercase letters, digits and `_`, up to 5; keys are up to 200 bytes. Events sent before `group()` don't move into the group.

`init()` is async (it loads saved identity and unsent events first) but you don't need to await it: calls made before it finishes are buffered and replayed in order.

React Navigation screen tracking:

```tsx
<NavigationContainer
  ref={navRef}
  onStateChange={() => screen(navRef.getCurrentRoute()?.name ?? "unknown")}
/>
```

## What it does for you

- **App lifecycle events** (disable with `trackAppLifecycle: false`): `app_opened` on launch and on every return from the background (`from_background: true|false`), and `app_backgrounded`.
- **Offline-safe** (details below). Events are batched (20 events / 5 s by default) and sent in the background; when there's no network they are stored on the device and sent when it returns.
- **Survives being killed.** The unsent queue is saved to AsyncStorage when the app backgrounds and, while offline, as events happen. A crash while *online* can lose events from the last few seconds (they were only in memory).
- **Context:** `platform` (`ios`/`android`), `os_version`, `app_version`, `device_model`. React Native exposes the Android model but not the iOS one; pass `deviceModel` (e.g. from `react-native-device-info`) to set it.
- **Deep links** (details below): `deep_link_opened` for each link that opens the app, and the link's utm tags as the session's source.
- Sessions start after 30 minutes of inactivity (`sessionTimeout`).

## Deep links and traffic sources

Nothing to set up: the SDK reads React Native's `Linking`, which covers custom schemes (`myapp://…`) and iOS universal / Android app links, once those are configured in your app.

- **`deep_link_opened`** is recorded for the link that launched the app (`cold_start: true`) and for each link that opens it while it runs (`cold_start: false`). It carries `deep_link` (the link without its query string, e.g. `myapp://product/42`) and the link's `utm_source`, `utm_medium`, `utm_campaign`, `utm_term` and `utm_content`.
- **The rest of the query string is dropped**, because links often carry sign-in or password reset tokens. Name the parameters you do want with `deepLinkParams: ["ref", "promo"]`.
- **Session source.** A link with utm tags makes them the source of the current session: every later event in it carries them, including `app_opened` when the link launched the app. Break any report down by `utm_source` or `utm_campaign`, or use the Sessions report's "Source" view.
- **First source.** `initial_utm_source`, `initial_utm_medium` and `initial_utm_campaign` are kept on the device from a link in its first session and added to every event, for "which campaign brought this user". Devices that had the app before this version have no first source.
- **Links the OS doesn't hand to `Linking`**: push notifications, and deferred deep links (installed from a link, then opened from the app store) from Branch, AppsFlyer, Firebase or the Play Install Referrer. Pass them on yourself: `trackDeepLink(url, { provider: "branch" })`. The Play Install Referrer is a bare query string, so pass `"?" + referrer`. One that arrives in the first session also sets the first source.
- `trackDeepLinks: false` stops listening to `Linking` (`trackDeepLink` still works); `attribution: false` stops adding sources to events.

```ts
import { trackDeepLink } from "@infooverload/react-native";

messaging().onNotificationOpenedApp((m) => m.data?.link && trackDeepLink(m.data.link, { from: "push" }));
```

## Offline

- **Going offline** is detected instantly from NetInfo (if installed) or from a send that gets no response (no network, DNS failure, server down). From that moment events are written to AsyncStorage (on the next tick, in small batches) and the SDK stops trying to send.
- **Checking for the network.** While offline the SDK probes `GET <endpoint>/healthz` at 10 s, then 15 s, 22 s … up to once a minute, so it costs almost nothing. It also checks right away when NetInfo reports connectivity, when the app returns to the foreground, and when you call `flush()`.
- **Coming back.** As soon as the probe or NetInfo says the network is back, stored events are sent, oldest first, in batches of up to 500. If the network turns out not to work (a captive portal), it goes straight back to offline mode.
- **Limit.** The queue holds `maxQueueSize` events (1000 by default); beyond that the oldest are dropped. Raise it if users can be offline for long stretches.
- Event timestamps are set when you call `track`, so events delivered hours later still land at the right time.

## Performance

`track()` does no I/O and no JSON work: it appends to an in-memory queue (about 1 µs in Node, measured). Storage is touched only while offline, in small coalesced writes, plus the session timestamp at most every 15 s. Sending is batched, asynchronous and off the UI path. Loading a full stored queue at launch takes about 1 ms.

## Options

`writeKey`, `endpoint`, `appVersion`, `batchSize` (20), `flushInterval` (5000 ms), `maxQueueSize` (1000), `sessionTimeout` (30 min), `debug`, `attribution` (true), plus `trackAppLifecycle`, `deviceModel`, `trackDeepLinks` (true), `deepLinkParams` ([]), and `storage` (any AsyncStorage-compatible object; default is `@react-native-async-storage/async-storage`, falling back to memory with a warning).

## Status

Covered by unit tests (fake AsyncStorage / AppState / NetInfo / network) and Node end-to-end runs against the real gateway, ClickHouse and query API, including stopping the gateway mid-session and restarting it. It has **not yet been run inside a real React Native app**, so try it in a dev build before relying on it.
