// Sudden surge (a push notification, a launch): baseline traffic jumps 10x for 30 seconds, then returns.
// Checks the gateway and Kafka absorb the burst and that latency recovers afterwards.
//   k6 run -e WRITE_KEY=wk_... -e BASE_URL=... -e EPS=100 -e SPIKE_EPS=2000 ingest-spike.js
import { num, rps, requireWriteKey } from "./lib/config.js";
import { sendBatch } from "./lib/ingest.js";
import { ingestThresholds } from "./lib/thresholds.js";

const base = rps(num("EPS", 100));
const spike = rps(num("SPIKE_EPS", 2000));
export const options = {
  scenarios: {
    spike: {
      executor: "ramping-arrival-rate",
      startRate: base,
      timeUnit: "1s",
      preAllocatedVUs: Math.max(20, spike),
      maxVUs: Math.max(100, spike * 5),
      stages: [
        { target: base, duration: "1m" },
        { target: spike, duration: "10s" }, // surge
        { target: spike, duration: "30s" },
        { target: base, duration: "10s" },
        { target: base, duration: "2m" }, // recovery: latency should return to normal here
      ],
    },
  },
  thresholds: { ...ingestThresholds, "http_req_duration{name:POST /v1/batch}": ["p(95)<500"] },
};

export function setup() {
  requireWriteKey();
}

export default function () {
  sendBatch();
}
