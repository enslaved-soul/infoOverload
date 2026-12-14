# infoOverload

Self-hosted product analytics (Mixpanel-style). Send events from your app with an SDK, then explore them in a dashboard: trends and rankings, funnels (with what sets converters apart), retention, flows, lifecycle, frequency, sessions and traffic sources, A/B test results, saved dashboards you can share by link or have posted to Slack, and alerts. A control panel shows how the installation is doing and tunes it.

```
 SDK ──► nginx :8082 ──► ingest-api (xN) ──► Redpanda ──► worker (xN) ──► ClickHouse (events)
                              │ write keys                                    ▲
                              ▼                                               │
                          Postgres (accounts, projects, keys, dashboards) ◄── query API :8083 ◄── Dashboard :3000
```

| Service | Dir | Role |
|---|---|---|
| `ingest-api` | `ingestor/` | Validates the write key, stamps `project_id`, publishes to Redpanda. Stateless, scale it out. |
| `worker` | `ingestor/cmd/worker` | Consumer group: batches events (1000 / 5s), inserts into ClickHouse, then commits offsets. |
| `query` | `querying-engine/` | Query API (`/v1/query`), sign-in, and the API for accounts, projects, keys, dashboards and cohorts. |
| `postgres` | | App data: users, sessions, roles, invites, audit log, projects and their settings, API keys, dashboards, share links, digests, cohorts, event definitions, chart notes, alerts, data deletions, instance settings. Events never go here. |
| `dashboard` | `dashboard/` | React SPA (served by nginx, which proxies `/api` to `query`). |
| Web SDK | `sdk-web/` | Browser SDK: `init`, `track`, `page`, `identify`, `reset`; adds each visit's source (utm tags, referring site) to its events. |
| React Native SDK | `sdk-react-native/` | iOS + Android: adds `screen`, app lifecycle events, deep links (with their utm tags as the session's source), offline queue ([docs](sdk-react-native/README.md)). |
| Node SDK | `sdk-node/` | Server-side Node.js (18+): `track`, `identify` with the user's id on each call, explicit timestamps for backfills, `flush` for serverless ([docs](sdk-node/README.md)). |
| Python SDK | `sdk-python/` | Server-side Python (3.9+, standard library only): the same API from a thread-safe background sender ([docs](sdk-python/README.md)). |
| SDK core | `sdk-core/` | Shared queue / retry / session / client logic, bundled into the web and React Native SDKs (not published on its own). |

## Performance

Measured with k6 against the live deployment: one AWS t3.medium (2 vCPU, 4 GB) running every component. Full results and scripts are in [load-testing/](load-testing/README.md).

- **~20,000 events/s** with the SDKs' default batching (up to 20 events per request), p95 56 ms. Peak about 23,000 events/s.
- **~10,000 people active at the same moment.** The SDK sends at most one request every 5 seconds per active user, and the server handles about 2,000 requests/s (p95 72 ms), so request rate, not event volume, is the real limit. As a rough rule, that fits an app with 100,000 to 1 million daily active users.
- **Zero loss:** 5,728,734 events accepted and 5,728,734 stored, including runs past capacity. Overload slows the server and turns some requests away (the SDKs retry); accepted events are never dropped.
- **Reads under load:** dashboard queries kept working during full ingestion. Report p95 over 357,000 events: trends 87–161 ms, funnel 226 ms, retention 559 ms.

The limit is CPU. These were runs of a few minutes; for sustained traffic at this rate, disk size becomes the next limit.

## Run it

```sh
docker compose up -d --build
# scale the write path
docker compose up -d --scale ingest-api=2 --scale worker=2
```

1. Open <http://localhost:3000> and create the owner account. The setup code it asks for is `ADMIN_PASSWORD` (default `admin` locally; **change it** for anything shared: `ADMIN_PASSWORD=... docker compose up -d`). Then invite the rest of the team from **Team**.
2. **Settings → API keys** has the write key for the SDK. A `Default` project and keys are created on first start.
3. Send events with the SDK (`endpoint` = the nginx gateway, `http://<host>:8082`):
   ```ts
   import { init, track } from "@infooverload/web";
   init({ writeKey: "wk_...", endpoint: "http://localhost:8082" });
   track("app_opened", { plan: "pro" });
   ```
4. **Events** lists every event type with its volume, users, platforms and properties (type, how often it appears, example values), with one-click hand-off to Insights. **Insights** builds a report and **Save to dashboard** pins it.

## Concepts

- **Projects & keys.** A project is an isolated dataset. *Write keys* (SDK, send-only) and *read keys* (scripts, query-only) are managed in the dashboard and stored in Postgres; revocation takes effect within ~10s.
- **Events.** `track(name, props)`; `props` is free-form JSON. Every event also carries `anon_id`, `user_id` (after `identify`), `session_id`, platform/app version/OS/device. A "user" is `user_id` if set, else `anon_id`.
- **People and their properties.** `identify(userId, traits)` says who someone is, using whatever id your system has, and `traits` describe them with keys you choose (`{ plan: "pro", company: "Acme", seats: 12 }`); `setUserProperties(props)` updates them later (e.g. after an upgrade; `null` clears a key). The latest value of each key is kept per person and every report can filter or break down by it as `user.<key>`. Nothing is predefined: the dashboard lists whatever keys your app has sent.
- **Reports.** Trends (with a ranking of every breakdown value), funnels, retention, flows, active users, lifecycle, frequency, sessions and A/B tests (below). Every report exports to CSV.
- **Time zones.** Each project has one (Settings → Project settings, UTC by default). Days, weeks and hours in every report, alert, digest and date picker start at its midnight and on its hours, whatever the viewer's own computer is set to; India's half-hour offset included.
- **Where visits come from.** The web SDK adds the `utm_source/medium/campaign/term/content` tags and `referring_domain` of the page each session started on to that session's events, and `initial_utm_source/medium/campaign` and `initial_referring_domain` (the first visit ever, kept on the device) to every event. Break any report down by them, or see sessions by source. `init({ attribution: false })` turns this off. The React Native SDK does the same from deep links: a `deep_link_opened` event for each link that opens the app, the link's `utm_*` tags on the rest of that session, and `initial_utm_*` from a link in the device's first session (see [its docs](sdk-react-native/README.md#deep-links-and-traffic-sources)).

## Query API

`POST /v1/query` with `X-Read-Key: rk_...` (scripts), or from the dashboard with its session cookie + `X-Project-Id`. `from`/`to` are RFC 3339 or `YYYY-MM-DD` (UTC). Nine report types:

```jsonc
// Trends: up to 5 metrics (A..E), an optional formula over them, a breakdown and a previous-period comparison.
// "Conversion: % of active people who bought, and revenue"
{ "type": "trends", "from": "2026-11-11", "to": "2026-12-11", "granularity": "day", "compare": true,
  "series": [
    { "event": "",         "measure": "unique_users" },                          // A: anyone active
    { "event": "purchase", "measure": "unique_users" },                          // B: buyers
    { "event": "purchase", "measure": "sum", "property": "props.amount",         // C: revenue
      "filters": [{ "field": "props.currency", "op": "eq", "value": "USD" }] }   //    (per-metric filter)
  ],
  "formula": "B / A * 100",
  "filters": [{ "field": "cohort", "op": "in", "value": "c_58597cb7" }],         // applies to every metric
  "group_by": "platform" }

// Active users: DAU, rolling WAU (7d) and MAU (30d), stickiness and new users per day; "events" defines active.
{ "type": "active", "events": ["app_opened", "purchase"], "compare": true, "from": "...", "to": "..." }

// Funnel: people (not events) who did the steps in order within the window; breakdown by a step-1 property or a
// person property. "exclude" drops people who did one of those events between starting and finishing.
// The result also has the median and 90th-percentile time between steps, and conversion by start day/week.
{ "type": "funnel", "steps": ["app_opened", "signup", "purchase"], "window_seconds": 604800, "group_by": "user.plan",
  "exclude": ["support_ticket"], "from": "...", "to": "..." }

// Flows: the most common next (or previous) events after each person's first "event" in the range, in the same
// session (or "within": "day"); depth 1-5, the top 6 events per step plus "Other". Returns nodes and links.
{ "type": "flows", "event": "app_opened", "direction": "after", "depth": 3, "collapse": true, "from": "...", "to": "..." }

// Retention: first_time (default) = cohort by the first time EVER; recurring = first time in range. "" = any event.
{ "type": "retention", "start_event": "", "return_event": "", "period": "week", "periods": 8, "mode": "first_time", "from": "...", "to": "..." }

// Ranking ("which video is watched most"): add "leaderboard": true to a trends report with a breakdown. The result
// gets every value of metric A (top 500) with its value, events, distinct people and, with "compare", the previous value.
{ "type": "trends", "series": [{ "event": "video_watched", "measure": "sum", "property": "props.seconds" }],
  "group_by": "props.title", "leaderboard": true, "compare": true, "from": "...", "to": "..." }

// Lifecycle: each period's active people split into new (first time ever), returning (also active the period
// before), resurrected (back after a gap) and dormant (active the period before, not this one), plus the quick ratio
// (new + resurrected) / dormant. "events" defines active (empty = any event).
{ "type": "lifecycle", "period": "week", "events": ["app_opened"], "from": "...", "to": "..." }

// Frequency: a histogram of people by how many days ("days") or times ("events") they did "event" in the range.
{ "type": "frequency", "event": "app_opened", "measure": "days", "from": "...", "to": "..." }

// Sessions: count, median/average length, events per session, bounce rate (one-event sessions), sessions over time,
// and the top 10 things sessions start and end with: event names, or a field ("props.path" for pages,
// "props.utm_source" / "props.referring_domain" for where they came from). Includes the previous period's summary.
{ "type": "sessions", "granularity": "day", "entry_by": "props.referring_domain", "from": "...", "to": "..." }

// A/B test: each person counts once, in the variant of their first exposure; they converted if they did the
// conversion event after it (within "window_days", 0 = the rest of the range). Per variant: people, conversions,
// rate with a 95% Wilson interval; against the control ("" = a variant named "control", else the biggest): lift and
// the p-value of a two-proportion z-test. "winner" is the variant that beats the control significantly, if any.
{ "type": "experiment", "exposure_event": "paywall_view", "variant_by": "props.variant", "conversion_event": "purchase",
  "window_days": 7, "control": "", "from": "...", "to": "..." }
```

Granularity: `minute`, `hour`, `day`, `week` or `month`, up to 1,500 points per series (a day by the minute, two months by the hour, four years by the day). Events are stored to the millisecond; the minute is the smallest interval a chart groups by. In the dashboard, ranges are presets (today, yesterday, last 7 days, 30 days, 3 months, 6 months) or custom: the last N hours/days/weeks/months, between two dates, or since a date (UTC, up to two years).

Measures: `total`, `unique_users`, `per_user` (events per person), `sessions`, and over a numeric property `sum avg min max median p90 p99`. Every series has a `total` for the whole range computed the way the measure needs (distinct people across the range, not a sum of daily uniques), plus `prev_total`/`prev_points` when comparing. The single-metric form (`"event"` + `"measure"` at the top level) still works.

**People, not ids.** Events are attributed to a person with identity stitching: an anonymous id is linked to the user it was later identified as (a ClickHouse materialized view keeps an `identities` table up to date on every insert), so a visitor who browses anonymously and then signs in counts once, and funnels across sign-up work. Unique users, funnels, retention, active users and cohorts all use it.

**People.** `POST /v1/people` lists people active in a range, most recent first, with their properties: `{ "from", "to", "search": "acme", "filters": [...], "limit": 50, "offset": 0 }`, or the people behind a funnel number with `"funnel": { "steps": [...], "window_seconds": 604800, "step": 2, "mode": "dropped" }` (`reached` = got to step 2, `dropped` = got to step 2 and no further). `GET /v1/people/{id}` is a profile (properties, first/last seen, sessions, linked device ids, top events) and `GET /v1/people/{id}/events?before=` pages through their activity. `GET /v1/meta/person-properties` lists the keys apps have sent.

**Cohorts.** Saved per project (`/v1/admin/projects/{id}/cohorts`) and evaluated live. A cohort is people who match all/any of: did an event (optionally with filters) at least/at most/exactly N times in the last D days, did not do it, were first seen in the last D days, have a person property (`{"type": "property", "filters": [{"field": "user.plan", "op": "eq", "value": "pro"}]}`), or reached / dropped off at a funnel step (`{"type": "funnel", "steps": [...], "window_days": 7, "step": 1, "mode": "dropped"}`; the dashboard saves these from a funnel's drop-off list). Use one anywhere as a filter: `{ "field": "cohort", "op": "in" | "not_in", "value": "<cohort id>" }`. `POST /v1/cohorts/preview` with `{ "definition": {...} }` or `{ "cohort_id": "..." }` returns the current size and a sample.

Filter `field`: a column (`event_name`, `platform`, `app_version`, `os_version`, `device_model`, `event_type`, `user_id`), `props.<key>` (the event's properties), `user.<key>` (the person's latest property), or `cohort`. Ops: `eq neq contains not_contains gt gte lt lte set not_set` (numeric ops need a `props.` or `user.` field). Property keys, values and formulas never reach SQL as text: keys and values are bound as parameters, and formulas are evaluated in Go on the results.

The dashboard's **Overview** page is a starter board built on these: active-user KPIs with change against the previous period, DAU/WAU/MAU, new users, stickiness, top events, people by platform and new-user retention. It needs no setup (any event counts as activity).

**Data hygiene** (Events page; editors and above). Give events and properties descriptions, hide test or junk events from the pickers (their data stays), and merge a misspelled or renamed event into another (`Sign Up` into `signup`): every report then reads the old name as the new one, past events included, and unmerging restores it. `GET /v1/meta/definitions`; `PUT /v1/admin/projects/{id}/definitions` with `{ "kind": "event" | "property", "name", "description", "hidden", "merged_into" }` (sending just kind and name clears it). Merges can't chain or loop. Project admins can also erase one person's data for a privacy request: **Delete this person's data** on their profile, or `DELETE /v1/admin/projects/{id}/people/{person}`, removes their events, linked device ids and properties (recorded in the activity log).

**What converters do differently** (funnels, in Insights). Pick two steps and **Compare**: people who went on from the first to the second are set against those who didn't, by the other events they did in between (until converting, or the end of the window) and by the properties of the step they started from (plus platform and app version). Each row shows the conversion rate with and without it, how many times more (or less) likely converting was, and whether the difference is more than chance (two-proportion test, p < 0.05). Only values at least 10 people (and 1%) had are compared. It shows what goes with converting, not what causes it. API: `POST /v1/query` with `"type": "funnel_correlation"`, the funnel's fields, and `correlate_from` / `correlate_to`.

**Chart notes.** Mark a date on a project's charts ("v2.3 shipped", "spring campaign"): **+ Add note** under any time chart in Insights (editors). Notes show as a dashed line on every trends, funnel, active-users, lifecycle and sessions chart of the project, on dashboards and share links too. `GET/POST /v1/admin/projects/{id}/annotations` (`{ "at", "text" }`), `DELETE /v1/admin/annotations/{id}`.

**Sharing dashboards** (Dashboards → **Share**). A read-only link (editors) shows one dashboard to anyone who has it, without signing in: they see its cards and can change the time range, but can only run that dashboard's own saved reports (the server runs each card by its id, so a link can't be turned into other queries), and see nothing else in the project. Only a hash of the link is stored; it is shown once, works until turned off, and records when it was last opened. A **digest** (project admins) posts every card's headline number, with the change against the previous period, to Slack or any webhook every day or every week at an hour in the project's time zone; webhook addresses get the same checks as alerts. `POST /v1/admin/dashboards/{id}/shares`, `DELETE /v1/admin/shares/{id}`; `GET /v1/shared/{token}` and `POST /v1/shared/{token}/items/{card}` (optionally `{ "range": "7d" }`); `/v1/admin/dashboards/{id}/digests`, `/v1/admin/digests/{id}` (`PUT`, `DELETE`, `POST …/send` to try one).

**Importing history** (Settings → **Import past events**, project admins). Upload a file of past events, with no age limit: newline-delimited JSON in the SDKs' own format or a Mixpanel export (`{"event", "properties": {"time", "distinct_id", "$insert_id", …}}`), a JSON array, or CSV with `event` and `time` columns plus `user_id` and/or `anon_id` (other columns become properties; numbers and true/false are typed, values with leading zeros stay text). **Check file** reads it without storing anything and lists the rows it can't use; **Import** stores it. Events whose id is already stored are skipped, and rows without an id get one from their content, so importing the same file twice adds nothing. Up to 200 MB per upload. `POST /v1/admin/projects/{id}/import[?dry_run=1]` with the file as the body.

**Project settings** (Settings, project admins): the time zone; **Keep data for** N days (events older than that are deleted once a day, listed under Delete data; it deletes data, so it needs the permission to delete data); **Pause** ingestion (the gateway still answers 202, so SDKs don't pile events up to resend, but drops them); and **blocked events**, names dropped on arrival (`X-Events-Blocked` in the response). Ingestion rules reach the gateway within about 10 seconds. `PATCH /v1/admin/projects/{id}` with any of `name`, `timezone`, `retention_days` (0 = off), `ingest_paused`, `blocked_events`.

**Control panel** (owners and admins). How the installation is doing: events stored and in the last 24 hours (with an hourly chart), disk free, ClickHouse and Postgres status, table sizes, usage per project (events, last event, estimated storage, time zone, retention, ingestion), alerts, digests, share links and deletions, and the day's reports (count, failures, median and 95th-percentile time, the 10 slowest with their SQL). Settings that apply without a restart, defaulting to the environment: memory per report, report time limit (5–110 s), the oldest event the SDKs may send, and on/off switches for checking alerts, sending digests and the public demo. Maintenance: compact people data (`OPTIMIZE … FINAL` on identity links and person properties), build the event-id index for older data, and (owners) stop a running ClickHouse deletion. Every change is in the activity log. `GET /v1/admin/system`, `PUT /v1/admin/system/settings`, `POST /v1/admin/system/actions`.

**Alerts** (project admins, **Alerts** page). An alert measures an event's count or distinct people each hour or day and fires when it goes above or below a number, or drops or rises by a percentage against the usual value (the same hour on each of the previous 7 days, or the previous 7 days' average). It is checked once each window has closed (plus 5 minutes for late events), and a webhook is called when it starts firing and when it resolves, not on every check. A Slack incoming webhook works as is (`{"text": ...}`, also Mattermost and Google Chat); anything else gets the same JSON with an `alert` object. Webhook URLs must be public `https` addresses: the server refuses loopback, private, link-local (cloud metadata) and other internal addresses, checked on the address actually dialled, and doesn't follow redirects (`ALERT_WEBHOOK_ALLOW_PRIVATE=1` lifts this for a receiver on your own network). URLs are stored as secrets and shown only by host. Each alert keeps its last 100 messages; **Send test** posts one now. Several query replicas share the work without double-sending.

Helper endpoints: `GET /v1/meta/events`, `/v1/meta/properties?event=`, `/v1/meta/values?event=&field=`, and `GET /v1/meta/schema?days=30` (per-event counts, users, first/last seen, platforms, and property types/coverage/examples; properties are sampled from each event's latest 1000 occurrences).

Tests: unit tests run with `go test ./...`; the query engine also has integration tests that load hand-built people into a real ClickHouse and check every KPI against numbers worked out by hand (`CLICKHOUSE_ADDR=localhost:9001 CLICKHOUSE_PASSWORD=dev go test -tags integration ./internal/query/` with the dev stack running), the account store has integration tests against a throwaway Postgres database (`go test -tags integration ./internal/meta/`), alerts are tested end to end, firing and resolving against Postgres, ClickHouse and a local webhook receiver (`go test -tags integration ./internal/alerts/`), and bulk deletion, retention, the funnel comparison and digest headlines have integration tests of their own. The server's reading of saved report ranges is tested against the same cases as the dashboard's, time zones and daylight-saving days included.

## Accounts and roles

People sign in with an email and password. The first account (the owner) is created in the dashboard with the setup code, `ADMIN_PASSWORD`; set `ADMIN_EMAIL` as well to create it at start instead. After that, owners and admins invite people from **Team**: an invite is a one-time link (7 days) the inviter passes on, and the invited person chooses their own password. There is no email sending.

| Role | Can |
|---|---|
| Owner | Everything, in every project, including managing other owners. There is always at least one. |
| Admin | Everything in every project, and the team, except changing owners. |
| Member | Only the projects they are added to, with a role in each: |
| · project viewer | Read reports, dashboards, cohorts and people |
| · project editor | Also save and change dashboards and cohorts |
| · project admin | Also manage the project's API keys and rename it |

**Deleting data in bulk** (Settings → Delete data) is an owner's call: owners always can, and an owner can turn on **Can delete data** for anyone else on **Team** (they also need to be an admin of the project). It deletes all of a project's events, a date range, some events, or some events in a range: preview what matches, then confirm by typing the project name. It runs in the background (a restart resumes it), one at a time per project, and is listed under the form and in the activity log. Event names merged into a chosen one are included. Identity links and person properties are rebuilt from the events that remain, so reports, People and cohorts match. Events that arrive after it starts, including late ones from offline devices, are kept. API: `POST /v1/admin/projects/{id}/deletions/preview` and `POST /v1/admin/projects/{id}/deletions` with `{ "from", "to", "events", "confirm": "<project name>" }` (`from`/`to` RFC 3339, `to` exclusive; leave any out for no limit), `GET /v1/admin/projects/{id}/deletions` for the history.

How it is protected:
- Passwords are hashed with argon2id (19 MiB, 2 passes). Sign-in answers in the same time whether or not the email exists, waits after a wrong password, and nginx allows 10 attempts per minute per IP.
- A session is a random token in an `HttpOnly`, `SameSite=Lax` cookie (`Secure` on HTTPS); only its SHA-256 is stored, so the database holds nothing usable. Sessions last 14 days and can be ended: sign out, **Sign out everywhere**, a password change or reset, or an admin disabling the account all take effect immediately.
- Every state-changing request from the dashboard must carry `X-Requested-With` (CSRF protection); read-key scripts are unaffected.
- Forgotten passwords: an admin creates a one-time reset link (24 hours) from **Team**; using it signs out the person's other sessions.
- **Team** shows an activity log: sign-ins and failed attempts, invites, role and access changes, key and project changes, data deletions.
- The public demo is a separate, signed, read-only pass for one project (below); it can never act as an account.

## Configuration

| Env | Service | Default | |
|---|---|---|---|
| `ADMIN_PASSWORD` | query | `admin` (compose) | Setup code for creating the owner account. If unset outside compose, a random one is logged at startup. |
| `ADMIN_EMAIL` | query | – | Creates the owner at start (first password = `ADMIN_PASSWORD`) instead of the setup screen. |
| `ADMIN_SECRET` | query | random per start | Signs the public demo's read-only passes. Without it, demo visits end when the service restarts. |
| `POSTGRES_URL` | query, ingest-api | the compose `postgres` service | App data and write keys. Migrations run when the query service starts. |
| `POSTGRES_PASSWORD` | compose | `dev` | |
| `COOKIE_SECURE` | query | auto (HTTPS) | `1` always sets the `Secure` flag (the prod stack does), `0` never. |
| `RATE_LIMIT_*`, `TRUSTED_PROXIES` | nginx | see above | Gateway rate limits. |
| `QUERY_READ_KEYS` / `INGESTOR_WRITE_KEYS` | query / ingest-api | – | Optional static `key:project_id,…` lists, in addition to keys created in the dashboard. |
| `KAFKA_PARTITIONS` | compose | 6 | Partitions of the `events` topic (max parallel workers). |
| `INGESTOR_BATCH_SIZE`, `INGESTOR_FLUSH_INTERVAL` | worker | 1000, 5s | |
| `INGEST_MAX_EVENT_AGE` | ingest-api | `720h` (30 days) | Events with an older `time_stamp` are dropped (the response says how many in `X-Events-Dropped`); timestamps more than 5 minutes ahead are set to the arrival time. The control panel can override it. Import has no age limit. |
| `QUERY_MAX_MEMORY` | query | 1 GiB | ClickHouse memory cap per report query, in bytes (the control panel can override it). Reports run read-only and cover at most 2 years. |
| `APP_URL` | query | – (prod: `https://DASHBOARD_HOST`) | The dashboard's address, linked from alert and digest messages. |
| `ALERT_WEBHOOK_ALLOW_PRIVATE` | query | – | `1` lets alert webhooks use plain HTTP and internal addresses. |
| `DEV_BIND` | compose | `127.0.0.1` | Interface the local stack's ports listen on. `0.0.0.0` opens them to your network: set your own passwords first. |
| `*_CORS_ORIGINS` | both APIs | `*` | |

## Delivery, duplicates and rate limits

- **Offline.** Both SDKs keep working without a network. When a send gets no response (or the browser/device reports it's offline), events are stored on the device right away (`localStorage` / AsyncStorage), sending pauses, and the SDK checks `GET /healthz` on a backoff schedule (10 s up to 1 min) plus whenever the OS reports the network is back. Stored events are then sent oldest first with their original timestamps. The queue holds 1000 events by default (`maxQueueSize`), dropping the oldest beyond that. While online nothing is written to storage and `track()` is a memory-only append.

- **At-least-once, deduplicated.** SDK retries and worker redelivery can send an event twice, so the worker skips any event whose `(project_id, event_id)` is already stored (and repeats within a batch). Lookups are bounded by the batch's time window, use a bloom-filter index on `event_id`, and are split into chunks of 1000 ids so a large batch never exceeds ClickHouse's query size limit. The SDK generates `event_id` once per event, so retries are safe; if you call the API directly, send a stable `event_id` per event. Reusing one `event_id` for different events in a project drops all but the first. Two workers can only race on the same event across a consumer-group rebalance.
- **Rate limiting** (nginx gateway, HTTP 429 with `Retry-After: 1`; the SDK backs off and retries). Two layers: per client IP and per write key (header or `?write_key=`). Tune with `RATE_LIMIT_IP_RPS/BURST` and `RATE_LIMIT_KEY_RPS/BURST` (defaults 50/100 and 2000/4000). Set `TRUSTED_PROXIES` (comma-separated CIDRs) when behind a load balancer so the real client IP is used. **For load tests from one machine, raise the IP limit**, e.g. `RATE_LIMIT_IP_RPS=100000 RATE_LIMIT_IP_BURST=100000 docker compose up -d nginx`.
- The dashboard login is throttled to 10 attempts/min per IP.

## TLS

TLS is on when `deploy/certs/fullchain.pem` and `privkey.pem` exist (TLS 1.2/1.3, HTTP/2, HSTS):

| | HTTP | HTTPS |
|---|---|---|
| Ingest gateway | `:8082` | `:8443` |
| Dashboard + API | `:3000` | `:3443` |

```sh
./deploy/gen-dev-cert.sh          # self-signed, for local testing (curl -k)
# production: copy your real certs (e.g. Let's Encrypt) into deploy/certs/, then
docker compose up -d --force-recreate nginx dashboard
```

For production use the prod stack below, which publishes only the HTTPS ports. Passwords travel to the dashboard on sign-in, so don't expose `:3000` publicly without TLS.

## Production deployment (single host)

`docker-compose.prod.yml` is the same stack hardened for a real server. Compared with the dev compose file:

- `CLICKHOUSE_PASSWORD`, `POSTGRES_PASSWORD`, `ADMIN_PASSWORD` and `ADMIN_SECRET` are **required**; there are no `dev`/`admin` defaults.
- Only the two HTTPS ports are published. ClickHouse, Redpanda and the query API stay on the internal network (the dashboard reaches the query API through its `/api` proxy).
- TLS is mandatory: the gateway and dashboard refuse to start without `fullchain.pem` and `privkey.pem`.
- Redpanda runs in production mode (the dev stack's `dev-container` mode skips fsync, which is wrong for the durable queue).
- Logs are rotated; replica counts and capacity come from env.

```sh
./deploy/gen-env.sh                                   # writes .env.prod with random secrets, prints the setup code
cp /path/to/fullchain.pem /path/to/privkey.pem deploy/certs/   # or set CERTS_DIR in .env.prod
docker compose --env-file .env.prod -f docker-compose.prod.yml up -d --build
docker compose --env-file .env.prod -f docker-compose.prod.yml logs query | grep key   # default write/read keys, first start only
```

On a fresh Ubuntu VM, `sudo DASHBOARD_DOMAIN=app.example.com ./deploy/vm-setup.sh analytics.example.com you@example.com` does all of this for you: Docker, 2 GB swap, one Let's Encrypt certificate for both names with automatic renewal, `.env.prod`, and starting the stack (both hostnames' DNS must already point at the VM, with ports 80 and 443 open). ClickHouse is capped at half the machine's RAM by [`deploy/clickhouse/memory.xml`](deploy/clickhouse/memory.xml); raise it on bigger machines.

Both services share port 443 and are told apart by hostname: the SDKs send events to `https://analytics.example.com`, and people open the dashboard at `https://app.example.com` (`DASHBOARD_HOST`). Every variable, with what it does, is in [`.env.prod.example`](.env.prod.example); the ones you will most likely touch:

| Env | Default | |
|---|---|---|
| `CLICKHOUSE_PASSWORD`, `POSTGRES_PASSWORD`, `ADMIN_PASSWORD`, `ADMIN_SECRET` | – (required) | Generated by `deploy/gen-env.sh`. `ADMIN_PASSWORD` is the setup code for the owner account. |
| `DASHBOARD_HOST` | – (required) | Hostname the dashboard is served on. It needs its own DNS record and must be covered by the certificate. |
| `GATEWAY_PORT`, `GATEWAY_BIND` | 443, `0.0.0.0` | Published HTTPS port and interface. Use `127.0.0.1` behind another reverse proxy on the same host. |
| `DEMO_PROJECT_ID` | empty | Enables the public read-only demo for that project (see below). |
| `CERTS_DIR` | `./deploy/certs` | Directory with `fullchain.pem` + `privkey.pem`. |
| `TRUSTED_PROXIES` | empty | CIDRs of the load balancer/CDN in front, so rate limits use the real client IP. |
| `INGEST_REPLICAS`, `WORKER_REPLICAS` | 2, 2 | Workers beyond `KAFKA_PARTITIONS` sit idle. |
| `KAFKA_PARTITIONS` | 6 | Fixed when the topic is first created. |
| `REDPANDA_MEMORY`, `REDPANDA_SMP` | 1G, 1 | |
| `INGESTOR_CORS_ORIGINS`, `QUERY_CORS_ORIGINS` | `*`, `https://localhost` | The dashboard is same-origin and needs no CORS. |

Operating notes:

- Renew certificates by replacing the files and running `docker compose ... exec nginx nginx -s reload` (and the same for `dashboard`).
- Backups run every day by themselves (see [Backups](#backups)); point them at an S3 bucket so they survive losing the machine.
- Changing `CLICKHOUSE_PASSWORD` after the first start also needs `ALTER USER` inside ClickHouse; changing `ADMIN_SECRET` ends current demo visits (accounts are not affected).
- This is one node of ClickHouse and one of Redpanda. A host failure means downtime until it is restored from a backup; for no single point of failure, see [Deploying at scale](#deploying-at-scale).
- The query API is not published. To use it from another service, call it through the dashboard host (`https://app.example.com/api/v1/query`) with a read key.

### Backups

The `backup` service backs up both databases every day at `BACKUP_HOUR` (UTC): ClickHouse with its own `BACKUP` command, and Postgres with `pg_dump`. Redpanda is only a buffer in front of ClickHouse and isn't backed up. ClickHouse backups are incremental: a full one every `BACKUP_FULL_EVERY_DAYS` days, and in between only what changed since it. Backups older than `BACKUP_KEEP_DAYS` are deleted, but never the newest full backup or anything built on it. The Control panel shows when the last backup succeeded, and turns red if one fails or none has succeeded for a day and a half.

| Env | Default | |
|---|---|---|
| `BACKUP_S3_BUCKET` | empty | An S3-compatible bucket: AWS S3, Cloudflare R2, Backblaze B2, MinIO, and so on. With `BACKUP_S3_ENDPOINT`, `BACKUP_S3_REGION`, `BACKUP_S3_ACCESS_KEY`, `BACKUP_S3_SECRET_KEY` and `BACKUP_S3_PREFIX`. |
| `BACKUP_DIR` | `./backups` | Where backups go when no bucket is set: a folder on the same machine. It protects against mistakes, not against losing the machine. |
| `BACKUP_HOUR`, `BACKUP_KEEP_DAYS`, `BACKUP_FULL_EVERY_DAYS` | 3, 14, 7 | |

With a local folder, a backup is skipped (and reported as failing) when the disk lacks room for it plus 1 GB, so backups never fill the disk ClickHouse runs on.

```sh
B="docker compose --env-file .env.prod -f docker-compose.prod.yml"
$B exec backup backup now                  # back up right away
$B exec backup backup list                 # CHAIN/NAME of every backup
$B stop worker query                       # restoring: stop the writers first (ingestion keeps queueing in Redpanda)
$B exec backup backup restore latest --yes # or a CHAIN/NAME from the list; replaces all events and app data
$B start worker query
```

A restore replaces every event in ClickHouse and all app data in Postgres with the backup's. Try one on a spare machine before you need it.

### Public read-only demo

Set `DEMO_PROJECT_ID` to a project id and the login page gets an **Explore the live demo** button. Visitors need no password and get a 4-hour, view-only session pinned to that one project: they can build trends, funnels and retention reports and browse events, but cannot see other projects or API keys, create or delete anything, or save dashboards. This is enforced on the server (the demo pass is a signed, project-bound, read-only cookie that every write and admin endpoint refuses), not just hidden in the UI. The dashboard's API is rate limited to 10 requests/s and 8 concurrent requests per client IP, and every report runs read-only in ClickHouse with a memory cap (`QUERY_MAX_MEMORY`) over at most 2 years.

### Demo project

Every install can build a **Demo** project (id `p_demo`) from a built-in simulation: people discover the product, most drift away within a couple of weeks and some become regulars, about 40% sign up (once, with their earlier anonymous activity stitched to them), only signed-in people check out, and paid plans buy more often. 90 days come to roughly 600,000 events from 17,000 people, with about 13% stickiness and 39% week-1 retention. It also saves six cohorts and a Growth dashboard.

```sh
docker compose exec query /query demo            # or: Settings → Demo project → Create demo project
docker compose exec query /query demo -days 30   # shorter history
```

Running it again replaces the demo. The simulation is deterministic (every user and day has its own seeded random stream), so the same time window always produces the same events; when `DEMO_PROJECT_ID=p_demo`, the query service uses that to extend the demo to the present every 5 minutes, so a public demo never goes stale and never gets duplicates.

## Deploying at scale

The same images run on one machine and across many; only settings change. On a cluster there's no single point of failure: two or more ClickHouse replicas, three Redpanda (or Kafka) brokers, and as many copies of each app service as you like behind a load balancer.

| | One machine | At scale |
|---|---|---|
| ingest-api, worker, query, dashboard | Compose, `INGEST_REPLICAS`/`WORKER_REPLICAS` | Any number of copies on several machines (or ECS, Kubernetes, Nomad) behind a load balancer. Workers beyond `KAFKA_PARTITIONS` sit idle. |
| Kafka | One Redpanda container | Three or more brokers: self-hosted Redpanda, Redpanda Cloud, Amazon MSK, Confluent. Topic replication 3. |
| ClickHouse | One server | Two or more replicas plus three ClickHouse Keeper nodes, or ClickHouse Cloud. |
| Postgres | One container | Any managed Postgres with failover (RDS Multi-AZ, Cloud SQL, Neon) or your own primary and replica. |
| Backups | `backup` service to a folder or a bucket | `backup` service to a bucket (required on a cluster) |

Settings for a cluster, the same on every copy of every service:

| Env | Service | |
|---|---|---|
| `CLICKHOUSE_ADDR` | worker, query | Every replica, comma-separated, in the same order everywhere. Each service uses the first that answers, so it reads what it just wrote, and moves to the next while one is down. |
| `CLICKHOUSE_CLUSTER` | worker, query, backup | The cluster's name in the servers' `remote_servers` config. The database is then created on every replica as a `Replicated` database, and tables use replicated engines. Schema changes made while a replica is down skip it, and it catches up when it is back. `CLICKHOUSE_DB` must be a new database name, not `default`. |
| `CLICKHOUSE_SECURE` | worker, query | `1` for TLS (hosted ClickHouse, port 9440). For the backup service, use `https://…:8443` in `CLICKHOUSE_HTTP`. |
| `KAFKA_BROKERS` | ingest-api, worker | Every broker, comma-separated. |
| `KAFKA_SASL_MECHANISM`, `KAFKA_USERNAME`, `KAFKA_PASSWORD` | ingest-api, worker | `PLAIN`, `SCRAM-SHA-256` or `SCRAM-SHA-512`. |
| `KAFKA_TLS`, `KAFKA_TLS_CA_FILE` | ingest-api, worker | `1` for an encrypted connection; a CA bundle file for brokers with a private certificate. |
| `KAFKA_REPLICAS` | compose | Copies of each message when the topic is created (3 on three brokers). Create it yourself on hosted Kafka: `events`, `KAFKA_PARTITIONS` partitions, replication 3. |

Several query copies can run safely. Alerts, digests, retention and interrupted deletions are claimed in Postgres, so only one copy runs each. First-start setup and the demo's refresher take a lock. Give every query copy the same `ADMIN_PASSWORD` and `ADMIN_SECRET`: without them, each copy makes up its own setup code and demo signing key, and the copies reject each other's. The production compose file requires both already.

On ClickHouse Cloud, leave `CLICKHOUSE_CLUSTER` empty: its tables are replicated already. Set `CLICKHOUSE_SECURE=1`, and rely on its own backups for events (keep the `backup` service for Postgres, or use your Postgres provider's).

**Try it on one computer.** [`deploy/cluster/`](deploy/cluster/) runs the whole cluster locally:
- 3 Keeper nodes and 2 ClickHouse replicas;
- 3 Redpanda brokers with a SCRAM login;
- 2 copies of every app service;
- a local S3 server for backups.

[`deploy/cluster/check.sh`](deploy/cluster/check.sh) then sends events while it stops a replica, stops a broker, restarts the workers and deletes data, and finally backs up, breaks and restores. After each step it checks that every event is on both replicas exactly once. The ClickHouse server and Keeper configs in [`deploy/cluster/clickhouse/`](deploy/cluster/clickhouse/) are the ones to start from on real machines.

```sh
docker compose -f deploy/cluster/docker-compose.cluster.yml up -d --build
deploy/cluster/check.sh
docker compose -f deploy/cluster/docker-compose.cluster.yml down -v
```

**Moving from one machine to a cluster.** Point the new cluster's services at a new database name with `CLICKHOUSE_CLUSTER` set and start them once, so the replicated tables exist. Then copy the events over with `INSERT INTO newdb.events SELECT * FROM remote('old-host:9000', default.events, 'default', '<password>')`, followed by the same for `identities` and `person_props`. Move Postgres with `pg_dump` and `pg_restore`.

Sharding (splitting events across servers rather than copying them) isn't supported yet. One shard of replicas handles billions of events. When one server's disk or CPU is no longer enough, that is the next step.

## Publishing the SDKs to npm

`@infooverload/web` and `@infooverload/react-native` are published; `@infooverload/core` is private and bundled into both. `@infooverload/node` (`sdk-node/`) publishes the same way (`npm publish -w @infooverload/node`); the Python SDK goes to PyPI from `sdk-python/` (`python -m build && twine upload dist/*`). You need an npm account that owns the `@infooverload` scope (create an org with that name, or rename the scope everywhere) and 2FA enabled.

```sh
npm login
npm ci
npm version patch -w @infooverload/web -w @infooverload/react-native --no-git-tag-version   # skip for the first 0.1.0
(cd sdk-web && npm pack --dry-run)            # check the file list: dist/, README, LICENSE, package.json
npm publish -w @infooverload/web              # prepublishOnly runs typecheck, tests and build first
npm publish -w @infooverload/react-native
# until you have tried the SDKs in a real app, publish under a tag so `npm i` doesn't pick them up by default:
#   npm publish -w @infooverload/web --tag beta
```

`publishConfig.access` is already `public`. A published version can't be reused, and unpublishing is only allowed for 72 hours, so dry-run first. Afterwards tag the commit (`git tag web-v0.1.0 && git push --tags`).

## Known limits

- API keys are stored as they are (not hashed) in Postgres, so they can be shown again in Settings; treat database backups as secrets.
- On a ClickHouse cluster, a worker that retries a batch at the moment it switches to another replica can store a duplicate of an event the first replica hadn't copied over yet. A deletion made while a replica is down is applied there when it is back. If one deletion touched identity links, that replica may keep a few links the deletion removed elsewhere.
- No email sending: invites and password resets are links an admin passes on. No single sign-on or two-factor sign-in yet.
- Upgrading from a version without Postgres: on first start the query service copies projects, keys, dashboards and cohorts from ClickHouse into Postgres, checks the counts, then drops the old ClickHouse tables.
- Existing ClickHouse parts predate the `event_id` index (new inserts are indexed); dedup is still correct, just slower on old data. Run `ALTER TABLE events MATERIALIZE INDEX idx_event_id` to backfill.
- Properties are JSON text in one column; very property-heavy queries will be slower than typed columns.
- Identity stitching maps each anonymous id to the user it was most recently identified as; a shared device that two people sign in on is attributed to the later one. Merging two different user ids into one person is not supported.
- Alerts send to webhooks only (no email). A/B results are a fixed-horizon test: checking repeatedly while a test runs makes a false "win" more likely.
- On React Native, attribution comes from deep links only: there is no referrer, and installs from an app store link need your deferred-link provider (or the Play Install Referrer) passed to `trackDeepLink`.
- The SDKs can send events up to 30 days after they happened (`INGEST_MAX_EVENT_AGE`); older history goes in through import, up to 200 MB per file.
- Bulk deletion and retention rewrite ClickHouse parts; on a very large project a range deletion can take a while, and while identity links are rebuilt, people whose only links were in the deleted range briefly count as separate devices.
- The funnel comparison looks at single events and single property values, not combinations, and shows association, not cause.
- Breakdowns load the 200 largest values per metric (10 are shown); a formula or the previous period can read 0 for a value that ranks outside one metric's top 200. Flows read the 5,000 most common paths.

## Develop

```sh
cd dashboard && npm i && npm run dev     # http://localhost:5173, proxies /api to :8083
cd ingestor && go build ./... ; cd ../querying-engine && go build ./...
npm install && npm test   # sdk-core, sdk-web, sdk-react-native (npm workspaces at the repo root)
```
