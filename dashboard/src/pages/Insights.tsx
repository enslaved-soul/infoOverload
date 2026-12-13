import { useEffect, useState } from "react";
import { api } from "../api";
import { Builder, withRange } from "../components/Builder";
import { RangePicker } from "../components/RangePicker";
import { ReportView, reportTitle } from "../components/ReportView";
import { funnelPeopleQuery, withColor, type Dashboard, type PeopleQuery, type Report } from "../types";

function SaveModal({ project, report, onClose, onSaved }: { project: string; report: Report; onClose: () => void; onSaved: (msg: string) => void }) {
  const [dashboards, setDashboards] = useState<Dashboard[] | null>(null);
  const [target, setTarget] = useState("");
  const [newName, setNewName] = useState("");
  const [title, setTitle] = useState(reportTitle(report));
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    api.dashboards(project).then((d) => { setDashboards(d); setTarget(d[0]?.id ?? "__new__"); }).catch((e: Error) => setErr(e.message));
  }, [project]);

  const save = async () => {
    setBusy(true); setErr(null);
    try {
      let dash = dashboards?.find((d) => d.id === target);
      if (target === "__new__") {
        if (!newName.trim()) { setErr("Name the new dashboard"); setBusy(false); return; }
        dash = await api.createDashboard(project, newName.trim());
      }
      if (!dash) return;
      const item = { id: crypto.randomUUID(), title: title.trim() || reportTitle(report), report };
      await api.saveDashboard(dash.id, { items: [...(dash.items ?? []), item] });
      onSaved(`Saved to “${dash.name}”`);
    } catch (e) { setErr((e as Error).message); setBusy(false); }
  };

  return (
    <div className="scrim" onClick={onClose}>
      <div className="modal" role="dialog" aria-label="Save to dashboard" onClick={(e) => e.stopPropagation()}>
        <h2 style={{ marginBottom: 14 }}>Save to dashboard</h2>
        <div className="field"><label>Title</label><input value={title} onChange={(e) => setTitle(e.target.value)} /></div>
        <div className="field">
          <label>Dashboard</label>
          <select value={target} onChange={(e) => setTarget(e.target.value)} disabled={!dashboards}>
            {dashboards?.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
            <option value="__new__">+ New dashboard…</option>
          </select>
        </div>
        {target === "__new__" && <div className="field"><label>New dashboard name</label><input value={newName} onChange={(e) => setNewName(e.target.value)} autoFocus /></div>}
        {err && <p className="error small">{err}</p>}
        <div className="row" style={{ justifyContent: "flex-end" }}>
          <button className="btn" onClick={onClose}>Cancel</button>
          <button className="btn primary" onClick={save} disabled={busy || !dashboards}>Save</button>
        </div>
      </div>
    </div>
  );
}

export function Insights({ project, report, setReport, toast, readOnly = false, openPeople }: {
  project: string; report: Report; setReport: (r: Report) => void; toast: (m: string) => void; readOnly?: boolean; openPeople: (q: PeopleQuery) => void;
}) {
  const [run, setRun] = useState(0);
  const [saving, setSaving] = useState(false);
  return (
    <>
      <div className="page-head">
        <h1>Insights</h1>
        <div className="row wrap">
          <RangePicker value={report.range} onChange={(r) => setReport(withRange(report, r))} align="right" />
          <button className="btn" onClick={() => setRun((n) => n + 1)}>Refresh</button>
          {!readOnly && <button className="btn primary" onClick={() => setSaving(true)}>Save to dashboard</button>}
        </div>
      </div>
      <div className="builder">
        <Builder project={project} report={report} onChange={setReport} />
        <div className="card report-pane">
          <ReportView project={project} report={report} run={run} onColor={(k, c) => setReport(withColor(report, k, c))}
            onPeople={(sel, title) => openPeople(funnelPeopleQuery(report, sel, title))}
            onView={(v) => setReport({ ...report, trends: { ...report.trends, view: v } })} notesEditable={!readOnly} />
        </div>
      </div>
      {saving && <SaveModal project={project} report={report} onClose={() => setSaving(false)} onSaved={(m) => { setSaving(false); toast(m); }} />}
    </>
  );
}
