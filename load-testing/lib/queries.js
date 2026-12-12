import http from "k6/http";
import { check, fail } from "k6";
import { Counter } from "k6/metrics";
import { QUERY_URL, READ_KEY } from "./config.js";
import { EVENT_NAMES } from "./events.js";

export const queryErrors = new Counter("query_errors");

/** Call from setup(): returns the auth headers every query needs, plus the event names present in the project. */
export function queryAuth() {
  // Scripts authenticate with a project read key (Settings → API keys); dashboard sign-in is for people.
  if (!READ_KEY) fail("set READ_KEY (a read key of the project to query; Settings → API keys in the dashboard)");
  const headers = { "X-Read-Key": READ_KEY };

  // Use whatever events really exist, busiest first, so queries return data instead of empty results.
  const meta = http.get(`${QUERY_URL}/v1/meta/events`, { headers });
  let names = [];
  if (meta.status === 200) names = (meta.json("events") || []).map((e) => e.name);
  if (names.length < 2) names = EVENT_NAMES;
  return { headers: Object.assign({ "Content-Type": "application/json" }, headers), events: names };
}

const DAY = 86400000;
const range = (days) => ({ from: new Date(Date.now() - days * DAY).toISOString(), to: new Date().toISOString() });
const pick = (arr) => arr[Math.floor(Math.random() * arr.length)];

// The same request bodies the dashboard builds.
const QUERIES = {
  trends_total: (ev) => ({ type: "trends", ...range(7), event: pick(ev), measure: "total", filters: [], group_by: "", granularity: "day" }),
  trends_unique: (ev) => ({ type: "trends", ...range(30), event: pick(ev), measure: "unique_users", filters: [], group_by: "", granularity: "day" }),
  trends_breakdown: (ev) => ({ type: "trends", ...range(14), event: pick(ev), measure: "total", filters: [], group_by: "platform", granularity: "day" }),
  trends_filtered: (ev) => ({
    type: "trends", ...range(7), event: pick(ev), measure: "total", granularity: "hour", group_by: "",
    filters: [{ field: "platform", op: "eq", value: "web" }, { field: "props.load_test", op: "set", value: "" }],
  }),
  funnel: (ev) => ({ type: "funnel", ...range(30), steps: [ev[0], ev[1], ev[2] || ev[1]], window_seconds: 7 * 86400 }),
  retention: (ev) => ({ type: "retention", ...range(30), start_event: ev[0], return_event: ev[0], period: "day", periods: 7 }),
};
export const QUERY_NAMES = Object.keys(QUERIES);

/** Runs one query (random if none is named) and checks it came back with a result. */
export function runQuery(auth, name = pick(QUERY_NAMES)) {
  const body = QUERIES[name](auth.events);
  const res = http.post(`${QUERY_URL}/v1/query`, JSON.stringify(body), {
    headers: auth.headers,
    tags: { name: "POST /v1/query", query: name },
    timeout: "60s",
  });
  const ok = check(res, { [`${name}: 200 with result`]: (r) => r.status === 200 && r.json("result") !== undefined });
  if (!ok) queryErrors.add(1);
  return res;
}
