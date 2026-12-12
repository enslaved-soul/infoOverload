import type { ActiveResult, FunnelResult, Report, RetentionCohort, TrendsResult } from "../types";
import type { OnColor } from "../theme";
import { isRunnable } from "../api";
import { ActiveChart, FunnelChart, RetentionGrid, TrendChart } from "./Charts";
import { useReport } from "./useReport";

/** Runs and draws a report. With `onColor`, legend swatches open a colour picker that reports each pick. */
export function ReportView({ project, report, run, compact, onColor }: { project: string; report: Report; run?: number; compact?: boolean; onColor?: OnColor }) {
  const paint = { colors: report.colors, onColor };
  const s = useReport<unknown>(project, report, run);
  if (!isRunnable(report)) return <div className="empty">{report.type === "funnel" ? "Choose an event for every step." : "Pick a property for the value measure."}</div>;
  if (s.error) return <div className="empty error">{s.error}</div>;
  if (!s.data) return <div className="empty">{s.loading ? "Loading…" : ""}</div>;
  return (
    <div style={{ opacity: s.loading ? 0.55 : 1, transition: "opacity .15s" }}>
      {report.type === "trends" && <TrendChart data={s.data as TrendsResult} granularity={report.trends.granularity} compact={compact} {...paint} />}
      {report.type === "funnel" && <FunnelChart data={s.data as FunnelResult} {...paint} />}
      {report.type === "retention" && <RetentionGrid cohorts={s.data as RetentionCohort[]} period={report.retention.period} {...paint} />}
      {report.type === "active" && <ActiveChart data={s.data as ActiveResult} compact={compact} {...paint} />}
    </div>
  );
}

const MEASURE_NAMES: Record<string, string> = {
  total: "Total", unique_users: "Unique users", per_user: "Per user", sessions: "Sessions",
  sum: "Sum", avg: "Average", min: "Min", max: "Max", median: "Median", p90: "P90", p99: "P99",
};

export function reportTitle(r: Report): string {
  if (r.type === "trends") {
    const t = r.trends;
    if (t.formula) return `Formula · ${t.formula}`;
    const parts = t.series.map((m) => `${MEASURE_NAMES[m.measure] ?? m.measure}${m.property ? ` ${m.property.replace("props.", "")}` : ""} · ${m.event || "all events"}`);
    return parts.join(" vs ") + (t.group_by ? ` by ${t.group_by.replace("props.", "")}` : "");
  }
  if (r.type === "funnel") return `Funnel · ${r.funnel.steps.filter(Boolean).join(" → ")}`;
  if (r.type === "active") return `Active users${r.active.events.length ? ` · ${r.active.events.join(", ")}` : ""}`;
  return `Retention · ${r.retention.start_event || "any event"} → ${r.retention.return_event || "any event"}`;
}
