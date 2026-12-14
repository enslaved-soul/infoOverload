#!/usr/bin/env bash
# Failover checks against the local cluster (docker-compose.cluster.yml, already up). Each step sends events
# while something is broken, then checks that every event arrived exactly once on every ClickHouse replica.
#
#   1. everything up
#   2. a ClickHouse replica down: writers and reports move to the other; it catches up when back
#   3. a Redpanda broker down: nothing accepted is lost
#   4. the workers restarting while a replica is down: they start (schema changes skip the missing replica)
#   5. a deletion while a replica is down: the replica deletes too once back
#   6. Kafka refuses clients without the login
#   7. a backup to S3, a mistake, and a restore that undoes it
set -euo pipefail
cd "$(dirname "$0")"
C() { docker compose -f docker-compose.cluster.yml "$@"; }
GW=http://localhost:28082
API=http://localhost:23000/api
JAR=$(mktemp)
trap 'rm -f "$JAR"' EXIT

step() { printf '\n== %s\n' "$*"; }
ok() { printf '   ok: %s\n' "$*"; }
fail() { printf '   FAILED: %s\n' "$*"; exit 1; }
ch() { C exec -T "clickhouse-$1" clickhouse-client --password dev -d infooverload -q "$2"; }
pg() { C exec -T postgres psql -U infooverload -d infooverload -tAc "$1"; }

KEY=$(pg "SELECT key FROM api_keys WHERE kind = 'write' ORDER BY created_at LIMIT 1")
PROJECT=$(pg "SELECT project_id FROM api_keys WHERE key = '$KEY'")
[ -n "$KEY" ] || fail "no write key yet (did the query service start?)"

# send TAG N: N events (ids TAG-0..N-1) in batches of 250, retried until accepted.
send() {
	local tag=$1 n=$2 i=0
	while [ $i -lt "$n" ]; do
		local body="[" j
		for ((j = i; j < i + 250 && j < n; j++)); do
			local name=page_view; ((j % 5 == 0)) && name=signup
			body+="{\"event_id\":\"$tag-$j\",\"event_type\":\"track\",\"event_name\":\"$name\",\"user_id\":\"u$((j % 50))\",\"anon_id\":\"a$((j % 50))\",\"props\":{\"step\":\"$tag\"}},"
		done
		body="${body%,}]"
		for attempt in $(seq 1 30); do
			code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$GW/v1/batch" -H "X-Write-Key: $KEY" -H 'Content-Type: application/json' --data-binary "$body" || true)
			[ "$code" = 202 ] && break
			sleep 1
		done
		[ "$code" = 202 ] || fail "batch $tag/$i not accepted (HTTP $code)"
		i=$j
	done
}

# expect REPLICA TAG N: wait until the replica holds exactly N distinct events of TAG, and no duplicates.
expect() {
	local r=$1 tag=$2 n=$3 got
	for _ in $(seq 1 90); do
		got=$(ch "$r" "SELECT count(), uniqExact(event_id) FROM events WHERE event_id LIKE '$tag-%'" 2>/dev/null | tr '\t' ' ') || got="?"
		[ "$got" = "$n $n" ] && { ok "clickhouse-$r has all $n '$tag' events, no duplicates"; return; }
		sleep 1
	done
	fail "clickhouse-$r: wanted $n '$tag' events, have (rows, distinct) = $got"
}

# report: runs a trends report through the dashboard's API (spread over the query copies), prints the total.
report() {
	curl -s -b "$JAR" -X POST "$API/v1/query" -H 'X-Requested-With: check' -H 'Content-Type: application/json' -H "X-Project-Id: $PROJECT" \
		--data "{\"type\":\"trends\",\"event\":\"page_view\",\"measure\":\"total\",\"from\":\"$(date -u -v-1d +%Y-%m-%dT00:00:00Z 2>/dev/null || date -u -d yesterday +%Y-%m-%dT00:00:00Z)\",\"to\":\"$(date -u -v+1d +%Y-%m-%dT00:00:00Z 2>/dev/null || date -u -d tomorrow +%Y-%m-%dT00:00:00Z)\",\"granularity\":\"day\"}"
}

# Owner account, for reports and deletions.
if [ "$(pg "SELECT count(*) FROM users")" = 0 ]; then
	curl -s -c "$JAR" -X POST "$API/v1/auth/setup" -H 'X-Requested-With: check' -H 'Content-Type: application/json' \
		--data '{"setup_code":"admin","email":"owner@example.com","name":"Owner","password":"cluster-check-pw"}' >/dev/null
else
	curl -s -c "$JAR" -X POST "$API/v1/auth/login" -H 'X-Requested-With: check' -H 'Content-Type: application/json' \
		--data '{"email":"owner@example.com","password":"cluster-check-pw"}' >/dev/null
fi

RUN=r$(date +%s)
step "1. everything up"
send "$RUN-a" 1000
expect 1 "$RUN-a" 1000
expect 2 "$RUN-a" 1000

step "2. clickhouse-1 down"
C stop clickhouse-1 >/dev/null 2>&1
send "$RUN-b" 1000
expect 2 "$RUN-b" 1000
report | grep -q '"series"' && ok "reports still answer (from clickhouse-2)" || fail "report failed with clickhouse-1 down: $(report | head -c 300)"
C start clickhouse-1 >/dev/null 2>&1
expect 1 "$RUN-b" 1000

step "3. redpanda-2 down"
C stop redpanda-2 >/dev/null 2>&1
send "$RUN-c" 1000
expect 1 "$RUN-c" 1000
C start redpanda-2 >/dev/null 2>&1

step "4. workers restart while clickhouse-2 is down"
C stop clickhouse-2 >/dev/null 2>&1
sleep 35 # until Keeper notices it is gone
C restart worker >/dev/null 2>&1
send "$RUN-d" 1000
expect 1 "$RUN-d" 1000
C start clickhouse-2 >/dev/null 2>&1
expect 2 "$RUN-d" 1000

step "5. deleting signups while clickhouse-2 is down"
C stop clickhouse-2 >/dev/null 2>&1
sleep 35
pname=$(pg "SELECT name FROM projects WHERE id = '$PROJECT'")
before=$(ch 1 "SELECT count() FROM events WHERE event_id LIKE '$RUN-%' AND event_name = 'signup'")
curl -sf -b "$JAR" -X POST "$API/v1/admin/projects/$PROJECT/deletions" -H 'X-Requested-With: check' -H 'Content-Type: application/json' \
	--data "{\"events\":[\"signup\"],\"confirm\":\"$pname\"}" >/dev/null || fail "deletion request refused"
for _ in $(seq 1 120); do
	st=$(pg "SELECT status FROM data_deletions ORDER BY created_at DESC LIMIT 1")
	[ "$st" != running ] && break
	sleep 1
done
[ "$st" = done ] || fail "deletion ended as '$st': $(pg "SELECT error FROM data_deletions ORDER BY created_at DESC LIMIT 1")"
[ "$(ch 1 "SELECT count() FROM events WHERE event_name = 'signup'")" = 0 ] && ok "deleted $before signups on clickhouse-1" || fail "signups left on clickhouse-1"
C start clickhouse-2 >/dev/null 2>&1
for _ in $(seq 1 90); do
	left=$(ch 2 "SELECT count() FROM events WHERE event_name = 'signup'" 2>/dev/null || echo "?")
	[ "$left" = 0 ] && break
	sleep 1
done
[ "$left" = 0 ] && ok "clickhouse-2 deleted them too once back" || fail "clickhouse-2 still has $left signups"

step "6. Kafka needs the login"
if C exec -T redpanda-1 rpk topic list -X brokers=redpanda-1:9092 >/dev/null 2>&1; then fail "a client without the login could list topics"; fi
C exec -T redpanda-1 rpk topic list -X brokers=redpanda-1:9092 -X user=infooverload -X pass=kafka-dev -X sasl.mechanism=SCRAM-SHA-256 >/dev/null && ok "refused without it, accepted with it"
reps=$(C exec -T redpanda-1 rpk topic describe events -X user=infooverload -X pass=kafka-dev -X sasl.mechanism=SCRAM-SHA-256 -p | awk 'NR == 2' | grep -o '\[[0-9 ]*\]')
[ "$(echo "$reps" | awk '{print NF}')" = 3 ] && ok "every message is on 3 brokers $reps" || fail "partition 0 replicas: $reps"

step "7. backup, a mistake, restore"
total=$(ch 1 "SELECT count() FROM events")
C exec -T backup backup now 2>&1 | tail -1
C exec -T backup backup list | tail -2
ch 1 "TRUNCATE TABLE events" >/dev/null # the "mistake": every event gone, on both replicas
C stop worker query >/dev/null 2>&1
C exec -T backup backup restore latest --yes 2>&1 | tail -1
C start worker query >/dev/null 2>&1
for r in 1 2; do
	for _ in $(seq 1 60); do
		got=$(ch "$r" "SELECT count() FROM events" 2>/dev/null || echo "?")
		[ "$got" = "$total" ] && break
		sleep 1
	done
	[ "$got" = "$total" ] && ok "clickhouse-$r has all $total events back" || fail "clickhouse-$r has $got events after the restore, wanted $total"
done
[ "$(pg "SELECT value->>'ok' FROM settings WHERE key = 'backup_status'")" = true ] && ok "the Control panel sees the backup"

printf '\nAll checks passed.\n'
