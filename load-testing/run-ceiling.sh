#!/bin/bash
# Steps ingest-step.js up a ladder of request rates until ingestion stops keeping up, printing one line per step
# plus a server sample (load, container CPU, Kafka consumer lag) taken mid-step over SSH.
#
#   WRITE_KEY=wk_... READ_KEY=rk_... BASE_URL=https://analytics.example.com QUERY_URL=https://app.example.com/api \
#   SSH="ssh -i key.pem ubuntu@host" BATCH=1 RATES="500 1000 2000 4000" ./run-ceiling.sh
#
# A step "fails" when under 90% of requests are accepted or the achieved rate is under 80% of the target (either the
# server or the load generator could not keep up; the vus/dropped columns tell which). The ladder stops there.
set -u
cd "$(dirname "$0")"
BATCH="${BATCH:-1}"
RATES="${RATES:-500 1000 2000 4000 8000 16000 32000 64000 100000}"
DURATION="${DURATION:-45s}"
COMPOSE="cd ~/infoOverload && sudo docker compose --env-file .env.prod -f docker-compose.prod.yml"

sample() {
  [ -z "${SSH:-}" ] && return
  $SSH "uptime | sed 's/.*load average: //'; sudo docker stats --no-stream --format '{{.Name}} {{.CPUPerc}}' | sed 's/infooverload-prod-//' | tr '\n' ' '; echo; sudo docker exec infooverload-prod-redpanda-1 rpk group describe clickhouse-writers 2>/dev/null | awk '/TOTAL-LAG/{print \"lag=\"\$2}'" 2>/dev/null | tr '\n' ' '
}

for rate in $RATES; do
  mid=$(( ${DURATION%s} / 2 ))
  ( sleep "$mid"; echo "server@${rate}: $(sample)" > "/tmp/ceiling-sample-$rate" ) &
  line=$(k6 run --quiet -e RATE="$rate" -e BATCH="$BATCH" -e DURATION="$DURATION" ingest-step.js 2>/dev/null | tail -1)
  wait
  echo "$line"
  cat "/tmp/ceiling-sample-$rate" 2>/dev/null; rm -f "/tmp/ceiling-sample-$rate"
  ok=$(echo "$line" | python3 -c 'import sys,json
try:
  r=json.loads(sys.stdin.read()); print(1 if r["accepted_pct"]>=90 and r["achieved_rps"]>=0.8*r["target_rps"] else 0)
except Exception: print(0)')
  if [ "$ok" != "1" ]; then echo "stopping: step at $rate req/s did not keep up"; break; fi
  sleep 10
done
