// One step of an ingestion ceiling test: hold RATE requests/s (each carrying BATCH events) for DURATION, while a
// light, steady stream of reads (ingest health check + a real dashboard query) checks that reads keep working
// under the write load. Run it repeatedly with increasing RATE (see run-ceiling.sh) to find where ingestion breaks.
//
//   k6 run -e WRITE_KEY=wk_... -e BASE_URL=https://analytics.example.com \
//          -e READ_KEY=rk_... -e QUERY_URL=https://app.example.com/api -e RATE=2000 -e BATCH=1 ingest-step.js
import http from "k6/http";
import { Rate, Trend, Counter } from "k6/metrics";
import { num, str, BASE_URL, QUERY_URL, READ_KEY, requireWriteKey } from "./lib/config.js";
import { sendBatch } from "./lib/ingest.js";

const RATE = num("RATE", 1000);
const BATCH = num("BATCH", 1);
const DURATION = str("DURATION", "45s");

const readOk = new Rate("read_ok");
const readLatency = new Trend("read_latency", true);
const readFailures = new Counter("read_failures");

export const options = {
  discardResponseBodies: true,
  scenarios: {
    ingest: {
      executor: "constant-arrival-rate",
      exec: "ingest",
      rate: RATE,
      timeUnit: "1s",
      duration: DURATION,
      preAllocatedVUs: Math.min(Math.max(50, Math.ceil(RATE / 20)), 3000),
      maxVUs: num("MAX_VUS", 6000),
      gracefulStop: "10s",
    },
    reads: {
      executor: "constant-arrival-rate",
      exec: "reads",
      rate: 2,
      timeUnit: "1s",
      duration: DURATION,
      preAllocatedVUs: 4,
      maxVUs: 20,
    },
  },
  // No pass/fail here: the driver script reads the numbers and decides whether to go to the next step.
  thresholds: { "http_req_duration{scenario:ingest}": ["p(99)>=0"], "http_req_duration{scenario:reads}": ["p(99)>=0"] },
  summaryTrendStats: ["avg", "p(50)", "p(95)", "p(99)", "max"],
};

export function setup() {
  requireWriteKey();
}

export function ingest() {
  sendBatch(BATCH);
}

const DAY = 86400000;
export function reads() {
  let res;
  if (Math.random() < 0.5) {
    res = http.get(`${BASE_URL}/healthz`, { tags: { name: "GET /healthz" }, responseType: "none" });
  } else {
    const body = JSON.stringify({
      type: "trends", from: new Date(Date.now() - 7 * DAY).toISOString(), to: new Date().toISOString(),
      series: [{ event: "", measure: "unique_users" }], granularity: "day",
    });
    res = http.post(`${QUERY_URL}/v1/query`, body, {
      headers: { "Content-Type": "application/json", "X-Read-Key": READ_KEY },
      tags: { name: "POST /v1/query" },
      timeout: "30s",
    });
  }
  const ok = res.status === 200;
  readOk.add(ok);
  readLatency.add(res.timings.duration);
  if (!ok) readFailures.add(1);
}

export function handleSummary(data) {
  const m = (name) => data.metrics[name] && data.metrics[name].values;
  const reqs = m("http_reqs{scenario:ingest}") || m("http_reqs");
  const dur = m("http_req_duration{scenario:ingest}") || {};
  const acc = m("ingest_accepted") || { rate: 0, passes: 0, fails: 0 };
  const sent = (acc.passes || 0) + (acc.fails || 0);
  const result = {
    target_rps: RATE,
    batch: BATCH,
    achieved_rps: Math.round(sent / (data.state.testRunDurationMs / 1000 - 0)),
    requests: sent,
    accepted_pct: sent ? +(100 * acc.passes / sent).toFixed(2) : 0,
    events_accepted: (m("events_accepted") || { count: 0 }).count,
    rate_limited: (m("ingest_rate_limited") || { count: 0 }).count,
    server_5xx: (m("ingest_5xx") || { count: 0 }).count,
    dropped_iterations: (m("dropped_iterations") || { count: 0 }).count,
    vus_max: (m("vus_max") || { value: 0 }).value,
    p50_ms: +(dur["p(50)"] || 0).toFixed(1),
    p95_ms: +(dur["p(95)"] || 0).toFixed(1),
    p99_ms: +(dur["p(99)"] || 0).toFixed(1),
    reads_ok_pct: +(100 * ((m("read_ok") || { rate: 0 }).rate)).toFixed(1),
    read_p95_ms: +((m("read_latency") || {})["p(95)"] || 0).toFixed(1),
  };
  return { stdout: JSON.stringify(result) + "\n" };
}
