import { useCallback, useEffect, useState } from "react";
import { api } from "../api";
import type { ApiKey, Project } from "../types";

export function Settings({ project, projects, onCreated, toast }: { project: Project; projects: Project[]; onCreated: (p: Project) => void; toast: (m: string) => void }) {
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
        <button className="btn" onClick={newProject}>+ New project</button>
      </div>
      {err && <p className="error">{err}</p>}
      <div className="card" style={{ marginBottom: 16 }}>
        <h2 style={{ marginBottom: 4 }}>{project.name}</h2>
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
      <div className="card">
        <h3 style={{ marginBottom: 8 }}>Send your first event</h3>
        <pre className="mono small" style={{ margin: 0, overflowX: "auto", background: "var(--surface-2)", padding: 12, borderRadius: 8 }}>{snippet}</pre>
        <button className="btn" style={{ marginTop: 10 }} onClick={() => copy(snippet)}>Copy snippet</button>
      </div>
    </>
  );
}
