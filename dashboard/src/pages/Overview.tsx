import { useMemo, useState } from "react";
import { ActiveChart, ActiveTiles, Delta, RetentionGrid, fmt, pct } from "../components/Charts";
import { RangePicker } from "../components/RangePicker";
import { ReportView } from "../components/ReportView";
import { spanDays } from "../range";
import { useReport } from "../components/useReport";
import { defaultReport, newMetric, type ActiveResult, type Preset, type Report, type RetentionCohort, type TrendsResult } from "../types";

// The starter board: the KPIs every product team tracks, built from reports that need no setup (any event counts
// as activity), so a fresh project shows something useful immediately. Each card opens in Insights to customise.
function boards(range: Preset) {
  // Retention needs room to show anything: short ranges look at the last 14 days by day, longer ones by week or month.
  const days = spanDays(range);
  const ret = days <= 14 ? { range: "14d", period: "day" as const, periods: 7 }
    : days <= 45 ? { range, period: "week" as const, periods: 4 }
    : days <= 120 ? { range, period: "week" as const, periods: 8 }
    : { range, period: "month" as const, periods: 6 };
  const active: Report = { ...defaultReport(), type: "active", range, active: { events: [], filters: [], compare: true } };
  const topEvents: Report = { ...defaultReport(), type: "trends", range, trends: { ...defaultReport().trends, series: [newMetric()], group_by: "event_name", compare: true } };
  const platforms: Report = { ...defaultReport(), type: "trends", range, trends: { ...defaultReport().trends, series: [{ ...newMetric(), measure: "unique_users" }], group_by: "platform" } };
  const retention: Report = {
    ...defaultReport(), type: "retention", range: ret.range,
    retention: { start_event: "", return_event: "", period: ret.period, periods: ret.periods, mode: "first_time", filters: [] },
  };
  return { active, topEvents, platforms, retention };
}

function Card({ title, sub, onOpen, children, wide }: { title: string; sub?: string; onOpen?: () => void; children: React.ReactNode; wide?: boolean }) {
  return (
    <div className="card" style={wide ? { gridColumn: "1 / -1" } : undefined}>
      <div className="card-head">
        <div><h3>{title}</h3>{sub && <div className="muted small">{sub}</div>}</div>
        {onOpen && <button className="btn ghost small" onClick={onOpen}>Open in Insights</button>}
      </div>
      {children}
    </div>
  );
}

function TopEvents({ project, report }: { project: string; report: Report }) {
  const s = useReport<TrendsResult>(project, report);
  if (s.error) return <div className="empty error">{s.error}</div>;
  if (!s.data) return <div className="empty">{s.loading ? "Loading…" : ""}</div>;
  const rows = s.data.series.slice(0, 8);
  const total = rows.reduce((a, r) => a + r.total, 0) || 1;
  if (!rows.length) return <div className="empty">No events in this range.</div>;
  return (
    <table className="data top-events">
      <thead><tr><th>Event</th><th>Count</th><th>vs previous</th><th aria-label="Share" /></tr></thead>
      <tbody>
        {rows.map((r) => (
          <tr key={r.group}>
            <td>{r.group}</td>
            <td>{fmt(r.total)}</td>
            <td><Delta now={r.total} prev={r.prev_total} /></td>
            <td className="share"><div><i style={{ width: pct(r.total / total) }} /></div></td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

export function Overview({ project, explore }: { project: string; explore: (r: Report) => void }) {
  const [range, setRange] = useState<Preset>("30d");
  const b = useMemo(() => boards(range), [range]);
  const active = useReport<ActiveResult>(project, b.active);
  const retention = useReport<RetentionCohort[]>(project, b.retention);

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Overview</h1>
          <div className="muted small" style={{ marginTop: 4 }}>The core product KPIs. People are identity-stitched: anonymous activity counts toward the user it later signs in as.</div>
        </div>
        <RangePicker value={range} onChange={setRange} align="right" />
      </div>

      {active.error && <div className="card empty error">{active.error}</div>}
      {active.data ? <ActiveTiles s={active.data.summary} prev={active.data.previous} /> : <div className="tiles skeleton" aria-busy="true" />}

      <div className="grid">
        <Card title="Active users" sub="Daily, and rolling 7 and 30 days" onOpen={() => explore(b.active)} wide>
          {active.data ? <ActiveChart data={active.data} compact /> : <div className="empty">Loading…</div>}
        </Card>
        <Card title="New users" sub="People seen for the first time ever" onOpen={() => explore(b.active)}>
          {active.data ? <ActiveChart data={active.data} compact show="new" /> : <div className="empty">Loading…</div>}
        </Card>
        <Card title="Stickiness" sub="DAU ÷ MAU: share of monthly users active on a given day" onOpen={() => explore(b.active)}>
          {active.data ? <ActiveChart data={active.data} compact show="stickiness" /> : <div className="empty">Loading…</div>}
        </Card>
        <Card title="Top events" sub="Volume, with change against the previous period" onOpen={() => explore(b.topEvents)}>
          <TopEvents project={project} report={b.topEvents} />
        </Card>
        <Card title="People by platform" sub="Unique people per day" onOpen={() => explore(b.platforms)}>
          <ReportView project={project} report={b.platforms} compact />
        </Card>
        <Card title="New-user retention" sub={`Share of new people active again, by ${b.retention.retention.period}`} onOpen={() => explore(b.retention)} wide>
          {retention.error ? <div className="empty error">{retention.error}</div>
            : retention.data ? <RetentionGrid cohorts={retention.data} period={b.retention.retention.period} /> : <div className="empty">Loading…</div>}
        </Card>
      </div>
    </>
  );
}
