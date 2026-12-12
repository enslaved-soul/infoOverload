import type { ActiveResult, FlowsResult, FunnelResult, FunnelSelection, Report, RetentionCohort, TrendsResult } from "../types";
import { FlowChart } from "./Flows";
import type { OnColor } from "../theme";
import { isRunnable } from "../api";
import { ActiveChart, FunnelChart, RetentionGrid, TrendChart } from "./Charts";
import { useReport } from "./useReport";

/** Runs and draws a report. With `onColor`, legend swatches open a colour picker that reports each pick. */
export function ReportView({ project, report, run, compact, onColor, onPeople }: {
  project: string; report: Report; run?: number; compact?: boolean; onColor?: OnColor;
  /** Opens the People page for people picked out of this report (funnel steps). */
  onPeople?: (sel: FunnelSelection, title: string) => void;
}) {
  const paint = { colors: report.colors, onColor };
  const funnelPeople = onPeople && ((step: number, mode: "reached" | "dropped", group?: string) => {
    const f = report.funnel;
    const name = f.steps[step - 1];
    onPeople(
      { steps: f.steps, window_seconds: f.window_days * 86400, filters: f.filters, group_by: f.group_by, exclude: f.exclude, step, mode, group },
      mode === "reached" ? `Reached step ${step}: ${name}` : `Did ${name} (step ${step}) but not ${f.steps[step]}`,
    );
  });
  const s = useReport<unknown>(project, report, run);
  if (!isRunnable(report)) {
    const hint = report.type === "funnel" ? "Choose an event for every step." : report.type === "flows" ? "Choose the event to start from." : "Pick a property for the value measure.";
    return <div className="empty">{hint}</div>;
  }
  if (s.error) return <div className="empty error">{s.error}</div>;
  if (!s.data) return <div className="empty">{s.loading ? "Loading…" : ""}</div>;
  return (
    <div style={{ opacity: s.loading ? 0.55 : 1, transition: "opacity .15s" }}>
      {report.type === "trends" && <TrendChart data={s.data as TrendsResult} granularity={report.trends.granularity} compact={compact} {...paint} />}
      {report.type === "funnel" && <FunnelChart data={s.data as FunnelResult} onPeople={funnelPeople} compact={compact} {...paint} />}
      {report.type === "retention" && <RetentionGrid cohorts={s.data as RetentionCohort[]} period={report.retention.period} {...paint} />}
      {report.type === "flows" && <FlowChart data={s.data as FlowsResult} compact={compact} colors={report.colors} onColor={onColor} within={report.flows.within} />}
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
  if (r.type === "flows") return `Flows · ${r.flows.direction === "before" ? "before" : "after"} ${r.flows.event || "…"}`;
  if (r.type === "active") return `Active users${r.active.events.length ? ` · ${r.active.events.join(", ")}` : ""}`;
  return `Retention · ${r.retention.start_event || "any event"} → ${r.retention.return_event || "any event"}`;
}
