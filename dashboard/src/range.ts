// Time ranges, stored on reports as short strings so saved dashboards stay readable and keep working:
//
//   presets      today | yesterday | 7d | 30d | 90d | 180d   (older reports may also hold 24h or 14d)
//   relative     last:<n>:<hour|day|week|month>               e.g. last:12:hour, last:2:week
//   between      2026-11-01..2026-11-30                       whole days, both ends included
//   since        2026-11-01..                                 up to now
//
// Days start at midnight in the project's time zone (zone.ts), like the reports. Relative ranges of days or longer
// start at midnight so the first day on a chart is a whole day; hour ranges are exact.

import { dateStart, getZone, zonedMidnight, zonedMonth, zonedTime, zoneLabel } from "./zone";

export type TimeRange = string;
export type Unit = "hour" | "day" | "week" | "month";
export type Granularity = "minute" | "hour" | "day" | "week" | "month";

export const PRESETS: [TimeRange, string][] = [
  ["today", "Today"], ["yesterday", "Yesterday"], ["7d", "Last 7 days"], ["30d", "Last 30 days"], ["90d", "Last 3 months"], ["180d", "Last 6 months"],
];
const LEGACY: Record<string, string> = { "24h": "Last 24 hours", "14d": "Last 14 days" };
const PRESET_DAYS: Record<string, number> = { "7d": 7, "14d": 14, "30d": 30, "90d": 90, "180d": 180 };

/** Longest range a custom choice may cover. */
export const MAX_DAYS = 730;
const DAY = 86_400_000;

export type Parsed =
  | { kind: "preset"; id: string }
  | { kind: "last"; n: number; unit: Unit }
  | { kind: "between"; from: string; to: string }
  | { kind: "since"; from: string };

const DATE = /^\d{4}-\d{2}-\d{2}$/;

export function parseRange(r: TimeRange): Parsed | null {
  if (PRESETS.some(([k]) => k === r) || r in LEGACY) return { kind: "preset", id: r };
  const m = /^last:(\d{1,4}):(hour|day|week|month)$/.exec(r);
  if (m) return Number(m[1]) > 0 ? { kind: "last", n: Number(m[1]), unit: m[2] as Unit } : null;
  const [a, b, extra] = r.split("..");
  const real = (d: string) => DATE.test(d) && !Number.isNaN(Date.parse(`${d}T00:00:00Z`));
  if (extra === undefined && a && real(a)) {
    if (b === "") return { kind: "since", from: a };
    if (b && real(b) && a <= b) return { kind: "between", from: a, to: b };
  }
  return null;
}

/** A yyyy-mm-dd date as UTC midnight: only for writing the date itself in a label. */
const dateMs = (d: string) => Date.parse(`${d}T00:00:00Z`);

/** The absolute window a range covers right now: [from, to). */
export function resolve(r: TimeRange, now = new Date()): { from: Date; to: Date } {
  const n = now.getTime();
  const p = parseRange(r) ?? { kind: "preset", id: "30d" };
  let from: number, to = n;
  switch (p.kind) {
    case "preset":
      if (p.id === "today") from = zonedMidnight(n);
      else if (p.id === "yesterday") { from = zonedMidnight(n, -1); to = zonedMidnight(n); }
      else if (p.id === "24h") from = n - DAY;
      else from = zonedMidnight(n, -PRESET_DAYS[p.id]!);
      break;
    case "last":
      if (p.unit === "hour") from = n - p.n * 3_600_000;
      else if (p.unit === "month") { const d = zonedMonth(n); from = zonedTime(d.y, d.m - p.n, d.d); }
      else from = zonedMidnight(n, -p.n * (p.unit === "week" ? 7 : 1));
      break;
    case "between":
      from = dateStart(p.from); to = Math.min(dateStart(p.to, 1), n);
      break;
    case "since":
      from = dateStart(p.from);
      break;
  }
  if (to <= from) to = from + 1; // a range entirely in the future: empty, but still valid
  return { from: new Date(from), to: new Date(to) };
}

export const resolveISO = (r: TimeRange, now = new Date()) => {
  const { from, to } = resolve(r, now);
  return { from: from.toISOString(), to: to.toISOString() };
};

/** Whole days the range spans (at least 1), for cohort windows built from a report. */
export function spanDays(r: TimeRange): number {
  const { from, to } = resolve(r);
  return Math.max(1, Math.ceil((to.getTime() - from.getTime()) / DAY));
}

const fmtDate = (ms: number, year = false) =>
  new Date(ms).toLocaleDateString(undefined, { timeZone: "UTC", month: "short", day: "numeric", year: year ? "numeric" : undefined });

export function rangeLabel(r: TimeRange): string {
  const p = parseRange(r);
  if (!p) return "Last 30 days";
  switch (p.kind) {
    case "preset": return PRESETS.find(([k]) => k === p.id)?.[1] ?? LEGACY[p.id];
    case "last": return `Last ${p.n} ${p.unit}${p.n === 1 ? "" : "s"}`;
    case "between": {
      const a = dateMs(p.from), b = dateMs(p.to);
      return p.from === p.to ? fmtDate(a, true) : `${fmtDate(a, new Date(a).getUTCFullYear() !== new Date(b).getUTCFullYear())} – ${fmtDate(b, true)}`;
    }
    case "since": return `Since ${fmtDate(dateMs(p.from), true)}`;
  }
}

/** The exact window in words, e.g. "Nov 12, 00:00 – Dec 12, 14:05 IST" (in the project's time zone). */
export function windowLabel(r: TimeRange): string {
  const { from, to } = resolve(r);
  const f = (d: Date) => d.toLocaleString(undefined, { timeZone: getZone(), month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  return `${f(from)} – ${f(to)} ${zoneLabel()}`;
}

export function validRange(r: unknown): r is TimeRange {
  if (typeof r !== "string") return false;
  const p = parseRange(r);
  if (!p) return false;
  if (p.kind === "preset") return true;
  // Custom ranges are checked by the window they actually cover (a partial first day counts as one).
  const { from, to } = resolve(r);
  return (to.getTime() - from.getTime()) / DAY <= MAX_DAYS + 1;
}

// ---- granularity ----

/** The server draws at most this many points per series. */
export const MAX_BUCKETS = 1500;
const UNIT_MS: Record<Granularity, number> = { minute: 60_000, hour: 3_600_000, day: DAY, week: 7 * DAY, month: 30 * DAY };
export const GRANULARITIES: [Granularity, string][] = [["minute", "Minute"], ["hour", "Hour"], ["day", "Day"], ["week", "Week"], ["month", "Month"]];

/** Intervals that fit the range: not more than MAX_BUCKETS points, and not coarser than the whole range. */
export function allowedGranularities(r: TimeRange): Granularity[] {
  const { from, to } = resolve(r);
  const span = to.getTime() - from.getTime();
  return GRANULARITIES.map(([g]) => g).filter((g) => span / UNIT_MS[g] <= MAX_BUCKETS && (g === "minute" || g === "hour" || UNIT_MS[g] <= Math.max(span, DAY)));
}

/** Keeps the chosen interval if it fits the range, otherwise the nearest one that does. */
export function fitGranularity(g: Granularity, r: TimeRange): Granularity {
  const ok = allowedGranularities(r);
  if (ok.includes(g)) return g;
  const order = GRANULARITIES.map(([x]) => x);
  const i = order.indexOf(g);
  return ok.find((x) => order.indexOf(x) > i) ?? ok[ok.length - 1] ?? "day";
}

/**
 * The interval to use after the range changes: the current one if it fits and gives at least 3 points, otherwise
 * the default for the new range (so switching to "Today" shows hours rather than a single day).
 */
export function granularityFor(current: Granularity, r: TimeRange): Granularity {
  const { from, to } = resolve(r);
  const points = (to.getTime() - from.getTime()) / UNIT_MS[current];
  return allowedGranularities(r).includes(current) && points >= 3 ? current : defaultGranularity(r);
}

/** A sensible interval for a range: hours for a day or less, days up to six months, weeks beyond. */
export function defaultGranularity(r: TimeRange): Granularity {
  const days = (resolve(r).to.getTime() - resolve(r).from.getTime()) / DAY;
  return fitGranularity(days <= 2 ? "hour" : days <= 190 ? "day" : "week", r);
}
