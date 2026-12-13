import { useEffect, useState } from "react";
import { api } from "../api";
import type { EventInfo, Project, ProjectSettings as Patch } from "../types";
import { allZones, zoneLabel } from "../zone";

const RETENTION: [number, string][] = [[0, "Keep everything"], [30, "30 days"], [90, "90 days"], [180, "6 months"], [365, "1 year"], [730, "2 years"], [1095, "3 years"]];

/** Time zone, data retention and ingestion rules of one project (project admins; retention needs delete rights). */
export function ProjectSettingsCard({ project, canDeleteData, onSaved, toast }: {
  project: Project; canDeleteData: boolean; onSaved: () => void; toast: (m: string) => void;
}) {
  const [tz, setTz] = useState(project.timezone || "UTC");
  const [retention, setRetention] = useState(project.retention_days ?? 0);
  const [paused, setPaused] = useState(project.ingest_paused);
  const [blocked, setBlocked] = useState<string[]>(project.blocked_events ?? []);
  const [typed, setTyped] = useState("");
  const [events, setEvents] = useState<EventInfo[]>([]);
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const zones = allZones();
  const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone;

  useEffect(() => { api.events(project.id).then(setEvents).catch(() => setEvents([])); }, [project.id]);

  const patch: Patch = {};
  if (tz !== (project.timezone || "UTC")) patch.timezone = tz;
  if (retention !== (project.retention_days ?? 0)) patch.retention_days = retention;
  if (paused !== project.ingest_paused) patch.ingest_paused = paused;
  if (JSON.stringify(blocked) !== JSON.stringify(project.blocked_events ?? [])) patch.blocked_events = blocked;
  const dirty = Object.keys(patch).length > 0;

  const addBlocked = (name: string) => {
    const n = name.trim();
    if (n && !blocked.includes(n)) setBlocked([...blocked, n]);
    setTyped("");
  };
  const save = async () => {
    if (patch.retention_days && !confirm(`Events older than ${patch.retention_days} days will be deleted from “${project.name}” within the hour, and every day after. Deleted events can't be recovered. Continue?`)) return;
    if (patch.ingest_paused && !confirm(`Pause ingestion for “${project.name}”? Everything its apps send is dropped until you resume.`)) return;
    setBusy(true); setErr(null);
    try { await api.updateProject(project.id, patch); toast("Project settings saved"); onSaved(); } catch (e) { setErr((e as Error).message); }
    setBusy(false);
  };

  return (
    <div className="card project-settings" style={{ marginBottom: 16 }}>
      <h3 style={{ marginBottom: 12 }}>Project settings</h3>
      <div className="settings-grid">
        <div className="field">
          <label htmlFor="ps-tz">Time zone</label>
          <select id="ps-tz" value={tz} onChange={(e) => setTz(e.target.value)}>
            {!zones.includes(tz) && <option value={tz}>{tz}</option>}
            {zones.map((z) => <option key={z} value={z}>{z}</option>)}
          </select>
          <span className="muted small">
            Days, weeks and hours in every report, alert and digest start at midnight here ({zoneLabel(tz)}).
            {tz !== browserZone && <> <button className="link small" onClick={() => setTz(browserZone)}>Use mine ({browserZone})</button></>}
          </span>
        </div>
        <div className="field">
          <label htmlFor="ps-ret">Keep data for</label>
          <select id="ps-ret" value={retention} disabled={!canDeleteData} onChange={(e) => setRetention(Number(e.target.value))}>
            {!RETENTION.some(([d]) => d === retention) && <option value={retention}>{retention} days</option>}
            {RETENTION.map(([d, l]) => <option key={d} value={d}>{l}</option>)}
          </select>
          <span className="muted small">
            {canDeleteData ? "Older events are deleted automatically once a day (listed under Delete data)." : "Changing this deletes data, so it needs an owner's permission."}
          </span>
        </div>
      </div>
      <div className="field">
        <label>Ingestion</label>
        <label className="check"><input type="checkbox" checked={paused} onChange={(e) => setPaused(e.target.checked)} /> Pause: accept nothing this project's apps send</label>
        <span className="muted small">SDKs are told the events arrived, so they don't pile them up to resend later; the events are dropped.</span>
      </div>
      <div className="field">
        <label htmlFor="ps-block">Blocked events</label>
        <div className="chips">
          {blocked.map((b) => <span className="chip-x" key={b}>{b}<button aria-label={`Unblock ${b}`} onClick={() => setBlocked(blocked.filter((x) => x !== b))}>✕</button></span>)}
          {blocked.length === 0 && <span className="muted small">None: every event name is stored.</span>}
        </div>
        <div className="row wrap">
          <input id="ps-block" list="ps-block-names" value={typed} placeholder="Event name, e.g. debug_ping" onChange={(e) => setTyped(e.target.value)}
            onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); addBlocked(typed); } }} style={{ flex: 1, minWidth: 180 }} />
          <datalist id="ps-block-names">{events.filter((e) => !blocked.includes(e.name)).map((e) => <option key={e.name} value={e.name} />)}</datalist>
          <button className="btn" onClick={() => addBlocked(typed)} disabled={!typed.trim()}>Block</button>
        </div>
        <span className="muted small">Events with these names are dropped when they arrive (within about 10 seconds of saving). Data already stored is kept; delete it below if needed.</span>
      </div>
      {err && <p className="error small">{err}</p>}
      <button className="btn primary" onClick={save} disabled={!dirty || busy}>{busy ? "Saving…" : "Save project settings"}</button>
    </div>
  );
}
