# infoOverload

Self-hosted product analytics (Mixpanel-style). Send events from your app with an SDK, then explore them in a dashboard: trends, funnels, retention, saved dashboards.

```
 SDK ──► nginx :8082 ──► ingest-api (xN) ──► Redpanda ──► worker (xN) ──► ClickHouse
                                                                              ▲
                          Dashboard :3000 ──► query API :8083 ────────────────┘
```

| Service | Dir | Role |
|---|---|---|
| `ingest-api` | `ingestor/` | Validates the write key, stamps `project_id`, publishes to Redpanda. Stateless, scale it out. |
| `worker` | `ingestor/cmd/worker` | Consumer group: batches events (1000 / 5s), inserts into ClickHouse, then commits offsets. |
| `query` | `querying-engine/` | Query API (`/v1/query`), plus admin API for projects, keys and saved dashboards. |
| `dashboard` | `dashboard/` | React SPA (served by nginx, which proxies `/api` to `query`). |
| SDK | `sdk-web/` | Browser SDK: `init`, `track`, `page`, `identify`, `reset`. |

## Run it

```sh
docker compose up -d --build
# scale the write path
docker compose up -d --scale ingest-api=2 --scale worker=2
```

1. Open <http://localhost:3000> and sign in with `ADMIN_PASSWORD` (default `admin` — **change it**: `ADMIN_PASSWORD=... docker compose up -d`).
2. **Settings → API keys** has the write key for the SDK. A `Default` project and keys are created on first start.
3. Send events with the SDK (`endpoint` = the nginx gateway, `http://<host>:8082`):
   ```ts
   import { init, track } from "@infooverload/web";
   init({ writeKey: "wk_...", endpoint: "http://localhost:8082" });
   track("app_opened", { plan: "pro" });
   ```
4. **Insights** to build a report, **Save to dashboard** to pin it.

## Concepts

- **Projects & keys.** A project is an isolated dataset. *Write keys* (SDK, send-only) and *read keys* (scripts, query-only) are managed in the dashboard and stored in ClickHouse; revocation takes effect within ~10s.
- **Events.** `track(name, props)`; `props` is free-form JSON. Every event also carries `anon_id`, `user_id` (after `identify`), `session_id`, platform/app version/OS/device. A "user" is `user_id` if set, else `anon_id`.
- **Reports.** Trends (total events or unique users, filters, breakdown, hour/day/week/month), funnels (ordered steps within a window), retention (cohort by first start-event in range). Time is UTC.

## Query API

`POST /v1/query` with either `X-Read-Key: rk_...` or the dashboard's admin token + `X-Project-Id`.

```jsonc
// "How many app_opened events this week, by platform?"
{ "type": "trends", "event": "app_opened", "measure": "total",
  "group_by": "platform", "granularity": "day",
  "filters": [{ "field": "props.plan", "op": "eq", "value": "pro" }],
  "from": "2026-11-24", "to": "2026-12-01" }

{ "type": "funnel", "steps": ["app_opened", "signup"], "window_seconds": 604800, "from": "...", "to": "..." }
{ "type": "retention", "start_event": "app_opened", "return_event": "app_opened", "period": "week", "periods": 8, "from": "...", "to": "..." }
```

Filter `field`: a column (`platform`, `app_version`, `os_version`, `device_model`, `event_type`, `user_id`) or `props.<key>`. Ops: `eq neq contains not_contains gt gte lt lte set not_set` (numeric ops need a `props.` field). Property keys and values are always bound as query parameters.

Helper endpoints: `GET /v1/meta/events`, `/v1/meta/properties?event=`, `/v1/meta/values?event=&field=`.

## Configuration

| Env | Service | Default | |
|---|---|---|---|
| `ADMIN_PASSWORD` | query | `admin` (compose) | Dashboard login. If unset outside compose, a random one is logged at startup. |
| `ADMIN_SECRET` | query | derived from password | Token signing secret. |
| `QUERY_READ_KEYS` / `INGESTOR_WRITE_KEYS` | query / ingest-api | – | Optional static `key:project_id,…` lists, in addition to keys created in the dashboard. |
| `KAFKA_PARTITIONS` | compose | 6 | Partitions of the `events` topic (max parallel workers). |
| `INGESTOR_BATCH_SIZE`, `INGESTOR_FLUSH_INTERVAL` | worker | 1000, 5s | |
| `*_CORS_ORIGINS` | both APIs | `*` | |

## Known limits

- Delivery is at-least-once; a worker crash between insert and offset commit can duplicate events (no dedup on `event_id` yet).
- No TLS or rate limiting at nginx — put it behind your own TLS terminator.
- One admin password (no per-user accounts). Read keys are stored in plaintext in ClickHouse.
- Properties are JSON text in one column; very property-heavy queries will be slower than typed columns.
- Retention treats a user's cohort as their first start-event *within the selected range*.

## Develop

```sh
cd dashboard && npm i && npm run dev     # http://localhost:5173, proxies /api to :8083
cd ingestor && go build ./... ; cd ../querying-engine && go build ./...
cd sdk-web && npm test
```
