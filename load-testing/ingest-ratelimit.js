// Verifies the gateway's rate limiting: a burst of single-event requests from one machine must be answered with
// 429 + Retry-After (never 5xx), and requests below the limit must still be accepted.
// Defaults of the gateway: 50 req/s per IP (burst 100) and 2000 req/s per write key (burst 4000).
//   k6 run -e WRITE_KEY=wk_... -e BASE_URL=... ingest-ratelimit.js
import { check } from "k6";
import { Counter } from "k6/metrics";
import { num, requireWriteKey } from "./lib/config.js";
import { sendOne } from "./lib/ingest.js";

const ok202 = new Counter("rl_202");
const limited429 = new Counter("rl_429");
const other = new Counter("rl_other");
const missingRetryAfter = new Counter("rl_429_without_retry_after");

const rate = num("RATE", 300); // requests per second, well above the default 50 req/s per-IP limit
export const options = {
  scenarios: {
    burst: { executor: "constant-arrival-rate", rate, timeUnit: "1s", duration: "15s", preAllocatedVUs: 50, maxVUs: 300 },
  },
  thresholds: {
    rl_other: ["count==0"], // only 202 and 429 are acceptable answers
    rl_429_without_retry_after: ["count==0"],
    rl_202: ["count>0"], // the limiter never blocks everything
  },
};

export function setup() {
  requireWriteKey();
}
export default function () {
  const res = sendOne();
  if (res.status === 202) ok202.add(1);
  else if (res.status === 429) {
    limited429.add(1);
    if (!res.headers["Retry-After"]) missingRetryAfter.add(1);
  } else other.add(1);
  check(res, { "202 or 429": (r) => r.status === 202 || r.status === 429 });
}

export function handleSummary(data) {
  const n = (m) => (data.metrics[m] ? data.metrics[m].values.count : 0);
  const total = n("rl_202") + n("rl_429") + n("rl_other");
  const text = `\nrate limit: ${total} requests -> ${n("rl_202")} accepted, ${n("rl_429")} limited (429), ${n("rl_other")} other\n` +
    (n("rl_429") === 0 ? "NOTE: no 429 seen. The limit may be raised, or RATE is below it.\n" : "");
  return { stdout: text };
}
