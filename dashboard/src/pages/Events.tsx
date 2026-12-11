import { Fragment, useEffect, useMemo, useState } from "react";
import { api } from "../api";
import { defaultReport, newMetric, type EventSchema, type Report } from "../types";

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

function PropertyTable({ ev, explore }: { ev: EventSchema; explore: (r: Report) => void }) {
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
                <td className="mono">{p.key}</td>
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

export function Events({ project, explore }: { project: string; explore: (r: Report) => void }) {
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
  }, [project, days]);

  const shown = useMemo(() => (events ?? []).filter((e) => e.name.toLowerCase().includes(q.trim().toLowerCase())), [events, q]);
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
                  return (
                    <Fragment key={e.name}>
                      <tr className="clickable" onClick={() => toggle(e.name)}>
                        <td>
                          <button className="twisty" aria-expanded={isOpen} aria-label={`${isOpen ? "Collapse" : "Expand"} ${e.name}`}>{isOpen ? "▾" : "▸"}</button>
                          <b className="mono">{e.name}</b>{" "}
                          {e.event_types.filter((t) => t !== "track").map((t) => <span className="chip" key={t}>{t}</span>)}
                        </td>
                        <td>{fmt(e.count)}</td>
                        <td>{fmt(e.users)}</td>
                        <td title={new Date(e.last_seen).toLocaleString()}>{ago(e.last_seen)}</td>
                        <td style={{ textAlign: "left" }}><Chips items={e.platforms} /></td>
                        <td>{e.properties.length}</td>
                        <td><button className="btn small" onClick={(ev) => { ev.stopPropagation(); analyze(e.name); }}>Analyze</button></td>
                      </tr>
                      {isOpen && (
                        <tr className="detail"><td colSpan={7}><PropertyTable ev={e} explore={explore} /></td></tr>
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
      {events && events.length > 0 && <p className="muted small">{events.length} event type{events.length === 1 ? "" : "s"} · counts cover the last {days} days · users = distinct user_id (or anonymous id).</p>}
    </>
  );
}
