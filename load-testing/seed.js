// Loads a fixed number of events with timestamps spread over the past days, so dashboards, trends, funnels and
// retention have realistic history to query. Run it once before query-load.js.
//   k6 run -e WRITE_KEY=wk_... -e BASE_URL=... -e TOTAL=200000 -e BACKFILL_DAYS=30 seed.js
// Raise the gateway's per-IP rate limit first (RATE_LIMIT_IP_RPS/BURST), or this will be throttled to 429.
import { num, requireWriteKey, BACKFILL_DAYS } from "./lib/config.js";
import { sendBatch } from "./lib/ingest.js";

const TOTAL = num("TOTAL", 100000);
const SEED_BATCH = 200;
export const options = {
  scenarios: {
    seed: { executor: "shared-iterations", vus: 10, iterations: Math.ceil(TOTAL / SEED_BATCH), maxDuration: "30m" },
  },
  thresholds: { ingest_accepted: ["rate>0.99"] },
};

export function setup() {
  requireWriteKey();
  if (BACKFILL_DAYS === 0) console.log("BACKFILL_DAYS=0: all events will be stamped now. Use e.g. -e BACKFILL_DAYS=30 for history.");
  console.log(`seeding ${TOTAL} events in batches of ${SEED_BATCH}`);
}

export default function () {
  sendBatch(SEED_BATCH);
}
