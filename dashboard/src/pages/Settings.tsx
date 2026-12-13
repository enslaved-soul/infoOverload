import { useCallback, useEffect, useState } from "react";
import { api, type DemoStatus } from "../api";
import type { ApiKey, Project } from "../types";
import { DeleteData } from "./DeleteData";
import { ProjectSettingsCard } from "./ProjectSettings";
import { ImportCard } from "./ImportCard";

function DemoCard({ projects, onChanged, toast }: { projects: Project[]; onChanged: (select?: string) => void; toast: (m: string) => void }) {
  const [st, setSt] = useState<DemoStatus | null>(null);
  const [demoId, setDemoId] = useState("p_demo");
  const exists = projects.some((p) => p.id === demoId);
  const running = st?.state === "running";

  useEffect(() => { api.demoStatus().then((r) => { setDemoId(r.project_id); setSt(r.status); }).catch(() => {}); }, []);
  useEffect(() => {
    if (!running) return;
    const t = setInterval(() => {
      api.demoStatus().then((r) => {
        setSt(r.status);
        if (r.status.state === "done") { toast(`Demo project ready: ${r.status.events.toLocaleString()} events`); onChanged(r.project_id); }
      }).catch(() => {});
    }, 1500);
    return () => clearInterval(t);
  }, [running, onChanged, toast]);

  const start = async () => {
    if (exists && !confirm("Rebuild the Demo project? Its current data, cohorts and dashboards are replaced.")) return;
    try { const r = await api.createDemo(); setSt(r.status); } catch (e) { setSt({ state: "failed", events: 0, error: (e as Error).message }); }
  };
  return (
    <div className="card" style={{ marginTop: 16 }}>
      <h3 style={{ marginBottom: 6 }}>Demo project</h3>
      <p className="muted small" style={{ marginTop: 0 }}>
        Builds a project called “Demo” with 90 days of simulated product activity (about 600,000 events from 17,000 people),
        plus saved cohorts and a Growth dashboard, so you can try every report before sending your own data.
      </p>
      <div className="row">
        <button className="btn" onClick={start} disabled={running}>{running ? "Building…" : exists ? "Rebuild demo project" : "Create demo project"}</button>
        {running && <span className="muted small">{st?.events ? `${st.events.toLocaleString()} events written` : "Starting…"}</span>}
        {st?.state === "failed" && <span className="error small">{st.error}</span>}
      </div>
    </div>
  );
}

/** Project settings (project admins): name and API keys. Owners and admins also get new projects, the demo builder
 * and deleting the project. */
export function Settings({ project, projects, instanceAdmin, canDeleteData, onCreated, onChanged, toast }: {
  project: Project; projects: Project[]; instanceAdmin: boolean; canDeleteData: boolean;
  onCreated: (p: Project) => void; onChanged: (select?: string) => void; toast: (m: string) => void;
}) {
  const [keys, setKeys] = useState<ApiKey[]>([]);
  const [err, setErr] = useState<string | null>(null);

  const load = useCallback(() => api.keys(project.id).then(setKeys).catch((e: Error) => setErr(e.message)), [project.id]);
  useEffect(() => { load(); }, [load]);

  const copy = (text: string) => navigator.clipboard?.writeText(text).then(() => toast("Copied"), () => toast("Copy failed"));
  const addKey = async (kind: "write" | "read") => {
    const name = prompt(`Name for the new ${kind} key`, "")?.trim() ?? "";
    try { await api.createKey(project.id, kind, name); await load(); } catch (e) { setErr((e as Error).message); }
  };
  const revoke = async (k: ApiKey) => {
    if (!confirm(`Revoke this ${k.kind} key? Clients using it will be rejected within seconds.`)) return;
    try { await api.revokeKey(k.key); await load(); } catch (e) { setErr((e as Error).message); }
  };
  const newProject = async () => {
    const name = prompt("Project name")?.trim();
    if (!name) return;
    try { onCreated(await api.createProject(name)); } catch (e) { setErr((e as Error).message); }
  };

  const rename = async () => {
    const name = prompt("Project name", project.name)?.trim();
    if (!name || name === project.name) return;
    try { await api.renameProject(project.id, name); toast("Renamed"); onChanged(project.id); } catch (e) { setErr((e as Error).message); }
  };

  const removeProject = async () => {
    const typed = prompt(`This deletes “${project.name}” with all its events, cohorts, dashboards and keys. It cannot be undone.\n\nType the project name to confirm:`);
    if (typed === null) return;
    if (typed.trim() !== project.name) { setErr("The name did not match; nothing was deleted."); return; }
    try { await api.deleteProject(project.id); toast(`Deleted “${project.name}”`); onChanged(); } catch (e) { setErr((e as Error).message); }
  };

  const writeKey = keys.find((k) => k.kind === "write")?.key ?? "<write key>";
  const host = typeof location !== "undefined" ? location.hostname : "localhost";
  const snippet = `import { init, track } from "@infooverload/web";

init({
  writeKey: "${writeKey}",
  endpoint: "http://${host}:8082", // your nginx gateway
});

track("app_opened", { plan: "pro" });`;

  return (
    <>
      <div className="page-head">
        <h1>Settings</h1>
        {instanceAdmin && <button className="btn" onClick={newProject}>+ New project</button>}
      </div>
      {err && <p className="error">{err}</p>}
      <div className="card" style={{ marginBottom: 16 }}>
        <div className="card-head">
          <h2 style={{ marginBottom: 4 }}>{project.name}</h2>
          <button className="btn ghost small" onClick={rename}>Rename</button>
        </div>
        <p className="muted small mono" style={{ marginTop: 0 }}>{project.id} · {projects.length} project{projects.length === 1 ? "" : "s"}</p>
        <h3 style={{ margin: "16px 0 8px" }}>API keys</h3>
        <p className="muted small" style={{ marginTop: 0 }}>
          <b>Write keys</b> go in your SDK (they only allow sending events). <b>Read keys</b> let a script query this project’s data — keep them secret.
        </p>
        <div className="scroll-x">
          <table className="data">
            <thead><tr><th>Key</th><th>Type</th><th>Name</th><th>Created</th><th /></tr></thead>
            <tbody>
              {keys.map((k) => (
                <tr key={k.key}>
                  <td><div className="key"><code className="mono">{k.key}</code><button className="btn ghost" onClick={() => copy(k.key)}>Copy</button></div></td>
                  <td>{k.kind}</td><td>{k.name || "—"}</td><td>{new Date(k.created_at).toLocaleDateString()}</td>
                  <td><button className="btn ghost danger" onClick={() => revoke(k)}>Revoke</button></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <div className="row" style={{ marginTop: 12 }}>
          <button className="btn" onClick={() => addKey("write")}>+ Write key</button>
          <button className="btn" onClick={() => addKey("read")}>+ Read key</button>
        </div>
      </div>
      <ProjectSettingsCard key={project.id + JSON.stringify([project.timezone, project.retention_days, project.ingest_paused, project.blocked_events])}
        project={project} canDeleteData={canDeleteData} onSaved={() => onChanged(project.id)} toast={toast} />
      <div className="card">
        <h3 style={{ marginBottom: 8 }}>Send your first event</h3>
        <pre className="mono small" style={{ margin: 0, overflowX: "auto", background: "var(--surface-2)", padding: 12, borderRadius: 8 }}>{snippet}</pre>
        <button className="btn" style={{ marginTop: 10 }} onClick={() => copy(snippet)}>Copy snippet</button>
      </div>
      <ImportCard key={"imp" + project.id} project={project} toast={toast} />
      {instanceAdmin && <DemoCard projects={projects} onChanged={onChanged} toast={toast} />}
      <DeleteData key={project.id} project={project} canDelete={canDeleteData} toast={toast} />
      {instanceAdmin && (
        <div className="card danger-zone" style={{ marginTop: 16 }}>
          <h3 style={{ marginBottom: 6 }}>Delete project</h3>
          <p className="muted small" style={{ marginTop: 0 }}>Removes “{project.name}” with all of its events, cohorts, dashboards and API keys.</p>
          <button className="btn danger" onClick={removeProject}>Delete this project…</button>
        </div>
      )}
    </>
  );
}
