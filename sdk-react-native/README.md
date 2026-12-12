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
import { init, track, screen, identify, setUserProperties, reset } from "@infooverload/react-native";

init({
  writeKey: "wk_...",                      // Dashboard → Settings → API keys
  endpoint: "https://ingest.example.com",  // your nginx gateway
  appVersion: "2.4.0",
});

track("checkout_started", { items: 3 });
screen("Checkout");                        // event `screen_view`, property `screen_name`
identify("user-42", { plan: "pro" });      // after login: your user id, plus any properties you like
setUserProperties({ plan: "team" });       // later changes to the person (null clears a key)
reset();                                   // on logout
```

**Identifying people is up to you.** Use whatever id your system already has (database id, a hash of the email). The traits are free-form: send the keys that matter to your product (`plan`, `company`, `role`, `country`...) and each one shows up in the dashboard as a person property (`user.<key>`) for filters, breakdowns, cohorts and the People page.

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
- Sessions start after 30 minutes of inactivity (`sessionTimeout`).

## Offline

- **Going offline** is detected instantly from NetInfo (if installed) or from a send that gets no response (no network, DNS failure, server down). From that moment events are written to AsyncStorage (on the next tick, in small batches) and the SDK stops trying to send.
- **Checking for the network.** While offline the SDK probes `GET <endpoint>/healthz` at 10 s, then 15 s, 22 s … up to once a minute, so it costs almost nothing. It also checks right away when NetInfo reports connectivity, when the app returns to the foreground, and when you call `flush()`.
- **Coming back.** As soon as the probe or NetInfo says the network is back, stored events are sent, oldest first, in batches of up to 500. If the network turns out not to work (a captive portal), it goes straight back to offline mode.
- **Limit.** The queue holds `maxQueueSize` events (1000 by default); beyond that the oldest are dropped. Raise it if users can be offline for long stretches.
- Event timestamps are set when you call `track`, so events delivered hours later still land at the right time.

## Performance

`track()` does no I/O and no JSON work: it appends to an in-memory queue (about 1 µs in Node, measured). Storage is touched only while offline, in small coalesced writes, plus the session timestamp at most every 15 s. Sending is batched, asynchronous and off the UI path. Loading a full stored queue at launch takes about 1 ms.

## Options

`writeKey`, `endpoint`, `appVersion`, `batchSize` (20), `flushInterval` (5000 ms), `maxQueueSize` (1000), `sessionTimeout` (30 min), `debug`, plus `trackAppLifecycle`, `deviceModel`, and `storage` (any AsyncStorage-compatible object; default is `@react-native-async-storage/async-storage`, falling back to memory with a warning).

## Status

Covered by unit tests (fake AsyncStorage / AppState / NetInfo / network) and Node end-to-end runs against the real gateway, ClickHouse and query API, including stopping the gateway mid-session and restarting it. It has **not yet been run inside a real React Native app**, so try it in a dev build before relying on it.
