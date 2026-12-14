import { RichText } from "../components/RichText";
import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "../api";
import { ReportView } from "../components/ReportView";
import { funnelPeopleQuery, normalizeReport, withColor, type Dashboard, type PeopleQuery, type Report } from "../types";
import type { OnColor } from "../theme";
import { SharePanel } from "./SharePanel";

export function Dashboards({ project, openInInsights, openPeople, readOnly = false, canAdmin = false, toast }: {
  project: string; openInInsights: (r: Report) => void; openPeople: (q: PeopleQuery) => void; readOnly?: boolean;
  /** Project admins also schedule digests. */
  canAdmin?: boolean; toast: (m: string) => void;
}) {
  const [sharing, setSharing] = useState(false);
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

  // Colour picks apply at once; for admins they are saved shortly after the last change (the custom picker fires
  // continuously while dragging). Demo viewers can recolour too, but nothing is saved.
  const listRef = useRef(list);
  listRef.current = list;
  const saveTimer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(saveTimer.current), []);
  const recolor = (dashId: string, itemId: string): OnColor => (key, color) => {
    setList((ls) => ls?.map((d) => d.id !== dashId ? d : { ...d, items: d.items.map((i) => (i.id === itemId ? { ...i, report: withColor(i.report, key, color) } : i)) }) ?? ls);
    if (readOnly) return;
    clearTimeout(saveTimer.current);
    saveTimer.current = setTimeout(() => {
      const d = listRef.current?.find((x) => x.id === dashId);
      if (d) api.saveDashboard(d.id, { items: d.items }).catch((e: Error) => setErr(e.message));
    }, 600);
  };

  return (
    <>
      <div className="page-head">
        <h1>Dashboards</h1>
        <div className="row">
          {dash && <button className="btn" onClick={() => setRun((n) => n + 1)}>Refresh</button>}
          {dash && !readOnly && <button className="btn" onClick={() => setSharing(!sharing)} aria-expanded={sharing}>Share</button>}
          {dash && !readOnly && <button className="btn" onClick={rename}>Rename</button>}
          {dash && !readOnly && <button className="btn danger" onClick={remove}>Delete</button>}
          {!readOnly && <button className="btn primary" onClick={create}>+ New dashboard</button>}
        </div>
      </div>
      {err && <p className="error">{err}</p>}
      {sharing && dash && !readOnly && <SharePanel key={dash.id} dash={dash} canAdmin={canAdmin} onClose={() => setSharing(false)} toast={toast} />}
      {list && list.length > 0 && (
        <div className="tabs">
          {list.map((d) => <button key={d.id} aria-pressed={d.id === active} onClick={() => setActive(d.id)}>{d.name}</button>)}
        </div>
      )}
      {list && list.length === 0 && <div className="card empty">{readOnly ? "No dashboards in this demo yet. Try Insights to build your own chart." : "No dashboards yet. Build a report in Insights and use “Save to dashboard”, or create an empty one."}</div>}
      {dash && dash.items.length === 0 && <div className="card empty">{readOnly ? "This dashboard is empty." : "This dashboard is empty. Save reports to it from Insights."}</div>}
      {dash && dash.items.length > 0 && (
        <div className="grid">
          {dash.items.map((item) => item.text ? (
            <div className="card text-card" key={item.id}>
              <div className="card-head">
                <h3>{item.title}</h3>
                {!readOnly && <button className="btn ghost small danger" aria-label={`Remove ${item.title}`} onClick={() => removeItem(item.id)}>✕</button>}
              </div>
              <RichText text={item.text} />
            </div>
          ) : (
            <div className="card" key={item.id} style={item.report.type === "retention" || item.report.type === "active" ? { gridColumn: "1 / -1" } : undefined}>
              <div className="card-head">
                <h3>{item.title}</h3>
                <div className="row">
                  <button className="btn ghost small" onClick={() => openInInsights(item.report)}>Open</button>
                  {!readOnly && <button className="btn ghost small danger" aria-label={`Remove ${item.title}`} onClick={() => removeItem(item.id)}>✕</button>}
                </div>
              </div>
              <ReportView project={project} report={item.report} run={run} compact={item.report.type === "trends" || item.report.type === "funnel"}
                onColor={recolor(dash.id, item.id)} onPeople={(sel, title) => openPeople(funnelPeopleQuery(item.report, sel, title))} />
            </div>
          ))}
        </div>
      )}
    </>
  );
}
