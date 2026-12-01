import { useCallback, useEffect, useState } from "react";
import { api, getSavedProject, getToken, setSavedProject, setToken, setUnauthorizedHandler } from "./api";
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
  const submit = async (e: React.FormEvent) => {
    e.preventDefault(); setBusy(true); setErr(null);
    try { setToken((await api.login(pw)).token); onLogin(); }
    catch (x) { setErr((x as Error).message); setBusy(false); }
  };
  return (
    <div className="login">
      <form className="card" onSubmit={submit}>
        <div className="brand" style={{ marginBottom: 16, padding: 0 }}><i />infoOverload</div>
        <div className="field">
          <label htmlFor="pw">Admin password</label>
          <input id="pw" type="password" value={pw} onChange={(e) => setPw(e.target.value)} autoFocus autoComplete="current-password" />
        </div>
        {err && <p className="error small">{err}</p>}
        <button className="btn primary" style={{ width: "100%" }} disabled={busy || !pw}>Sign in</button>
      </form>
    </div>
  );
}

export default function App() {
  const [authed, setAuthed] = useState(!!getToken());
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

  if (!authed) return <Login onLogin={() => setAuthed(true)} />;
  const project = projects.find((p) => p.id === projectId);

  const pick = (id: string) => { setProjectId(id); setSavedProject(id); };
  const navItems: [Page, string][] = [["insights", "Insights"], ["events", "Events"], ["dashboards", "Dashboards"], ["settings", "Settings"]];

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
        <button className="btn ghost" onClick={logout}>Sign out</button>
      </aside>
      <main className="main">
        {!project ? <div className="empty">Loading projects…</div> : (
          <>
            {page === "insights" && <Insights key={project.id} project={project.id} report={report} setReport={setReport} toast={toast} />}
            {page === "events" && <Events project={project.id} explore={(r) => { setReport(r); setPage("insights"); }} />}
            {page === "dashboards" && <Dashboards project={project.id} openInInsights={(r) => { setReport(r); setPage("insights"); }} />}
            {page === "settings" && (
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
