// The current project's time zone. Reports count days, weeks and hours from its midnight and on its hours, and
// every date the dashboard shows or picks is in it, whatever the viewer's own browser is set to.

let zone = "UTC";

export function setZone(z: string | undefined | null) {
  zone = z && validZone(z) ? z : "UTC";
}
export const getZone = () => zone;

export function validZone(z: string): boolean {
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: z });
    return true;
  } catch {
    return false;
  }
}

/** Every IANA zone the browser knows (a short list on old browsers). */
export function allZones(): string[] {
  const f = (Intl as unknown as { supportedValuesOf?: (k: string) => string[] }).supportedValuesOf;
  const list = f ? f("timeZone") : ["Asia/Kolkata", "Asia/Dubai", "Asia/Singapore", "Asia/Tokyo", "Australia/Sydney", "Europe/London", "Europe/Berlin", "America/New_York", "America/Chicago", "America/Los_Angeles"];
  return list.includes("UTC") ? list : ["UTC", ...list];
}

const formatters = new Map<string, Intl.DateTimeFormat>();
function parts(t: number, z: string) {
  let f = formatters.get(z);
  if (!f) {
    f = new Intl.DateTimeFormat("en-US", { timeZone: z, hourCycle: "h23", year: "numeric", month: "numeric", day: "numeric", hour: "numeric", minute: "numeric", second: "numeric" });
    formatters.set(z, f);
  }
  const o: Record<string, number> = {};
  for (const p of f.formatToParts(new Date(t))) if (p.type !== "literal") o[p.type] = Number(p.value);
  return { y: o.year!, m: o.month!, d: o.day!, h: o.hour! % 24, mi: o.minute!, s: o.second! };
}

/** How far the zone's clock is ahead of UTC at instant t, in ms. */
function offset(t: number, z: string): number {
  const p = parts(t, z);
  return Date.UTC(p.y, p.m - 1, p.d, p.h, p.mi, p.s) - Math.floor(t / 1000) * 1000;
}

/** The instant the zone's clock shows y-m-d h:00 (month 1-12; out-of-range days roll over like Date.UTC). */
export function zonedTime(y: number, m: number, d: number, h = 0, z = zone): number {
  const guess = Date.UTC(y, m - 1, d, h);
  const t = guess - offset(guess, z);
  return guess - offset(t, z); // second pass settles DST changes
}

/** Midnight (in the zone) of the day holding t, moved by `days`. */
export function zonedMidnight(t: number, days = 0, z = zone): number {
  const p = parts(t, z);
  return zonedTime(p.y, p.m, p.d + days, 0, z);
}

/** Midnight at the start of a yyyy-mm-dd date in the zone. */
export function dateStart(date: string, days = 0, z = zone): number {
  const [y, m, d] = date.split("-").map(Number);
  return zonedTime(y!, m!, d! + days, 0, z);
}

/** The zone's calendar date of t, as yyyy-mm-dd. */
export function zonedDate(t: number, z = zone): string {
  const p = parts(t, z);
  return `${p.y}-${String(p.m).padStart(2, "0")}-${String(p.d).padStart(2, "0")}`;
}

/** The zone's year and month of t (month 1-12). */
export function zonedMonth(t: number, z = zone): { y: number; m: number; d: number } {
  const p = parts(t, z);
  return { y: p.y, m: p.m, d: p.d };
}

/** A short name for the zone, e.g. "IST" or "GMT+5:30" where the browser has no abbreviation. */
export function zoneLabel(z = zone): string {
  if (z === "UTC") return "UTC";
  try {
    const n = new Intl.DateTimeFormat("en-US", { timeZone: z, timeZoneName: "short" }).formatToParts(new Date()).find((p) => p.type === "timeZoneName")?.value;
    return n ?? z;
  } catch {
    return z;
  }
}
