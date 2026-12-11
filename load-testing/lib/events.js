// Realistic-looking synthetic events: weighted event mix, a fixed user population, three platforms,
// sessions that roll over every 30 minutes, and varied property shapes (strings, numbers, booleans).
import exec from "k6/execution";
import { BACKFILL_DAYS, TAG, USERS } from "./config.js";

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

// Timestamps for backfilled data. Uniform random times give flat, lifeless charts, so shape them like a real
// product: a daytime peak (UTC 06-18), quieter weekends, and steady growth towards today. Rejection sampling:
// draw a candidate time, keep it with probability equal to its traffic weight.
function shapedTimestamp(now, days) {
  for (let tries = 0; tries < 50; tries++) {
    const ageMs = Math.random() * days * 86400000;
    const t = new Date(now - ageMs);
    const hour = t.getUTCHours() + t.getUTCMinutes() / 60;
    const diurnal = 0.25 + 0.75 * Math.max(0, Math.sin(((hour - 6) / 12) * Math.PI)); // 0.25 at night, 1.0 at noon
    const weekday = t.getUTCDay() === 0 || t.getUTCDay() === 6 ? 0.55 : 1;
    const growth = 0.45 + 0.55 * (1 - ageMs / (days * 86400000)); // 45% of today's traffic at the start of the range
    if (Math.random() < diurnal * weekday * growth) return now - ageMs;
  }
  return now;
}

let counter = 0; // module state is per VU in k6, so ids only need the VU id to stay unique
const runStamp = Date.now().toString(36);

// ---- a believable user base (only for backfilled data; live load tests pick users uniformly) ----
// 15% of users already existed when the backfill window starts; the rest join steadily through it. An event at
// time t is done by someone who had joined by t, favouring recent joiners, so activity decays with account age
// the way real retention does. 70% of users sign in a few days after joining: before that their events are
// anonymous (same anon_id), which is exactly the case identity stitching exists for.
const frac = (idx, salt) => (((idx * 2654435761 + salt * 40503) >>> 0) % 10000) / 10000; // stable per user
const PREEXISTING = 0.15;
const RECENCY = Number(__ENV.RECENCY || 6);

function joinedBy(ts, now, days) {
  const span = days * 86400000;
  const f = Math.min(1, Math.max(0, (ts - (now - span)) / span));
  return Math.max(1, Math.floor(USERS * (PREEXISTING + (1 - PREEXISTING) * f)));
}
function joinAt(idx, now, days) {
  const span = days * 86400000;
  return now - span + span * Math.max(0, (idx / USERS - PREEXISTING) / (1 - PREEXISTING));
}
function pickUser(ts, now) {
  if (BACKFILL_DAYS <= 0) return int(1, USERS);
  const joined = joinedBy(ts, now, BACKFILL_DAYS);
  // Skewed towards recent joiners: with RECENCY=6 and ~30k users per 150k events this gives ~13% stickiness and
  // week-1/2/3 retention of roughly 43/33/22%, typical of a consumer app (checked with a simulation).
  return joined - Math.floor((joined - 1) * Math.random() ** RECENCY);
}
function isIdentified(idx, ts, now) {
  if (idx % 10 >= 7) return false; // 30% never sign in
  if (BACKFILL_DAYS <= 0) return true;
  return ts >= joinAt(idx, now, BACKFILL_DAYS) + frac(idx, 1) * 3 * 86400000; // sign in 0-3 days after joining
}

// Some actions come as a short journey, the way real users do them, so funnels have real conversion:
// a purchase follows a checkout a few minutes earlier (checkouts without a purchase are abandoned carts),
// and a signup follows a visit to the signup page.
const JOURNEYS = {
  purchase: [{ name: "checkout_started", type: "track", before: [2, 15] }],
  signup: [{ name: "page_view", type: "page", before: [1, 6], props: { path: "/signup", source: "organic" } }],
};

function eventFor(def, userIdx, ts, plat, props) {
  counter++;
  return {
    event_id: `${TAG}-${exec.vu.idInTest}-${runStamp}-${counter}`,
    event_type: def.type,
    event_name: def.name,
    time_stamp: new Date(ts).toISOString(),
    user_id: isIdentified(userIdx, ts, Date.now()) ? `user_${userIdx}` : "",
    anon_id: `anon_${userIdx}`,
    session_id: `s_${userIdx}_${Math.floor(ts / 1800000)}`,
    context: plat,
    props: Object.assign({ load_test: TAG }, props),
  };
}

/** One action: usually a single event, sometimes a short journey ending in it (oldest first). */
export function makeEvents() {
  const def = pickEvent();
  const p = pickPlatform();
  const plat = { platform: p.platform, app_version: pick(VERSIONS), os_version: p.os, device_model: p.device };
  const now = Date.now();
  const ts = BACKFILL_DAYS > 0 ? Math.floor(shapedTimestamp(now, BACKFILL_DAYS)) : now;
  const userIdx = pickUser(ts, now);
  const out = [];
  for (const step of JOURNEYS[def.name] ?? []) {
    const before = (step.before[0] + Math.random() * (step.before[1] - step.before[0])) * 60000;
    out.push(eventFor(step, userIdx, ts - Math.floor(before), plat, step.props ?? {}));
  }
  out.push(eventFor(def, userIdx, ts, plat, def.props()));
  return out;
}

export function makeEvent() {
  return makeEvents()[0];
}

/** Exactly `size` events (a journey may be cut at the end of a batch). */
export function makeBatch(size) {
  const out = [];
  while (out.length < size) out.push(...makeEvents());
  out.length = size;
  return out;
}
