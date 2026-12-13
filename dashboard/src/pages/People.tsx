import { useEffect, useMemo, useState } from "react";
import { api } from "../api";
import { FilterList, useProjectMeta } from "../components/Builder";
import { duration, fmt } from "../components/Charts";
import { RangePicker } from "../components/RangePicker";
import type { PeopleQuery, PeopleResult, Person, PersonEvent } from "../types";

const when = (iso: string) => new Date(iso).toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
const day = (iso: string) => new Date(iso).toLocaleDateString(undefined, { weekday: "short", month: "short", day: "numeric", year: "numeric" });
const time = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit", second: "2-digit" });

function ago(iso: string): string {
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 90) return "just now";
  return `${duration(s).split(" ")[0]} ago`;
}

function PropChips({ props, max = 3 }: { props: Record<string, string>; max?: number }) {
  const entries = Object.entries(props).sort(([a], [b]) => a.localeCompare(b));
  if (!entries.length) return <span className="muted small">–</span>;
  return (
    <>
      {entries.slice(0, max).map(([k, v]) => <span className="chip" key={k} title={`${k}: ${v}`}>{k}: {v}</span>)}
      {entries.length > max && <span className="muted small">+{entries.length - max}</span>}
    </>
  );
}

/** Everyone active in a range, or the people behind a funnel step or cohort; click one for their profile. */
export function People({ project, query, setQuery, readOnly, toast, canDelete = false }: {
  project: string; query: PeopleQuery; setQuery: (q: PeopleQuery) => void; readOnly: boolean; toast: (m: string) => void;
  /** Project admins can erase a person's data (privacy requests). */
  canDelete?: boolean;
}) {
  const { cohorts } = useProjectMeta(project);
  const [search, setSearch] = useState("");
  const [debounced, setDebounced] = useState("");
  const [res, setRes] = useState<PeopleResult | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [open, setOpen] = useState<string | null>(null);

  useEffect(() => { const t = setTimeout(() => setDebounced(search.trim()), 300); return () => clearTimeout(t); }, [search]);
  const key = JSON.stringify([project, query, debounced]);
  useEffect(() => {
    let live = true;
    setLoading(true); setErr(null);
    api.people(project, query, debounced)
      .then((r) => { if (live) { setRes(r); setLoading(false); } })
      .catch((e: Error) => { if (live) { setErr(e.message); setLoading(false); } });
    return () => { live = false; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key]);

  const more = async () => {
    if (!res) return;
    setLoading(true);
    try {
      const r = await api.people(project, query, debounced, res.people.length);
      setRes({ people: [...res.people, ...r.people], total: r.total });
    } catch (e) { setErr((e as Error).message); }
    setLoading(false);
  };
  const saveCohort = async () => {
    if (!query.cohort) return;
    const name = prompt("Cohort name", query.cohort.name)?.trim();
    if (!name) return;
    try { await api.createCohort(project, name, query.cohort.def); toast(`Saved cohort “${name}”`); } catch (e) { setErr((e as Error).message); }
  };

  if (open) return <Profile project={project} id={open} onBack={() => setOpen(null)} canDelete={canDelete} toast={toast} />;

  return (
    <>
      <div className="page-head">
        <div>
          <h1>People</h1>
          <div className="muted small" style={{ marginTop: 4 }}>Everyone active in the range, identity-stitched. Properties are what your app sends with <code>identify()</code>.</div>
        </div>
        <RangePicker value={query.range} onChange={(r) => setQuery({ ...query, range: r })} align="right" />
      </div>

      {query.title && (
        <div className="selection" role="note">
          <span><b>{query.title}</b>{query.funnel && <span className="muted"> · funnel {query.funnel.steps.join(" → ")}</span>}</span>
          <span className="grow" />
          {query.cohort && !readOnly && <button className="btn small" onClick={saveCohort}>Save as cohort</button>}
          <button className="btn ghost small" onClick={() => setQuery({ range: query.range, filters: [] })}>Show everyone</button>
        </div>
      )}

      <div className="people-layout">
        <div className="card">
          <div className="field">
            <label htmlFor="psearch">Search</label>
            <input id="psearch" type="search" value={search} placeholder="User id or property value" onChange={(e) => setSearch(e.target.value)} />
          </div>
          <FilterList project={project} event="" filters={query.filters} cohorts={cohorts} label="Only people who match"
            addLabel="+ Add filter" onChange={(f) => setQuery({ ...query, filters: f })} />
          <p className="muted small" style={{ margin: 0 }}>
            Person properties (under <i>Person properties</i> in the list) filter on who someone is; the rest match people who did such an event in the range.
          </p>
        </div>

        <div className="card" style={{ minWidth: 0 }}>
          {err && <div className="empty error">{err}</div>}
          {!err && !res && <div className="empty">Loading…</div>}
          {res && res.people.length === 0 && <div className="empty">No one matches in this range.</div>}
          {res && res.people.length > 0 && (
            <div style={{ opacity: loading ? 0.6 : 1 }}>
              <div className="muted small" style={{ marginBottom: 8 }}>{fmt(res.total)} {res.total === 1 ? "person" : "people"}, most recently active first</div>
              <div className="scroll-x">
                <table className="data people">
                  <thead><tr><th>Person</th><th>Properties</th><th>Platform</th><th>Events</th><th>Last seen</th></tr></thead>
                  <tbody>
                    {res.people.map((p) => (
                      <tr key={p.id} className="clickable" tabIndex={0} onClick={() => setOpen(p.id)} onKeyDown={(e) => e.key === "Enter" && setOpen(p.id)}>
                        <td className="mono">{p.id}</td>
                        <td className="props"><PropChips props={p.props} /></td>
                        <td>{p.platforms.join(", ")}</td>
                        <td>{fmt(p.events)}</td>
                        <td title={when(p.last_seen)}>{ago(p.last_seen)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              {res.people.length < res.total && (
                <div className="row" style={{ justifyContent: "center", marginTop: 12 }}>
                  <button className="btn" onClick={more} disabled={loading}>Show more ({fmt(res.total - res.people.length)} left)</button>
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </>
  );
}

interface Session { id: string; events: PersonEvent[] }

/** Splits a newest-first event list into sessions (runs of the same session id). */
function sessions(evs: PersonEvent[]): Session[] {
  const out: Session[] = [];
  for (const e of evs) {
    const last = out[out.length - 1];
    if (last && last.id === e.session_id) last.events.push(e);
    else out.push({ id: e.session_id, events: [e] });
  }
  return out;
}

function EventRow({ e }: { e: PersonEvent }) {
  const [open, setOpen] = useState(false);
  const props = useMemo(() => { try { return JSON.parse(e.props || "{}") as Record<string, unknown>; } catch { return {}; } }, [e.props]);
  const entries = Object.entries(props);
  return (
    <li className={open ? "open" : undefined}>
      <button className="ev" onClick={() => setOpen((o) => !o)} aria-expanded={open} disabled={!entries.length}>
        <span className="t mono">{time(e.ts)}</span>
        <span className="n">{e.name}</span>
        {e.type === "identify" && <span className="chip">identify</span>}
        <span className="p muted">{entries.slice(0, 3).map(([k, v]) => `${k}: ${typeof v === "string" ? v : JSON.stringify(v)}`).join(" · ")}</span>
      </button>
      {open && <pre className="ev-props">{JSON.stringify(props, null, 2)}</pre>}
    </li>
  );
}

function Profile({ project, id, onBack, canDelete, toast }: { project: string; id: string; onBack: () => void; canDelete: boolean; toast: (m: string) => void }) {
  const [deleting, setDeleting] = useState(false);
  const erase = async () => {
    const typed = prompt(`This permanently deletes every event, device link and property of ${id} in this project (for privacy requests). ` +
      `New events from their devices would start a new record. Type the person's id to confirm.`);
    if (typed === null) return;
    if (typed.trim() !== id) { toast("The id didn't match; nothing was deleted"); return; }
    setDeleting(true);
    try {
      const r = await api.deletePerson(project, id);
      toast(`Deleted ${id}'s data${r.devices ? ` (and ${r.devices} linked device id${r.devices === 1 ? "" : "s"})` : ""}`);
      onBack();
    } catch (e) { toast((e as Error).message); setDeleting(false); }
  };
  const [p, setP] = useState<Person | null>(null);
  const [evs, setEvs] = useState<PersonEvent[]>([]);
  const [done, setDone] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let live = true;
    Promise.all([api.person(project, id), api.personEvents(project, id)])
      .then(([person, events]) => { if (live) { setP(person); setEvs(events); setDone(events.length < 200); } })
      .catch((e: Error) => live && setErr(e.message));
    return () => { live = false; };
  }, [project, id]);

  const older = async () => {
    setBusy(true);
    try {
      const more = await api.personEvents(project, id, evs[evs.length - 1]?.ts);
      setEvs([...evs, ...more]); setDone(more.length < 200);
    } catch (e) { setErr((e as Error).message); }
    setBusy(false);
  };

  const groups = useMemo(() => sessions(evs), [evs]);
  let lastDay = "";

  return (
    <>
      <div className="page-head">
        <div style={{ minWidth: 0 }}>
          <button className="btn ghost small" style={{ paddingLeft: 0 }} onClick={onBack}>← People</button>
          <h1 className="mono person-id">{id}</h1>
          {p && <div className="muted small">First seen {when(p.first_seen)} · last seen {when(p.last_seen)} ({ago(p.last_seen)})</div>}
        </div>
        {canDelete && p && <button className="btn small danger" onClick={erase} disabled={deleting}>{deleting ? "Deleting…" : "Delete this person's data"}</button>}
      </div>
      {err && <div className="card empty error">{err}</div>}
      {!p && !err && <div className="card empty">Loading…</div>}
      {p && (
        <>
          <div className="tiles">
            <div className="tile"><div className="tile-label">Events</div><div className="tile-value">{fmt(p.events)}</div></div>
            <div className="tile"><div className="tile-label">Sessions</div><div className="tile-value">{fmt(p.sessions)}</div></div>
            <div className="tile"><div className="tile-label">Platforms</div><div className="tile-value sm">{p.platforms.join(", ") || "–"}</div></div>
            <div className="tile"><div className="tile-label" title="Anonymous ids stitched into this person">Devices</div><div className="tile-value">{fmt(p.device_ids.length)}</div></div>
          </div>
          <div className="profile">
            <div>
              <div className="card">
                <h3 style={{ marginBottom: 8 }}>Properties</h3>
                {Object.keys(p.props).length === 0 ? (
                  <p className="muted small" style={{ margin: 0 }}>None yet. Your app sets them with <code>identify(userId, traits)</code> or <code>setUserProperties(props)</code>, using any keys it likes.</p>
                ) : (
                  <table className="data kv">
                    <tbody>{Object.entries(p.props).sort(([a], [b]) => a.localeCompare(b)).map(([k, v]) => <tr key={k}><td>{k}</td><td>{v}</td></tr>)}</tbody>
                  </table>
                )}
                {p.props_set_at && <p className="muted small" style={{ margin: "8px 0 0" }}>Last updated {when(p.props_set_at)}</p>}
              </div>
              <div className="card">
                <h3 style={{ marginBottom: 8 }}>Most frequent events</h3>
                <table className="data kv"><tbody>{p.top_events.map((e) => <tr key={e.name}><td>{e.name}</td><td>{fmt(e.count)}</td></tr>)}</tbody></table>
              </div>
              <div className="card">
                <h3 style={{ marginBottom: 8 }}>Ids</h3>
                <div className="muted small">App versions: {p.app_versions.join(", ") || "–"}</div>
                <div className="muted small" style={{ marginTop: 6 }}>Anonymous device ids:</div>
                <ul className="ids">{p.device_ids.map((d) => <li key={d} className="mono">{d}</li>)}</ul>
              </div>
            </div>
            <div className="card" style={{ minWidth: 0 }}>
              <h3 style={{ marginBottom: 8 }}>Activity</h3>
              {groups.map((g, i) => {
                const first = g.events[g.events.length - 1], last = g.events[0];
                const d = day(first.ts);
                const header = d !== lastDay ? (lastDay = d) : null;
                const secs = (new Date(last.ts).getTime() - new Date(first.ts).getTime()) / 1000;
                return (
                  <div key={g.id + i}>
                    {header && <div className="day">{header}</div>}
                    <div className="session">
                      <div className="session-head muted small">
                        {time(first.ts)} · {secs >= 1 ? duration(secs) : "single event"} · {first.platform} · {g.events.length} event{g.events.length > 1 ? "s" : ""}
                      </div>
                      <ul className="events-list">{g.events.map((e, j) => <EventRow key={j} e={e} />)}</ul>
                    </div>
                  </div>
                );
              })}
              {!done && <div className="row" style={{ justifyContent: "center", marginTop: 12 }}><button className="btn" disabled={busy} onClick={older}>Older activity</button></div>}
            </div>
          </div>
        </>
      )}
    </>
  );
}
