import { useCallback, useEffect, useState } from "react";
import { api } from "../api";
import { ReportView } from "../components/ReportView";
import { normalizeReport, type Dashboard, type Report } from "../types";

export function Dashboards({ project, openInInsights, readOnly = false }: { project: string; openInInsights: (r: Report) => void; readOnly?: boolean }) {
  const [list, setList] = useState<Dashboard[] | null>(null);
  const [active, setActive] = useState<string>("");
  const [err, setErr] = useState<string | null>(null);
  const [run, setRun] = useState(0);

  const load = useCallback(async (keep?: string) => {
    try {
      // Reports saved by older versions are upgraded to the current shape on load.
      const d = (await api.dashboards(project)).map((x) => ({ ...x, items: (x.items ?? []).map((i) => ({ ...i, report: normalizeReport(i.report) })) }));
      setList(d);
      setActive((cur) => (d.some((x) => x.id === (keep ?? cur)) ? (keep ?? cur) : d[0]?.id ?? ""));
    } catch (e) { setErr((e as Error).message); }
  }, [project]);
  useEffect(() => { setList(null); load(); }, [load]);

  const dash = list?.find((d) => d.id === active);
  const mutate = async (fn: () => Promise<unknown>, keep?: string) => {
    try { setErr(null); await fn(); await load(keep); } catch (e) { setErr((e as Error).message); }
  };

  const create = () => {
    const name = prompt("Dashboard name")?.trim();
    if (name) mutate(async () => { const d = await api.createDashboard(project, name); setActive(d.id); }, undefined);
  };
  const rename = () => {
    const name = prompt("Rename dashboard", dash?.name)?.trim();
    if (name && dash) mutate(() => api.saveDashboard(dash.id, { name }));
  };
  const remove = () => {
    if (dash && confirm(`Delete dashboard “${dash.name}”?`)) mutate(() => api.deleteDashboard(dash.id));
  };
  const removeItem = (id: string) => dash && mutate(() => api.saveDashboard(dash.id, { items: dash.items.filter((i) => i.id !== id) }));

  return (
    <>
      <div className="page-head">
        <h1>Dashboards</h1>
        <div className="row">
          {dash && <button className="btn" onClick={() => setRun((n) => n + 1)}>Refresh</button>}
          {dash && !readOnly && <button className="btn" onClick={rename}>Rename</button>}
          {dash && !readOnly && <button className="btn danger" onClick={remove}>Delete</button>}
          {!readOnly && <button className="btn primary" onClick={create}>+ New dashboard</button>}
        </div>
      </div>
      {err && <p className="error">{err}</p>}
      {list && list.length > 0 && (
        <div className="tabs">
          {list.map((d) => <button key={d.id} aria-pressed={d.id === active} onClick={() => setActive(d.id)}>{d.name}</button>)}
        </div>
      )}
      {list && list.length === 0 && <div className="card empty">{readOnly ? "No dashboards in this demo yet. Try Insights to build your own chart." : "No dashboards yet. Build a report in Insights and use “Save to dashboard”, or create an empty one."}</div>}
      {dash && dash.items.length === 0 && <div className="card empty">{readOnly ? "This dashboard is empty." : "This dashboard is empty. Save reports to it from Insights."}</div>}
      {dash && dash.items.length > 0 && (
        <div className="grid">
          {dash.items.map((item) => (
            <div className="card" key={item.id} style={item.report.type === "retention" || item.report.type === "active" ? { gridColumn: "1 / -1" } : undefined}>
              <div className="card-head">
                <h3>{item.title}</h3>
                <div className="row">
                  <button className="btn ghost small" onClick={() => openInInsights(item.report)}>Open</button>
                  {!readOnly && <button className="btn ghost small danger" aria-label={`Remove ${item.title}`} onClick={() => removeItem(item.id)}>✕</button>}
                </div>
              </div>
              <ReportView project={project} report={item.report} run={run} compact={item.report.type === "trends"} />
            </div>
          ))}
        </div>
      )}
    </>
  );
}
