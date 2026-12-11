import http from "k6/http";
import { check } from "k6";
import { Counter, Rate } from "k6/metrics";
import { BASE_URL, WRITE_KEY, BATCH } from "./config.js";
import { makeBatch } from "./events.js";

export const accepted = new Rate("ingest_accepted"); // share of requests answered 202
export const eventsAccepted = new Counter("events_accepted"); // events inside accepted requests
export const rateLimited = new Counter("ingest_rate_limited"); // 429 from the gateway
export const serverErrors = new Counter("ingest_5xx");
export const unauthorized = new Counter("ingest_401");

const headers = { "Content-Type": "application/json", "X-Write-Key": WRITE_KEY };
// Scoped to each request (not global) so other traffic in the same script, such as dashboard queries, is judged separately.
const only202 = http.expectedStatuses(202);
const params = { headers, tags: { name: "POST /v1/batch" }, responseCallback: only202 };

/** Sends one batch the way the SDKs do and records the outcome. Returns the response. */
export function sendBatch(size = BATCH) {
  const res = http.post(`${BASE_URL}/v1/batch`, JSON.stringify(makeBatch(size)), params);
  const ok = res.status === 202;
  accepted.add(ok);
  if (ok) eventsAccepted.add(size);
  else if (res.status === 429) rateLimited.add(1);
  else if (res.status >= 500) serverErrors.add(1);
  else if (res.status === 401) unauthorized.add(1);
  check(res, { "accepted (202)": (r) => r.status === 202 });
  return res;
}

/** Sends a single event to /v1/event (used by the rate-limit test, where 429 is an expected answer). */
export function sendOne() {
  return http.post(`${BASE_URL}/v1/event`, JSON.stringify(makeBatch(1)[0]), {
    headers,
    tags: { name: "POST /v1/event" },
    responseCallback: http.expectedStatuses(202, 429),
  });
}
