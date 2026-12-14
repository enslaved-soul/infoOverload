import {
  PROPERTY_MEASURES, type Alert, type AlertDefinition, type Annotation, type SystemInfo, type Tuning, type ImportReport, type Digest, type DigestInput, type Share, type SharedDashboard, type CorrelationResult, type AlertEvent, type DataDeletion, type DataScope, type DeletionPreview, type Definition, type ApiKey, type AuditEntry, type InstanceRole, type Invite, type Membership, type ProjectRole, type User, type Cohort, type CohortDef, type CohortPreview, type Dashboard, type DashboardItem, type EventInfo,
  type GroupProfile, type GroupsResult, type GroupType,
  type AIConnection, type AIConnectionInput, type AIStatus, type AskEvent, type AskTurn,
  type EventSchema, type Filter, type PeopleQuery, type PeopleResult, type Person, type PersonEvent, type PersonProperty, type Project, type ProjectSettings, type Report,
} from "./types";
import { resolveISO } from "./range";

const PROJECT_KEY = "io:project";

function safe<T>(fn: () => T, fallback: T): T {
  try { return fn(); } catch { return fallback; }
}
export const getSavedProject = () => safe(() => localStorage.getItem(PROJECT_KEY), null);
export const setSavedProject = (id: string) => safe(() => localStorage.setItem(PROJECT_KEY, id), undefined);

export interface DemoStatus { state: "idle" | "running" | "done" | "failed"; events: number; error?: string }

let onUnauthorized: () => void = () => {};
export const setUnauthorizedHandler = (fn: () => void) => { onUnauthorized = fn; };

export class ApiError extends Error {
  constructor(public status: number, message: string) { super(message); }
}

// Signing in sets an HttpOnly session cookie: no token is ever visible to page scripts. Every request sends
// X-Requested-With, which the API requires on changes (CSRF protection).
async function call<T>(method: string, path: string, body?: unknown, project?: string): Promise<T> {
  const headers: Record<string, string> = { "X-Requested-With": "infooverload" };
  if (project) headers["X-Project-Id"] = project;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const res = await fetch(`/api${path}`, { method, headers, credentials: "same-origin", body: body === undefined ? undefined : JSON.stringify(body) });
  if (res.status === 401 && !path.startsWith("/v1/auth/")) onUnauthorized();
  if (!res.ok) throw new ApiError(res.status, (await res.text()).trim() || res.statusText);
  return res.status === 204 ? (undefined as T) : res.json();
}

export interface Me { user: User | null; demo_project?: string }

/** Uploads a file of past events (Settings → Import); a dry run only checks it. */
async function importEvents(project: string, file: Blob, dryRun: boolean, format = ""): Promise<ImportReport> {
  const q = new URLSearchParams();
  if (dryRun) q.set("dry_run", "1");
  if (format) q.set("format", format);
  const res = await fetch(`/api/v1/admin/projects/${project}/import?${q}`, {
    method: "POST", credentials: "same-origin", body: file,
    headers: { "X-Requested-With": "infooverload", "Content-Type": "application/octet-stream" },
  });
  if (res.status === 401) onUnauthorized();
  if (res.status === 413) throw new ApiError(413, "The file is too large: import at most 200 MB at a time (split bigger files).");
  if (!res.ok) throw new ApiError(res.status, (await res.text()).trim() || res.statusText);
  return res.json();
}

/**
 * Asks a question; the answer streams in as server-sent events (progress, charts, the answer), each handed to
 * onEvent as it arrives. Resolves when the stream ends; abort with the signal.
 */
async function ask(project: string, body: { question: string; connection_id?: string; history: AskTurn[] }, onEvent: (e: AskEvent) => void, signal?: AbortSignal): Promise<void> {
  const res = await fetch("/api/v1/ai/ask", {
    method: "POST", credentials: "same-origin", signal, body: JSON.stringify(body),
    headers: { "X-Requested-With": "infooverload", "X-Project-Id": project, "Content-Type": "application/json" },
  });
  if (res.status === 401) onUnauthorized();
  if (!res.ok || !res.body) throw new ApiError(res.status, (await res.text()).trim() || res.statusText);
  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buf = "";
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    buf += decoder.decode(value, { stream: true });
    let cut: number;
    while ((cut = buf.indexOf("\n\n")) >= 0) {
      const chunk = buf.slice(0, cut);
      buf = buf.slice(cut + 2);
      for (const line of chunk.split("\n")) {
        if (line.startsWith("data: ")) {
          try { onEvent(JSON.parse(line.slice(6)) as AskEvent); } catch { /* a malformed event is skipped */ }
        }
      }
    }
  }
}

export interface AlertInput {
  name: string; definition: AlertDefinition; webhook_url: string; enabled: boolean;
  /** Recipients (accounts of this installation); omit to keep the current ones. */
  emails?: string[]; remove_webhook?: boolean;
}

// Whether this server sends email (SMTP set up): asked once per page load.
let emailOn: Promise<boolean> | null = null;
export const emailEnabled = () => (emailOn ??= call<{ email?: boolean }>("GET", "/v1/auth/config").then((c) => !!c.email).catch(() => false));

/** "a@x.com, b@y.com" → ["a@x.com", "b@y.com"]. */
export const splitEmails = (s: string) => s.split(/[\s,;]+/).map((x) => x.trim()).filter(Boolean);

export const api = {
  authConfig: () => call<{ demo: boolean; setup_required: boolean; email?: boolean }>("GET", "/v1/auth/config"),
  forgotPassword: (email: string) => call<void>("POST", "/v1/auth/forgot", { email }),
  testEmail: () => call<{ ok: boolean; to?: string; error?: string }>("POST", "/v1/admin/system/test-email"),
  me: () => call<Me>("GET", "/v1/auth/me"),
  login: (email: string, password: string) => call<{ user: User }>("POST", "/v1/auth/login", { email, password }),
  setup: (setup_code: string, email: string, name: string, password: string) => call<{ user: User }>("POST", "/v1/auth/setup", { setup_code, email, name, password }),
  logout: () => call<void>("POST", "/v1/auth/logout"),
  logoutAll: () => call<void>("POST", "/v1/auth/logout-all"),
  changePassword: (current: string, next: string) => call<void>("POST", "/v1/auth/password", { current, new: next }),
  demoLogin: () => call<{ demo_project: string }>("POST", "/v1/auth/demo"),
  linkInfo: (token: string) => call<{ kind: "invite" | "reset"; email: string; role: string; expires_at: string }>("GET", `/v1/auth/links/${encodeURIComponent(token)}`),
  acceptLink: (token: string, name: string, password: string) => call<{ user: User }>("POST", `/v1/auth/links/${encodeURIComponent(token)}`, { name, password }),

  users: () => call<{ users: User[]; invites: Invite[] }>("GET", "/v1/admin/users"),
  invite: (email: string, role: InstanceRole, projects: Membership[]) => call<{ invite: Invite; token: string; emailed?: boolean }>("POST", "/v1/admin/invites", { email, role, projects }),
  deleteInvite: (id: string) => call<void>("DELETE", `/v1/admin/invites/${id}`),
  updateUser: (id: string, patch: { role?: InstanceRole; disabled?: boolean; name?: string; can_delete_data?: boolean; can_manage_ai?: boolean }) => call<User>("PATCH", `/v1/admin/users/${id}`, patch),
  deleteUser: (id: string) => call<void>("DELETE", `/v1/admin/users/${id}`),
  setMembership: (userId: string, projectId: string, role: ProjectRole | "") => call<void>("PUT", `/v1/admin/users/${userId}/projects/${projectId}`, { role }),
  resetLink: (id: string) => call<{ token: string; expires_at: string; emailed?: boolean }>("POST", `/v1/admin/users/${id}/reset`),
  audit: (limit = 100) => call<{ entries: AuditEntry[] }>("GET", `/v1/admin/audit?limit=${limit}`).then((r) => r.entries),
  renameProject: (id: string, name: string) => call<void>("PATCH", `/v1/admin/projects/${id}`, { name }),
  updateProject: (id: string, patch: ProjectSettings) => call<void>("PATCH", `/v1/admin/projects/${id}`, patch),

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

  groupTypes: (project: string) => call<{ types: GroupType[] }>("GET", "/v1/meta/groups", undefined, project).then((r) => r.types),
  groups: (project: string, b: { type: string; search?: string; filters?: Filter[]; limit?: number; offset?: number; from: string; to: string }) =>
    call<GroupsResult>("POST", "/v1/groups", b, project),
  groupProfile: (project: string, type: string, key: string) =>
    call<GroupProfile>("GET", `/v1/groups/${encodeURIComponent(type)}/${encodeURIComponent(key)}`, undefined, project),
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

  definitions: (project: string) =>
    call<{ definitions: Definition[] }>("GET", "/v1/meta/definitions", undefined, project).then((r) => r.definitions),
  setDefinition: (project: string, d: Definition) => call<void>("PUT", `/v1/admin/projects/${project}/definitions`, d),
  deletePerson: (project: string, id: string) =>
    call<{ devices: number }>("DELETE", `/v1/admin/projects/${project}/people/${encodeURIComponent(id)}`),

  /** The funnel's "what converters do differently" comparison between two steps. */
  funnelCorrelation: (project: string, report: Report, from: number, to: number) =>
    call<{ result: CorrelationResult }>("POST", "/v1/query", { ...toQueryBody(report), type: "funnel_correlation", group_by: "", correlate_from: from, correlate_to: to }, project)
      .then((r) => r.result),
  importEvents,
  aiStatus: () => call<AIStatus>("GET", "/v1/ai"),
  aiConnections: () => call<{ connections: AIConnection[]; allow_private_endpoints: boolean }>("GET", "/v1/admin/ai/connections"),
  createAIConnection: (b: AIConnectionInput) => call<AIConnection>("POST", "/v1/admin/ai/connections", b),
  updateAIConnection: (id: string, b: AIConnectionInput) => call<AIConnection>("PATCH", `/v1/admin/ai/connections/${id}`, b),
  deleteAIConnection: (id: string) => call<void>("DELETE", `/v1/admin/ai/connections/${id}`),
  testAIConnection: (id: string) => call<{ ok: boolean; reply?: string; ms?: number; error?: string }>("POST", `/v1/admin/ai/connections/${id}/test`),
  ask,
  system: () => call<SystemInfo>("GET", "/v1/admin/system"),
  updateTuning: (patch: Record<string, unknown>) => call<Tuning>("PUT", "/v1/admin/system/settings", patch),
  systemAction: (body: Record<string, string>) => call<void>("POST", "/v1/admin/system/actions", body),
  shares: (dashboard: string) => call<{ shares: Share[] }>("GET", `/v1/admin/dashboards/${dashboard}/shares`).then((r) => r.shares),
  createShare: (dashboard: string) => call<{ share: Share; token: string }>("POST", `/v1/admin/dashboards/${dashboard}/shares`),
  deleteShare: (id: string) => call<void>("DELETE", `/v1/admin/shares/${id}`),
  digests: (dashboard: string) => call<{ digests: Digest[] }>("GET", `/v1/admin/dashboards/${dashboard}/digests`).then((r) => r.digests),
  createDigest: (dashboard: string, d: DigestInput) => call<Digest>("POST", `/v1/admin/dashboards/${dashboard}/digests`, d),
  updateDigest: (id: string, d: DigestInput) => call<Digest>("PUT", `/v1/admin/digests/${id}`, d),
  deleteDigest: (id: string) => call<void>("DELETE", `/v1/admin/digests/${id}`),
  sendDigest: (id: string) => call<{ delivered: boolean; error?: string }>("POST", `/v1/admin/digests/${id}/send`),
  sharedDashboard: (token: string) => call<SharedDashboard>("GET", `/v1/shared/${encodeURIComponent(token)}`),
  sharedQuery: <T>(token: string, item: string, range?: string) =>
    call<{ result: T }>("POST", `/v1/shared/${encodeURIComponent(token)}/items/${encodeURIComponent(item)}`, range ? { range } : {}).then((r) => r.result),
  annotations: (project: string) => call<{ annotations: Annotation[] }>("GET", `/v1/admin/projects/${project}/annotations`).then((r) => r.annotations),
  createAnnotation: (project: string, at: string, text: string) => call<Annotation>("POST", `/v1/admin/projects/${project}/annotations`, { at, text }),
  deleteAnnotation: (id: string) => call<void>("DELETE", `/v1/admin/annotations/${id}`),
  deletions: (project: string) => call<{ deletions: DataDeletion[] }>("GET", `/v1/admin/projects/${project}/deletions`).then((r) => r.deletions),
  previewDeletion: (project: string, scope: DataScope) => call<DeletionPreview>("POST", `/v1/admin/projects/${project}/deletions/preview`, scope),
  deleteData: (project: string, scope: DataScope, confirm: string) =>
    call<DataDeletion>("POST", `/v1/admin/projects/${project}/deletions`, { ...scope, confirm }),
  alerts: (project: string) => call<{ alerts: Alert[] }>("GET", `/v1/admin/projects/${project}/alerts`).then((r) => r.alerts),
  createAlert: (project: string, a: AlertInput) =>
    call<Alert>("POST", `/v1/admin/projects/${project}/alerts`, a),
  updateAlert: (id: string, a: AlertInput) =>
    call<Alert>("PUT", `/v1/admin/alerts/${id}`, a),
  deleteAlert: (id: string) => call<void>("DELETE", `/v1/admin/alerts/${id}`),
  testAlert: (id: string) =>
    call<{ value: number; baseline: number | null; breached: boolean; delivered: boolean; error: string }>("POST", `/v1/admin/alerts/${id}/test`),
  alertEvents: (id: string) => call<{ events: AlertEvent[] }>("GET", `/v1/admin/alerts/${id}/events`).then((r) => r.events),
};

/** Resolves a report's range to absolute times (see range.ts). */
export const resolveRange = (r: Report["range"], now = new Date()) => resolveISO(r, now);

export function toQueryBody(r: Report) {
  return { ...queryBody(r), ...(r.unit ? { unit: r.unit } : {}) };
}

function queryBody(r: Report) {
  const { from, to } = resolveRange(r.range);
  switch (r.type) {
    case "trends": {
      const t = r.trends;
      return {
        type: "trends", from, to, granularity: t.granularity, group_by: t.group_by, compare: t.compare,
        leaderboard: t.view === "ranking" && !!t.group_by,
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
    case "lifecycle":
      return { type: "lifecycle", from, to, events: r.lifecycle.events, period: r.lifecycle.period, filters: r.lifecycle.filters.filter(validFilter) };
    case "frequency":
      return { type: "frequency", from, to, event: r.frequency.event, measure: r.frequency.measure, filters: r.frequency.filters.filter(validFilter) };
    case "sessions":
      return { type: "sessions", from, to, granularity: r.sessions.granularity, entry_by: r.sessions.entry_by, filters: r.sessions.filters.filter(validFilter) };
    case "experiment": {
      const x = r.experiment;
      return {
        type: "experiment", from, to, exposure_event: x.exposure_event, variant_by: x.variant_by, conversion_event: x.conversion_event,
        window_days: x.window_days, control: x.control, filters: x.filters.filter(validFilter),
      };
    }
  }
}

export const validFilter = (f: Filter) =>
  f.field !== "" && (f.op === "set" || f.op === "not_set" || f.value !== "");

/** True once the report has the minimum inputs to run. */
export function isRunnable(r: Report): boolean {
  if (r.type === "funnel") return r.funnel.steps.length >= 2 && r.funnel.steps.every((s) => s);
  if (r.type === "trends") return r.trends.series.every((m) => !PROPERTY_MEASURES.includes(m.measure) || !!m.property);
  if (r.type === "flows") return !!r.flows.event;
  if (r.type === "experiment") return !!r.experiment.variant_by && !!r.experiment.conversion_event;
  return true;
}
