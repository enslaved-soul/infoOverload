# Scaling

The same images run on one server and on a replicated cluster; only configuration changes. A cluster has no single point of failure:
- two or more ClickHouse replicas, coordinated by three ClickHouse Keeper nodes;
- three Kafka-compatible brokers, with every message replicated to all three;
- any number of stateless ingest, worker and query replicas behind a load balancer.

## Topology

| Component | One server | Cluster |
|---|---|---|
| ingest-api, worker, query, dashboard | Compose, `INGEST_REPLICAS` / `WORKER_REPLICAS` | Replicas across machines (ECS, Kubernetes, Nomad, or Compose per host) behind a load balancer. Workers form a Kafka consumer group: at most one per partition does work. |
| Queue | One Redpanda broker | Three or more brokers: Redpanda (self-hosted or Cloud), Amazon MSK, Confluent. Topic replication factor 3; producers wait for all in-sync replicas. |
| ClickHouse | One server | One shard of two or more replicas plus three Keeper nodes, or ClickHouse Cloud |
| Postgres | One container | Managed Postgres with failover (RDS Multi-AZ, Cloud SQL, Neon), or your own primary and standby |
| Backups | To a bucket or a local folder | To a bucket (required) |

## Configuration

Set these identically on every replica of every service:

| Variable | Service | |
|---|---|---|
| `CLICKHOUSE_ADDR` | worker, query | Every ClickHouse replica, comma-separated, in the same order everywhere. Each service uses the first replica that answers (so it reads its own writes) and fails over to the next. |
| `CLICKHOUSE_CLUSTER` | worker, query, backup | The cluster name from the servers' `remote_servers` config. The events database is created `ON CLUSTER` as a `Replicated` database, and tables use `Replicated*MergeTree` engines. DDL waits only for live replicas; a replica that was down replays it when it returns. `CLICKHOUSE_DB` must name a new database, not `default`. |
| `CLICKHOUSE_SECURE` | worker, query | `1` for TLS (hosted ClickHouse, port 9440). The backup service takes `https://…:8443` in `CLICKHOUSE_HTTP`. |
| `KAFKA_BROKERS` | ingest-api, worker | Every broker, comma-separated |
| `KAFKA_SASL_MECHANISM`, `KAFKA_USERNAME`, `KAFKA_PASSWORD` | ingest-api, worker | `PLAIN`, `SCRAM-SHA-256` or `SCRAM-SHA-512` |
| `KAFKA_TLS`, `KAFKA_TLS_CA_FILE` | ingest-api, worker | `1` for TLS; a CA bundle for brokers with a private certificate |
| `KAFKA_REPLICAS` | compose | Replication factor when the topic is created. On hosted Kafka, create the topic yourself: `events`, `KAFKA_PARTITIONS` partitions, replication 3. |
| `ADMIN_PASSWORD`, `ADMIN_SECRET` | query | Must match across query replicas, or each generates its own setup code and demo signing key |

**Several query replicas.** Background work is coordinated through Postgres:
- Alerts, digests and retention jobs are claimed with `FOR UPDATE SKIP LOCKED`, so exactly one replica runs each.
- A bulk deletion is claimed by heartbeat: another replica picks it up only after its owner stops refreshing it for two minutes.
- First-start setup and the demo refresher take advisory locks.

**Deletions on a cluster.** Mutations replicate through Keeper. A deletion waits until every live replica has applied the events mutation before it rebuilds identity links, because that step's subquery runs on each replica. A replica that was down applies the queued mutations when it returns.

**ClickHouse Cloud.** Leave `CLICKHOUSE_CLUSTER` empty, because its tables are already replicated, and set `CLICKHOUSE_SECURE=1`. Rely on its own backups for events, and keep the `backup` service (or your Postgres provider's backups) for Postgres.

## Try it locally

[`deploy/cluster/`](../deploy/cluster/) runs a full cluster on one machine:
- 3 Keeper nodes and 2 ClickHouse replicas;
- 3 Redpanda brokers with SCRAM authentication and replication factor 3;
- 2 replicas of every service;
- a local S3 server for backups.

[`check.sh`](../deploy/cluster/check.sh) sends events through the gateway while it breaks things, and after each step verifies that every event is on both ClickHouse replicas exactly once:

1. all nodes up;
2. a ClickHouse replica stopped, with reports served from the other;
3. a broker stopped;
4. workers restarted while a replica is down;
5. a deletion made while a replica is down, then applied once it returns;
6. unauthenticated Kafka clients refused;
7. a backup to S3, every event truncated, and a restore.

```sh
docker compose -f deploy/cluster/docker-compose.cluster.yml up -d --build
deploy/cluster/check.sh
docker compose -f deploy/cluster/docker-compose.cluster.yml down -v
```

The ClickHouse server and Keeper configs in [`deploy/cluster/clickhouse/`](../deploy/cluster/clickhouse/) are the starting point for real machines: list your replicas in `remote_servers` and your Keeper nodes in `zookeeper`.

## Migrating from one server

1. Start the cluster's services once with `CLICKHOUSE_CLUSTER` and a new `CLICKHOUSE_DB`, so the replicated tables exist.
2. Copy events from the old server:
   ```sql
   INSERT INTO newdb.events SELECT * FROM remote('old-host:9000', default.events, 'default', '<password>');
   ```
   Then copy `identities` and `person_props` the same way.
3. Move Postgres with `pg_dump` and `pg_restore`.

## Limits

- **No sharding yet.** Every replica holds all events. One replica set handles billions of events; sharding is the next step when a single server's disk or CPU is no longer enough.
- **Possible duplicates during failover.** If a worker retries a batch at the moment it fails over to another replica, it can store a duplicate of an event the first replica hadn't replicated yet.
- **Identity links after a partial deletion.** A replica that was down during one can keep a few identity links the other replicas removed.
