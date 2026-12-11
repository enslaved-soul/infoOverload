// 1 virtual user, ~20 requests: proves the key, URL, TLS and payload are right before any real load.
//   k6 run -e WRITE_KEY=wk_... -e BASE_URL=https://analytics.example.com ingest-smoke.js
import { sleep } from "k6";
import { requireWriteKey } from "./lib/config.js";
import { sendBatch } from "./lib/ingest.js";
import { ingestThresholds } from "./lib/thresholds.js";

export const options = { vus: 1, iterations: 20, thresholds: ingestThresholds };

export function setup() {
  requireWriteKey();
}

export default function () {
  sendBatch(20);
  sleep(0.2);
}
