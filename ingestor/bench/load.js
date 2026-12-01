import http from "k6/http";
import { check } from "k6";

// Usage:
//   k6 run -e MODE=event  ingestor/bench/load.js
//   k6 run -e MODE=batch  ingestor/bench/load.js
const MODE = __ENV.MODE || "batch";
const BASE = __ENV.BASE || "http://localhost:8082";
const BATCH_SIZE = Number(__ENV.BATCH_SIZE || 50);

export const options = {
  scenarios: {
    ramp: {
      executor: "ramping-arrival-rate",
      startRate: 200,
      timeUnit: "1s",
      preAllocatedVUs: 100,
      maxVUs: 500,
      stages: [
        { target: 1000, duration: "15s" },
        { target: 3000, duration: "20s" },
        { target: 5000, duration: "20s" },
        { target: 0, duration: "5s" },
      ],
    },
  },
  thresholds: {
    http_req_failed: ["rate<0.05"],
  },
};

function oneEvent(i) {
  return {
    event_name: "bench_ping",
    anon_id: `anon-${__VU}-${i}`,
    context: { platform: "bench", app_version: "0.0.1" },
    props: { i },
  };
}

export default function () {
  const headers = {
    "Content-Type": "application/json",
    "X-Write-Key": "bench",
  };

  let res;
  if (MODE === "event") {
    res = http.post(`${BASE}/v1/event`, JSON.stringify(oneEvent(__ITER)), { headers });
  } else {
    const body = [];
    for (let i = 0; i < BATCH_SIZE; i++) body.push(oneEvent(i));
    res = http.post(`${BASE}/v1/batch`, JSON.stringify(body), { headers });
  }

  check(res, { accepted: (r) => r.status === 202 });
}
