// Dashboard-style read load: trends (total, unique users, breakdown, filtered), funnel and retention queries,
// run concurrently. Point it at the built-in Demo project (a read key for p_demo) so the queries scan real history.
//   k6 run -e READ_KEY=rk_... -e QUERY_URL=http://localhost:8083 query-load.js
//   k6 run -e ADMIN_PASSWORD=... -e QUERY_URL=https://analytics.example.com:3443/api query-load.js
import { num } from "./lib/config.js";
import { queryAuth, runQuery } from "./lib/queries.js";
import { sleep } from "k6";

const vus = num("VUS", 5);
export const options = {
  scenarios: {
    queries: {
      executor: "ramping-vus",
      startVUs: 1,
      stages: [
        { target: vus, duration: "20s" },
        { target: vus, duration: __ENV.DURATION || "2m" },
        { target: 0, duration: "10s" },
      ],
    },
  },
  thresholds: {
    query_errors: ["count==0"],
    http_req_failed: ["rate<0.01"],
    // per-query latency budgets; tune these to your data volume
    "http_req_duration{query:trends_total}": ["p(95)<1500"],
    "http_req_duration{query:trends_unique}": ["p(95)<2000"],
    "http_req_duration{query:trends_breakdown}": ["p(95)<2000"],
    "http_req_duration{query:trends_filtered}": ["p(95)<2000"],
    "http_req_duration{query:funnel}": ["p(95)<3000"],
    "http_req_duration{query:retention}": ["p(95)<4000"],
  },
};

export function setup() {
  return queryAuth();
}

export default function (auth) {
  runQuery(auth);
  sleep(Math.random() * 1.5 + 0.5); // a person looking at a chart, not a tight loop
}
