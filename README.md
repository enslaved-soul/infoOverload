# infoOverload

**Open-source product analytics you host yourself.** A self-hosted alternative to Mixpanel and Amplitude.

Instrument web, mobile and backend apps with an SDK, then answer the questions product teams ask every week: who is active, where people drop out of a funnel, who comes back, and what converters do differently. Events flow through a Kafka-compatible queue into ClickHouse. A single 2-vCPU server ingests about 20,000 events/s with no data loss, and the same containers scale out to a replicated cluster.

[Live demo](https://app.infooverload.in) · [Website](https://infooverload.in) · [Product guide](docs/guide.md) · [Query API](docs/query-api.md) · [Self-hosting](docs/self-hosting.md) · [Scaling](docs/scaling.md)

![The Overview board: active users, DAU, WAU, MAU, stickiness and new users, with change against the previous period](site/img/overview-light.webp)

## Why infoOverload

- **Your data stays on your infrastructure.** No third-party processor, no per-event pricing, no sampling. Raw events sit in your ClickHouse, so you can query them with SQL.
- **People, not devices.** Identity stitching links each anonymous device to the account it later signs in to, so a visitor who browses and then signs up counts once, and funnels across sign-up work.
- **Accepted events are never lost.** The ingest API acknowledges an event only after it's written to a durable queue (replicated on a cluster). Workers commit offsets only after ClickHouse accepts the batch, and duplicates are dropped by event id. Load tests stored 5,728,734 of 5,728,734 accepted events, overload included.
- **Metrics defined the way product teams expect.** Unique users, retention, stickiness and funnels follow Mixpanel and Amplitude semantics. Integration tests check them against hand-computed values.
- **Runs on one server, scales to a cluster.** Start with `docker compose up`. Add ClickHouse replicas, Kafka brokers and service replicas by configuration alone.

## Features

| | |
|---|---|
| **Ask AI** | Questions in plain language, answered with charts by the model of your choice (Claude, OpenAI, Gemini, or a local model) using your own API key. Save charts and answers to dashboards, or ask it to: it offers dashboards, cohorts and chart notes for you to confirm. |
| **Analysis** | Trends with formulas and rankings, funnels, funnel correlation ("what converters do differently"), retention, flows, active users, lifecycle, frequency, sessions and traffic sources, A/B tests |
| **People** | Profiles with full event history, person properties from `identify()`, behavioural and property cohorts usable as a filter in every report |
| **Accounts (B2B)** | Put people in companies, teams or workspaces with `group()`. Any report can count companies instead of people ("weekly active companies", funnels and retention per company), and company properties work as filters and breakdowns. A company page lists its properties, people and top events. |
| **Sharing and alerting** | Dashboards, read-only share links, scheduled digests and threshold or anomaly alerts by email, Slack or any webhook, chart annotations, CSV export |
| **Data management** | Event descriptions, hiding and merging; historical import (JSON, Mixpanel export, CSV); per-project time zones, retention, ingestion pause and blocklists; bulk and per-person deletion |
| **Operations** | Roles and per-project access, invites and password resets by email (through your own SMTP server), audit log, a control panel for health and live tuning, daily incremental backups to S3 |

The [product guide](docs/guide.md) explains how each report computes its numbers.

## Quick start

```sh
git clone https://github.com/enslaved-soul/infoOverload.git && cd infoOverload
docker compose up -d --build
```

1. Open <http://localhost:3000> and create the owner account with the setup code `admin`.
2. Copy the write key from **Settings → API keys**.
3. Send events:

```ts
import { init, track, identify } from "@infooverload/web";

init({ writeKey: "wk_...", endpoint: "http://localhost:8082" });
track("checkout_started", { items: 3, value: 49.9 });
identify("user-42", { plan: "pro" });   // earlier anonymous events now belong to user-42
```

To explore every report before sending your own data, build the demo project: `docker compose exec query /query demo` (90 days of simulated activity from 17,000 people).

## SDKs

| SDK | Install | |
|---|---|---|
| Browser | `npm i @infooverload/web` | Page views, sessions, UTM and referrer attribution; optional autocapture of page changes, clicks and form submits. [Docs](sdk-web/README.md) |
| React Native | `npm i @infooverload/react-native` | iOS and Android: screens, app lifecycle, deep links, offline queue. [Docs](sdk-react-native/README.md) |
| iOS and macOS (Swift) | Swift Package, from [`sdk-ios/`](sdk-ios/) | iOS 14+ and macOS 12+, SwiftUI, UIKit and AppKit; app lifecycle, offline queue, no dependencies. [Docs](sdk-ios/README.md) |
| Android (Kotlin) | Gradle module or AAR, from [`sdk-android/`](sdk-android/) | minSdk 21, Kotlin or Java; app lifecycle, offline queue, no dependencies besides the Kotlin standard library. [Docs](sdk-android/README.md) |
| Node.js | `npm i @infooverload/node` | Server-side events with explicit user ids and timestamps; `flush()` for serverless. [Docs](sdk-node/README.md) |
| Python | `pip install infooverload` | Standard library only, thread-safe background sender. [Docs](sdk-python/README.md) |

Every SDK has `group()` for account-level analytics (companies, teams, workspaces). The client SDKs batch events in memory (`track()` costs about a microsecond and never blocks). Offline, they persist events on the device and resend them with their original timestamps. Every event carries a unique id, so retries can't double count. Anything that can make an HTTP request can also send to `POST /v1/batch` directly.

## Self-hosting

On a fresh Ubuntu VM with DNS for both hostnames pointing at it:

```sh
sudo DASHBOARD_DOMAIN=app.example.com ./deploy/vm-setup.sh analytics.example.com you@example.com
```

That installs Docker, gets a Let's Encrypt certificate with automatic renewal, generates secrets, and starts the production stack (`docker-compose.prod.yml`). The stack has TLS on port 443 only, internal services off the public network, rotated logs, and a daily backup service. To set it up by hand, configure backups, or see every setting, read [Self-hosting](docs/self-hosting.md).

| | One server | Cluster |
|---|---|---|
| Ingest, workers, query, dashboard | Docker Compose replicas | Replicas behind a load balancer |
| Queue | One Redpanda broker | Three brokers, replication factor 3 (Redpanda, MSK, Confluent) |
| ClickHouse | One server | Replicated across two or more servers with ClickHouse Keeper, or ClickHouse Cloud |
| Postgres | One container | Managed Postgres with failover |

Moving between them is a configuration change; [Scaling](docs/scaling.md) has the settings, a local three-broker, two-replica cluster, and a script that tests failover.

## Performance

Measured with k6 against one AWS t3.medium (2 vCPU, 4 GB) running every component ([method and full results](load-testing/README.md)):

| | |
|---|---|
| Ingestion | ~20,000 events/s with the SDKs' default batching (p95 56 ms); peak ~23,000 events/s |
| Concurrent users | ~10,000 people sending at once (~2,000 requests/s, p95 72 ms): roughly an app with 100k–1M daily active users |
| Durability | 5,728,734 events accepted, 5,728,734 stored, no duplicates, including runs past capacity |
| Queries under full ingest load | p95 over 357,000 events: trends 87–161 ms, funnel 226 ms, retention 559 ms |

CPU is the limit. Past capacity, the gateway slows and sheds requests with `429`, which the SDKs retry; accepted events are never dropped.

## Architecture

```
 SDKs ──► nginx ──► ingest-api ──► Redpanda ──► workers ──► ClickHouse ◄── query API ◄── dashboard
                        │                                                     │
                        └──────────────────► Postgres ◄───────────────────────┘
                                  (accounts, projects, keys, dashboards)
```

| Component | Role |
|---|---|
| **nginx** | TLS termination, per-IP and per-key rate limits, load balancing across ingest replicas |
| **ingest-api** (Go, [`ingestor/`](ingestor/)) | Validates the write key and applies project rules, then publishes to Redpanda keyed by project. Stateless. |
| **Redpanda** | Kafka-compatible durable buffer, so a slow or restarting database never makes clients wait or lose events |
| **worker** (Go, [`ingestor/`](ingestor/)) | Consumer group that batches inserts into ClickHouse, deduplicates by event id, and commits offsets after the insert |
| **ClickHouse** | Event storage. Materialized views maintain identity links and person properties on every insert. |
| **query** (Go, [`querying-engine/`](querying-engine/)) | Compiles reports to parameterized ClickHouse SQL; also handles accounts, alerts, digests, retention and backup status |
| **Postgres** | App data: users, sessions, projects, keys, dashboards, cohorts, alerts, audit log |
| **dashboard** (React, TypeScript, [`dashboard/`](dashboard/)) | The UI, served by nginx, which proxies `/api` to the query service |

## Limits

- **Sign-in.** No SSO and no two-factor authentication yet. Email needs an SMTP server you provide; without one, invites and password resets are links an admin passes on.
- **Groups.** Up to 5 group types per event. A report counts one group type at a time, and can't combine that with cohorts or person properties. An event belongs to the groups the SDK knew when it was sent; calling `group()` doesn't move earlier events.
- **Native SDKs** aren't in a package registry yet: install the Swift package from a checkout of this repository, and the Android SDK as a local module or Maven-local build.
- **Late events.** The SDKs can send events up to 30 days late; older history goes in through import (200 MB per file).
- **Properties** are stored as JSON text in one column. Very property-heavy queries are slower than typed columns would be.
- **Identity stitching** maps each anonymous id to the user it was most recently identified as; a shared device is attributed to whoever signed in last. Merging two user ids isn't supported.
- **Breakdowns** load the 200 largest values per metric (10 are charted). Flows read the 5,000 most common paths.
- **Statistics.** A/B results use a fixed-horizon test, so peeking inflates false positives. Funnel correlation shows association, not cause.
- **React Native attribution** comes from deep links only; install attribution from app stores needs your deferred-link provider.
- **API keys** are stored unhashed, so they can be shown again; treat database backups as secrets.
- **No sharding yet:** each ClickHouse replica holds all events. See [Scaling](docs/scaling.md#limits) for the edge cases during failover.

## Development

```sh
cd dashboard && npm i && npm run dev          # http://localhost:5173, proxies /api to :8083
cd ingestor && go test ./...
cd querying-engine && go test ./...
npm install && npm test                       # SDKs (npm workspaces)
```

Integration tests run against the dev stack's ClickHouse, Postgres and Mailpit (sent mail shows at <http://localhost:8025>). They load hand-built users and check every metric against hand-computed values, and run alerts end to end against a local webhook:

```sh
cd querying-engine
CLICKHOUSE_ADDR=localhost:9001 CLICKHOUSE_PASSWORD=dev \
POSTGRES_URL='postgres://infooverload:dev@localhost:5433/infooverload?sslmode=disable' \
go test -tags integration -p 1 ./...
```

Releasing the SDKs: [docs/publishing-sdks.md](docs/publishing-sdks.md).

## License

[MIT](LICENSE)
