import { Fragment, useEffect, useMemo, useState } from "react";
import { api } from "../api";
import { defaultReport, newMetric, type Definition, type EventSchema, type Report } from "../types";

type Defs = Map<string, Definition>;
const defKey = (kind: Definition["kind"], name: string) => `${kind}:${name}`;

const RANGES = [7, 30, 90];
const fmt = (n: number) => n.toLocaleString();

function ago(iso: string): string {
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}

function Chips({ items }: { items: string[] }) {
  if (!items.length) return <span className="muted">—</span>;
  return <>{items.map((i) => <span className="chip" key={i}>{i}</span>)}</>;
}

/** A description shown under a name, editable in place by editors. */
function Describe({ def, canEdit, onSave }: { def?: Definition; canEdit: boolean; onSave: (description: string) => Promise<void> }) {
  const [editing, setEditing] = useState(false);
  const [text, setText] = useState(def?.description ?? "");
  const [busy, setBusy] = useState(false);
  if (editing) {
    return (
      <form className="describe" onSubmit={async (e) => { e.preventDefault(); setBusy(true); try { await onSave(text.trim()); setEditing(false); } finally { setBusy(false); } }}>
        <input value={text} autoFocus maxLength={1000} placeholder="What this means, when it is sent…" onChange={(e) => setText(e.target.value)} aria-label="Description" />
        <button className="btn small primary" disabled={busy}>Save</button>
        <button type="button" className="btn ghost small" onClick={() => { setEditing(false); setText(def?.description ?? ""); }}>Cancel</button>
      </form>
    );
  }
  if (!def?.description) return canEdit ? <button className="link small" onClick={(e) => { e.stopPropagation(); setEditing(true); }}>+ Describe</button> : null;
  return (
    <div className="muted small desc">
      {def.description}
      {canEdit && <button className="link small" onClick={(e) => { e.stopPropagation(); setEditing(true); }} aria-label="Edit description"> edit</button>}
    </div>
  );
}

function PropertyTable({ ev, explore, defs, canEdit, save }: {
  ev: EventSchema; explore: (r: Report) => void; defs: Defs; canEdit: boolean; save: (d: Definition) => Promise<void>;
}) {
  if (!ev.properties.length) return <p className="muted small" style={{ margin: 0 }}>This event has no properties.</p>;
  const breakdown = (key: string) => {
    const r = defaultReport();
    r.trends.series = [newMetric(ev.name)];
    r.trends.group_by = `props.${key}`;
    explore(r);
  };
  return (
    <>
      <p className="muted small" style={{ marginTop: 0 }}>
        Properties found in the latest {fmt(ev.sampled)} event{ev.sampled === 1 ? "" : "s"}. “Seen in” is the share of those events that include the property.
      </p>
      <div className="scroll-x">
        <table className="data props">
          <thead><tr><th>Property</th><th>Type</th><th>Seen in</th><th>Examples</th><th /></tr></thead>
          <tbody>
            {ev.properties.map((p) => (
              <tr key={p.key}>
                <td>
                  <span className="mono">{p.key}</span>
                  <Describe def={defs.get(defKey("property", p.key))} canEdit={canEdit}
                    onSave={(description) => save({ ...(defs.get(defKey("property", p.key)) ?? { kind: "property", name: p.key, hidden: false }), description })} />
                </td>
                <td style={{ textAlign: "left" }}><Chips items={p.types} /></td>
                <td style={{ textAlign: "left" }}>
                  <div className="cov" title={`${fmt(p.count)} of ${fmt(ev.sampled)}`}>
                    <div><i style={{ width: `${Math.max(p.coverage * 100, 2)}%` }} /></div>
                    <span>{Math.round(p.coverage * 100)}%</span>
                  </div>
                </td>
                <td style={{ textAlign: "left" }} className="samples">
                  {p.samples.map((s, i) => <code key={i} className="mono">{s}</code>)}
                </td>
                <td><button className="btn ghost small" onClick={() => breakdown(p.key)}>Break down</button></td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}

/** Hide an event from pickers, or merge it into another name (a misspelling, a renamed event). */
function EventSettings({ ev, def, names, save, onClose }: {
  ev: EventSchema; def?: Definition; names: string[]; save: (d: Definition) => Promise<void>; onClose: () => void;
}) {
  const [hidden, setHidden] = useState(def?.hidden ?? false);
  const [into, setInto] = useState(def?.merged_into ?? "");
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    setBusy(true); setErr(null);
    try { await save({ kind: "event", name: ev.name, description: def?.description ?? "", hidden, merged_into: into }); onClose(); }
    catch (e) { setErr((e as Error).message); }
    setBusy(false);
  };
  return (
    <div className="event-settings">
      <label className="check"><input type="checkbox" checked={hidden} onChange={(e) => setHidden(e.target.checked)} /> Hide from event pickers (test or junk events). Data stays.</label>
      <div className="field" style={{ marginTop: 10 }}>
        <label htmlFor={`merge-${ev.name}`}>Merge into</label>
        <select id={`merge-${ev.name}`} value={into} onChange={(e) => setInto(e.target.value)}>
          <option value="">Don't merge</option>
          {names.filter((n) => n !== ev.name).map((n) => <option key={n} value={n}>{n}</option>)}
        </select>
        <span className="muted small">Every report then reads <b className="mono">{ev.name}</b> as the event you pick, past events included. Undo by unmerging.</span>
      </div>
      {err && <p className="error small">{err}</p>}
      <div className="row"><button className="btn primary small" disabled={busy} onClick={submit}>Save</button><button className="btn ghost small" onClick={onClose}>Cancel</button></div>
    </div>
  );
}

export function Events({ project, explore, canEdit = false, toast }: { project: string; explore: (r: Report) => void; canEdit?: boolean; toast?: (m: string) => void }) {
  const [defs, setDefs] = useState<Defs>(new Map());
  const [settings, setSettings] = useState<string | null>(null);
  const loadDefs = () => api.definitions(project).then((ds) => setDefs(new Map(ds.map((d) => [defKey(d.kind, d.name), d])))).catch(() => {});
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => { loadDefs(); }, [project]);
  const [reload, setReload] = useState(0);
  const save = async (d: Definition) => {
    await api.setDefinition(project, d);
    await loadDefs();
    if (d.kind === "event") setReload((n) => n + 1); // merges change what the schema shows
    toast?.("Saved");
  };
  const merged = [...defs.values()].filter((d) => d.kind === "event" && d.merged_into);
  const [days, setDays] = useState(30);
  const [events, setEvents] = useState<EventSchema[] | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [q, setQ] = useState("");
  const [open, setOpen] = useState<Set<string>>(new Set());

  useEffect(() => {
    let live = true;
    setEvents(null); setErr(null);
    api.schema(project, days).then((e) => live && setEvents(e)).catch((e: Error) => live && setErr(e.message));
    return () => { live = false; };
  }, [project, days, reload]);

  const shown = useMemo(() => (events ?? []).filter((e) => e.name.toLowerCase().includes(q.trim().toLowerCase())), [events, q]);
  const mergedInto = (name: string) => merged.filter((d) => d.merged_into === name).map((d) => d.name);
  const toggle = (name: string) => setOpen((s) => { const n = new Set(s); if (!n.delete(name)) n.add(name); return n; });
  const analyze = (name: string) => {
    const r = defaultReport();
    r.trends.series = [newMetric(name), { ...newMetric(name), measure: "unique_users" }];
    explore(r);
  };

  return (
    <>
      <div className="page-head">
        <h1>Events</h1>
        <div className="row">
          <input type="search" placeholder="Search events…" value={q} onChange={(e) => setQ(e.target.value)} aria-label="Search events" />
          <select value={days} onChange={(e) => setDays(Number(e.target.value))} aria-label="Time window">
            {RANGES.map((d) => <option key={d} value={d}>Last {d} days</option>)}
          </select>
        </div>
      </div>
      {err && <p className="error">{err}</p>}
      {!events && !err && <div className="card empty">Loading…</div>}
      {events && events.length === 0 && (
        <div className="card empty">No events in the last {days} days. Send some with an SDK — see Settings for your write key and a snippet.</div>
      )}
      {events && events.length > 0 && (
        <div className="card" style={{ padding: 0 }}>
          <div className="scroll-x">
            <table className="data events">
              <thead>
                <tr><th>Event</th><th>Events</th><th>Users</th><th>Last seen</th><th>Platforms</th><th>Properties</th><th /></tr>
              </thead>
              <tbody>
                {shown.map((e) => {
                  const isOpen = open.has(e.name);
                  const def = defs.get(defKey("event", e.name));
                  return (
                    <Fragment key={e.name}>
                      <tr className={`clickable${def?.hidden ? " is-hidden" : ""}`} onClick={() => toggle(e.name)}>
                        <td>
                          <button className="twisty" aria-expanded={isOpen} aria-label={`${isOpen ? "Collapse" : "Expand"} ${e.name}`}>{isOpen ? "▾" : "▸"}</button>
                          <b className="mono">{e.name}</b>{" "}
                          {e.event_types.filter((t) => t !== "track").map((t) => <span className="chip" key={t}>{t}</span>)}
                          {def?.hidden && <span className="chip" title="Left out of event pickers">hidden</span>}
                          {mergedInto(e.name).length > 0 && <span className="chip" title="Merged into this event">+ {mergedInto(e.name).join(", ")}</span>}
                          <div onClick={(x) => x.stopPropagation()}>
                            <Describe def={def} canEdit={canEdit} onSave={(description) => save({ ...(def ?? { kind: "event", name: e.name, hidden: false }), description })} />
                          </div>
                        </td>
                        <td>{fmt(e.count)}</td>
                        <td>{fmt(e.users)}</td>
                        <td title={new Date(e.last_seen).toLocaleString()}>{ago(e.last_seen)}</td>
                        <td style={{ textAlign: "left" }}><Chips items={e.platforms} /></td>
                        <td>{e.properties.length}</td>
                        <td className="actions">
                          <button className="btn small" onClick={(ev) => { ev.stopPropagation(); analyze(e.name); }}>Analyze</button>
                          {canEdit && <button className="btn ghost small" aria-expanded={settings === e.name} onClick={(ev) => { ev.stopPropagation(); setSettings(settings === e.name ? null : e.name); }}>Settings</button>}
                        </td>
                      </tr>
                      {settings === e.name && (
                        <tr className="detail"><td colSpan={7}>
                          <EventSettings ev={e} def={def} names={(events ?? []).map((x) => x.name)} save={save} onClose={() => setSettings(null)} />
                        </td></tr>
                      )}
                      {isOpen && (
                        <tr className="detail"><td colSpan={7}><PropertyTable ev={e} explore={explore} defs={defs} canEdit={canEdit} save={save} /></td></tr>
                      )}
                    </Fragment>
                  );
                })}
                {shown.length === 0 && <tr><td colSpan={7} className="muted" style={{ textAlign: "center", padding: 24 }}>No events match “{q}”.</td></tr>}
              </tbody>
            </table>
          </div>
        </div>
      )}
      {merged.length > 0 && (
        <div className="card" style={{ marginTop: 16 }}>
          <h3 style={{ marginBottom: 8 }}>Merged event names</h3>
          <p className="muted small" style={{ marginTop: 0 }}>Reports read the old name as the new one. The stored events are unchanged, so unmerging restores them.</p>
          <table className="data kv"><tbody>
            {merged.map((d) => (
              <tr key={d.name}>
                <td className="mono">{d.name}</td><td className="mono">→ {d.merged_into}</td>
                <td className="actions">{canEdit && <button className="btn ghost small" onClick={() => save({ ...d, merged_into: "" })}>Unmerge</button>}</td>
              </tr>
            ))}
          </tbody></table>
        </div>
      )}
      {events && events.length > 0 && <p className="muted small">{events.length} event type{events.length === 1 ? "" : "s"} · counts cover the last {days} days · users = distinct user_id (or anonymous id).</p>}
    </>
  );
}
