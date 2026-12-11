import { useCallback, useEffect, useState } from "react";
import { api, getRole, getSavedProject, getToken, setSavedProject, setToken, setUnauthorizedHandler } from "./api";
import { Dashboards } from "./pages/Dashboards";
import { Events } from "./pages/Events";
import { Insights } from "./pages/Insights";
import { Settings } from "./pages/Settings";
import { defaultReport, type Project, type Report } from "./types";

type Page = "insights" | "events" | "dashboards" | "settings";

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
        <div className="brand" style={{ marginBottom: 8, padding: 0 }}><i />infoOverload</div>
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
      </div>
    </div>
  );
}

export default function App() {
  const [authed, setAuthed] = useState(!!getToken());
  const [role, setRole] = useState(getRole());
  const readOnly = role === "viewer";
  const [projects, setProjects] = useState<Project[]>([]);
  const [projectId, setProjectId] = useState<string>(getSavedProject() ?? "");
  const [page, setPage] = useState<Page>("insights");
  const [report, setReport] = useState<Report>(defaultReport);
  const [msg, setMsg] = useState<string | null>(null);

  const toast = useCallback((m: string) => { setMsg(m); setTimeout(() => setMsg(null), 2200); }, []);
  const logout = useCallback(() => { setToken(null); setAuthed(false); setProjects([]); }, []);
  useEffect(() => setUnauthorizedHandler(logout), [logout]);

  useEffect(() => {
    if (!authed) return;
    api.projects().then((ps) => {
      setProjects(ps);
      setProjectId((cur) => (ps.some((p) => p.id === cur) ? cur : ps[0]?.id ?? ""));
    }).catch(() => {});
  }, [authed]);

  if (!authed) return <Login onLogin={() => { setRole(getRole()); setAuthed(true); }} />;
  const project = projects.find((p) => p.id === projectId);

  const pick = (id: string) => { setProjectId(id); setSavedProject(id); };
  const navItems: [Page, string][] = [["insights", "Insights"], ["events", "Events"], ["dashboards", "Dashboards"], ...(readOnly ? [] : [["settings", "Settings"] as [Page, string]])];

  return (
    <div className="shell">
      <aside className="side">
        <div className="brand"><i />infoOverload</div>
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
        <button className="btn ghost" onClick={logout}>{readOnly ? "Exit demo" : "Sign out"}</button>
      </aside>
      <main className="main">
        {readOnly && <div className="demo-banner" role="note"><b>Live demo</b>: read-only, with generated sample data. Build any chart you like; nothing you do here is saved.</div>}
        {!project ? <div className="empty">Loading projects…</div> : (
          <>
            {page === "insights" && <Insights key={project.id} project={project.id} report={report} setReport={setReport} toast={toast} readOnly={readOnly} />}
            {page === "events" && <Events project={project.id} explore={(r) => { setReport(r); setPage("insights"); }} />}
            {page === "dashboards" && <Dashboards project={project.id} readOnly={readOnly} openInInsights={(r) => { setReport(r); setPage("insights"); }} />}
            {page === "settings" && !readOnly && (
              <Settings project={project} projects={projects} toast={toast}
                onCreated={(p) => { setProjects((ps) => [...ps, p]); pick(p.id); toast(`Created project “${p.name}”`); }} />
            )}
          </>
        )}
      </main>
      {msg && <div className="toast" role="status">{msg}</div>}
    </div>
  );
}
