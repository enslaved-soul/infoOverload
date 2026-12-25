# Query API

Every chart in the dashboard is a JSON request to the query service. Scripts, notebooks and internal tools can send the same requests with a read key and get the same numbers back.

## Authentication

| Caller | Send |
|---|---|
| Scripts | `X-Read-Key: rk_...`. The key determines the project. Create read keys in **Settings → API keys**; a revoked key stops working within about 10 seconds. |
| The dashboard | Its session cookie, `X-Project-Id`, and `X-Requested-With` on every state-changing request (CSRF protection). |

In the production stack the query service isn't exposed directly. Call it through the dashboard host: `https://app.example.com/api/v1/query`.

## Time ranges and granularity

`from` and `to` are RFC 3339 timestamps or `YYYY-MM-DD` dates (UTC). A report covers at most two years. Both are rounded down to the minute.

The same report asked for again within a minute returns the same result without querying again, so events can take up to a minute to appear in a report. Identical requests that arrive together run once. Changes made through the admin API, such as deleting data, editing cohorts or merging events, clear these results.

`granularity` is `minute`, `hour`, `day`, `week` or `month`, up to 1,500 points per series: a day by the minute, two months by the hour, four years by the day. Events are stored with millisecond precision. Buckets start at midnight in the project's time zone.

## Report types

`POST /v1/query` with a `type`:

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

// Ranking ("which video is watched most"): "leaderboard": true on a trends report with a breakdown returns every
// value of metric A (top 500) with its value, event count, distinct people and, with "compare", the previous value.
{ "type": "trends", "series": [{ "event": "video_watched", "measure": "sum", "property": "props.seconds" }],
  "group_by": "props.title", "leaderboard": true, "compare": true, "from": "...", "to": "..." }

// Active users: DAU, rolling WAU (7 d) and MAU (30 d), stickiness and new users per day. "events" defines active.
{ "type": "active", "events": ["app_opened", "purchase"], "compare": true, "from": "...", "to": "..." }

// Funnel: people (not events) who did the steps in order within the window. Break down by a step-1 property or a
// person property; "exclude" drops people who did one of those events between starting and finishing. The result
// includes the median and 90th-percentile time between steps, and conversion by start day or week.
{ "type": "funnel", "steps": ["app_opened", "signup", "purchase"], "window_seconds": 604800, "group_by": "user.plan",
  "exclude": ["support_ticket"], "from": "...", "to": "..." }

// Funnel correlation: what people who went on from step "correlate_from" to step "correlate_to" (numbered from 1)
// did differently from those who didn't (see the product guide).
{ "type": "funnel_correlation", "steps": ["app_opened", "signup", "purchase"], "window_seconds": 604800,
  "correlate_from": 2, "correlate_to": 3, "from": "...", "to": "..." }

// Flows: the most common next (or previous) events after each person's first "event" in the range, within the
// same session (or "within": "day"). Depth 1-5; the top 6 events per step plus "Other". Returns nodes and links.
{ "type": "flows", "event": "app_opened", "direction": "after", "depth": 3, "collapse": true, "from": "...", "to": "..." }

// Retention: "first_time" (default) groups people by the first time they ever did the start event;
// "recurring" by the first time within the range. "" means any event.
{ "type": "retention", "start_event": "", "return_event": "", "period": "week", "periods": 8, "mode": "first_time", "from": "...", "to": "..." }

// Lifecycle: each period's active people split into new (first time ever), returning (also active the period
// before), resurrected (back after a gap) and dormant (active the period before, not this one), plus the quick
// ratio (new + resurrected) / dormant. "events" defines active (empty = any event).
{ "type": "lifecycle", "period": "week", "events": ["app_opened"], "from": "...", "to": "..." }

// Frequency: a histogram of people by how many days ("days") or times ("events") they did "event" in the range.
{ "type": "frequency", "event": "app_opened", "measure": "days", "from": "...", "to": "..." }

// Sessions: count, median and mean length, events per session, bounce rate (one-event sessions), sessions over
// time, and the top 10 entry and exit values: event names, or a field ("props.path" for pages,
// "props.utm_source" / "props.referring_domain" for traffic sources). Includes the previous period's summary.
{ "type": "sessions", "granularity": "day", "entry_by": "props.referring_domain", "from": "...", "to": "..." }

// A/B test: each person counts once, in the variant of their first exposure, and converted if they did the
// conversion event afterwards (within "window_days"; 0 = the rest of the range). Per variant: people, conversions,
// and the rate with a 95% Wilson interval. Against the control ("" = a variant named "control", otherwise the
// largest): lift and the p-value of a two-proportion z-test. "winner" is a variant that beats the control
// significantly, if any.
{ "type": "experiment", "exposure_event": "paywall_view", "variant_by": "props.variant", "conversion_event": "purchase",
  "window_days": 7, "control": "", "from": "...", "to": "..." }
```

### Counting groups instead of people

Add `"unit": "company"` (any group type your apps send with `group()`) to count companies instead of people. It works with `trends`, `funnel`, `retention`, `active`, `lifecycle`, `frequency` and `experiment`. `unique_users` then counts distinct companies and `per_user` is events per company. A funnel follows each company through the steps (anyone in it can do each one), and retention, active and lifecycle follow companies. Events without that group are left out.

```jsonc
// Weekly active companies, by company plan
{ "type": "trends", "unit": "company", "granularity": "week", "from": "...", "to": "...",
  "series": [{ "event": "", "measure": "unique_users" }], "group_by": "group.company.plan" }
```

With `unit` set, `cohort` and `user.*` fields aren't allowed (they describe people), and one report can use the properties of one group type.

## Measures

| Measure | |
|---|---|
| `total` | Event count |
| `unique_users` | Distinct people, after identity stitching |
| `per_user` | Events per person |
| `sessions` | Distinct sessions |
| `sum` `avg` `min` `max` `median` `p90` `p99` | Over a numeric `property` |

Every series has a `total` for the whole range, computed the way the measure requires: distinct people across the range, not a sum of daily uniques. With `compare`, each series also has `prev_total` and `prev_points`. The single-metric form (`event` and `measure` at the top level) still works.

## Filters

```json
{ "field": "props.plan", "op": "eq", "value": "pro" }
```

| `field` | |
|---|---|
| `event_name`, `event_type`, `platform`, `app_version`, `os_version`, `device_model`, `user_id` | Columns every event has |
| `props.<key>` | The event's own properties |
| `user.<key>` | The person's latest value for that property (from `identify` traits or `setUserProperties`) |
| `group.<type>` | The key of the event's group of that type (`group.company` = `"acme"`) |
| `group.<type>.<key>` | That group's latest value for a property (from `group()` traits), e.g. `group.company.plan` |
| `cohort` | Membership, with `op` `in` or `not_in` and a cohort id as `value` |

Operators: `eq neq contains not_contains gt gte lt lte set not_set` (`in` and `not_in` for cohorts). Numeric comparisons need a `props.`, `user.` or `group.<type>.<key>` field.

Property keys and values are always bound as query parameters, and formulas are evaluated in Go on the results, so no user input reaches the SQL as text. Reports run read-only, with a per-query memory cap and time limit (set in the Control panel).

## People

| Endpoint | |
|---|---|
| `POST /v1/people` | People active in a range, most recent first, with their properties: `{ "from", "to", "search", "filters", "limit", "offset" }`. Or the people behind a funnel number: `"funnel": { "steps", "window_seconds", "step": 2, "mode": "reached" \| "dropped" }`. |
| `GET /v1/people/{id}` | Profile: properties, first and last seen, sessions, linked device ids, top events |
| `GET /v1/people/{id}/events?before=` | Their activity, newest first, paged |
| `GET /v1/meta/person-properties` | Person property keys apps have sent |
| `DELETE /v1/admin/projects/{id}/people/{person}` | Erase one person's events, linked device ids and properties (project admins) |

## Groups

| Endpoint | |
|---|---|
| `GET /v1/meta/groups` | Group types seen in the last 30 days, each with its number of groups and property keys (with sample values) |
| `POST /v1/groups` | Groups of a type active in a range, most recent first: `{ "type": "company", "from", "to", "search", "filters", "limit" (max 200), "offset" }`. Each has `key`, `props`, `first_seen`, `last_seen`, `events` and `people`. |
| `GET /v1/groups/{type}/{key}` | Profile: properties, first and last seen, event count, top events, and the people in it (most recently active first) |

## Cohorts

Cohorts are saved per project at `/v1/admin/projects/{id}/cohorts` and evaluated at query time. A cohort matches people who satisfy all (or any) of these conditions:
- did an event (optionally filtered) at least, at most or exactly N times in the last D days;
- did not do it;
- were first seen in the last D days;
- have a person property: `{ "type": "property", "filters": [{ "field": "user.plan", "op": "eq", "value": "pro" }] }`;
- reached, or dropped off at, a funnel step: `{ "type": "funnel", "steps": [...], "window_days": 7, "step": 1, "mode": "dropped" }`.

`POST /v1/cohorts/preview` with `{ "definition": {...} }` or `{ "cohort_id": "..." }` returns the current size and a sample.

## Metadata

| Endpoint | |
|---|---|
| `GET /v1/meta/events` | Event names |
| `GET /v1/meta/properties?event=` | Property keys of an event |
| `GET /v1/meta/values?event=&field=` | Common values of a field |
| `GET /v1/meta/schema?days=30` | Per event: count, people, first and last seen, platforms, and property types, coverage and examples (sampled from each event's latest 1,000 occurrences) |
| `GET /v1/meta/definitions` | Descriptions, hidden events and merges |

## Admin endpoints

| Endpoint | Role | |
|---|---|---|
| `PATCH /v1/admin/projects/{id}` | project admin | `name`, `timezone`, `retention_days` (0 = off), `ingest_paused`, `blocked_events` |
| `PUT /v1/admin/projects/{id}/definitions` | editor | `{ "kind": "event" \| "property", "name", "description", "hidden", "merged_into" }`; send only `kind` and `name` to clear |
| `GET/POST /v1/admin/projects/{id}/annotations`, `DELETE /v1/admin/annotations/{id}` | editor | Chart notes: `{ "at", "text" }` |
| `POST /v1/admin/dashboards/{id}/shares`, `DELETE /v1/admin/shares/{id}` | editor | Share links |
| `GET /v1/shared/{token}`, `POST /v1/shared/{token}/items/{card}` | anyone with the link | A shared dashboard and its cards (optionally `{ "range": "7d" }`) |
| `/v1/admin/dashboards/{id}/digests`, `PUT/DELETE /v1/admin/digests/{id}`, `POST /v1/admin/digests/{id}/send` | project admin | Scheduled digests. Delivered to `webhook_url`, `emails` (up to 10 addresses of accounts here), or both; on update, `"remove_webhook": true` drops the webhook. |
| `GET/POST /v1/admin/projects/{id}/alerts`, `PUT/DELETE /v1/admin/alerts/{id}`, `POST …/{id}/test`, `GET …/{id}/events` | project admin | Alerts: `{ "name", "definition", "webhook_url", "emails", "enabled" }`, with the same delivery rules as digests |
| `POST /v1/admin/projects/{id}/import[?dry_run=1]` | project admin | Import a file of past events (body = the file) |
| `POST /v1/admin/projects/{id}/deletions/preview`, `POST /v1/admin/projects/{id}/deletions`, `GET` the same | project admin with **Can delete data** | Bulk deletion: `{ "from", "to", "events", "confirm": "<project name>" }` (`to` exclusive; omit any for no limit) |
| `GET /v1/admin/system`, `PUT /v1/admin/system/settings`, `POST /v1/admin/system/actions` | owner, admin | Control panel |
| `POST /v1/admin/system/test-email` | owner, admin | Sends a test email to the caller now: `{ "ok", "to" }` or `{ "ok": false, "error" }` |
| `GET/POST /v1/admin/ai/connections`, `PATCH/DELETE /v1/admin/ai/connections/{id}`, `POST …/{id}/test` | owner, admin, or **Can manage AI** | AI connections: `{ "name", "provider": "anthropic" \| "openai", "model", "base_url", "api_key", "share_results", "is_default" }`. Keys are write-only. |

`POST /v1/auth/forgot` with `{ "email" }` (no sign-in) emails a password-reset link if the address has an enabled account and email is set up. It always answers `204` after the same delay, at most 3 links per account per hour.

## Ask AI

`POST /v1/ai/ask` (signed-in people with access to the project, `X-Project-Id`) with `{ "question", "connection_id": "" (default), "history": [{ "question", "answer", "reports": [{ "title", "report" }] }] }` answers as server-sent events, one JSON object per `data:` line:

| `type` | |
|---|---|
| `status` | Progress, e.g. "Running funnel: Sign-up to purchase" |
| `note` | Text the model wrote alongside its tool calls |
| `report` | A chart: `title`, the saved `report` definition (the dashboard's format), `from`, `to` and the full `result` |
| `answer` | The written answer |
| `error` | Why it stopped |
| `done` | `input_tokens`, `output_tokens`, `connection`, `model` |

`GET /v1/ai` lists the connections someone can pick and whether they may manage them.
