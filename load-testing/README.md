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
| `ingest-step.js` + `run-ceiling.sh` | Holds one request rate (with `BATCH` events each) per step and climbs a ladder until ingestion stops keeping up, while a steady stream of dashboard queries checks that reads still work | Finding the real ingestion ceiling |
| `query-load.js` | Dashboard queries: trends (4 variants), funnel, retention | Read performance; run it against the built-in Demo project, which has 90 days of history |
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
| `USERS` | 5000 | Simulated user population |
| `STEPS` | `200,500,1000,2000,4000` | Events/s per step for `ingest-stress.js` |
| `SPIKE_EPS` | 2000 | Peak for `ingest-spike.js` |
| `VUS` | 5 (mixed: 3) | Concurrent dashboard users |
| `TAG` | `k6` | Written to `props.load_test` on every event |

## Examples

```sh
cd load-testing
export WK=wk_...  RK=rk_...  H=https://analytics.example.com  DASH=https://app.example.com

k6 run -e WRITE_KEY=$WK -e BASE_URL=$H ingest-smoke.js
k6 run -e WRITE_KEY=$WK -e BASE_URL=$H -e EPS=1500 -e DURATION=2m ingest-load.js
k6 run -e READ_KEY=$RK -e QUERY_URL=$DASH/api -e VUS=5 query-load.js
k6 run -e WRITE_KEY=$WK -e BASE_URL=$H -e READ_KEY=$RK -e QUERY_URL=$DASH/api -e EPS=500 mixed.js
```

A failed threshold makes `k6` exit non-zero, so the scripts also work in CI. The thresholds are in `lib/thresholds.js` and at the top of each script.

## Before you point this at a real server

1. **Use a separate project.** Create one in the dashboard (Settings → Projects) and use its keys, so test data stays out of real analytics. Every test event also carries `props.load_test`.
2. **The gateway rate limit.** Default 50 requests/s per IP (burst 100) and 2000/s per write key. Requests, not events: with `BATCH=20`, 1000 events/s is only 50 requests/s. Stress and spike tests from one machine exceed it. Raise the per-IP limit for the run, then restore it:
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

## Results: AWS t3.medium (2 vCPU, 4 GB)

All components on one t3.medium; k6 run from a laptop over the internet. In every run the server's two cores were saturated before the load generator was (load average 5-7), so the ceilings below are the server's.

### Ingestion ceiling (2026-12-12, `run-ceiling.sh`, 45 s per step, per-IP and per-key limits lifted)

Gateway tuned: 16,384 connections per nginx worker, a keep-alive pool to the ingest API, and no access-log line for successful ingests.

| Step | Delivered | Accepted | p50 / p95 / p99 | Queries during the step |
|---|---|---|---|---|
| Batches of 20, 500 req/s | 498 req/s (10k events/s) | 100% | 30 / 35 / 42 ms | 100% ok, p95 248 ms |
| Batches of 20, 1,000 req/s | 995 req/s (20k events/s) | 100% | 32 / 56 / 99 ms | 100% ok, p95 459 ms |
| Batches of 20, 1,500 req/s | 1,172 req/s (23k events/s) | 98.4% | 68 / 918 / 1,952 ms | 95.5% ok, p95 1.4 s |
| Single events, 1,000 req/s | 997 req/s | 100% | 29 / 35 / 58 ms | 100% ok |
| Single events, 2,000 req/s | 1,989 req/s | 100% | 32 / 72 / 143 ms | 100% ok, p95 316 ms |
| Single events, 3,000 req/s | 1,937 req/s | 95.8% | 50 / 659 / 1,030 ms | 84% ok |

Before tuning (default nginx: 1,024 connections per worker, a new upstream connection per request, every request logged), the same server reached the same throughput but with much worse latency at the top (single events at 2,000 req/s: p95 490 ms; batches at 1,000 req/s: p95 139 ms) and collapsed harder past it (reads 18-28% ok).

Integrity: across all eight ladders, including the overload steps, 5,728,734 events were accepted and 5,728,734 stored, all unique. Requests that failed were never acknowledged, so the SDK retries them.

### Earlier functional runs (2026-12-11)

| Test | Result |
|---|---|
| Smoke | 20/20 accepted, p95 56 ms |
| Load, 1,500 events/s for 2 min | 214,040 events, 100% accepted, p95 51 ms |
| Bulk load, 100,000 events in batches of 200 | About 14,000 events/s |
| Queries, 5 users, 357k rows | All 6 query types 200 OK. p95: trends 87-161 ms, funnel 226 ms, retention 559 ms |
| Mixed, 500 events/s + 3 dashboard users | Ingest p95 48 ms, queries p95 296 ms, no errors |
| Rate limit (limits on) | 4,491 requests: 846 accepted, 3,645 `429` with `Retry-After`, 0 other |

**One project uses one worker.** Events are keyed by `project_id`, so all of a project's traffic goes to one Kafka partition and one worker consumes it. In the ceiling runs that worker fell behind at 20k+ events/s (lag up to ~28k records) and caught up within seconds afterwards; more workers do not help a single very busy project.
