import type {
  ActiveResult, ExperimentResult, FlowsResult, FrequencyResult, FunnelResult, LifecycleResult, Report, RetentionCohort, SessionsResult, TrendsResult,
} from "./types";

type Cell = string | number | null | undefined;

/**
 * One CSV cell. Text that a spreadsheet would run as a formula (=, +, -, @ first: event names and property
 * values come from client apps, so anyone can send one) is prefixed with an apostrophe.
 */
export function cell(v: Cell): string {
  if (v === null || v === undefined) return "";
  if (typeof v === "number") return Number.isFinite(v) ? String(v) : "";
  let s = v;
  if (/^[=+\-@\t\r]/.test(s)) s = "'" + s;
  return /[",\n\r]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
}

export const toCSV = (rows: Cell[][]) => rows.map((r) => r.map(cell).join(",")).join("\r\n") + "\r\n";

/** The rows behind a report's result, as shown (the ranking view exports the ranking). */
export function reportRows(r: Report, data: unknown): Cell[][] {
  switch (r.type) {
    case "trends": {
      const d = data as TrendsResult;
      if (r.trends.view === "ranking" && d.leaderboard) {
        const prev = d.leaderboard.some((x) => x.prev !== undefined);
        return [
          [r.trends.group_by || "group", "value", "events", "people", ...(prev ? ["previous"] : [])],
          ...d.leaderboard.map((x) => [x.group, x.value, x.events, x.people, ...(prev ? [x.prev] : [])]),
        ];
      }
      const series = d.series;
      return [
        ["period", ...series.map((s) => s.name || s.label)],
        ...(series[0]?.points ?? []).map((p, i) => [p.bucket, ...series.map((s) => s.points[i]?.value)]),
        ["total", ...series.map((s) => s.total)],
      ];
    }
    case "funnel": {
      const d = data as FunnelResult;
      const rows: Cell[][] = [["group", "step", "event", "people", "conversion", "median_seconds", "p90_seconds"]];
      d.steps.forEach((s, i) => rows.push(["(all)", i + 1, s.event_name, s.users, s.rate, s.median_seconds, s.p90_seconds]));
      for (const g of d.breakdown ?? []) g.steps.forEach((s, i) => rows.push([g.group, i + 1, s.event_name, s.users, s.rate, null, null]));
      return rows;
    }
    case "retention": {
      const d = data as RetentionCohort[];
      const n = Math.max(0, ...d.map((c) => c.retained.length));
      return [
        ["cohort", "people", ...Array.from({ length: n }, (_, i) => `${r.retention.period} ${i}`)],
        ...d.map((c) => [c.cohort, c.size, ...c.retained.map((x) => x)]),
      ];
    }
    case "active": {
      const d = data as ActiveResult;
      return [["day", "dau", "wau", "mau", "stickiness", "new_users"], ...d.points.map((p) => [p.day, p.dau, p.wau, p.mau, p.stickiness, p.new_users])];
    }
    case "flows": {
      const d = data as FlowsResult;
      return [
        ["from_step", "from_event", "to_step", "to_event", "people"],
        ...d.links.map((l) => [d.nodes[l.source]?.step, d.nodes[l.source]?.name, d.nodes[l.target]?.step, d.nodes[l.target]?.name, l.people]),
      ];
    }
    case "lifecycle": {
      const d = data as LifecycleResult;
      return [["period", "new", "returning", "resurrected", "dormant"], ...d.points.map((p) => [p.bucket, p.new, p.returning, p.resurrected, p.dormant])];
    }
    case "frequency": {
      const d = data as FrequencyResult;
      return [[d.measure, "from", "to", "people"], ...d.buckets.map((b) => [b.label, b.min, b.max || null, b.people])];
    }
    case "sessions": {
      const d = data as SessionsResult;
      return [
        ["period", "sessions", "median_seconds", "bounce_rate"],
        ...d.points.map((p) => [p.bucket, p.sessions, p.median_seconds, p.bounce_rate]),
        [],
        ["entry", "sessions", "bounce_rate"], ...d.entries.map((e) => [e.name, e.sessions, e.bounce_rate]),
        [],
        ["exit", "sessions", "bounce_rate"], ...d.exits.map((e) => [e.name, e.sessions, e.bounce_rate]),
      ];
    }
    case "experiment": {
      const d = data as ExperimentResult;
      return [
        ["variant", "control", "people", "converted", "rate", "rate_low_95", "rate_high_95", "lift", "p_value", "significant"],
        ...d.variants.map((v) => [v.variant, v.variant === d.control ? "yes" : "", v.exposed, v.converted, v.rate, v.rate_low, v.rate_high, v.lift, v.p_value, v.significant ? "yes" : ""]),
      ];
    }
  }
}

/** Saves text as a file. */
export function download(filename: string, text: string, type = "text/csv;charset=utf-8") {
  const url = URL.createObjectURL(new Blob([text], { type }));
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export const fileName = (title: string) =>
  (title.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "").slice(0, 60) || "report") + `-${new Date().toISOString().slice(0, 10)}.csv`;
