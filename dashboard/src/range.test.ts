import { describe, expect, it } from "vitest";
import { allowedGranularities, fitGranularity, granularityFor, parseRange, rangeLabel, resolve, spanDays, validRange } from "./range";

const now = new Date("2026-12-12T14:05:30Z");
const iso = (r: string) => { const { from, to } = resolve(r, now); return [from.toISOString(), to.toISOString()]; };

describe("time ranges", () => {
  it("resolves the presets in UTC", () => {
    expect(iso("today")).toEqual(["2026-12-12T00:00:00.000Z", "2026-12-12T14:05:30.000Z"]);
    expect(iso("yesterday")).toEqual(["2026-12-11T00:00:00.000Z", "2026-12-12T00:00:00.000Z"]);
    expect(iso("7d")[0]).toBe("2026-12-05T00:00:00.000Z");
    expect(iso("180d")[0]).toBe("2026-06-15T00:00:00.000Z");
    expect(iso("24h")[0]).toBe("2026-12-11T14:05:30.000Z"); // older saved reports keep working
  });

  it("resolves custom ranges", () => {
    expect(iso("last:6:hour")).toEqual(["2026-12-12T08:05:30.000Z", "2026-12-12T14:05:30.000Z"]);
    expect(iso("last:2:week")[0]).toBe("2026-11-28T00:00:00.000Z");
    expect(iso("last:1:month")[0]).toBe("2026-11-12T00:00:00.000Z");
    // Both dates included; an end date of today stops at now.
    expect(iso("2026-11-01..2026-11-30")).toEqual(["2026-11-01T00:00:00.000Z", "2026-12-01T00:00:00.000Z"]);
    expect(iso("2026-12-01..2026-12-12")[1]).toBe("2026-12-12T14:05:30.000Z");
    expect(iso("2026-12-01..")).toEqual(["2026-12-01T00:00:00.000Z", "2026-12-12T14:05:30.000Z"]);
  });

  it("rejects malformed or oversized ranges", () => {
    for (const bad of ["", "8d", "last:0:day", "last:3:year", "2026-12-10..2026-12-01", "2026-13-01..", "a..b", 42, null]) {
      expect(validRange(bad), String(bad)).toBe(false);
    }
    expect(validRange("last:800:day")).toBe(false);
    expect(validRange("last:24:month")).toBe(true);
    expect(parseRange("last:12:hour")).toEqual({ kind: "last", n: 12, unit: "hour" });
  });

  it("labels ranges for the picker button", () => {
    expect(rangeLabel("90d")).toBe("Last 3 months");
    expect(rangeLabel("last:1:week")).toBe("Last 1 week");
    expect(rangeLabel("2026-11-01..")).toMatch(/^Since /);
    expect(spanDays("today")).toBe(1);
  });

  it("only offers intervals that fit the range", () => {
    expect(allowedGranularities("today")).toContain("minute");
    expect(allowedGranularities("7d")).not.toContain("minute"); // 10,000+ points
    expect(allowedGranularities("180d")).not.toContain("hour");
    expect(fitGranularity("minute", "90d")).toBe("day");
    expect(fitGranularity("hour", "today")).toBe("hour");
    expect(fitGranularity("month", "today")).toBe("day");
    expect(granularityFor("day", "today")).toBe("hour"); // one day by day is a single point
    expect(granularityFor("week", "30d")).toBe("week");
    expect(granularityFor("minute", "180d")).toBe("day"); // a month is coarser than the whole range: the coarsest that fits
  });
});

describe("time ranges in the project's time zone", () => {
  it("starts days at the zone's midnight", async () => {
    const { setZone } = await import("./zone");
    setZone("Asia/Kolkata");
    try {
      // 13 Dec 2026, 20:00 UTC is 14 Dec 01:30 in India: "today" began 13 Dec 18:30 UTC.
      const now = new Date("2026-12-13T20:00:00Z");
      expect(resolve("today", now).from.toISOString()).toBe("2026-12-13T18:30:00.000Z");
      expect(resolve("yesterday", now).to.toISOString()).toBe("2026-12-13T18:30:00.000Z");
      expect(resolve("7d", now).from.toISOString()).toBe("2026-12-06T18:30:00.000Z");
      expect(resolve("2026-12-01..2026-12-02", now)).toEqual({ from: new Date("2026-11-30T18:30:00Z"), to: new Date("2026-12-02T18:30:00Z") });
      expect(resolve("last:1:month", now).from.toISOString()).toBe("2026-11-13T18:30:00.000Z");
      setZone("America/New_York"); // DST ends 1 Nov 2026: that day is 25 hours long
      expect(resolve("2026-11-01..2026-11-01", now)).toEqual({ from: new Date("2026-11-01T04:00:00Z"), to: new Date("2026-11-02T05:00:00Z") });
    } finally {
      setZone("UTC");
    }
  });
});
