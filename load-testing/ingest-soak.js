// Long, moderate load to catch leaks and slow degradation: memory growth in ClickHouse/Redpanda/the Go services,
// consumer lag creeping up, disk filling. Watch `docker stats` and the worker logs while it runs.
//   k6 run -e WRITE_KEY=wk_... -e BASE_URL=... -e EPS=200 -e DURATION=1h ingest-soak.js
import { rps, str, requireWriteKey } from "./lib/config.js";
import { sendBatch } from "./lib/ingest.js";
import { ingestThresholds } from "./lib/thresholds.js";

const target = rps(Number(__ENV.EPS || 200)); // 200 events/s by default
export const options = {
  scenarios: {
    soak: {
      executor: "constant-arrival-rate",
      rate: target,
      timeUnit: "1s",
      duration: str("DURATION", "30m"),
      preAllocatedVUs: Math.max(10, target),
      maxVUs: Math.max(50, target * 5),
    },
  },
  thresholds: ingestThresholds,
};

export function setup() {
  requireWriteKey();
}

export default function () {
  sendBatch();
}
