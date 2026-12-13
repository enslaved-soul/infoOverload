# @infooverload/web

Browser SDK for [infoOverload](https://github.com/enslaved-soul/infoOverload), a self-hosted product analytics engine. Track events with properties from your site; they are batched and sent to your own ingest gateway. About 5 kB gzipped, no dependencies.

```sh
npm i @infooverload/web
```

```ts
import { init, track, page, identify, setUserProperties, reset } from "@infooverload/web";

init({
  writeKey: "wk_...",                      // Dashboard → Settings → API keys
  endpoint: "https://ingest.example.com",  // your nginx gateway
  appVersion: "1.8.0",
});

page();                                    // event `page_view` (call it on route changes too)
track("signup_completed", { plan: "pro", seats: 3 });
identify("user-42", { plan: "pro", company: "Acme" });   // after login: your user id, plus any properties you like
setUserProperties({ plan: "team" });       // later changes to the person (null clears a key)
reset();                                   // on logout
```

**Identifying people is up to you.** Use whatever id your system already has (database id, a hash of the email). The traits are free-form: send the keys that matter to your product (`plan`, `company`, `role`, `country`...) and each one shows up in the dashboard as a person property (`user.<key>`) for filters, breakdowns, cohorts and the People page.

Or with a script tag:

```html
<script src="https://unpkg.com/@infooverload/web/dist/index.global.js"></script>
<script>
  InfoOverload.init({ writeKey: "wk_...", endpoint: "https://ingest.example.com" });
  InfoOverload.track("app_opened");
</script>
```

Pin a version in the URL (`@infooverload/web@0.1.0`) for production pages.

## API

| Call | |
|---|---|
| `init(config)` | Once per page. Returns the client; a second call returns the existing one. |
| `track(name, props?)` | Any event name; `props` is a flat or nested JSON object. |
| `page(name?, props?)` | Page view (`page_view` by default). Not automatic, call it on load and on route changes. |
| `identify(userId, traits?)` | Links this browser's anonymous events to a user. `userId` is whatever identifies the person in your system; `traits` are their properties with keys you choose (`{ plan: "pro", company: "Acme" }`), usable as `user.<key>` in every report. |
| `setUserProperties(props)` | Updates the current person's properties without re-identifying (e.g. `{ plan: "team" }` after an upgrade). Unlisted keys keep their values; `null` clears one. |
| `reset()` | Forgets the user and starts a new anonymous identity and session. |
| `flush()` | Sends queued events now (returns a promise). |

Config: `writeKey`, `endpoint`, `appVersion`, `batchSize` (20), `flushInterval` (5000 ms), `maxQueueSize` (1000), `sessionTimeout` (30 min), `attribution` (true), `debug`.

**Where visits come from.** Each session's events carry the `utm_source`, `utm_medium`, `utm_campaign`, `utm_term` and `utm_content` tags and the `referring_domain` (`direct` with no referrer) of the page the session started on, and every event carries `initial_utm_source`, `initial_utm_medium`, `initial_utm_campaign` and `initial_referring_domain` from the first visit on this device. A property you pass to `track` wins over these; `identify` traits never get them. Set `attribution: false` to leave them out.

## Delivery

- Events are queued in memory and sent in batches in the background. `track()` does no I/O, so it is safe on hot paths.
- When the tab is hidden or closed, anything unsent is handed to `navigator.sendBeacon`.
- **Offline:** when the browser reports no network, or a send gets no response, events are stored in `localStorage` immediately and sending pauses. The SDK checks `GET <endpoint>/healthz` on a backoff schedule (10 s up to 1 min) and when the browser fires `online`, then sends stored events oldest first with their original timestamps. The queue keeps 1000 events by default; beyond that the oldest are dropped.
- Retries are safe: every event has a unique `event_id` and the backend skips duplicates.
- Rate-limited (429) or failing servers are retried with backoff. Events the server rejects for good (bad key, malformed) are dropped.
- Your ingest gateway must allow your site's origin (`INGESTOR_CORS_ORIGINS`, `*` by default).

## Notes

- Write keys are meant to be public (they ship in your page) and can only add events. Revoke one in the dashboard if it is abused.
- A crash or hard kill while *online* can lose events from the last few seconds, since they were only in memory.
- Verified with unit tests (jsdom) and against a real gateway, ClickHouse and query API from Node. Not yet run through a matrix of real browsers.

MIT licensed.
