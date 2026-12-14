import { useEffect, useState } from "react";
import { api } from "../api";
import { useGroupTypes } from "../components/Builder";
import { duration, fmt } from "../components/Charts";
import { RangePicker } from "../components/RangePicker";
import { resolve, type TimeRange } from "../range";
import { defaultReport, groupLabel, groupPlural, newMetric, type GroupProfile, type GroupsResult, type Report } from "../types";

const when = (iso: string) => new Date(iso).toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
function ago(iso: string): string {
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  return s < 90 ? "just now" : `${duration(s).split(" ")[0]} ago`;
}
/** A group's display name: its name property when it has one, else its key. */
const nameOf = (key: string, props: Record<string, string>) => props.name || props.title || key;

/**
 * Groups (companies, teams, workspaces…): the ones active in a range with their properties, people and activity;
 * click one for its profile. Groups come from the SDKs' group(type, key, traits) call.
 */
export function Groups({ project, explore }: { project: string; explore: (r: Report) => void }) {
  const types = useGroupTypes(project);
  const [type, setType] = useState("");
  const [range, setRange] = useState<TimeRange>("30d");
  const [search, setSearch] = useState("");
  const [q, setQ] = useState("");
  const [page, setPage] = useState(0);
  const [res, setRes] = useState<GroupsResult | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  const t = type || types[0]?.type || "";
  const limit = 50;

  useEffect(() => { const h = setTimeout(() => { setQ(search); setPage(0); }, 300); return () => clearTimeout(h); }, [search]);
  useEffect(() => {
    if (!t) return;
    let live = true;
    const { from, to } = resolve(range);
    setRes(null);
    api.groups(project, { type: t, search: q, from: from.toISOString(), to: to.toISOString(), limit, offset: page * limit })
      .then((r) => { if (live) { setRes(r); setErr(null); } })
      .catch((e: Error) => live && setErr(e.message));
    return () => { live = false; };
  }, [project, t, range, q, page]);

  if (types.length === 0) {
    return (
      <>
        <div className="page-head"><h1>Groups</h1></div>
        <div className="card empty">
          No groups yet. Call <code>group("company", companyId, {"{"} name, plan {"}"})</code> in an SDK and every later event is tied to
          that company, so reports can count companies and this page lists them.
        </div>
      </>
    );
  }
  if (open) return <GroupView project={project} type={t} groupKey={open} onBack={() => setOpen(null)} explore={explore} />;

  const propKeys = (types.find((g) => g.type === t)?.properties ?? []).map((p) => p.key).filter((k) => k !== "name").slice(0, 3);
  return (
    <>
      <div className="page-head">
        <div>
          <h1>{groupLabel(groupPlural(t))}</h1>
          <div className="muted small" style={{ marginTop: 4 }}>{res ? `${fmt(res.total)} active in this range` : " "}</div>
        </div>
        <div className="row wrap">
          <input type="search" placeholder={`Search ${groupPlural(t)}`} value={search} onChange={(e) => setSearch(e.target.value)} aria-label="Search" />
          <RangePicker value={range} onChange={(r) => { setRange(r); setPage(0); }} align="right" />
        </div>
      </div>
      {types.length > 1 && (
        <div className="tabs">
          {types.map((g) => <button key={g.type} aria-pressed={g.type === t} onClick={() => { setType(g.type); setPage(0); }}>{groupLabel(groupPlural(g.type))}</button>)}
        </div>
      )}
      {err && <p className="error">{err}</p>}
      <div className="card" style={{ minWidth: 0 }}>
        {!res ? <div className="empty">Loading…</div> : res.groups.length === 0 ? <div className="empty">No {groupPlural(t)} in this range.</div> : (
          <div className="scroll-x">
            <table className="data">
              <thead><tr><th>{groupLabel(t)}</th>{propKeys.map((k) => <th key={k}>{k}</th>)}<th className="num">People</th><th className="num">Events</th><th>Last active</th></tr></thead>
              <tbody>
                {res.groups.map((g) => (
                  <tr key={g.key} className="clickable" onClick={() => setOpen(g.key)}>
                    <td><b>{nameOf(g.key, g.props)}</b>{nameOf(g.key, g.props) !== g.key && <div className="muted small">{g.key}</div>}</td>
                    {propKeys.map((k) => <td key={k}>{g.props[k] ?? <span className="muted">–</span>}</td>)}
                    <td className="num">{fmt(g.people)}</td>
                    <td className="num">{fmt(g.events)}</td>
                    <td title={when(g.last_seen)}>{ago(g.last_seen)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {res && res.total > limit && (
          <div className="row" style={{ justifyContent: "flex-end", marginTop: 10 }}>
            <button className="btn small" disabled={page === 0} onClick={() => setPage(page - 1)}>Previous</button>
            <span className="muted small">{page * limit + 1}–{Math.min((page + 1) * limit, res.total)} of {fmt(res.total)}</span>
            <button className="btn small" disabled={(page + 1) * limit >= res.total} onClick={() => setPage(page + 1)}>Next</button>
          </div>
        )}
      </div>
    </>
  );
}

function GroupView({ project, type, groupKey, onBack, explore }: { project: string; type: string; groupKey: string; onBack: () => void; explore: (r: Report) => void }) {
  const [p, setP] = useState<GroupProfile | null>(null);
  const [err, setErr] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    api.groupProfile(project, type, groupKey).then((x) => live && setP(x)).catch((e: Error) => live && setErr(e.message));
    return () => { live = false; };
  }, [project, type, groupKey]);
  const activity = (): Report => {
    const r = defaultReport();
    return { ...r, trends: { ...r.trends, series: [{ ...newMetric(""), measure: "unique_users" }], filters: [{ field: `group.${type}`, op: "eq", value: groupKey }], group_by: "event_name" } };
  };
  const props = Object.entries(p?.props ?? {}).sort(([a], [b]) => a.localeCompare(b));
  return (
    <>
      <div className="page-head">
        <div>
          <button className="btn ghost small" onClick={onBack}>← All {groupPlural(type)}</button>
          <h1 style={{ marginTop: 8 }}>{p ? nameOf(groupKey, p.props) : groupKey}</h1>
          {p && <div className="muted small">{groupLabel(type)} {groupKey}{p.last_seen ? ` · first seen ${when(p.first_seen!)} · last active ${ago(p.last_seen)}` : ""}</div>}
        </div>
        <button className="btn" onClick={() => explore(activity())}>Explore in Insights</button>
      </div>
      {err && <p className="error">{err}</p>}
      {!p ? !err && <div className="card empty">Loading…</div> : (
        <div className="grid">
          <div className="card">
            <h3 style={{ marginBottom: 8 }}>Properties</h3>
            {props.length === 0 ? <p className="muted small">None yet: pass traits to group() to describe this {type}.</p> : (
              <dl className="kv-list">{props.map(([k, v]) => <><dt key={k + "k"}>{k}</dt><dd key={k + "v"}>{v}</dd></>)}</dl>
            )}
          </div>
          <div className="card">
            <h3 style={{ marginBottom: 8 }}>Top events</h3>
            {p.top_events.length === 0 ? <p className="muted small">No events yet.</p> : (
              <table className="data"><tbody>{p.top_events.map((e) => <tr key={e.name}><td>{e.name}</td><td className="num">{fmt(e.count)}</td></tr>)}</tbody></table>
            )}
            <p className="muted small" style={{ marginBottom: 0 }}>{fmt(p.events)} events in total</p>
          </div>
          <div className="card" style={{ gridColumn: "1 / -1" }}>
            <h3 style={{ marginBottom: 8 }}>People ({fmt(p.people.length)}{p.people.length === 100 ? "+" : ""})</h3>
            {p.people.length === 0 ? <p className="muted small">No one yet.</p> : (
              <div className="scroll-x">
                <table className="data">
                  <thead><tr><th>Person</th><th className="num">Events</th><th>Last active</th></tr></thead>
                  <tbody>{p.people.map((m) => <tr key={m.id}><td><code>{m.id}</code></td><td className="num">{fmt(m.events)}</td><td title={when(m.last_seen)}>{ago(m.last_seen)}</td></tr>)}</tbody>
                </table>
              </div>
            )}
          </div>
        </div>
      )}
    </>
  );
}
