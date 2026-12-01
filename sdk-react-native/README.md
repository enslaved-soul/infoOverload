# @infooverload/react-native

React Native SDK (iOS + Android) for infoOverload. Same event model as the web SDK, so web and mobile show up side by side in one project (break down by `platform`).

```sh
npm i @infooverload/react-native @react-native-async-storage/async-storage
# recommended: gives event IDs real randomness on Hermes
npm i react-native-get-random-values   # and `import "react-native-get-random-values"` first in index.js
```

```ts
import { init, track, screen, identify, reset } from "@infooverload/react-native";

init({
  writeKey: "wk_...",                      // Dashboard → Settings → API keys
  endpoint: "https://ingest.example.com",  // your nginx gateway
  appVersion: "2.4.0",
});

track("checkout_started", { items: 3 });
screen("Checkout");                        // event `screen_view`, property `screen_name`
identify("user-42", { plan: "pro" });      // after login
reset();                                   // on logout
```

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
- **Offline-safe.** Events are batched (20 events / 5 s by default), retried with backoff, and sent again immediately when the app returns to the foreground. Retries keep the same `event_id`, so the server deduplicates them.
- **Survives being killed.** When the app goes to the background the unsent queue is saved to AsyncStorage and restored on next launch. A crash with no prior background transition can lose events from the last few seconds.
- **Context:** `platform` (`ios`/`android`), `os_version`, `app_version`, `device_model`. React Native exposes the Android model but not the iOS one; pass `deviceModel` (e.g. from `react-native-device-info`) to set it.
- Sessions start after 30 minutes of inactivity (`sessionTimeout`).

## Options

`writeKey`, `endpoint`, `appVersion`, `batchSize` (20), `flushInterval` (5000 ms), `maxQueueSize` (1000), `sessionTimeout` (30 min), `debug`, plus `trackAppLifecycle`, `deviceModel`, and `storage` (any AsyncStorage-compatible object; default is `@react-native-async-storage/async-storage`, falling back to memory with a warning).

## Status

Covered by unit tests (fake AsyncStorage / AppState / network) and a Node end-to-end run against the real gateway, ClickHouse and query API. It has **not yet been run inside a real React Native app**, so try it in a dev build before relying on it.
