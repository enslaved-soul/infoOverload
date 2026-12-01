export interface Project { id: string; name: string; created_at: string }
export interface ApiKey { key: string; project_id: string; kind: "write" | "read"; name: string; created_at: string }

export type Op = "eq" | "neq" | "contains" | "not_contains" | "gt" | "gte" | "lt" | "lte" | "set" | "not_set";
export interface Filter { field: string; op: Op; value: string }

export type Granularity = "hour" | "day" | "week" | "month";
export type Preset = "24h" | "7d" | "14d" | "30d" | "90d";

export interface TrendsSpec {
  event: string;
  measure: "total" | "unique_users";
  filters: Filter[];
  group_by: string;
  granularity: Granularity;
}
export interface FunnelSpec { steps: string[]; window_days: number }
export interface RetentionSpec { start_event: string; return_event: string; period: "day" | "week" | "month"; periods: number }

/** A report is what the builder edits and what a dashboard card stores. Ranges are relative so cards stay fresh. */
export interface Report {
  type: "trends" | "funnel" | "retention";
  range: Preset;
  trends: TrendsSpec;
  funnel: FunnelSpec;
  retention: RetentionSpec;
}

export interface DashboardItem { id: string; title: string; report: Report }
export interface Dashboard { id: string; project_id: string; name: string; items: DashboardItem[] }

export interface Point { bucket: string; count: number }
export interface Series { name: string; total: number; points: Point[] }
export interface TrendsResult { series: Series[]; truncated: boolean }
export interface FunnelStep { event_name: string; users: number; rate: number }
export interface RetentionCohort { cohort: string; size: number; retained: (number | null)[] }

export interface EventInfo { name: string; count: number }

export const defaultReport = (): Report => ({
  type: "trends",
  range: "7d",
  trends: { event: "", measure: "total", filters: [], group_by: "", granularity: "day" },
  funnel: { steps: ["", ""], window_days: 7 },
  retention: { start_event: "", return_event: "", period: "day", periods: 7 },
});

export interface PropertyInfo { key: string; types: string[]; count: number; coverage: number; samples: string[] }
export interface EventSchema {
  name: string; count: number; users: number; first_seen: string; last_seen: string;
  event_types: string[]; platforms: string[]; sampled: number; properties: PropertyInfo[];
}
