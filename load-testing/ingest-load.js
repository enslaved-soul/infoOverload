// Steady load at a fixed arrival rate (open model: new requests keep coming even if the server slows down,
// which is how real SDK traffic behaves). Ramp up, hold, ramp down.
//   k6 run -e WRITE_KEY=wk_... -e BASE_URL=... -e EPS=500 -e BATCH=20 -e DURATION=3m ingest-load.js
import { DURATION, EPS, BATCH, rps, requireWriteKey } from "./lib/config.js";
import { sendBatch } from "./lib/ingest.js";
import { ingestThresholds } from "./lib/thresholds.js";

const target = rps();
export const options = {
  scenarios: {
    ingest: {
      executor: "ramping-arrival-rate",
      startRate: 1,
      timeUnit: "1s",
      preAllocatedVUs: Math.max(10, target),
      maxVUs: Math.max(50, target * 5),
      stages: [
        { target, duration: "30s" }, // ramp up
        { target, duration: DURATION }, // hold
        { target: 0, duration: "15s" }, // ramp down
      ],
    },
  },
  thresholds: ingestThresholds,
};

export function setup() {
  requireWriteKey();
  console.log(`target: ${EPS} events/s = ${target} requests/s x ${BATCH} events`);
}

export default function () {
  sendBatch();
}
