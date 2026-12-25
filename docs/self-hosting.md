# Self-hosting

infoOverload runs as a set of containers: a gateway, the ingest API, workers, the query service, the dashboard, ClickHouse, Redpanda and Postgres. This page covers running them on one machine. For replicated clusters, see [Scaling](scaling.md).

- [Local](#local)
- [Production on one server](#production-on-one-server)
- [Backups](#backups)
- [Delivery guarantees](#delivery-guarantees)
- [Public demo](#public-demo)
- [Configuration reference](#configuration-reference)
- [Upgrading](#upgrading)

## Local

```sh
docker compose up -d --build
```

Open <http://localhost:3000> and create the owner account with the setup code `admin` (`ADMIN_PASSWORD`). A `Default` project with a write key and a read key is created on first start (**Settings → API keys**). Point an SDK at the ingest gateway, `http://localhost:8082`.

Ports bind to `127.0.0.1`. Set `DEV_BIND=0.0.0.0` to reach the stack from other devices (for example, a phone running your app), but set your own `ADMIN_PASSWORD`, `CLICKHOUSE_PASSWORD` and `POSTGRES_PASSWORD` first.

Scale the write path with `docker compose up -d --scale ingest-api=2 --scale worker=2`.

**HTTPS locally.** `./deploy/gen-dev-cert.sh` writes a self-signed certificate to `deploy/certs/`; then `docker compose up -d --force-recreate nginx dashboard` serves the ingest gateway on `:8443` and the dashboard on `:3443`. Passwords travel to the dashboard on sign-in, so don't expose `:3000` beyond your machine without TLS.

**Demo data.** `docker compose exec query /query demo` (or Settings → Demo project) builds a `Demo` project from a deterministic simulation: 90 days, about 600,000 events from 17,000 people, with realistic sign-up, retention and purchase behaviour. It also saves six cohorts and a Growth dashboard. `-days 30` builds less. Running it again replaces the demo.

## Production on one server

`docker-compose.prod.yml` is the same stack hardened for a public server:
- `CLICKHOUSE_PASSWORD`, `POSTGRES_PASSWORD`, `ADMIN_PASSWORD` and `ADMIN_SECRET` are required; there are no defaults.
- Only ports 443 and 80 (redirect and certificate renewal) are published. ClickHouse, Redpanda, Postgres and the query service stay on the internal network.
- TLS is mandatory. The gateway serves the ingest API on the default host and the dashboard on `DASHBOARD_HOST`, both on port 443.
- Redpanda runs in production mode, with fsync on.
- Container logs are rotated, and a backup service runs daily.

**On a fresh Ubuntu VM**, with DNS for both hostnames pointing at it and ports 80 and 443 open:

```sh
sudo DASHBOARD_DOMAIN=app.example.com ./deploy/vm-setup.sh analytics.example.com you@example.com
```

That installs Docker, adds 2 GB of swap, gets one Let's Encrypt certificate for both names (with automatic renewal), generates `.env.prod` with random secrets, and starts the stack. SDKs then send to `https://analytics.example.com`, and the dashboard is at `https://app.example.com`.

**By hand:**

```sh
./deploy/gen-env.sh                                            # .env.prod with random secrets; prints the setup code
cp /path/to/fullchain.pem /path/to/privkey.pem deploy/certs/   # or set CERTS_DIR
docker compose --env-file .env.prod -f docker-compose.prod.yml up -d --build
```

Every variable is documented in [`.env.prod.example`](../.env.prod.example). The ones you're most likely to change:

| Variable | Default | |
|---|---|---|
| `DASHBOARD_HOST` | required | Hostname for the dashboard; needs its own DNS record and must be on the certificate |
| `GATEWAY_PORT`, `GATEWAY_BIND` | `443`, `0.0.0.0` | Use `127.0.0.1` behind another reverse proxy on the same host |
| `CERTS_DIR` | `./deploy/certs` | `fullchain.pem` and `privkey.pem` |
| `TRUSTED_PROXIES` | empty | CIDRs of a load balancer or CDN in front, so rate limits see the real client IP |
| `INGEST_REPLICAS`, `WORKER_REPLICAS` | `2`, `2` | Workers beyond `KAFKA_PARTITIONS` sit idle |
| `KAFKA_PARTITIONS` | `6` | Fixed when the topic is created: choose your maximum worker count up front |
| `REDPANDA_MEMORY`, `REDPANDA_SMP` | `1G`, `1` | About 1 GB per core |
| `QUERY_MAX_MEMORY` | 1 GiB | ClickHouse memory per report (the Control panel can override it) |

Sizing: [`deploy/clickhouse/memory.xml`](../deploy/clickhouse/memory.xml) caps ClickHouse at half the machine's RAM, leaving room for Redpanda and the Go services; raise it on larger machines. A 2-vCPU, 4 GB server handles about 20,000 events/s ([benchmarks](../load-testing/README.md)).

Operating notes:
- **Certificates.** Renew by replacing the files and running `docker compose … exec nginx nginx -s reload` (and the same for `dashboard`); `vm-setup.sh` sets this up automatically.
- **Passwords.** Changing `CLICKHOUSE_PASSWORD` after the first start also needs `ALTER USER` inside ClickHouse. Rotating `ADMIN_SECRET` ends current demo visits; accounts aren't affected.
- **Calling the query API.** It isn't published. Call it through the dashboard host: `https://app.example.com/api/v1/query` with a read key.
- **Single point of failure.** One server is one point of failure. Backups bound the data loss to a day; [Scaling](scaling.md) removes the single point.

## Email

infoOverload sends four kinds of email: invites, password resets (including **Forgot your password?** on the sign-in page), alerts and digests. It needs an SMTP server; any email service offers one (Amazon SES, Postmark, SendGrid, Mailgun, Resend, Google Workspace). Without one, email is off: invites and resets are links an admin copies and passes on, and alerts and digests use webhooks.

Set these in `.env.prod`, then restart the query service:

```sh
SMTP_HOST=email-smtp.eu-west-1.amazonaws.com
SMTP_PORT=587                 # 587 with SMTP_TLS=starttls (the default), or 465 with SMTP_TLS=tls
SMTP_USERNAME=...
SMTP_PASSWORD=...
SMTP_FROM="infoOverload <analytics@example.com>"
```

- `SMTP_FROM` must be an address your service is allowed to send for (usually a verified domain with SPF and DKIM), or messages land in spam or are refused.
- Links in messages point at `APP_URL`, which the production compose file sets to `https://DASHBOARD_HOST`. The query service refuses to start with `SMTP_HOST` set and no `APP_URL`.
- `SMTP_TLS=none` sends unencrypted, and passwords are then only sent to a server on `localhost`. Use it only for a relay on the same machine, or for the dev stack's Mailpit (<http://localhost:8025> shows every message the dev stack sends).

**Check it** in the Control panel: the Email row shows the server and sender, and **Send me a test email** sends one to you at once and shows the server's error if it fails.

**How sending works.** Messages are written to an outbox table in Postgres and sent in the background within a few seconds, so a slow mail server never slows the dashboard. Each message is claimed by one query replica at a time. A failed send is retried after 1, 5 and 30 minutes, then 2 and 6 hours, up to 6 attempts; the Control panel shows how many are waiting and failed. Messages are deleted after 30 days, and invite and reset messages lose their body (the link) as soon as they're sent or given up on.

**What can be emailed to whom.** Invites and resets go to the account's own address. Alerts and digests go only to addresses of enabled accounts on this installation, at most 10 each, so nobody can use them to send mail to outside addresses. Password resets requested from the sign-in page are limited to 3 per account per hour, and the form answers the same way for every address, so it can't be used to find out who has an account.

## Backups

The `backup` service backs up both stateful stores every day at `BACKUP_HOUR` (UTC):
- **ClickHouse** with its native `BACKUP` command: a full backup every `BACKUP_FULL_EVERY_DAYS` days, and incremental backups (only changed parts) in between;
- **Postgres** with `pg_dump`.

Redpanda isn't backed up: it's a buffer, and an event is durable once a worker has inserted it into ClickHouse.

Backups older than `BACKUP_KEEP_DAYS` are deleted, but never the newest full backup or the incrementals that depend on it. The Control panel shows the last successful backup, and turns red when one fails or none has succeeded for 36 hours.

| Variable | Default | |
|---|---|---|
| `BACKUP_S3_BUCKET` | empty | Any S3-compatible bucket: AWS S3, Cloudflare R2, Backblaze B2, MinIO. Set it with `BACKUP_S3_ENDPOINT`, `BACKUP_S3_REGION`, `BACKUP_S3_ACCESS_KEY`, `BACKUP_S3_SECRET_KEY` and `BACKUP_S3_PREFIX`. ClickHouse uploads directly; the Postgres dump goes up with rclone. |
| `BACKUP_DIR` | `./backups` | Used when no bucket is set: a folder on the same disk. It recovers from mistakes, not from losing the server. A local backup is skipped (and reported) when it would leave less than 1 GB free. |
| `BACKUP_HOUR`, `BACKUP_KEEP_DAYS`, `BACKUP_FULL_EVERY_DAYS` | `3`, `14`, `7` | |

```sh
B="docker compose --env-file .env.prod -f docker-compose.prod.yml"
$B exec backup backup now                    # back up immediately
$B exec backup backup list                   # every backup, as CHAIN/NAME
$B stop worker query                         # stop the writers; ingestion keeps buffering in Redpanda
$B exec backup backup restore latest --yes   # or a CHAIN/NAME from the list
$B start worker query
```

A restore replaces every event in ClickHouse and all app data in Postgres with the backup's contents. Rehearse one on a spare machine before you need it.

## Delivery guarantees

- **Offline.** The SDKs keep working without a network. When a send fails, the queue is persisted on the device (`localStorage` or AsyncStorage) and sending pauses. The SDK then probes `GET /healthz` with backoff (10 s up to 1 min), and also when the OS reports connectivity. Stored events are sent oldest first with their original timestamps. The queue holds 1,000 events by default (`maxQueueSize`), dropping the oldest beyond that. While online, `track()` is an in-memory append and nothing touches storage.
- **At-least-once, deduplicated.** SDK retries and worker redelivery can deliver an event twice. The worker skips any `(project_id, event_id)` already stored, and repeats within a batch. Lookups are bounded to the batch's time window and use a bloom-filter index on `event_id`. The SDKs assign `event_id` once per event; if you call the HTTP API directly, send a stable `event_id`.
- **Commit after insert.** Workers commit Kafka offsets only after ClickHouse accepts the batch, so a crash means redelivery (then deduplication), never loss.
- **Late and early events.** Events older than `INGEST_MAX_EVENT_AGE` (30 days) are dropped, and the response reports how many in `X-Events-Dropped`. Timestamps more than 5 minutes in the future are set to the arrival time. Import has no age limit.
- **Rate limits** (nginx). Limits apply per client IP and per write key; the response is HTTP 429 with `Retry-After: 1`, and the SDKs back off and retry. Tune with `RATE_LIMIT_IP_RPS/BURST` and `RATE_LIMIT_KEY_RPS/BURST` (defaults 50/100 and 2,000/4,000), and raise the IP limit for load tests from one machine. Dashboard sign-in is limited to 10 attempts per minute per IP.

## Public demo

Set `DEMO_PROJECT_ID` to a project id (usually `p_demo`) and the sign-in page gets an **Explore the live demo** button. Visitors get a 4-hour, view-only session pinned to that project: they can build any report, but can't see other projects or API keys, change anything, or save dashboards. The server enforces this, not just the UI. The dashboard API is rate limited to 10 requests/s and 8 concurrent requests per IP, and reports run read-only with a memory cap.

With `DEMO_PROJECT_ID=p_demo`, the query service also extends the demo to the present every 5 minutes. The simulation is deterministic, so this never creates duplicates.

## Configuration reference

| Variable | Service | Default | |
|---|---|---|---|
| `ADMIN_PASSWORD` | query | `admin` (dev) | Setup code for the owner account; a random one is logged at start when unset |
| `ADMIN_EMAIL` | query | | Create the owner at start (first password = `ADMIN_PASSWORD`) |
| `ADMIN_SECRET` | query | random per start | Signs demo passes; set it so demo sessions survive restarts |
| `POSTGRES_URL` | query, ingest-api | compose `postgres` | App data and write keys; migrations run when the query service starts |
| `CLICKHOUSE_ADDR`, `CLICKHOUSE_DB`, `CLICKHOUSE_USER`, `CLICKHOUSE_PASSWORD` | worker, query | `clickhouse:9000`, `default` | Comma-separate several addresses on a cluster |
| `CLICKHOUSE_CLUSTER`, `CLICKHOUSE_SECURE` | worker, query | | See [Scaling](scaling.md) |
| `KAFKA_BROKERS`, `KAFKA_TOPIC`, `KAFKA_GROUP` | ingest-api, worker | `redpanda:9092`, `events`, `clickhouse-writers` | |
| `KAFKA_SASL_MECHANISM`, `KAFKA_USERNAME`, `KAFKA_PASSWORD`, `KAFKA_TLS`, `KAFKA_TLS_CA_FILE` | ingest-api, worker | | Hosted Kafka; see [Scaling](scaling.md) |
| `KAFKA_PARTITIONS`, `KAFKA_REPLICAS` | compose | `6`, `1` | Applied when the topic is created |
| `INGESTOR_BATCH_SIZE`, `INGESTOR_FLUSH_INTERVAL` | worker | `1000`, `5s` | Events per insert, and the longest an event waits |
| `INGEST_MAX_EVENT_AGE` | ingest-api | `720h` | The Control panel can override it |
| `QUERY_MAX_MEMORY` | query | 1 GiB | Bytes per report; the Control panel can override it |
| `QUERY_READ_KEYS`, `INGESTOR_WRITE_KEYS` | query, ingest-api | | Static `key:project_id,…` lists in addition to dashboard-managed keys |
| `COOKIE_SECURE` | query | auto | `1` always sets `Secure` (the prod stack does), `0` never |
| `APP_URL` | query | prod: `https://DASHBOARD_HOST` | Linked from emails, alerts and digests; required when `SMTP_HOST` is set |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_TLS`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM` | query | email off; `587`, `starttls` | See [Email](#email) |
| `ALERT_WEBHOOK_ALLOW_PRIVATE` | query | | `1` allows webhooks to internal addresses |
| `SECRETS_KEY` | query | `ADMIN_SECRET` | Encrypts stored AI API keys. Changing the secret in use makes saved keys unreadable (they must be entered again); `gen-env.sh` generates a dedicated one. |
| `AI_ALLOW_PRIVATE_ENDPOINTS` | query | dev: `1` | `1` lets AI connections use endpoints on a private network, such as Ollama next to the stack |
| `RATE_LIMIT_*`, `TRUSTED_PROXIES` | nginx | see above | |
| `INGESTOR_CORS_ORIGINS`, `QUERY_CORS_ORIGINS` | both APIs | `*` | The dashboard is same-origin and needs no CORS |
| `DEV_BIND` | dev compose | `127.0.0.1` | Interface the local stack listens on |
| `BACKUP_*` | backup | see [Backups](#backups) | |

## Upgrading

```sh
git pull
docker compose --env-file .env.prod -f docker-compose.prod.yml up -d --build
docker compose --env-file .env.prod -f docker-compose.prod.yml restart nginx   # when deploy/nginx/ changed
```

Postgres migrations run automatically when the query service starts, and several replicas can start at once. Notes for older installs:
- **Installs from before Postgres.** On first start, the query service copies projects, keys, dashboards and cohorts from ClickHouse into Postgres, checks the counts, then drops the old ClickHouse tables.
- **Data stored before the `event_id` index.** Deduplication over that data is correct, just slower. Run **Build event-id index** in the Control panel (`ALTER TABLE events MATERIALIZE INDEX idx_event_id`) to backfill it.
- **Installs from before monthly partitions.** Events used to be partitioned by day, which made reports over long ranges open hundreds of small parts. On the first start after upgrading, the query service copies the events into a table partitioned by month, swaps it in, copies events that workers wrote meanwhile, and drops the old table. Ingestion keeps running throughout, but the dashboard API starts about a minute later than usual (longer with tens of millions of events). The copy briefly needs free disk space equal to the size of the events table. If it fails, the old layout stays in place and the log says why.
- **Installs from before `first_seen`.** Retention, new users, lifecycle and "first seen" cohorts read each person's first event from a small `first_seen` table instead of scanning all history. The workers fill it from stored events once, on their first start. Until that finishes, reports compute first times the old way and give the same answers.
