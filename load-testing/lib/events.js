// Synthetic events for load tests: weighted event mix, a fixed user population, three platforms, sessions that
// roll over every 30 minutes, and varied property shapes (strings, numbers, booleans).
import exec from "k6/execution";
import { TAG, USERS } from "./config.js";

const pick = (arr) => arr[Math.floor(Math.random() * arr.length)];
const int = (lo, hi) => lo + Math.floor(Math.random() * (hi - lo + 1));
const money = (lo, hi) => Math.round((lo + Math.random() * (hi - lo)) * 100) / 100;

const PATHS = ["/", "/pricing", "/docs", "/blog", "/signup", "/login", "/dashboard", "/settings"];
const BUTTONS = ["start_trial", "invite", "export", "upgrade", "save", "share", "help"];
const SCREENS = ["Home", "Search", "Cart", "Profile", "Settings", "Checkout"];
const PLANS = ["free", "pro", "team", "enterprise"];
const SOURCES = ["organic", "ads", "referral", "email", "direct"];

// weight = relative frequency
const CATALOGUE = [
  { name: "app_opened", type: "track", weight: 30, props: () => ({ from_background: Math.random() < 0.6 }) },
  { name: "page_view", type: "page", weight: 25, props: () => ({ path: pick(PATHS), source: pick(SOURCES) }) },
  { name: "screen_view", type: "screen", weight: 12, props: () => ({ screen_name: pick(SCREENS) }) },
  { name: "button_clicked", type: "track", weight: 18, props: () => ({ button: pick(BUTTONS), screen: pick(SCREENS) }) },
  { name: "search", type: "track", weight: 6, props: () => ({ query_length: int(1, 40), results: int(0, 200) }) },
  { name: "signup", type: "track", weight: 3, props: () => ({ plan: pick(PLANS), method: pick(["email", "google", "github"]) }) },
  { name: "checkout_started", type: "track", weight: 6, props: () => ({ items: int(1, 8), value: money(5, 400) }) },
  { name: "purchase", type: "track", weight: 4, props: () => ({ amount: money(5, 400), currency: pick(["USD", "EUR", "INR"]), plan: pick(PLANS) }) },
];
const TOTAL_WEIGHT = CATALOGUE.reduce((s, e) => s + e.weight, 0);
export const EVENT_NAMES = CATALOGUE.map((e) => e.name);

function pickEvent() {
  let r = Math.random() * TOTAL_WEIGHT;
  for (const e of CATALOGUE) {
    r -= e.weight;
    if (r <= 0) return e;
  }
  return CATALOGUE[0];
}

const PLATFORMS = [
  { platform: "web", os: "macOS 14", device: "Desktop", weight: 50 },
  { platform: "ios", os: "iOS 18", device: "iPhone 15", weight: 28 },
  { platform: "android", os: "Android 15", device: "Pixel 8", weight: 22 },
];
const VERSIONS = ["1.8.0", "1.8.1", "1.9.0", "2.0.0"];
function pickPlatform() {
  let r = Math.random() * 100;
  for (const p of PLATFORMS) {
    r -= p.weight;
    if (r <= 0) return p;
  }
  return PLATFORMS[0];
}

let counter = 0; // module state is per VU in k6, so ids only need the VU id to stay unique
const runStamp = Date.now().toString(36);

// Load-test events: stamped "now", spread over USERS people (70% signed in). Realistic history for exploring
// reports comes from the built-in demo project instead (Settings → Demo project, or `query demo`).
export function makeEvent() {
  const def = pickEvent();
  const userIdx = int(1, USERS);
  const plat = pickPlatform();
  const ts = Date.now();
  counter++;
  return {
    event_id: `${TAG}-${exec.vu.idInTest}-${runStamp}-${counter}`,
    event_type: def.type,
    event_name: def.name,
    time_stamp: new Date(ts).toISOString(),
    user_id: userIdx % 10 < 7 ? `lt_user_${userIdx}` : "",
    anon_id: `lt_anon_${userIdx}`,
    session_id: `lt_s_${userIdx}_${Math.floor(ts / 1800000)}`,
    context: { platform: plat.platform, app_version: pick(VERSIONS), os_version: plat.os, device_model: plat.device },
    props: Object.assign({ load_test: TAG }, def.props()),
  };
}

export function makeBatch(size) {
  const out = new Array(size);
  for (let i = 0; i < size; i++) out[i] = makeEvent();
  return out;
}
