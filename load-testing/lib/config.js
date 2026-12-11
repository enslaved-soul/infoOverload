// Shared settings, all overridable with `-e NAME=value` (or environment variables via `k6 run -e`).

const trim = (s) => s.replace(/\/+$/, "");
const num = (name, fallback) => {
  const v = __ENV[name];
  if (v === undefined || v === "") return fallback;
  const n = Number(v);
  if (Number.isNaN(n)) throw new Error(`${name} must be a number, got "${v}"`);
  return n;
};
const str = (name, fallback = "") => (__ENV[name] === undefined || __ENV[name] === "" ? fallback : __ENV[name]);

// Ingest gateway (nginx), where the SDKs send events.
export const BASE_URL = trim(str("BASE_URL", "http://localhost:8082"));
export const WRITE_KEY = str("WRITE_KEY");

// Query API. Direct: http://localhost:8083. Through the dashboard proxy: http://localhost:3000/api (dev) or
// https://<host>:3443/api (production, where the query service is not published).
export const QUERY_URL = trim(str("QUERY_URL", "http://localhost:8083"));
export const READ_KEY = str("READ_KEY"); // preferred: no login needed
export const ADMIN_PASSWORD = str("ADMIN_PASSWORD"); // alternative: log in once in setup()
export const PROJECT_ID = str("PROJECT_ID"); // optional with ADMIN_PASSWORD; first project is used if empty

// Workload shape.
export const EPS = num("EPS", 500); // target events per second
export const BATCH = num("BATCH", 20); // events per request (the SDKs send up to 20 by default; the API accepts 500)
export const DURATION = str("DURATION", "2m"); // steady-state length
export const USERS = num("USERS", 5000); // size of the simulated user population
export const BACKFILL_DAYS = num("BACKFILL_DAYS", 0); // spread event timestamps over the past N days (0 = now)
export const TAG = str("TAG", "k6"); // written to props.load_test so the data can be found and deleted later

export { num, str };

export function requireWriteKey() {
  if (!WRITE_KEY) {
    throw new Error("WRITE_KEY is required: k6 run -e WRITE_KEY=wk_... -e BASE_URL=https://... script.js");
  }
}

// Requests per second needed to reach EPS events per second with BATCH events per request.
export const rps = (eps = EPS, batch = BATCH) => Math.max(1, Math.round(eps / batch));
