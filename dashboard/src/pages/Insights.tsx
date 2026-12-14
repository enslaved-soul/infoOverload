import { useState } from "react";
import { Builder, withRange } from "../components/Builder";
import { RangePicker } from "../components/RangePicker";
import { SaveModal } from "../components/SaveModal";
import { ReportView, reportTitle } from "../components/ReportView";
import { funnelPeopleQuery, withColor, type PeopleQuery, type Report } from "../types";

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
      {saving && <SaveModal project={project} cards={[{ title: reportTitle(report), report }]} onClose={() => setSaving(false)} onSaved={(m) => { setSaving(false); toast(m); }} />}
    </>
  );
}
