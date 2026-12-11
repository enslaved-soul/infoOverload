// The realistic one: SDK traffic keeps arriving while people use the dashboard. Shows whether queries slow
// ingestion (or the other way round) when they share ClickHouse.
//   k6 run -e WRITE_KEY=wk_... -e BASE_URL=... -e READ_KEY=rk_... -e QUERY_URL=... -e EPS=300 -e VUS=3 mixed.js
import { sleep } from "k6";
import { DURATION, num, rps, requireWriteKey } from "./lib/config.js";
import { sendBatch } from "./lib/ingest.js";
import { queryAuth, runQuery } from "./lib/queries.js";
import { ingestThresholds } from "./lib/thresholds.js";

const target = rps();
export const options = {
  scenarios: {
    ingest: {
      executor: "constant-arrival-rate",
      exec: "ingest",
      rate: target,
      timeUnit: "1s",
      duration: DURATION,
      preAllocatedVUs: Math.max(10, target),
      maxVUs: Math.max(50, target * 5),
    },
    dashboard: {
      executor: "constant-vus",
      exec: "dashboard",
      vus: num("VUS", 3),
      duration: DURATION,
      startTime: "10s", // let some data arrive first
    },
  },
  thresholds: {
    ...ingestThresholds,
    query_errors: ["count==0"],
    "http_req_duration{name:POST /v1/query}": ["p(95)<3000"],
  },
};

export function setup() {
  requireWriteKey();
  return queryAuth();
}

export function ingest() {
  sendBatch();
}

export function dashboard(auth) {
  runQuery(auth);
  sleep(Math.random() * 1.5 + 0.5);
}
