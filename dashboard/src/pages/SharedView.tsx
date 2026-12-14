import { RichText } from "../components/RichText";
import { useEffect, useMemo, useState } from "react";
import { api } from "../api";
import { primeNotes } from "../components/Notes";
import { RangePicker } from "../components/RangePicker";
import { ReportView } from "../components/ReportView";
import { QueryRunner } from "../components/useReport";
import { normalizeReport, type DashboardItem, type Report, type SharedDashboard } from "../types";
import { setZone, zoneLabel } from "../zone";

/** A dashboard opened from a share link: read-only, no sign-in; each card runs by its id on the server. */
export function SharedView({ token }: { token: string }) {
  const [d, setD] = useState<SharedDashboard | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [range, setRange] = useState<string>("");
  const key = "shared:" + token;

  useEffect(() => {
    api.sharedDashboard(token).then((x) => {
      setZone(x.project.timezone);
      primeNotes(key, x.annotations);
      setD({ ...x, items: x.items.map((i) => ({ ...i, report: normalizeReport(i.report) })) });
      document.title = `${x.name} · ${x.project.name}`;
    }).catch((e: Error) => setErr(e.message));
  }, [token, key]);

  if (err) return <div className="login"><div className="card" style={{ maxWidth: 420 }}><h2>Link not available</h2><p className="muted">{err}</p></div></div>;
  if (!d) return <div className="login"><p className="muted">Loading…</p></div>;
  return (
    <div className="shared">
      <header className="shared-head">
        <div>
          <h1 style={{ margin: 0 }}>{d.name}</h1>
          <div className="muted small">{d.project.name} · read-only · times in {zoneLabel()}</div>
        </div>
        <div className="row">
          {range && <button className="btn ghost small" onClick={() => setRange("")}>Each card's own range</button>}
          <RangePicker value={range || "30d"} onChange={setRange} align="right" />
        </div>
      </header>
      {d.items.length === 0 && <div className="card empty">This dashboard is empty.</div>}
      <div className="grid">
        {d.items.map((item) => <SharedCard key={item.id} token={token} project={key} item={item} range={range} />)}
      </div>
      <p className="muted small" style={{ textAlign: "center", margin: "24px 0" }}>Made with infoOverload</p>
    </div>
  );
}

function SharedCard({ token, project, item, range }: { token: string; project: string; item: DashboardItem; range: string }) {
  if (item.text) return <div className="card text-card"><div className="card-head"><h3>{item.title}</h3></div><RichText text={item.text} /></div>;
  return <SharedReportCard token={token} project={project} item={item} range={range} />;
}

function SharedReportCard({ token, project, item, range }: { token: string; project: string; item: DashboardItem; range: string }) {
  const report: Report = range ? { ...item.report, range } : item.report;
  const run = useMemo(() => (_r: Report) => api.sharedQuery(token, item.id, range || undefined), [token, item.id, range]);
  return (
    <div className="card" style={item.report.type === "retention" || item.report.type === "active" ? { gridColumn: "1 / -1" } : undefined}>
      <div className="card-head"><h3>{item.title}</h3></div>
      <QueryRunner.Provider value={run}>
        <ReportView project={project} report={report} compact={item.report.type === "trends" || item.report.type === "funnel"} />
      </QueryRunner.Provider>
    </div>
  );
}
