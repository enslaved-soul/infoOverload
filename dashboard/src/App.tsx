import { Component, useCallback, useEffect, useState, type ReactNode } from "react";
import { api, getRole, getSavedProject, getToken, setSavedProject, setToken, setUnauthorizedHandler } from "./api";
import { Cohorts } from "./pages/Cohorts";
import { Dashboards } from "./pages/Dashboards";
import { Events } from "./pages/Events";
import { Insights } from "./pages/Insights";
import { Overview } from "./pages/Overview";
import { People } from "./pages/People";
import { Settings } from "./pages/Settings";
import { defaultReport, normalizeReport, type PeopleQuery, type Project, type Report } from "./types";

type Page = "overview" | "insights" | "people" | "events" | "cohorts" | "dashboards" | "settings";

function Login({ onLogin }: { onLogin: () => void }) {
  const [pw, setPw] = useState("");
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [demo, setDemo] = useState(false);
  const [showAdmin, setShowAdmin] = useState(false);
  useEffect(() => { api.authConfig().then((c) => { setDemo(c.demo); setShowAdmin(!c.demo); }).catch(() => setShowAdmin(true)); }, []);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault(); setBusy(true); setErr(null);
    try { const r = await api.login(pw); setToken(r.token, r.role); onLogin(); }
    catch (x) { setErr((x as Error).message); setBusy(false); }
  };
  const openDemo = async () => {
    setBusy(true); setErr(null);
    try { const r = await api.demoLogin(); setToken(r.token, r.role); onLogin(); }
    catch (x) { setErr((x as Error).message); setBusy(false); }
  };
  return (
    <div className="login">
      <div className="card">
        <div className="brand" style={{ marginBottom: 8, padding: 0 }}><Mark />infoOverload</div>
        <p className="small muted" style={{ margin: "0 0 16px" }}>Self-hosted product analytics: event trends, funnels and retention.</p>
        {demo && (
          <>
            <button className="btn primary" style={{ width: "100%" }} onClick={openDemo} disabled={busy}>Explore the live demo</button>
            <p className="small muted" style={{ margin: "8px 0 0" }}>No sign-up. Read-only, with sample data.</p>
          </>
        )}
        {demo && !showAdmin && <button className="btn ghost small" style={{ marginTop: 16 }} onClick={() => setShowAdmin(true)}>Admin sign in</button>}
        {showAdmin && (
          <form onSubmit={submit} style={{ marginTop: demo ? 16 : 0, paddingTop: demo ? 16 : 0, borderTop: demo ? "1px solid var(--border)" : undefined }}>
            <div className="field">
              <label htmlFor="pw">Admin password</label>
              <input id="pw" type="password" value={pw} onChange={(e) => setPw(e.target.value)} autoFocus={!demo} autoComplete="current-password" />
            </div>
            <button className="btn" style={{ width: "100%" }} disabled={busy || !pw}>Sign in</button>
          </form>
        )}
        {err && <p className="error small" style={{ marginTop: 12 }}>{err}</p>}
        <p className="desktop-note">Best viewed on a desktop or laptop. It works on a phone, but charts and tables have more room on a bigger screen.</p>
        {demo && <p className="login-foot"><a href="https://infooverload.in/">What is infoOverload?</a> · <a href="https://github.com/enslaved-soul/infoOverload">Source on GitHub</a></p>}
      </div>
    </div>
  );
}

const Mark = () => (
  <svg viewBox="0 0 32 32" aria-hidden="true" className="mark">
    <rect x="4" y="15" width="6.5" height="13" rx="3.25" fill="#00b894"/><rect x="12.75" y="9" width="6.5" height="19" rx="3.25" fill="#f47230"/><rect x="21.5" y="3" width="6.5" height="25" rx="3.25" fill="#257de0"/>
  </svg>
);

/** Phones only (CSS shows it under 760px); dismissing it is remembered in this browser. */
function DesktopHint() {
  const KEY = "io.desktopHintDismissed";
  const [hidden, setHidden] = useState(() => { try { return localStorage.getItem(KEY) === "1"; } catch { return false; } });
  if (hidden) return null;
  const dismiss = () => { setHidden(true); try { localStorage.setItem(KEY, "1"); } catch { /* private mode */ } };
  return (
    <div className="desktop-hint" role="note">
      <span>Best viewed on a desktop. Charts are scaled down here and wide tables scroll sideways.</span>
      <button className="btn ghost small" aria-label="Dismiss" onClick={dismiss}>✕</button>
    </div>
  );
}

const PAGE_TITLES: Record<string, string> = {
  overview: "Overview", insights: "Insights", people: "People", events: "Events", cohorts: "Cohorts", dashboards: "Dashboards", settings: "Settings",
};

/** Shown when an admin has no projects at all (fresh install after deleting the default, or everything deleted). */
function NoProjects({ onCreated }: { onCreated: (select?: string) => void }) {
  const [msg, setMsg] = useState<string | null>(null);
  const create = async () => {
    const name = prompt("Project name")?.trim();
    if (!name) return;
    try { const p = await api.createProject(name); onCreated(p.id); } catch (e) { setMsg((e as Error).message); }
  };
  const demo = async () => {
    try {
      const r = await api.createDemo();
      setMsg("Building the demo project…");
      const poll = setInterval(async () => {
        const st = await api.demoStatus().catch(() => null);
        if (!st) return;
        if (st.status.state === "running") { setMsg(`Building the demo project… ${st.status.events.toLocaleString()} events`); return; }
        clearInterval(poll);
        if (st.status.state === "done") onCreated(r.project_id); else setMsg(st.status.error ?? "Building the demo failed");
      }, 1500);
    } catch (e) { setMsg((e as Error).message); }
  };
  return (
    <div className="card empty">
      <h2 style={{ marginBottom: 8 }}>No projects yet</h2>
      <p className="muted" style={{ marginTop: 0 }}>Create a project to get a write key for your app, or build the demo project to explore with sample data.</p>
      <div className="row" style={{ justifyContent: "center" }}>
        <button className="btn primary" onClick={create}>Create a project</button>
        <button className="btn" onClick={demo}>Create the demo project</button>
      </div>
      {msg && <p className="muted small" style={{ marginTop: 12 }}>{msg}</p>}
    </div>
  );
}

/** Keeps one broken page from blanking the whole app; resets when the page or project changes. */
class PageBoundary extends Component<{ children: ReactNode; resetKey: string }, { error: Error | null; key: string }> {
  state = { error: null as Error | null, key: this.props.resetKey };
  static getDerivedStateFromError(error: Error) { return { error }; }
  static getDerivedStateFromProps(p: { resetKey: string }, s: { key: string }) { return p.resetKey !== s.key ? { error: null, key: p.resetKey } : null; }
  render() {
    if (this.state.error) return <div className="card empty error">Something went wrong on this page: {this.state.error.message}</div>;
    return this.props.children;
  }
}

export default function App() {
  const [authed, setAuthed] = useState(!!getToken());
  const [role, setRole] = useState(getRole());
  const readOnly = role === "viewer";
  const [projects, setProjects] = useState<Project[]>([]);
  const [projectId, setProjectId] = useState<string>(getSavedProject() ?? "");
  const [page, setPage] = useState<Page>("overview");
  const [report, setReport] = useState<Report>(defaultReport);
  const [peopleQuery, setPeopleQuery] = useState<PeopleQuery>({ range: "30d", filters: [] });
  const [msg, setMsg] = useState<string | null>(null);

  const toast = useCallback((m: string) => { setMsg(m); setTimeout(() => setMsg(null), 2200); }, []);
  useEffect(() => { document.title = authed ? `${PAGE_TITLES[page]} · infoOverload` : "infoOverload"; }, [authed, page]);
  const logout = useCallback(() => { setToken(null); setAuthed(false); setProjects([]); }, []);
  useEffect(() => setUnauthorizedHandler(logout), [logout]);

  const [loaded, setLoaded] = useState(false);
  const loadProjects = useCallback((select?: string) => {
    api.projects().then((ps) => {
      setProjects(ps);
      setLoaded(true);
      setProjectId((cur) => {
        const want = select ?? cur;
        const id = ps.some((p) => p.id === want) ? want : ps[0]?.id ?? "";
        setSavedProject(id);
        return id;
      });
    }).catch(() => {});
  }, []);
  useEffect(() => { if (authed) loadProjects(); }, [authed, loadProjects]);

  if (!authed) return <Login onLogin={() => { setRole(getRole()); setAuthed(true); }} />;
  const project = projects.find((p) => p.id === projectId);

  const pick = (id: string) => { setProjectId(id); setSavedProject(id); };
  const navItems: [Page, string][] = [
    ["overview", "Overview"], ["insights", "Insights"], ["people", "People"], ["events", "Events"], ["cohorts", "Cohorts"], ["dashboards", "Dashboards"],
    ...(readOnly ? [] : [["settings", "Settings"] as [Page, string]]),
  ];
  const explore = (r: Report) => { setReport(normalizeReport(r)); setPage("insights"); };
  const openPeople = (q: PeopleQuery) => { setPeopleQuery(q); setPage("people"); };

  return (
    <div className="shell">
      <aside className="side">
        <div className="brand"><Mark />infoOverload</div>
        <div className="field" style={{ margin: 0 }}>
          <label htmlFor="proj">Project</label>
          <select id="proj" value={projectId} onChange={(e) => pick(e.target.value)}>
            {projects.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
        </div>
        <nav className="nav">
          {navItems.map(([k, l]) => <button key={k} aria-current={page === k ? "page" : undefined} onClick={() => setPage(k)}>{l}</button>)}
        </nav>
        <div className="spacer" />
        <button className="btn ghost side-foot" onClick={logout}>{readOnly ? "Exit demo" : "Sign out"}</button>
      </aside>
      <main className="main">
        <DesktopHint />
        {readOnly && <div className="demo-banner" role="note"><b>Live demo</b>: read-only, with generated sample data. Build any chart you like; nothing you do here is saved.</div>}
        {loaded && projects.length === 0 && !readOnly ? <NoProjects onCreated={loadProjects} /> : !project ? <div className="empty">Loading projects…</div> : (
          <PageBoundary resetKey={`${page}:${project.id}`}>
            {page === "overview" && <Overview key={project.id} project={project.id} explore={explore} />}
            {page === "cohorts" && <Cohorts key={project.id} project={project.id} readOnly={readOnly} explore={explore} openPeople={openPeople} toast={toast} />}
            {page === "insights" && <Insights key={project.id} project={project.id} report={report} setReport={setReport} toast={toast} readOnly={readOnly} openPeople={openPeople} />}
            {page === "people" && <People key={project.id} project={project.id} query={peopleQuery} setQuery={setPeopleQuery} readOnly={readOnly} toast={toast} />}
            {page === "events" && <Events project={project.id} explore={explore} />}
            {page === "dashboards" && <Dashboards project={project.id} readOnly={readOnly} openInInsights={explore} openPeople={openPeople} />}
            {page === "settings" && !readOnly && (
              <Settings project={project} projects={projects} toast={toast} onChanged={loadProjects}
                onCreated={(p) => { setProjects((ps) => [...ps, p]); pick(p.id); toast(`Created project “${p.name}”`); }} />
            )}
          </PageBoundary>
        )}
      </main>
      {msg && <div className="toast" role="status">{msg}</div>}
    </div>
  );
}
