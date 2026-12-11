// Finds the breaking point: arrival rate steps up every minute until something gives. Not meant to pass:
// read the report for the step where latency climbs, errors start, or Kafka/ClickHouse fall behind.
//   k6 run -e WRITE_KEY=wk_... -e BASE_URL=... -e STEPS=200,500,1000,2000,4000 ingest-stress.js
import { BATCH, rps, str, requireWriteKey } from "./lib/config.js";
import { sendBatch } from "./lib/ingest.js";

const steps = str("STEPS", "200,500,1000,2000,4000").split(",").map((s) => Number(s.trim()));
const peak = rps(Math.max(...steps));
export const options = {
  scenarios: {
    stress: {
      executor: "ramping-arrival-rate",
      startRate: 1,
      timeUnit: "1s",
      preAllocatedVUs: Math.max(20, peak),
      maxVUs: Math.max(100, peak * 5),
      stages: steps.flatMap((eps) => [
        { target: rps(eps), duration: "20s" },
        { target: rps(eps), duration: "40s" },
      ]),
    },
  },
  // Stop early if the service is clearly broken, instead of hammering it for the remaining steps.
  thresholds: {
    ingest_accepted: [{ threshold: "rate>0.9", abortOnFail: true, delayAbortEval: "30s" }],
    "http_req_duration{name:POST /v1/batch}": ["p(95)<1000"],
  },
};

export function setup() {
  requireWriteKey();
  console.log(`steps (events/s): ${steps.join(", ")}  batch=${BATCH}`);
}

export default function () {
  sendBatch();
}
