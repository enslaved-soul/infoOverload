/** role: what the signed-in person may do in this project. */
export interface Project { id: string; name: string; created_at: string; role?: ProjectRole }

// ---- accounts ----

/** Instance-wide: owners and admins can do everything in every project; members only what their projects allow. */
export type InstanceRole = "owner" | "admin" | "member";
/** Per project: viewers read, editors also save dashboards and cohorts, admins also manage keys and settings. */
export type ProjectRole = "viewer" | "editor" | "admin";
export interface Membership { project_id: string; role: ProjectRole }
export interface User {
  id: string; email: string; name: string; role: InstanceRole; created_at: string;
  last_login_at: string | null; disabled: boolean; projects: Membership[];
}
export interface Invite { id: string; kind: "invite" | "reset"; email: string; role: InstanceRole; projects: Membership[]; created_at: string; expires_at: string }
export interface AuditEntry { id: number; at: string; user_id: string; user_email: string; action: string; target: string; detail: Record<string, unknown> }
export interface ApiKey { key: string; project_id: string; kind: "write" | "read"; name: string; created_at: string }

export type Op = "eq" | "neq" | "contains" | "not_contains" | "gt" | "gte" | "lt" | "lte" | "set" | "not_set" | "in" | "not_in";
/**
 * A filter on a column, an event property (props.<key>), a person property (user.<key>: the latest value set with
 * identify traits), or cohort membership (field "cohort", op in/not_in, value = cohort id).
 */
export interface Filter { field: string; op: Op; value: string }

import { spanDays, validRange, type Granularity, type TimeRange } from "./range";

export type { Granularity };
/** A report's time range: a preset ("7d"), a relative range ("last:12:hour") or dates ("2026-11-01..2026-11-30"). See range.ts. */
export type Preset = TimeRange;

export type Measure = "total" | "unique_users" | "per_user" | "sessions" | "sum" | "avg" | "min" | "max" | "median" | "p90" | "p99";
export const PROPERTY_MEASURES: Measure[] = ["sum", "avg", "min", "max", "median", "p90", "p99"];

/** One line of a trends report (A, B, C...). */
export interface Metric { event: string; measure: Measure; property: string; filters: Filter[]; label?: string }

export interface TrendsSpec { series: Metric[]; formula: string; filters: Filter[]; group_by: string; granularity: Granularity; compare: boolean }
export interface FunnelSpec { steps: string[]; window_days: number; filters: Filter[]; group_by: string; exclude: string[] }
export interface RetentionSpec {
  start_event: string; return_event: string; period: "day" | "week" | "month"; periods: number;
  mode: "first_time" | "recurring"; filters: Filter[];
}
export interface ActiveSpec { events: string[]; filters: Filter[]; compare: boolean }
/** What people did right after (or before) `event`, in the same session. */
export interface FlowsSpec { event: string; direction: "after" | "before"; depth: number; collapse: boolean; within: "session" | "day"; filters: Filter[] }

export type ReportType = "trends" | "funnel" | "retention" | "active" | "flows";

/** A report is what the builder edits and what a dashboard card stores. Ranges are relative so cards stay fresh. */
export interface Report {
  type: ReportType;
  range: Preset;
  trends: TrendsSpec;
  funnel: FunnelSpec;
  retention: RetentionSpec;
  active: ActiveSpec;
  flows: FlowsSpec;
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
export interface FunnelStep { event_name: string; users: number; rate: number; median_seconds?: number; p90_seconds?: number }
export interface FunnelPoint { bucket: string; started: number; converted: number; rate: number }
export interface FunnelResult {
  steps: FunnelStep[]; breakdown?: { group: string; steps: FunnelStep[] }[];
  over_time?: FunnelPoint[]; granularity?: "hour" | "day" | "week"; median_seconds?: number; p90_seconds?: number;
}

/** People picked out of a funnel: who reached a step, or who reached it and went no further. */
export interface FunnelSelection {
  steps: string[]; window_seconds: number; filters: Filter[]; group_by: string; exclude: string[];
  step: number; mode: "reached" | "dropped"; group?: string;
}
export interface RetentionCohort { cohort: string; size: number; retained: (number | null)[] }
export interface FlowNode { step: number; name: string; people: number; exits: number }
export interface FlowsResult {
  event: string; direction: "after" | "before"; depth: number; people: number;
  nodes: FlowNode[]; links: { source: number; target: number; people: number }[];
}
export interface ActivePoint { day: string; dau: number; wau: number; mau: number; stickiness: number; new_users: number }
export interface ActiveSummary { active_users: number; avg_dau: number; wau: number; mau: number; stickiness: number; new_users: number }
export interface ActiveResult { points: ActivePoint[]; summary: ActiveSummary; previous?: ActiveSummary }

export interface EventInfo { name: string; count: number }

export interface CohortCondition {
  type: "did" | "did_not" | "first_seen" | "property" | "funnel";
  event: string; filters: Filter[]; op: "gte" | "lte" | "eq"; count: number; days: number;
  // funnel conditions (created from a funnel's drop-off list)
  steps?: string[]; window_days?: number; step?: number; mode?: "reached" | "dropped"; exclude?: string[];
}
export interface CohortDef { match: "all" | "any"; conditions: CohortCondition[] }
export interface Cohort { id: string; project_id: string; name: string; definition: CohortDef; created_at: string }
export interface CohortPreview { size: number; sample: string[] }

export const newMetric = (event = ""): Metric => ({ event, measure: "total", property: "", filters: [] });

export const defaultReport = (): Report => ({
  type: "trends",
  range: "30d",
  trends: { series: [newMetric()], formula: "", filters: [], group_by: "", granularity: "day", compare: false },
  funnel: { steps: ["", ""], window_days: 7, filters: [], group_by: "", exclude: [] },
  retention: { start_event: "", return_event: "", period: "day", periods: 7, mode: "first_time", filters: [] },
  active: { events: [], filters: [], compare: true },
  flows: { event: "", direction: "after", depth: 3, collapse: true, within: "session", filters: [] },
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
    range: validRange(raw.range) ? raw.range : d.range,
    trends: { ...d.trends, ...t, series, filters: t.filters ?? [], formula: t.formula ?? "", compare: !!t.compare },
    funnel: { ...d.funnel, ...(raw.funnel ?? {}), filters: raw.funnel?.filters ?? [], group_by: raw.funnel?.group_by ?? "", exclude: raw.funnel?.exclude ?? [] },
    retention: { ...d.retention, ...(raw.retention ?? {}), filters: raw.retention?.filters ?? [] },
    active: { ...d.active, ...(raw.active ?? {}) },
    flows: { ...d.flows, ...(raw.flows ?? {}), filters: raw.flows?.filters ?? [] },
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

// ---- people ----

export interface PersonRow { id: string; first_seen: string; last_seen: string; events: number; platforms: string[]; props: Record<string, string> }
export interface PeopleResult { people: PersonRow[]; total: number }
export interface Person {
  id: string; props: Record<string, string>; props_set_at?: string; first_seen: string; last_seen: string;
  events: number; sessions: number; platforms: string[]; app_versions: string[]; device_ids: string[];
  top_events: { name: string; count: number }[];
}
export interface PersonEvent { ts: string; name: string; type: string; session_id: string; platform: string; app_version: string; props: string }
export interface PersonProperty { key: string; people: number; samples: string[] }

/** What the People page opens with: everyone, or the people behind a chart, funnel step or cohort. */
export interface PeopleQuery {
  range: Preset;
  filters: Filter[];
  funnel?: FunnelSelection;
  /** Describes the selection, e.g. "Dropped off after checkout_started". */
  title?: string;
  /** Offered as "Save as cohort" (admins). */
  cohort?: { name: string; def: CohortDef };
}

/** The People page query for people picked out of a funnel report, with a matching cohort to save. */
export function funnelPeopleQuery(r: Report, sel: FunnelSelection, title: string): PeopleQuery {
  return {
    range: r.range, filters: [], funnel: sel, title,
    cohort: {
      name: title,
      def: {
        match: "all",
        conditions: [{
          type: "funnel", event: "", op: "gte", count: 1, days: Math.min(spanDays(r.range), 365),
          filters: sel.filters.filter((f) => f.field !== "cohort"), steps: sel.steps, window_days: Math.round(sel.window_seconds / 86400),
          step: sel.step, mode: sel.mode, exclude: sel.exclude,
        }],
      },
    },
  };
}

export interface PropertyInfo { key: string; types: string[]; count: number; coverage: number; samples: string[] }
export interface EventSchema {
  name: string; count: number; users: number; first_seen: string; last_seen: string;
  event_types: string[]; platforms: string[]; sampled: number; properties: PropertyInfo[];
}
