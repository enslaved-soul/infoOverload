import {
  PROPERTY_MEASURES, type ApiKey, type Cohort, type CohortDef, type CohortPreview, type Dashboard, type DashboardItem, type EventInfo,
  type EventSchema, type Filter, type PeopleQuery, type PeopleResult, type Person, type PersonEvent, type PersonProperty, type Project, type Report,
} from "./types";

const TOKEN_KEY = "io:token";
const PROJECT_KEY = "io:project";
const ROLE_KEY = "io:role";

function safe<T>(fn: () => T, fallback: T): T {
  try { return fn(); } catch { return fallback; }
}
export type Role = "admin" | "viewer";
export const getToken = () => safe(() => localStorage.getItem(TOKEN_KEY), null);
/** The role is only used to decide what to show; the server enforces it on every request. */
export const getRole = (): Role => safe(() => (localStorage.getItem(ROLE_KEY) === "viewer" ? "viewer" : "admin"), "admin");
export const setToken = (t: string | null, role: Role = "admin") =>
  safe(() => {
    if (t) { localStorage.setItem(TOKEN_KEY, t); localStorage.setItem(ROLE_KEY, role); }
    else { localStorage.removeItem(TOKEN_KEY); localStorage.removeItem(ROLE_KEY); }
  }, undefined);
export const getSavedProject = () => safe(() => localStorage.getItem(PROJECT_KEY), null);
export const setSavedProject = (id: string) => safe(() => localStorage.setItem(PROJECT_KEY, id), undefined);

export interface DemoStatus { state: "idle" | "running" | "done" | "failed"; events: number; error?: string }

let onUnauthorized: () => void = () => {};
export const setUnauthorizedHandler = (fn: () => void) => { onUnauthorized = fn; };

export class ApiError extends Error {
  constructor(public status: number, message: string) { super(message); }
}

async function call<T>(method: string, path: string, body?: unknown, project?: string): Promise<T> {
  const headers: Record<string, string> = {};
  const token = getToken();
  if (token) headers.Authorization = `Bearer ${token}`;
  if (project) headers["X-Project-Id"] = project;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const res = await fetch(`/api${path}`, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
  if (res.status === 401 && path !== "/v1/admin/login" && path !== "/v1/auth/demo") onUnauthorized();
  if (!res.ok) throw new ApiError(res.status, (await res.text()).trim() || res.statusText);
  return res.status === 204 ? (undefined as T) : res.json();
}

export const api = {
  login: (password: string) => call<{ token: string; role: Role }>("POST", "/v1/admin/login", { password }),
  authConfig: () => call<{ demo: boolean }>("GET", "/v1/auth/config"),
  demoLogin: () => call<{ token: string; role: Role }>("POST", "/v1/auth/demo"),

  projects: () => call<{ projects: Project[] }>("GET", "/v1/admin/projects").then((r) => r.projects),
  createProject: (name: string) => call<Project>("POST", "/v1/admin/projects", { name }),
  deleteProject: (id: string) => call<void>("DELETE", `/v1/admin/projects/${id}`),
  demoStatus: () => call<{ project_id: string; status: DemoStatus }>("GET", "/v1/admin/demo"),
  createDemo: (days?: number) => call<{ project_id: string; status: DemoStatus }>("POST", "/v1/admin/demo", days ? { days } : {}),
  keys: (project: string) => call<{ keys: ApiKey[] }>("GET", `/v1/admin/projects/${project}/keys`).then((r) => r.keys),
  createKey: (project: string, kind: "write" | "read", name: string) => call<ApiKey>("POST", `/v1/admin/projects/${project}/keys`, { kind, name }),
  revokeKey: (key: string) => call<void>("DELETE", `/v1/admin/keys/${encodeURIComponent(key)}`),

  dashboards: (project: string) =>
    call<{ dashboards: Dashboard[] }>("GET", `/v1/admin/projects/${project}/dashboards`).then((r) => r.dashboards),
  createDashboard: (project: string, name: string) => call<Dashboard>("POST", `/v1/admin/projects/${project}/dashboards`, { name }),
  saveDashboard: (id: string, patch: { name?: string; items?: DashboardItem[] }) => call<Dashboard>("PUT", `/v1/admin/dashboards/${id}`, patch),
  deleteDashboard: (id: string) => call<void>("DELETE", `/v1/admin/dashboards/${id}`),

  events: (project: string) => call<{ events: EventInfo[] }>("GET", "/v1/meta/events", undefined, project).then((r) => r.events),
  properties: (project: string, event: string) =>
    call<{ properties: string[] }>("GET", `/v1/meta/properties?event=${encodeURIComponent(event)}`, undefined, project).then((r) => r.properties),
  values: (project: string, event: string, field: string) =>
    call<{ values: string[] }>("GET", `/v1/meta/values?event=${encodeURIComponent(event)}&field=${encodeURIComponent(field)}`, undefined, project).then((r) => r.values),

  schema: (project: string, days: number) =>
    call<{ events: EventSchema[] }>("GET", `/v1/meta/schema?days=${days}`, undefined, project).then((r) => r.events),

  query: <T>(project: string, report: Report) => call<{ result: T }>("POST", "/v1/query", toQueryBody(report), project).then((r) => r.result),

  cohorts: (project: string) => call<{ cohorts: Cohort[] }>("GET", `/v1/admin/projects/${project}/cohorts`).then((r) => r.cohorts),
  createCohort: (project: string, name: string, definition: CohortDef) => call<Cohort>("POST", `/v1/admin/projects/${project}/cohorts`, { name, definition }),
  updateCohort: (id: string, name: string, definition: CohortDef) => call<Cohort>("PUT", `/v1/admin/cohorts/${id}`, { name, definition }),
  deleteCohort: (id: string) => call<void>("DELETE", `/v1/admin/cohorts/${id}`),
  previewCohort: (project: string, def: { definition?: CohortDef; cohort_id?: string }) =>
    call<CohortPreview>("POST", "/v1/cohorts/preview", def, project),

  personProperties: (project: string) =>
    call<{ properties: PersonProperty[] }>("GET", "/v1/meta/person-properties", undefined, project).then((r) => r.properties),
  people: (project: string, q: PeopleQuery, search: string, offset = 0, limit = 50) => {
    const { from, to } = resolveRange(q.range);
    return call<PeopleResult>("POST", "/v1/people", {
      from, to, search, offset, limit, filters: q.filters.filter(validFilter), funnel: q.funnel,
    }, project);
  },
  person: (project: string, id: string) => call<Person>("GET", `/v1/people/${encodeURIComponent(id)}`, undefined, project),
  personEvents: (project: string, id: string, before?: string) =>
    call<{ events: PersonEvent[] }>("GET", `/v1/people/${encodeURIComponent(id)}/events${before ? `?before=${encodeURIComponent(before)}` : ""}`, undefined, project)
      .then((r) => r.events),
};

const PRESET_MS: Record<string, number> = { "24h": 864e5, "7d": 7 * 864e5, "14d": 14 * 864e5, "30d": 30 * 864e5, "90d": 90 * 864e5 };

/** Resolves the relative range to absolute times. Day+ ranges start at UTC midnight so the first bucket is complete. */
export function resolveRange(preset: Report["range"], now = new Date()): { from: string; to: string } {
  let from = new Date(now.getTime() - PRESET_MS[preset]);
  if (preset !== "24h") from = new Date(Date.UTC(from.getUTCFullYear(), from.getUTCMonth(), from.getUTCDate()));
  return { from: from.toISOString(), to: now.toISOString() };
}

export function toQueryBody(r: Report) {
  const { from, to } = resolveRange(r.range);
  switch (r.type) {
    case "trends": {
      const t = r.trends;
      return {
        type: "trends", from, to, granularity: t.granularity, group_by: t.group_by, compare: t.compare,
        formula: t.formula.trim(), filters: t.filters.filter(validFilter),
        series: t.series.map((m) => ({
          event: m.event, measure: m.measure, filters: m.filters.filter(validFilter), label: m.label || undefined,
          property: PROPERTY_MEASURES.includes(m.measure) ? m.property : "",
        })),
      };
    }
    case "funnel":
      return {
        type: "funnel", from, to, steps: r.funnel.steps, window_seconds: r.funnel.window_days * 86400,
        filters: r.funnel.filters.filter(validFilter), group_by: r.funnel.group_by, exclude: r.funnel.exclude.filter(Boolean),
      };
    case "retention":
      return { type: "retention", from, to, ...r.retention, filters: r.retention.filters.filter(validFilter) };
    case "flows":
      return {
        type: "flows", from, to, event: r.flows.event, direction: r.flows.direction, depth: r.flows.depth,
        collapse: r.flows.collapse, within: r.flows.within, filters: r.flows.filters.filter(validFilter),
      };
    case "active":
      return { type: "active", from, to, events: r.active.events, filters: r.active.filters.filter(validFilter), compare: r.active.compare };
  }
}

export const validFilter = (f: Filter) =>
  f.field !== "" && (f.op === "set" || f.op === "not_set" || f.value !== "");

/** True once the report has the minimum inputs to run. */
export function isRunnable(r: Report): boolean {
  if (r.type === "funnel") return r.funnel.steps.length >= 2 && r.funnel.steps.every((s) => s);
  if (r.type === "trends") return r.trends.series.every((m) => !PROPERTY_MEASURES.includes(m.measure) || !!m.property);
  if (r.type === "flows") return !!r.flows.event;
  return true;
}
