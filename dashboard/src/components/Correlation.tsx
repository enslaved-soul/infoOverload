import { useEffect, useState } from "react";
import { api } from "../api";
import type { CorrelationResult, CorrelationRow, Report } from "../types";

const pct = (x: number) => `${Math.round(x * 1000) / 10}%`;
const times = (r: CorrelationRow) =>
  r.rate_without === 0 ? "only these converted" : r.ratio >= 1 ? `${(Math.round(r.ratio * 10) / 10).toLocaleString()}× more likely` : `${(Math.round((1 / r.ratio) * 10) / 10).toLocaleString()}× less likely`;

/** "What converters did differently": events and properties that go with converting (or dropping off) between two steps. */
export function FunnelCorrelation({ project, report }: { project: string; report: Report }) {
  const steps = report.funnel.steps;
  const [from, setFrom] = useState(1);
  const [to, setTo] = useState(steps.length);
  const [res, setRes] = useState<CorrelationResult | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const key = JSON.stringify([report.funnel, report.range]);
  useEffect(() => { setRes(null); setErr(null); setFrom(1); setTo(steps.length); }, [key, steps.length]);

  const run = async () => {
    setBusy(true); setErr(null);
    try {
      setRes(await api.funnelCorrelation(project, report, from, to));
    } catch (e) { setErr((e as Error).message); }
    setBusy(false);
  };

  const table = (title: string, rows: CorrelationRow[], label: (r: CorrelationRow) => string) => (
    <div style={{ minWidth: 0 }}>
      <div className="label" style={{ margin: "12px 0 6px" }}>{title}</div>
      {rows.length === 0 ? <p className="muted small">Nothing done by enough people to compare.</p> : (
        <div className="scroll-x">
          <table className="data corr">
            <thead><tr><th>{title === "Events" ? "Did" : "Had"}</th><th>People</th><th>Converted with</th><th>without</th><th>Effect</th></tr></thead>
            <tbody>
              {rows.map((r) => (
                <tr key={label(r)} className={r.significant ? undefined : "muted"}>
                  <td className="grp" title={label(r)}>{label(r)}</td>
                  <td>{r.people.toLocaleString()}</td>
                  <td>{pct(r.rate_with)}</td>
                  <td>{pct(r.rate_without)}</td>
                  <td className={r.ratio >= 1 || r.rate_without === 0 ? "up" : "down"}>
                    {r.ratio >= 1 || r.rate_without === 0 ? "▲" : "▼"} {times(r)}{!r.significant && <span className="small"> (could be chance)</span>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );

  return (
    <div className="correlation">
      <h3 style={{ marginBottom: 4 }}>What converters do differently</h3>
      <p className="muted small" style={{ marginTop: 0 }}>
        Compares people who went on from one step to another with those who didn't: the other events they did along the way, and the properties of the step they started from.
        It shows what goes together with converting, not what causes it.
      </p>
      <div className="row wrap">
        <label className="small">From step{" "}
          <select value={from} onChange={(e) => { const f = Number(e.target.value); setFrom(f); if (to <= f) setTo(f + 1); }} aria-label="From step">
            {steps.slice(0, -1).map((s, i) => <option key={i} value={i + 1}>{i + 1}. {s}</option>)}
          </select>
        </label>
        <label className="small">to step{" "}
          <select value={to} onChange={(e) => setTo(Number(e.target.value))} aria-label="To step">
            {steps.map((s, i) => i + 1 > from && <option key={i} value={i + 1}>{i + 1}. {s}</option>)}
          </select>
        </label>
        <button className="btn" onClick={run} disabled={busy}>{busy ? "Comparing…" : res ? "Compare again" : "Compare"}</button>
      </div>
      {err && <p className="error small">{err}</p>}
      {res && (
        <>
          <p className="small" style={{ marginBottom: 0 }}>
            {res.reached.toLocaleString()} people reached step {res.from}; {res.converted.toLocaleString()} ({res.reached ? pct(res.converted / res.reached) : "0%"}) went on to step {res.to}.
          </p>
          <div className="corr-grid">
            {table("Events", res.events, (r) => r.event ?? "")}
            {table("Properties", res.properties, (r) => `${r.property} = ${r.value}`)}
          </div>
        </>
      )}
    </div>
  );
}
