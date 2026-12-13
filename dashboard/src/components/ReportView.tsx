import type {
  ActiveResult, ExperimentResult, FlowsResult, FrequencyResult, FunnelResult, FunnelSelection, LifecycleResult, Report, RetentionCohort,
  SessionsResult, TrendsResult, TrendsView,
} from "../types";
import { FlowChart } from "./Flows";
import type { OnColor } from "../theme";
import { isRunnable } from "../api";
import { download, fileName, reportRows, toCSV } from "../csv";
import { ExperimentView, FrequencyChart, LifecycleChart, SessionsView } from "./Analysis";
import { ActiveChart, FunnelChart, RetentionGrid, TrendChart, type Ranking } from "./Charts";
import { useReport } from "./useReport";
import { FunnelCorrelation } from "./Correlation";
import { NotesBar, NotesContext, useProjectNotes } from "./Notes";
import { resolveRange } from "../api";

const strip = (field: string) => field.replace(/^(props|user)\./, "");

/** Labels for the ranking view of a trends breakdown (metric A by its breakdown). */
function ranking(r: Report): Ranking | undefined {
  const t = r.trends;
  if (!t.group_by || t.formula.trim()) return undefined;
  const m = t.series[0];
  const what = m.event || "events";
  const valueLabel = m.measure === "total" ? `${what}` : `${MEASURE_NAMES[m.measure] ?? m.measure}${m.property ? ` ${strip(m.property)}` : ""}`;
  return { valueLabel, perPerson: m.measure === "total" || m.measure === "sum", groupLabel: strip(t.group_by) };
}

/** Runs and draws a report. With `onColor`, legend swatches open a colour picker that reports each pick. */
export function ReportView({ project, report, run, compact, onColor, onPeople, onView, notesEditable }: {
  project: string; report: Report; run?: number; compact?: boolean; onColor?: OnColor;
  /** Show the notes in range under the chart, with a form to add one. */
  notesEditable?: boolean;
  /** Opens the People page for people picked out of this report (funnel steps). */
  onPeople?: (sel: FunnelSelection, title: string) => void;
  /** Switches the trends view (line, bar, table, ranking); it is saved with the report. */
  onView?: (v: TrendsView) => void;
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
  const notes = useProjectNotes(project);
  if (!isRunnable(report)) {
    const hint = report.type === "funnel" ? "Choose an event for every step."
      : report.type === "flows" ? "Choose the event to start from."
        : report.type === "experiment" ? "Choose where the variant is and the conversion event."
          : "Pick a property for the value measure.";
    return <div className="empty">{hint}</div>;
  }
  if (s.error) return <div className="empty error">{s.error}</div>;
  if (!s.data) return <div className="empty">{s.loading ? "Loading…" : ""}</div>;
  const entryLabel = report.sessions.entry_by ? strip(report.sessions.entry_by) : "Event";
  const timeChart = ["trends", "funnel", "active", "lifecycle", "sessions"].includes(report.type) && !(report.type === "trends" && report.trends.view === "ranking");
  const range = resolveRange(report.range);
  return (
    <NotesContext.Provider value={notes}>
    <div style={{ opacity: s.loading ? 0.55 : 1, transition: "opacity .15s" }}>
      {report.type === "trends" && (
        <TrendChart data={s.data as TrendsResult} granularity={report.trends.granularity} compact={compact} {...paint}
          view={report.trends.view} onView={onView} ranking={ranking(report)} />
      )}
      {report.type === "funnel" && <FunnelChart data={s.data as FunnelResult} onPeople={funnelPeople} compact={compact} {...paint} />}
      {/* Insights only (it sets notesEditable): the comparison runs on demand, not on dashboards. */}
      {report.type === "funnel" && !compact && notesEditable !== undefined && <FunnelCorrelation project={project} report={report} />}
      {report.type === "retention" && <RetentionGrid cohorts={s.data as RetentionCohort[]} period={report.retention.period} {...paint} />}
      {report.type === "flows" && <FlowChart data={s.data as FlowsResult} compact={compact} colors={report.colors} onColor={onColor} within={report.flows.within} />}
      {report.type === "active" && <ActiveChart data={s.data as ActiveResult} compact={compact} {...paint} />}
      {report.type === "lifecycle" && <LifecycleChart data={s.data as LifecycleResult} compact={compact} {...paint} />}
      {report.type === "frequency" && <FrequencyChart data={s.data as FrequencyResult} compact={compact} {...paint} />}
      {report.type === "sessions" && (
        <SessionsView data={s.data as SessionsResult} granularity={report.sessions.granularity} entryLabel={entryLabel} compact={compact} {...paint} />
      )}
      {report.type === "experiment" && <ExperimentView data={s.data as ExperimentResult} conversion={report.experiment.conversion_event} compact={compact} />}
      {!compact && timeChart && <NotesBar from={range.from} to={range.to} editable={!!notesEditable} />}
      {!compact && (
        <div className="row" style={{ justifyContent: "flex-end", marginTop: 10 }}>
          <button className="btn ghost small" onClick={() => download(fileName(reportTitle(report)), toCSV(reportRows(report, s.data)))}
            title="Download the numbers behind this report">Export CSV</button>
        </div>
      )}
    </div>
    </NotesContext.Provider>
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
    const parts = t.series.map((m) => `${MEASURE_NAMES[m.measure] ?? m.measure}${m.property ? ` ${strip(m.property)}` : ""} · ${m.event || "all events"}`);
    return parts.join(" vs ") + (t.group_by ? ` by ${strip(t.group_by)}` : "");
  }
  if (r.type === "funnel") return `Funnel · ${r.funnel.steps.filter(Boolean).join(" → ")}`;
  if (r.type === "flows") return `Flows · ${r.flows.direction === "before" ? "before" : "after"} ${r.flows.event || "…"}`;
  if (r.type === "active") return `Active users${r.active.events.length ? ` · ${r.active.events.join(", ")}` : ""}`;
  if (r.type === "lifecycle") return `Lifecycle · by ${r.lifecycle.period}${r.lifecycle.events.length ? ` · ${r.lifecycle.events.join(", ")}` : ""}`;
  if (r.type === "frequency") return `Frequency · ${r.frequency.measure === "days" ? "days with" : "times"} ${r.frequency.event || "any event"}`;
  if (r.type === "sessions") return `Sessions${r.sessions.entry_by ? ` · by ${strip(r.sessions.entry_by)}` : ""}`;
  if (r.type === "experiment") return `Experiment · ${strip(r.experiment.variant_by) || "…"} → ${r.experiment.conversion_event || "…"}`;
  return `Retention · ${r.retention.start_event || "any event"} → ${r.retention.return_event || "any event"}`;
}
