# @infooverload/web

Browser SDK for [infoOverload](https://github.com/enslaved-soul/infoOverload), a self-hosted product analytics engine. Track events with properties from your site; they are batched and sent to your own ingest gateway. About 5 kB gzipped, no dependencies.

```sh
npm i @infooverload/web
```

```ts
import { init, track, page, identify, setUserProperties, group, reset } from "@infooverload/web";

init({
  writeKey: "wk_...",                      // Dashboard → Settings → API keys
  endpoint: "https://ingest.example.com",  // your nginx gateway
  appVersion: "1.8.0",
});

page();                                    // event `page_view` (call it on route changes too)
track("signup_completed", { plan: "pro", seats: 3 });
identify("user-42", { plan: "pro", company: "Acme" });   // after login: your user id, plus any properties you like
setUserProperties({ plan: "team" });       // later changes to the person (null clears a key)
group("company", "acme", { name: "Acme Inc", plan: "enterprise" });   // the account they belong to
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
| `page(name?, props?)` | Page view (`page_view` by default). Call it on load and on route changes, or turn on [autocapture](#autocapture). |
| `identify(userId, traits?)` | Links this browser's anonymous events to a user. `userId` is whatever identifies the person in your system; `traits` are their properties with keys you choose (`{ plan: "pro", company: "Acme" }`), usable as `user.<key>` in every report. |
| `group(type, key, traits?)` | Puts the user in a group (company, team, workspace) so reports can count groups. Every later event carries it; see [Groups](#groups). |
| `removeGroup(type)` | Takes the user out of that type of group. |
| `setUserProperties(props)` | Updates the current person's properties without re-identifying (e.g. `{ plan: "team" }` after an upgrade). Unlisted keys keep their values; `null` clears one. |
| `reset()` | Forgets the user and their groups, and starts a new anonymous identity and session. |
| `flush()` | Sends queued events now (returns a promise). |

Config: `writeKey`, `endpoint`, `appVersion`, `batchSize` (20), `flushInterval` (5000 ms), `maxQueueSize` (1000), `sessionTimeout` (30 min), `attribution` (true), `autocapture` (off), `debug`.

**Where visits come from.** Each session's events carry the `utm_source`, `utm_medium`, `utm_campaign`, `utm_term` and `utm_content` tags and the `referring_domain` (`direct` with no referrer) of the page the session started on, and every event carries `initial_utm_source`, `initial_utm_medium`, `initial_utm_campaign` and `initial_referring_domain` from the first visit on this device. A property you pass to `track` wins over these; `identify` traits never get them. Set `attribution: false` to leave them out.

## Autocapture

Off by default. Turn it on to record common interactions without calling `track()`:

```ts
init({ writeKey: "wk_...", endpoint: "https://ingest.example.com", autocapture: true });
// or pick: autocapture: { pageviews: true, clicks: true, forms: false }
```

| Event | When | Properties |
|---|---|---|
| `page_view` | On load and on every route change of a single-page app (`history.pushState`/`replaceState`, back and forward, hash changes) | the usual page properties |
| `element_clicked` | A click on a link, button (`<button>`, `role="button"`, submit and button inputs), `<summary>`, or anything with `data-io-event` | `element_tag`, `element_text` (the visible label, up to 100 characters), `element_id`, `element_href` (links), `path` |
| `form_submitted` | A form is submitted | `form_id`, `form_name`, `form_action`, `path` |

**Privacy.** It never reads what people type: input values aren't recorded, password fields are skipped, and links lose their query string and fragment (which often carry tokens). Anything inside an element marked `data-io-ignore` is skipped:

```html
<div data-io-ignore>…account settings…</div>
```

**Naming events in markup.** `data-io-event` replaces the generic name, and `data-io-prop-*` attributes become properties:

```html
<button data-io-event="upgrade_clicked" data-io-prop-plan="pro">Upgrade</button>
<!-- records upgrade_clicked with { plan: "pro", element_text: "Upgrade", ... } -->
```

With autocapture on, don't also call `page()` on route changes, or each page is counted twice. `track()` still works as usual for anything autocapture doesn't see.

## Groups

For B2B products: put people in their company (or team, workspace...) and the dashboard can count companies instead of people (weekly active companies, funnels and retention per company) and break down by company properties.

```ts
group("company", "acme", { name: "Acme Inc", plan: "enterprise", seats: 40 });
group("workspace", "ws_81");
removeGroup("workspace");
```

- Every later event carries the user's groups (`groups: { company: "acme" }`); they're saved, so they survive reloads. Calling `group` again with a new key replaces the old one for that type. `reset()` clears them.
- `traits` are properties of the group itself, shown as `group.company.<key>` in reports and on the company's page. The latest value of each key is kept; `null` clears one. Every member's browser can send them, or just call `group(type, key)` without traits and set them from your server.
- Types are lowercase letters, digits and `_` (`company`, `team_space`), up to 5 per user; keys are up to 200 bytes. Invalid calls are logged with `debug: true` and ignored.
- Events sent before `group()` don't move into the group.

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
