# Load testing (k6)

[k6](https://k6.io) scripts that drive the real SDK-facing API (`POST /v1/batch`, same payload and batch size as the SDKs) and the real query API (the requests the dashboard builds). Install k6 with `brew install k6` (other platforms: <https://grafana.com/docs/k6/latest/set-up/install-k6/>).

| Script | What it does | When |
|---|---|---|
| `ingest-smoke.js` | 1 user, 20 requests | First: proves URL, key, TLS and payload |
| `ingest-load.js` | Steady arrival rate (`EPS`), ramp up, hold, ramp down | Capacity at an expected load |
| `ingest-stress.js` | Steps up every minute (`STEPS`) until something gives | Finding the breaking point (not meant to pass) |
| `ingest-spike.js` | Baseline, sudden 10x surge for 30 s, recovery | Push-notification / launch bursts |
| `ingest-soak.js` | Moderate load for a long time (default 30 m) | Leaks, memory growth, lag creeping up |
| `ingest-ratelimit.js` | Burst of single events from one IP | Checks 429 + `Retry-After`, and no 5xx |
| `seed.js` | Loads `TOTAL` events with timestamps spread over `BACKFILL_DAYS` | Giving the query tests realistic history |
| `query-load.js` | Dashboard queries: trends (4 variants), funnel, retention | Read performance |
| `mixed.js` | Ingest at `EPS` while `VUS` people use the dashboard | Realistic: do queries slow ingestion? |

## Settings (`-e NAME=value`)

| Name | Default | |
|---|---|---|
| `BASE_URL` | `http://localhost:8082` | Ingest gateway, e.g. `https://analytics.example.com` |
| `WRITE_KEY` | required for ingest | A write key (`wk_...`) |
| `QUERY_URL` | `http://localhost:8083` | Query API. Through the dashboard proxy: `http://localhost:3000/api` or `https://<dashboard-host>/api` (in production the query service is not published) |
| `READ_KEY` | | A read key (`rk_...`), preferred for query tests |
| `ADMIN_PASSWORD`, `PROJECT_ID` | | Alternative to `READ_KEY`: logs in once in `setup()`; first project is used if `PROJECT_ID` is empty |
| `EPS` | 500 | Target **events** per second. Requests/s = `EPS / BATCH` |
| `BATCH` | 20 | Events per request (SDK default 20, API max 500) |
| `DURATION` | `2m` (soak: `30m`) | Steady-state length |
| `USERS` | 5000 | Simulated user population. For demo data use ~1 user per 5 events (e.g. 30000 for 150k events) |
| `RECENCY` | 6 | With `BACKFILL_DAYS`: how strongly activity favours recently joined users (higher = lower retention) |
| `BACKFILL_DAYS` | 0 | Spread timestamps over the past N days |
| `STEPS` | `200,500,1000,2000,4000` | Events/s per step for `ingest-stress.js` |
| `SPIKE_EPS` | 2000 | Peak for `ingest-spike.js` |
| `TOTAL` | 100000 | Events for `seed.js` |
| `VUS` | 5 (mixed: 3) | Concurrent dashboard users |
| `TAG` | `k6` | Written to `props.load_test` on every event |

## Examples

```sh
cd load-testing
export WK=wk_...  RK=rk_...  H=https://analytics.example.com  DASH=https://app.example.com

k6 run -e WRITE_KEY=$WK -e BASE_URL=$H ingest-smoke.js
k6 run -e WRITE_KEY=$WK -e BASE_URL=$H -e EPS=1500 -e DURATION=2m ingest-load.js
k6 run -e WRITE_KEY=$WK -e BASE_URL=$H -e TOTAL=100000 -e BACKFILL_DAYS=30 seed.js
k6 run -e READ_KEY=$RK -e QUERY_URL=$DASH/api -e VUS=5 query-load.js
k6 run -e WRITE_KEY=$WK -e BASE_URL=$H -e READ_KEY=$RK -e QUERY_URL=$DASH/api -e EPS=500 mixed.js
```

A failed threshold makes `k6` exit non-zero, so the scripts also work in CI. The thresholds are in `lib/thresholds.js` and at the top of each script.

## Before you point this at a real server

1. **Use a separate project.** Create one in the dashboard (Settings → Projects) and use its keys, so test data stays out of real analytics. Every test event also carries `props.load_test`.
2. **The gateway rate limit.** Default 50 requests/s per IP (burst 100) and 2000/s per write key. Requests, not events: with `BATCH=20`, 1000 events/s is only 50 requests/s. Stress, spike and big seeds from one machine exceed it. Raise the per-IP limit for the run, then restore it:
   ```sh
   # server, .env.prod: RATE_LIMIT_IP_RPS=1000000 and RATE_LIMIT_IP_BURST=1000000
   docker compose --env-file .env.prod -f docker-compose.prod.yml up -d --force-recreate nginx
   ```
   While it is raised, nobody is throttled, so keep the window short. `ingest-ratelimit.js` is meant to run with the limits **on**.
3. **Watch the server** while a test runs (`docker stats`, `free -m`, load average). `ingest-stress.js` can push a small machine over.
4. **Clean up** when finished:
   ```sql
   ALTER TABLE events DELETE WHERE JSONExtractString(props, 'load_test') = 'k6';
   ```

## Results: AWS t3.medium (2 vCPU, 4 GB), 2026-12-11

Run from a laptop in India to `ap-south-1` (about 45 ms round trip), single ClickHouse and Redpanda node, 2 ingest-api and 2 worker containers, per-IP rate limit raised.

| Test | Result |
|---|---|
| Smoke | 20/20 accepted, p95 56 ms |
| Load, 300 events/s for 2 min | 43,040 events, 100% accepted, p95 53 ms, p99 186 ms. Server load average < 1 |
| Load, 1,500 events/s for 2 min | 214,040 events, 100% accepted, p95 51 ms, p99 154 ms. Server load average < 1, worker ~6% CPU |
| Seed, 100,000 events in batches of 200 | Accepted at about 14,000 events/s |
| Integrity | Every accepted event reached ClickHouse: 357,480 rows, 357,480 unique `event_id`s, consumer lag 0 |
| Queries, 5 users, 357k rows | All 6 query types 200 OK. p95: trends 87-161 ms, funnel 226 ms, retention 559 ms |
| Mixed, 500 events/s + 3 dashboard users | Ingest p95 48 ms, queries p95 296 ms, no errors, lag 0 |
| Rate limit (limits on) | 4,491 requests: 846 accepted, 3,645 `429` with `Retry-After`, 0 other |

Not yet run: stress (breaking point), spike and soak. Memory sat around 1.5-1.8 GB of 3.7 GB throughout.

**Finding: one project uses one worker.** Events are keyed by `project_id`, so all of a project's traffic goes to one Kafka partition and one worker consumes it (the others idle). It is not a limit at these volumes (the busy worker used about 6% CPU at 1,300 events/s), but adding workers will not speed up a single very busy project.
