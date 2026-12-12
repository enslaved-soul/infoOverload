export interface Project { id: string; name: string; created_at: string }
export interface ApiKey { key: string; project_id: string; kind: "write" | "read"; name: string; created_at: string }

export type Op = "eq" | "neq" | "contains" | "not_contains" | "gt" | "gte" | "lt" | "lte" | "set" | "not_set" | "in" | "not_in";
/** A filter on a column, an event property (props.<key>), or cohort membership (field "cohort", op in/not_in, value = cohort id). */
export interface Filter { field: string; op: Op; value: string }

export type Granularity = "hour" | "day" | "week" | "month";
export type Preset = "24h" | "7d" | "14d" | "30d" | "90d";

export type Measure = "total" | "unique_users" | "per_user" | "sessions" | "sum" | "avg" | "min" | "max" | "median" | "p90" | "p99";
export const PROPERTY_MEASURES: Measure[] = ["sum", "avg", "min", "max", "median", "p90", "p99"];

/** One line of a trends report (A, B, C...). */
export interface Metric { event: string; measure: Measure; property: string; filters: Filter[]; label?: string }

export interface TrendsSpec { series: Metric[]; formula: string; filters: Filter[]; group_by: string; granularity: Granularity; compare: boolean }
export interface FunnelSpec { steps: string[]; window_days: number; filters: Filter[]; group_by: string }
export interface RetentionSpec {
  start_event: string; return_event: string; period: "day" | "week" | "month"; periods: number;
  mode: "first_time" | "recurring"; filters: Filter[];
}
export interface ActiveSpec { events: string[]; filters: Filter[]; compare: boolean }

export type ReportType = "trends" | "funnel" | "retention" | "active";

/** A report is what the builder edits and what a dashboard card stores. Ranges are relative so cards stay fresh. */
export interface Report {
  type: ReportType;
  range: Preset;
  trends: TrendsSpec;
  funnel: FunnelSpec;
  retention: RetentionSpec;
  active: ActiveSpec;
  /** Colours picked for this report's series, keyed by metric letter, breakdown value, funnel step… (display only). */
  colors: Record<string, string>;
}

export interface DashboardItem { id: string; title: string; report: Report }
export interface Dashboard { id: string; project_id: string; name: string; items: DashboardItem[] }

export interface Point { bucket: string; value: number }
export interface Series {
  key: string; label: string; group: string; name: string;
  total: number; points: Point[];
  prev_total?: number; prev_points?: number[];
}
export interface TrendsResult { series: Series[]; truncated: boolean }
export interface FunnelStep { event_name: string; users: number; rate: number }
export interface FunnelResult { steps: FunnelStep[]; breakdown?: { group: string; steps: FunnelStep[] }[] }
export interface RetentionCohort { cohort: string; size: number; retained: (number | null)[] }
export interface ActivePoint { day: string; dau: number; wau: number; mau: number; stickiness: number; new_users: number }
export interface ActiveSummary { active_users: number; avg_dau: number; wau: number; mau: number; stickiness: number; new_users: number }
export interface ActiveResult { points: ActivePoint[]; summary: ActiveSummary; previous?: ActiveSummary }

export interface EventInfo { name: string; count: number }

export interface CohortCondition {
  type: "did" | "did_not" | "first_seen";
  event: string; filters: Filter[]; op: "gte" | "lte" | "eq"; count: number; days: number;
}
export interface CohortDef { match: "all" | "any"; conditions: CohortCondition[] }
export interface Cohort { id: string; project_id: string; name: string; definition: CohortDef; created_at: string }
export interface CohortPreview { size: number; sample: string[] }

export const newMetric = (event = ""): Metric => ({ event, measure: "total", property: "", filters: [] });

export const defaultReport = (): Report => ({
  type: "trends",
  range: "30d",
  trends: { series: [newMetric()], formula: "", filters: [], group_by: "", granularity: "day", compare: false },
  funnel: { steps: ["", ""], window_days: 7, filters: [], group_by: "" },
  retention: { start_event: "", return_event: "", period: "day", periods: 7, mode: "first_time", filters: [] },
  active: { events: [], filters: [], compare: true },
  colors: {},
});

/**
 * Brings any stored report (dashboards saved before metrics, cohorts and active users existed) up to the current
 * shape, filling defaults. Every place that reads a stored report goes through this.
 */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function normalizeReport(raw: any): Report {
  const d = defaultReport();
  if (!raw || typeof raw !== "object") return d;
  const t = raw.trends ?? {};
  const series: Metric[] = Array.isArray(t.series) && t.series.length
    ? t.series.map((m: Partial<Metric>) => ({ ...newMetric(), ...m, filters: m.filters ?? [] }))
    : [{ ...newMetric(t.event ?? ""), measure: (t.measure as Measure) ?? "total" }]; // legacy single-event trends
  return {
    type: raw.type ?? d.type,
    range: raw.range ?? d.range,
    trends: { ...d.trends, ...t, series, filters: t.filters ?? [], formula: t.formula ?? "", compare: !!t.compare },
    funnel: { ...d.funnel, ...(raw.funnel ?? {}), filters: raw.funnel?.filters ?? [], group_by: raw.funnel?.group_by ?? "" },
    retention: { ...d.retention, ...(raw.retention ?? {}), filters: raw.retention?.filters ?? [] },
    active: { ...d.active, ...(raw.active ?? {}) },
    colors: Object.fromEntries(Object.entries(raw.colors && typeof raw.colors === "object" ? raw.colors : {})
      .filter(([, v]) => typeof v === "string" && /^#[0-9a-f]{6}$/i.test(v))) as Record<string, string>,
  };
}

/** The report with one series' colour set (or cleared with null). */
export function withColor(r: Report, key: string, color: string | null): Report {
  const colors = { ...r.colors };
  if (color) colors[key] = color; else delete colors[key];
  return { ...r, colors };
}

export interface PropertyInfo { key: string; types: string[]; count: number; coverage: number; samples: string[] }
export interface EventSchema {
  name: string; count: number; users: number; first_seen: string; last_seen: string;
  event_types: string[]; platforms: string[]; sampled: number; properties: PropertyInfo[];
}
