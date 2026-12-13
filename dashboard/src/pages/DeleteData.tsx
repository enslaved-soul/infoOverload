import { useCallback, useEffect, useState } from "react";
import { api } from "../api";
import { EventChips } from "../components/Builder";
import type { DataDeletion, DataScope, DeletionPreview, EventInfo, Project } from "../types";

const day = (iso: string | null) => (iso ? new Date(iso).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" }) : "");
const stamp = (iso: string | null) => (iso ? new Date(iso).toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" }) : "");
/** Midnight at the start of a yyyy-mm-dd date in the browser's time zone, as ISO. */
const startOf = (d: string, plusDays = 0) => {
  const [y, m, dd] = d.split("-").map(Number);
  return new Date(y, m - 1, dd + plusDays).toISOString();
};
const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;

/** The scope in words, e.g. "page_view, signup from 1 Jan 2026 to 31 Jan 2026". */
export function describeScope(s: { from: string | null; to: string | null; events: string[] }): string {
  const what = s.events.length ? s.events.join(", ") : "all events";
  // `to` is exclusive: show the last day it covers.
  const last = s.to ? new Date(new Date(s.to).getTime() - 1).toISOString() : null;
  if (s.from && last) return `${what} from ${day(s.from)} to ${day(last)}`;
  if (s.from) return `${what} from ${day(s.from)} on`;
  if (last) return `${what} up to ${day(last)}`;
  return `${what}, all time`;
}

/** Bulk deletion of a project's events (Settings). Only owners and people an owner allows can run one. */
export function DeleteData({ project, canDelete, toast }: { project: Project; canDelete: boolean; toast: (m: string) => void }) {
  const [events, setEvents] = useState<EventInfo[]>([]);
  const [allTime, setAllTime] = useState(true);
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [chosen, setChosen] = useState<string[]>([]);
  const [preview, setPreview] = useState<{ scope: DataScope; result: DeletionPreview } | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [history, setHistory] = useState<DataDeletion[]>([]);
  const running = history.some((d) => d.status === "running");

  const load = useCallback(() => api.deletions(project.id).then(setHistory).catch(() => {}), [project.id]);
  useEffect(() => { load(); }, [load]);
  useEffect(() => { if (canDelete) api.events(project.id).then(setEvents).catch(() => setEvents([])); }, [project.id, canDelete]);
  useEffect(() => {
    if (!running) return;
    const t = setInterval(() => {
      api.deletions(project.id).then((h) => {
        setHistory(h);
        const d = h[0];
        if (d && d.status !== "running") toast(d.status === "done" ? "Deletion finished" : `Deletion failed: ${d.error}`);
      }).catch(() => {});
    }, 3000);
    return () => clearInterval(t);
  }, [running, project.id, toast]);
  // Any change to what is chosen invalidates the preview.
  useEffect(() => { setPreview(null); setErr(null); }, [allTime, from, to, chosen]);

  const scope = (): DataScope | null => {
    if (!allTime && !from && !to) { setErr("Choose a start date, an end date or both, or pick All time."); return null; }
    if (!allTime && from && to && from > to) { setErr("The start date is after the end date."); return null; }
    return {
      from: !allTime && from ? startOf(from) : null,
      to: !allTime && to ? startOf(to, 1) : null, // through the end of the chosen day
      events: chosen,
    };
  };
  const runPreview = async () => {
    const s = scope();
    if (!s) return;
    setBusy(true); setErr(null);
    try { setPreview({ scope: s, result: await api.previewDeletion(project.id, s) }); } catch (e) { setErr((e as Error).message); }
    setBusy(false);
  };
  const remove = async () => {
    if (!preview) return;
    const n = preview.result.events.toLocaleString();
    const typed = prompt(`This permanently deletes ${n} events (${describeScope(preview.scope)}) from “${project.name}”. It cannot be undone.\n\nType the project name to confirm:`);
    if (typed === null) return;
    if (typed.trim() !== project.name) { setErr("The name did not match; nothing was deleted."); return; }
    setBusy(true); setErr(null);
    try {
      await api.deleteData(project.id, preview.scope, typed.trim());
      toast("Deleting… this can take a few minutes on a large project");
      setPreview(null); await load();
    } catch (e) { setErr((e as Error).message); }
    setBusy(false);
  };

  const extra = preview ? preview.result.names.filter((n) => !chosen.includes(n)) : [];
  return (
    <div className="card danger-zone delete-data" style={{ marginTop: 16 }}>
      <h3 style={{ marginBottom: 6 }}>Delete data</h3>
      <p className="muted small" style={{ marginTop: 0 }}>
        Permanently removes events from “{project.name}”: everything, a time range, some events, or some events in a range.
        Reports, people and their properties are updated to match. Dashboards, cohorts, keys and settings are kept.
      </p>
      {!canDelete ? (
        <p className="small">Only owners, and people an owner allows, can delete data. Ask an owner to turn on <b>Can delete data</b> for you on the Team page.</p>
      ) : (
        <>
          <div className="field">
            <label>When</label>
            <div className="row wrap">
              <label className="check"><input type="radio" name="dd-when" checked={allTime} onChange={() => setAllTime(true)} /> All time</label>
              <label className="check"><input type="radio" name="dd-when" checked={!allTime} onChange={() => setAllTime(false)} /> Between dates</label>
            </div>
            {!allTime && (
              <div className="row wrap" style={{ marginTop: 6 }}>
                <label className="small">From <input type="date" value={from} onChange={(e) => setFrom(e.target.value)} aria-label="From date" /></label>
                <label className="small">To <input type="date" value={to} onChange={(e) => setTo(e.target.value)} aria-label="To date" /></label>
                <span className="muted small">Whole days in your time zone ({tz}); leave one empty for “since” or “until”.</span>
              </div>
            )}
          </div>
          <EventChips events={events} value={chosen} onChange={setChosen} label="Events" emptyLabel="All events (including identify, which sets person properties)"
            addLabel="Only these events…" includeHidden />
          {err && <p className="error small">{err}</p>}
          {preview && (
            <div className="preview-box">
              {preview.result.events === 0 ? <span>Nothing matches: no events would be deleted.</span> : (
                <>
                  <b>{preview.result.events.toLocaleString()} events</b> from <b>{preview.result.people.toLocaleString()} people</b>
                  {preview.result.first && <>, dated {day(preview.result.first)} to {day(preview.result.last)}</>}.
                  {extra.length > 0 && <div className="muted small" style={{ marginTop: 4 }}>Includes names merged into your choice: {extra.join(", ")}.</div>}
                  {!preview.scope.to && <div className="muted small" style={{ marginTop: 4 }}>Events that arrive after you start the deletion are kept.</div>}
                </>
              )}
            </div>
          )}
          <div className="row wrap" style={{ marginTop: 10 }}>
            <button className="btn" onClick={runPreview} disabled={busy || running}>Preview</button>
            <button className="btn danger" onClick={remove} disabled={busy || running || !preview || preview.result.events === 0}>
              {preview && preview.result.events > 0 ? `Delete ${preview.result.events.toLocaleString()} events…` : "Delete…"}
            </button>
            {running && <span className="muted small">A deletion is running…</span>}
          </div>
        </>
      )}
      {history.length > 0 && (
        <>
          <div className="label" style={{ margin: "14px 0 4px" }}>History</div>
          <ul className="audit">
            {history.map((d) => (
              <li key={d.id}>
                <span className="muted small mono">{stamp(d.created_at)}</span>
                <span>
                  <b>{d.requester || "someone"}</b> deleted {describeScope(d)} (~{d.estimated.toLocaleString()} events){" · "}
                  {d.status === "running" ? <span className="chip state firing">running</span>
                    : d.status === "done" ? <span className="muted">done {stamp(d.finished_at)}</span>
                      : <span className="error">failed: {d.error}</span>}
                </span>
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  );
}
