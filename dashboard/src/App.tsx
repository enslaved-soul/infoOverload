import { Component, useCallback, useEffect, useState, type ReactNode } from "react";
import { api, getSavedProject, setSavedProject, setUnauthorizedHandler, type Me } from "./api";
import { Account } from "./pages/Account";
import { Alerts } from "./pages/Alerts";
import { LinkPage, Login, Mark } from "./pages/Auth";
import { Cohorts } from "./pages/Cohorts";
import { Dashboards } from "./pages/Dashboards";
import { Events } from "./pages/Events";
import { Insights } from "./pages/Insights";
import { Overview } from "./pages/Overview";
import { People } from "./pages/People";
import { Settings } from "./pages/Settings";
import { Ask } from "./pages/Ask";
import { Groups } from "./pages/Groups";
import { useGroupTypes } from "./components/Builder";
import { ControlPanel } from "./pages/ControlPanel";
import { Team } from "./pages/Team";
import { setZone } from "./zone";
import { defaultReport, groupLabel, groupPlural, normalizeReport, type PeopleQuery, type Project, type Report } from "./types";

type Page = "overview" | "insights" | "ask" | "people" | "groups" | "events" | "cohorts" | "dashboards" | "alerts" | "settings" | "team" | "control" | "account";

const PAGE_TITLES: Record<Page, string> = {
  overview: "Overview", insights: "Insights", ask: "Ask AI", people: "People", groups: "Groups", events: "Events", cohorts: "Cohorts", dashboards: "Dashboards", alerts: "Alerts",
  settings: "Settings", team: "Team", control: "Control panel", account: "Account",
};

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

/** Shown when someone can see no projects: owners and admins can create one; members wait to be added. */
function NoProjects({ canCreate, onCreated }: { canCreate: boolean; onCreated: (select?: string) => void }) {
  const [msg, setMsg] = useState<string | null>(null);
  if (!canCreate) {
    return (
      <div className="card empty">
        <h2 style={{ marginBottom: 8 }}>No projects yet</h2>
        <p className="muted" style={{ marginTop: 0 }}>You haven't been added to a project. Ask an owner or admin of this workspace to give you access.</p>
      </div>
    );
  }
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

const linkToken = () => new URLSearchParams(location.search).get("link");
const clearLink = () => history.replaceState(null, "", location.pathname);

export default function App() {
  const [me, setMe] = useState<Me | null | "loading">("loading");
  const [link, setLink] = useState(linkToken);
  const [projects, setProjects] = useState<Project[]>([]);
  const [projectId, setProjectId] = useState<string>(getSavedProject() ?? "");
  const [page, setPage] = useState<Page>("overview");
  const [report, setReport] = useState<Report>(defaultReport);
  const [peopleQuery, setPeopleQuery] = useState<PeopleQuery>({ range: "30d", filters: [] });
  const [msg, setMsg] = useState<string | null>(null);
  const [loaded, setLoaded] = useState(false);

  const toast = useCallback((m: string) => { setMsg(m); setTimeout(() => setMsg(null), 2200); }, []);
  const refreshMe = useCallback(() => api.me().then(setMe).catch(() => setMe(null)), []);
  useEffect(() => { if (!link) refreshMe(); }, [link, refreshMe]);
  const signedOut = useCallback(() => { setMe(null); setProjects([]); setLoaded(false); setPage("overview"); }, []);
  useEffect(() => setUnauthorizedHandler(signedOut), [signedOut]);
  useEffect(() => { document.title = me && me !== "loading" ? `${PAGE_TITLES[page]} · infoOverload` : "infoOverload"; }, [me, page]);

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
  const authed = !!me && me !== "loading";
  useEffect(() => { if (authed) loadProjects(); }, [authed, loadProjects]);
  const groupTypes = useGroupTypes(authed && loaded ? projectId : ""); // before the early returns: hooks run every render

  if (link) return <LinkPage token={link} onDone={() => { clearLink(); setLink(null); }} onCancel={() => { clearLink(); setLink(null); }} />;
  if (me === "loading") return <div className="login"><p className="muted">Loading…</p></div>;
  if (!me) return <Login onSignedIn={refreshMe} />;

  const user = me.user;
  const isDemo = !user;
  const instanceAdmin = user?.role === "owner" || user?.role === "admin";
  const project = projects.find((p) => p.id === projectId);
  setZone(project?.timezone); // before any report or range below is computed
  const role = project?.role ?? "viewer";
  const readOnly = role === "viewer";

  const pick = (id: string) => { setProjectId(id); setSavedProject(id); };
  const navItems: [Page, string][] = [
    ["overview", "Overview"], ["insights", "Insights"],
    ...(user && !isDemo ? [["ask", "Ask AI"] as [Page, string]] : []), // signed-in people only: a demo never spends the key
    ["people", "People"],
    ...(groupTypes.length > 0 ? [["groups", groupTypes.length === 1 ? groupLabel(groupPlural(groupTypes[0]!.type)) : "Groups"] as [Page, string]] : []), ["events", "Events"], ["cohorts", "Cohorts"], ["dashboards", "Dashboards"],
    ...(role === "admin" && !isDemo ? [["alerts", "Alerts"] as [Page, string]] : []),
    ...(role === "admin" ? [["settings", "Settings"] as [Page, string]] : []),
    ...(instanceAdmin ? [["team", "Team"] as [Page, string]] : []),
    ...(instanceAdmin ? [["control", "Control panel"] as [Page, string]] : []),
  ];
  const current: Page = navItems.some(([k]) => k === page) || (page === "account" && user) ? page : "overview";
  const explore = (r: Report) => { setReport(normalizeReport(r)); setPage("insights"); };
  const openPeople = (q: PeopleQuery) => { setPeopleQuery(q); setPage("people"); };
  const signOut = async () => { await api.logout().catch(() => {}); signedOut(); };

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
          {navItems.map(([k, l]) => <button key={k} aria-current={current === k ? "page" : undefined} onClick={() => setPage(k)}>{l}</button>)}
        </nav>
        <div className="spacer" />
        <div className="side-foot">
          {user && (
            <button className="me" aria-current={current === "account" ? "page" : undefined} onClick={() => setPage("account")} title="Your account">
              <span className="avatar" aria-hidden="true">{(user.name || user.email)[0]?.toUpperCase()}</span>
              <span className="me-text"><b>{user.name || user.email}</b><span className="muted small">{user.role}{project && user.role === "member" ? ` · ${role} here` : ""}</span></span>
            </button>
          )}
          <button className="btn ghost small" onClick={signOut}>{isDemo ? "Exit demo" : "Sign out"}</button>
        </div>
      </aside>
      <main className="main">
        <DesktopHint />
        {isDemo && <div className="demo-banner" role="note"><b>Live demo</b>: read-only, with generated sample data. Build any chart you like; nothing you do here is saved.</div>}
        {!isDemo && project && readOnly && current !== "account" && current !== "team" && (
          <div className="role-banner" role="note">You can view this project. Saving dashboards and cohorts needs the editor role; ask an admin.</div>
        )}
        {current === "account" && user ? <Account me={user} projects={projects} onSignedOut={signedOut} toast={toast} />
          : current === "team" && user && instanceAdmin ? <Team me={user} projects={projects} toast={toast} />
          : current === "control" && user && instanceAdmin ? <ControlPanel isOwner={user.role === "owner"} toast={toast} />
          : loaded && projects.length === 0 && !isDemo ? <NoProjects canCreate={instanceAdmin} onCreated={loadProjects} />
          : !project ? <div className="empty">Loading projects…</div> : (
            <PageBoundary resetKey={`${current}:${project.id}`}>
              {current === "overview" && <Overview key={project.id} project={project.id} explore={explore} />}
              {current === "cohorts" && <Cohorts key={project.id} project={project.id} readOnly={readOnly} explore={explore} openPeople={openPeople} toast={toast} />}
              {current === "ask" && user && <Ask project={project.id} projectName={project.name} canEdit={!readOnly} explore={explore} open={setPage} toast={toast} />}
              {current === "groups" && <Groups key={project.id} project={project.id} explore={explore} />}
              {current === "insights" && <Insights key={project.id} project={project.id} report={report} setReport={setReport} toast={toast} readOnly={readOnly} openPeople={openPeople} />}
              {current === "people" && <People key={project.id} project={project.id} query={peopleQuery} setQuery={setPeopleQuery} readOnly={readOnly} toast={toast} canDelete={role === "admin" && !isDemo} />}
              {current === "events" && <Events project={project.id} explore={explore} canEdit={!readOnly} toast={toast} />}
              {current === "dashboards" && <Dashboards project={project.id} readOnly={readOnly} openInInsights={explore} openPeople={openPeople} canAdmin={role === "admin" && !isDemo} toast={toast} />}
              {current === "alerts" && role === "admin" && <Alerts key={project.id} project={project.id} toast={toast} />}
              {current === "settings" && role === "admin" && (
                <Settings project={project} projects={projects} instanceAdmin={instanceAdmin} canDeleteData={!!user?.can_delete_data} toast={toast} onChanged={loadProjects}
                  onCreated={(p) => { setProjects((ps) => [...ps, p]); pick(p.id); toast(`Created project “${p.name}”`); }} />
              )}
            </PageBoundary>
          )}
      </main>
      {msg && <div className="toast" role="status">{msg}</div>}
    </div>
  );
}
