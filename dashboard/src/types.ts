/** role: what the signed-in person may do in this project. */
export interface Project {
  id: string; name: string; created_at: string; role?: ProjectRole;
  /** IANA zone the project's days, weeks and hours are counted in. */
  timezone: string;
  /** Events older than this many days are deleted every day; null keeps everything. */
  retention_days: number | null;
  /** Ingestion rules: drop everything sent, or these event names. */
  ingest_paused: boolean; blocked_events: string[];
}
export interface ProjectSettings { name?: string; timezone?: string; retention_days?: number; ingest_paused?: boolean; blocked_events?: string[] }

// ---- accounts ----

/** Instance-wide: owners and admins can do everything in every project; members only what their projects allow. */
export type InstanceRole = "owner" | "admin" | "member";
/** Per project: viewers read, editors also save dashboards and cohorts, admins also manage keys and settings. */
export type ProjectRole = "viewer" | "editor" | "admin";
export interface Membership { project_id: string; role: ProjectRole }
export interface User {
  id: string; email: string; name: string; role: InstanceRole; created_at: string;
  last_login_at: string | null; disabled: boolean; projects: Membership[];
  /** May delete data in bulk (in projects they administer). Always true for owners, who grant it. */
  can_delete_data: boolean;
  /** May manage AI connections (always true for owners and admins). */
  can_manage_ai: boolean;
}
export interface Invite { id: string; kind: "invite" | "reset"; email: string; role: InstanceRole; projects: Membership[]; created_at: string; expires_at: string }
export interface AuditEntry { id: number; at: string; user_id: string; user_email: string; action: string; target: string; detail: Record<string, unknown> }
/** What a bulk deletion covers: [from, to) and some events; nothing set = everything. */
export interface DataScope { from: string | null; to: string | null; events: string[] }
export interface DeletionPreview { events: number; people: number; first: string | null; last: string | null; names: string[] }
export interface DataDeletion {
  id: string; project_id: string; from: string | null; to: string | null; events: string[]; estimated: number;
  status: "running" | "done" | "failed"; error: string; requester: string; created_at: string; finished_at: string | null;
}
export interface CorrelationRow {
  event?: string; property?: string; value?: string; people: number; converted: number;
  rate_with: number; rate_without: number; ratio: number; p_value: number; significant: boolean;
}
export interface CorrelationResult { from: number; to: number; reached: number; converted: number; events: CorrelationRow[]; properties: CorrelationRow[] }
export interface Share { id: string; dashboard_id: string; project_id: string; created_at: string; last_viewed_at: string | null }
export interface Digest {
  id: string; dashboard_id: string; project_id: string; webhook: string; emails: string[]; frequency: "daily" | "weekly"; hour: number; weekday: number;
  enabled: boolean; next_run_at: string; last_run_at: string | null; last_error: string; created_at: string;
}
export interface DigestInput {
  webhook_url: string; frequency: "daily" | "weekly"; hour: number; weekday: number; enabled: boolean;
  /** Recipients (accounts of this installation); omit to keep the current ones. */
  emails?: string[]; remove_webhook?: boolean;
}
export interface SharedDashboard { name: string; items: DashboardItem[]; annotations: Annotation[]; project: { name: string; timezone: string } }
export interface ImportReport {
  format: "json" | "csv"; dry_run: boolean; read: number; imported: number; duplicates: number; blocked: number; invalid: number;
  errors: { line: number; error: string }[]; first: string | null; last: string | null; stopped?: string;
}
export interface Tuning {
  query_memory_mb: number; query_timeout_seconds: number; ingest_max_event_age_days: number;
  demo_enabled: boolean; alerts_enabled: boolean; digests_enabled: boolean;
}
interface Section<T> { data: T; error?: string }
export interface SystemInfo {
  at: string;
  clickhouse: Section<{ version: string; uptime_seconds: number }>;
  postgres: Section<{ version: string; bytes: number }>;
  tables: Section<{ table: string; rows: number; bytes: number; parts: number }[]>;
  disks: Section<{ replica?: string; name: string; free: number; total: number }[]>;
  projects: Section<{ id: string; name: string; events: number; last_24h: number; last_event: string | null; bytes: number; timezone: string; retention_days: number | null; ingest_paused: boolean; blocked_events: number }[]>;
  hourly: Section<{ hour: string; events: number }[]>;
  mutations: Section<{ table: string; id: string; command: string; created: string; parts_to_do: number; fail_reason: string }[]>;
  queries: Section<{ count: number; failed: number; p50_ms: number; p95_ms: number; slowest: { at: string; duration_ms: number; read_rows: number; memory: number; query: string; error: string }[] }>;
  jobs: Section<{ users: number; active_sessions: number; alerts: number; alerts_firing: number; alerts_failing: number; digests: number; digests_failing: number; shares: number; deletions_running: number; deletions_failed_7d: number }>;
  tuning: Tuning; defaults: Tuning; limits: Record<string, [number, number]>; demo_configured: boolean;
  email: Section<{ enabled: boolean; host: string; from: string; sent_24h?: number; pending?: number; failed_7d?: number; last_error?: string }>;
  /** The backup service's last run (deploy/backup); null when it never ran. */
  backup: { ok: boolean; at: string; name: string; kind: string; error: string; destination: "s3" | "local"; keep_days: number; last_ok_at?: string | null } | null;
  /** ClickHouse cluster name; "" on a single server. */
  cluster: string;
  replicas: Section<{ replica: string; active: boolean; tables: number; read_only: number; delay_seconds: number; queue: number }[]>;
}
export interface Annotation { id: string; project_id: string; at: string; text: string; author: string; created_at: string }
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

/** How a trends report is drawn; "ranking" lists every breakdown value (it is the only view that changes the query). */
export type TrendsView = "line" | "bar" | "table" | "ranking";
export interface TrendsSpec { series: Metric[]; formula: string; filters: Filter[]; group_by: string; granularity: Granularity; compare: boolean; view: TrendsView }
export interface FunnelSpec { steps: string[]; window_days: number; filters: Filter[]; group_by: string; exclude: string[] }
export interface RetentionSpec {
  start_event: string; return_event: string; period: "day" | "week" | "month"; periods: number;
  mode: "first_time" | "recurring"; filters: Filter[];
}
export interface ActiveSpec { events: string[]; filters: Filter[]; compare: boolean }
/** What people did right after (or before) `event`, in the same session. */
export interface FlowsSpec { event: string; direction: "after" | "before"; depth: number; collapse: boolean; within: "session" | "day"; filters: Filter[] }

/** Each period's active people: new, returning, back after a gap (resurrected), and who went quiet (dormant). */
export interface LifecycleSpec { events: string[]; filters: Filter[]; period: "day" | "week" | "month" }
/** How often each person did something in the range: on how many days, or how many times. */
export interface FrequencySpec { event: string; filters: Filter[]; measure: "days" | "events" }
/** Sessions: length, bounces, and what they start and end with (an event, a page, or where they came from). */
export interface SessionsSpec { filters: Filter[]; granularity: Granularity; entry_by: string }
/** A/B test: conversion per variant, each person counted in the variant they saw first. */
export interface ExperimentSpec {
  exposure_event: string; variant_by: string; conversion_event: string; window_days: number; control: string; filters: Filter[];
}

export type ReportType = "trends" | "funnel" | "retention" | "active" | "flows" | "lifecycle" | "frequency" | "sessions" | "experiment";

/** A report is what the builder edits and what a dashboard card stores. Ranges are relative so cards stay fresh. */
export interface Report {
  type: ReportType;
  range: Preset;
  /** Count groups of this type (e.g. "company") instead of people; "" counts people. */
  unit: string;
  trends: TrendsSpec;
  funnel: FunnelSpec;
  retention: RetentionSpec;
  active: ActiveSpec;
  flows: FlowsSpec;
  lifecycle: LifecycleSpec;
  frequency: FrequencySpec;
  sessions: SessionsSpec;
  experiment: ExperimentSpec;
  /** Colours picked for this report's series, keyed by metric letter, breakdown value, funnel step… (display only). */
  colors: Record<string, string>;
}

/** A dashboard card: a saved report, or (with text) a written note such as an answer saved from Ask AI. */
export interface DashboardItem { id: string; title: string; report: Report; text?: string }
export interface Dashboard { id: string; project_id: string; name: string; items: DashboardItem[] }

export interface Point { bucket: string; value: number }
export interface Series {
  key: string; label: string; group: string; name: string;
  total: number; points: Point[];
  prev_total?: number; prev_points?: number[];
}
export interface LeaderRow { group: string; value: number; events: number; people: number; prev?: number }
export interface TrendsResult { series: Series[]; truncated: boolean; leaderboard?: LeaderRow[]; leaderboard_more?: boolean }
export interface LifecyclePoint { bucket: string; new: number; returning: number; resurrected: number; dormant: number }
export interface LifecycleResult { period: "day" | "week" | "month"; points: LifecyclePoint[]; quick_ratio?: number }
export interface FrequencyBucket { label: string; min: number; max: number; people: number }
export interface FrequencyResult { measure: "days" | "events"; days: number; people: number; average: number; median: number; buckets: FrequencyBucket[] }
export interface SessionsSummary { sessions: number; people: number; avg_seconds: number; median_seconds: number; events_per_session: number; bounce_rate: number }
export interface SessionsResult {
  summary: SessionsSummary; previous?: SessionsSummary;
  points: { bucket: string; sessions: number; median_seconds: number; bounce_rate: number }[];
  entries: { name: string; sessions: number; bounce_rate: number }[];
  exits: { name: string; sessions: number; bounce_rate: number }[];
}
export interface ExperimentVariant {
  variant: string; exposed: number; converted: number; rate: number; rate_low: number; rate_high: number;
  lift?: number; p_value?: number; significant: boolean;
}
export interface ExperimentResult { control: string; variants: ExperimentVariant[]; winner: string }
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

export interface EventInfo { name: string; count: number; description?: string; hidden?: boolean; merged?: string[] }
/** A description, hidden flag or merge for an event or property name (Events page). */
export interface Definition { kind: "event" | "property"; name: string; description: string; hidden: boolean; merged_into?: string; updated_at?: string }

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
  unit: "",
  trends: { series: [newMetric()], formula: "", filters: [], group_by: "", granularity: "day", compare: false, view: "line" },
  funnel: { steps: ["", ""], window_days: 7, filters: [], group_by: "", exclude: [] },
  retention: { start_event: "", return_event: "", period: "day", periods: 7, mode: "first_time", filters: [] },
  active: { events: [], filters: [], compare: true },
  flows: { event: "", direction: "after", depth: 3, collapse: true, within: "session", filters: [] },
  lifecycle: { events: [], filters: [], period: "week" },
  frequency: { event: "", filters: [], measure: "days" },
  sessions: { filters: [], granularity: "day", entry_by: "" },
  experiment: { exposure_event: "", variant_by: "", conversion_event: "", window_days: 0, control: "", filters: [] },
  colors: {},
});

const VIEWS: TrendsView[] = ["line", "bar", "table", "ranking"];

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
    unit: typeof raw.unit === "string" && /^[a-z][a-z0-9_]{0,31}$/.test(raw.unit) ? raw.unit : "",
    trends: { ...d.trends, ...t, series, filters: t.filters ?? [], formula: t.formula ?? "", compare: !!t.compare, view: VIEWS.includes(t.view) ? t.view : "line" },
    funnel: { ...d.funnel, ...(raw.funnel ?? {}), filters: raw.funnel?.filters ?? [], group_by: raw.funnel?.group_by ?? "", exclude: raw.funnel?.exclude ?? [] },
    retention: { ...d.retention, ...(raw.retention ?? {}), filters: raw.retention?.filters ?? [] },
    active: { ...d.active, ...(raw.active ?? {}) },
    flows: { ...d.flows, ...(raw.flows ?? {}), filters: raw.flows?.filters ?? [] },
    lifecycle: { ...d.lifecycle, ...(raw.lifecycle ?? {}), events: raw.lifecycle?.events ?? [], filters: raw.lifecycle?.filters ?? [] },
    frequency: { ...d.frequency, ...(raw.frequency ?? {}), filters: raw.frequency?.filters ?? [] },
    sessions: { ...d.sessions, ...(raw.sessions ?? {}), filters: raw.sessions?.filters ?? [] },
    experiment: { ...d.experiment, ...(raw.experiment ?? {}), filters: raw.experiment?.filters ?? [] },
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

// ---- alerts ----

export interface AlertDefinition {
  event: string; measure: "total" | "unique_users"; filters: Filter[]; window: "hour" | "day";
  condition: "above" | "below" | "drops" | "rises"; threshold: number;
}
export interface Alert {
  id: string; project_id: string; name: string; definition: AlertDefinition; webhook: string; emails: string[]; enabled: boolean;
  state: "ok" | "firing"; last_value: number | null; last_baseline: number | null; last_error: string;
  checked_at: string | null; next_check_at: string; created_at: string;
}
export interface AlertEvent { at: string; state: "firing" | "resolved" | "test"; value: number | null; baseline: number | null; delivered: boolean; error: string }

// ---- asking questions (Ask AI) ----

export type AIProvider = "anthropic" | "openai";
/** An AI connection as managers see it. The API key itself never leaves the server: only a hint. */
export interface AIConnection {
  id: string; name: string; provider: AIProvider; model: string; base_url: string;
  has_key: boolean; key_hint: string; share_results: boolean; is_default: boolean;
  created_at: string; updated_at: string;
  questions_30d: number; input_tokens_30d: number; output_tokens_30d: number;
}
export interface AIConnectionInput {
  name?: string; provider?: AIProvider; model?: string; base_url?: string;
  /** Omit to keep the stored key; "" removes it. */
  api_key?: string; share_results?: boolean; is_default?: boolean;
}
export interface AIStatus { connections: { id: string; name: string; provider: AIProvider; model: string; is_default: boolean }[]; can_manage: boolean }
/** One event of an answer as it streams in. */
export type AskEvent =
  | { type: "status"; text: string }
  | { type: "note"; text: string }
  | { type: "report"; title: string; report: unknown; from: string; to: string; result: unknown }
  | { type: "answer"; text: string }
  | { type: "proposal"; kind: "dashboard"; dashboard: string; existing: boolean; charts: string[]; include_answer: boolean }
  | { type: "proposal"; kind: "cohort"; name: string; definition: CohortDef; size: number }
  | { type: "proposal"; kind: "note"; at: string; date: string; text: string }
  | { type: "error"; message: string }
  | { type: "done"; input_tokens: number; output_tokens: number; connection: string; model: string };
/** An earlier question, sent with follow-ups so they can build on it. */
export interface AskTurn { question: string; answer: string; reports: { title: string; report: unknown }[] }

// ---- groups (accounts, teams, workspaces…) ----

/** A group type the project's events use (from the SDKs' group() call), with its properties. */
export interface GroupType { type: string; groups: number; properties: PersonProperty[] }
export interface GroupRow { key: string; first_seen: string; last_seen: string; events: number; people: number; props: Record<string, string> }
export interface GroupsResult { groups: GroupRow[]; total: number }
export interface GroupProfile {
  type: string; key: string; props: Record<string, string>; first_seen: string | null; last_seen: string | null; events: number;
  top_events: { name: string; count: number }[]; people: { id: string; events: number; last_seen: string }[];
}

/** "company" → "Company", "work_space" → "Work space". */
export const groupLabel = (t: string) => (t.charAt(0).toUpperCase() + t.slice(1)).replace(/_/g, " ");
/** "company" → "companies": for "unique companies", "Count by companies". */
export function groupPlural(t: string): string {
  const s = t.replace(/_/g, " ");
  if (/[^aeiou]y$/.test(s)) return s.slice(0, -1) + "ies";
  if (/(s|x|ch|sh)$/.test(s)) return s + "es";
  return s + "s";
}

