import { describe, expect, it } from "vitest";
import { cell, reportRows, toCSV } from "./csv";
import { defaultReport, type TrendsResult } from "./types";

describe("csv", () => {
  it("quotes and neutralises formulas", () => {
    expect(cell("plain")).toBe("plain");
    expect(cell('a,"b"')).toBe('"a,""b"""');
    expect(cell("=HYPERLINK(\"x\")")).toBe(`"'=HYPERLINK(""x"")"`);
    expect(cell("+1")).toBe("'+1");
    expect(cell("@sum")).toBe("'@sum");
    expect(cell(-2.5)).toBe("-2.5"); // numbers are numbers
    expect(cell(null)).toBe("");
    expect(cell(Infinity)).toBe("");
  });
  it("exports a trends report as periods by series", () => {
    const r = defaultReport();
    const data: TrendsResult = {
      truncated: false,
      series: [{ key: "A", label: "signup", group: "", name: "signup", total: 3, points: [{ bucket: "2026-12-01T00:00:00Z", value: 1 }, { bucket: "2026-12-02T00:00:00Z", value: 2 }] }],
    };
    expect(toCSV(reportRows(r, data))).toBe("period,signup\r\n2026-12-01T00:00:00Z,1\r\n2026-12-02T00:00:00Z,2\r\ntotal,3\r\n");
    r.trends.view = "ranking";
    r.trends.group_by = "props.title";
    data.leaderboard = [{ group: "=cmd", value: 5, events: 5, people: 2 }];
    expect(toCSV(reportRows(r, data))).toBe("props.title,value,events,people\r\n'=cmd,5,5,2\r\n");
  });
});
