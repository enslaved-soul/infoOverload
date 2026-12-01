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
| Web SDK | `sdk-web/` | Browser SDK: `init`, `track`, `page`, `identify`, `reset`. |
| React Native SDK | `sdk-react-native/` | iOS + Android: adds `screen`, app lifecycle events, offline queue ([docs](sdk-react-native/README.md)). |
| SDK core | `sdk-core/` | Shared queue / retry / session / client logic, bundled into both SDKs (not published on its own). |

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
4. **Events** lists every event type with its volume, users, platforms and properties (type, how often it appears, example values), with one-click hand-off to Insights. **Insights** builds a report and **Save to dashboard** pins it.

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

Helper endpoints: `GET /v1/meta/events`, `/v1/meta/properties?event=`, `/v1/meta/values?event=&field=`, and `GET /v1/meta/schema?days=30` (per-event counts, users, first/last seen, platforms, and property types/coverage/examples; properties are sampled from each event's latest 1000 occurrences).

## Configuration

| Env | Service | Default | |
|---|---|---|---|
| `ADMIN_PASSWORD` | query | `admin` (compose) | Dashboard login. If unset outside compose, a random one is logged at startup. |
| `ADMIN_SECRET` | query | derived from password | Token signing secret. |
| `RATE_LIMIT_*`, `TRUSTED_PROXIES` | nginx | see above | Gateway rate limits. |
| `QUERY_READ_KEYS` / `INGESTOR_WRITE_KEYS` | query / ingest-api | – | Optional static `key:project_id,…` lists, in addition to keys created in the dashboard. |
| `KAFKA_PARTITIONS` | compose | 6 | Partitions of the `events` topic (max parallel workers). |
| `INGESTOR_BATCH_SIZE`, `INGESTOR_FLUSH_INTERVAL` | worker | 1000, 5s | |
| `*_CORS_ORIGINS` | both APIs | `*` | |

## Delivery, duplicates and rate limits

- **Offline.** Both SDKs keep working without a network. When a send gets no response (or the browser/device reports it's offline), events are stored on the device right away (`localStorage` / AsyncStorage), sending pauses, and the SDK checks `GET /healthz` on a backoff schedule (10 s up to 1 min) plus whenever the OS reports the network is back. Stored events are then sent oldest first with their original timestamps. The queue holds 1000 events by default (`maxQueueSize`), dropping the oldest beyond that. While online nothing is written to storage and `track()` is a memory-only append.

- **At-least-once, deduplicated.** SDK retries and worker redelivery can send an event twice, so the worker skips any event whose `(project_id, event_id)` is already stored (and repeats within a batch). Lookups are bounded by the batch's time window and use a bloom-filter index on `event_id`. The SDK generates `event_id` once per event, so retries are safe; if you call the API directly, send a stable `event_id` per event. Reusing one `event_id` for different events in a project drops all but the first. Two workers can only race on the same event across a consumer-group rebalance.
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

In production, publish only the HTTPS ports (e.g. `443:8443`, `3443:443`) and drop the plain ones in `docker-compose.yml`. The dashboard sends the admin password, so don't expose `:3000` publicly without TLS.

## Known limits

- One admin password (no per-user accounts). Read keys are stored in plaintext in ClickHouse.
- Existing ClickHouse parts predate the `event_id` index (new inserts are indexed); dedup is still correct, just slower on old data. Run `ALTER TABLE events MATERIALIZE INDEX idx_event_id` to backfill.
- Properties are JSON text in one column; very property-heavy queries will be slower than typed columns.
- Retention treats a user's cohort as their first start-event *within the selected range*.

## Develop

```sh
cd dashboard && npm i && npm run dev     # http://localhost:5173, proxies /api to :8083
cd ingestor && go build ./... ; cd ../querying-engine && go build ./...
npm install && npm test   # sdk-core, sdk-web, sdk-react-native (npm workspaces at the repo root)
```
