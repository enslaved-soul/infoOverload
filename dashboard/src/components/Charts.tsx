import { useMemo, useState } from "react";
import { Bar, BarChart, CartesianGrid, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import type { FunnelStep, Granularity, RetentionCohort, TrendsResult } from "../types";
import { FUNNEL_DARK, FUNNEL_LIGHT, useDark, useSeriesColors } from "../theme";

const fmt = (n: number) => n.toLocaleString();
const MAX_SHOWN = 8;

export function bucketLabel(iso: string, g: Granularity | "day" | "week" | "month", long = false): string {
  const d = new Date(iso);
  const o: Intl.DateTimeFormatOptions = { timeZone: "UTC" };
  if (g === "hour") return d.toLocaleString(undefined, { ...o, month: "short", day: "numeric", hour: "numeric" });
  if (g === "month") return d.toLocaleDateString(undefined, { ...o, month: "short", year: long ? "numeric" : undefined });
  return d.toLocaleDateString(undefined, { ...o, month: "short", day: "numeric", year: long ? "numeric" : undefined });
}

interface TipProps { active?: boolean; label?: string; payload?: { name: string; value: number; color: string }[] }

function Tip({ active, label, payload }: TipProps) {
  if (!active || !payload?.length) return null;
  return (
    <div className="tip">
      <div className="t">{label}</div>
      {payload.map((p) => (
        <div className="r" key={p.name}>
          <span><i style={{ background: p.color }} />{p.name}</span>
          <b>{fmt(p.value)}</b>
        </div>
      ))}
    </div>
  );
}

export function TrendChart({ data, granularity, compact }: { data: TrendsResult; granularity: Granularity; compact?: boolean }) {
  const colors = useSeriesColors();
  const [view, setView] = useState<"line" | "bar" | "table">("line");

  // Fold series beyond the palette into one capped view; the legend says so.
  const series = data.series.slice(0, MAX_SHOWN);
  const hidden = data.series.length - series.length + (data.truncated ? 1 : 0);
  const rows = useMemo(
    () => (series[0]?.points ?? []).map((p, i) => {
      const row: Record<string, string | number> = { label: bucketLabel(p.bucket, granularity), iso: p.bucket };
      series.forEach((s) => { row[s.name || "Events"] = s.points[i]?.count ?? 0; });
      return row;
    }),
    [series, granularity],
  );
  const names = series.map((s) => s.name || "Events");
  const single = series.length === 1;
  const grandTotal = single ? series[0].total : 0;
  const allZero = series.every((s) => s.total === 0);

  return (
    <div>
      {!compact && (
        <div className="toolbar">
          {single && <div><div className="big">{fmt(grandTotal)}</div><div className="muted small">in period (sum of buckets)</div></div>}
          <span className="grow" />
          <div className="seg" role="group" aria-label="Chart view">
            {(["line", "bar", "table"] as const).map((v) => (
              <button key={v} aria-pressed={view === v} onClick={() => setView(v)}>{v[0].toUpperCase() + v.slice(1)}</button>
            ))}
          </div>
        </div>
      )}
      {allZero && <div className="muted small" style={{ marginBottom: 6 }}>No matching events in this range.</div>}
      {view === "table" && !compact ? (
        <div className="scroll-x">
          <table className="data">
            <thead><tr><th>Period</th>{names.map((n) => <th key={n}>{n}</th>)}</tr></thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.iso as string}><td>{r.label}</td>{names.map((n) => <td key={n}>{fmt(r[n] as number)}</td>)}</tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <div className={compact ? "chart-wrap sm" : "chart-wrap"}>
          <ResponsiveContainer width="100%" height="100%">
            {view === "bar" ? (
              <BarChart data={rows} margin={{ top: 8, right: 8, bottom: 0, left: -8 }}>
                <CartesianGrid vertical={false} stroke="var(--grid)" />
                <XAxis dataKey="label" tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} minTickGap={24} />
                <YAxis tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} allowDecimals={false} />
                <Tooltip content={<Tip />} cursor={{ fill: "var(--surface-2)" }} />
                {names.map((n, i) => (
                  <Bar key={n} dataKey={n} stackId="a" fill={colors[i]} stroke="var(--surface)" strokeWidth={1}
                    radius={i === names.length - 1 ? [4, 4, 0, 0] : 0} maxBarSize={36} isAnimationActive={false} />
                ))}
              </BarChart>
            ) : (
              <LineChart data={rows} margin={{ top: 8, right: 8, bottom: 0, left: -8 }}>
                <CartesianGrid vertical={false} stroke="var(--grid)" />
                <XAxis dataKey="label" tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} minTickGap={24} />
                <YAxis tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} allowDecimals={false} />
                <Tooltip content={<Tip />} cursor={{ stroke: "var(--text-3)", strokeDasharray: "3 3" }} />
                {names.map((n, i) => (
                  <Line key={n} type="linear" dataKey={n} stroke={colors[i]} strokeWidth={2} dot={rows.length <= 14 ? { r: 3, strokeWidth: 0, fill: colors[i] } : false}
                    activeDot={{ r: 5, stroke: "var(--surface)", strokeWidth: 2 }} isAnimationActive={false} />
                ))}
              </LineChart>
            )}
          </ResponsiveContainer>
        </div>
      )}
      {names.length > 1 && view !== "table" && (
        <ul className="legend">
          {names.map((n, i) => <li key={n}><i style={{ background: colors[i] }} />{n}</li>)}
          {hidden > 0 && <li>+ more values not shown (top {MAX_SHOWN} by volume)</li>}
        </ul>
      )}
    </div>
  );
}

export function FunnelChart({ steps }: { steps: FunnelStep[] }) {
  const dark = useDark();
  const ramp = dark ? FUNNEL_DARK : FUNNEL_LIGHT;
  if (steps.every((s) => s.users === 0)) return <div className="empty">No users completed the first step in this range.</div>;
  const overall = steps.length ? steps[steps.length - 1].rate : 0;
  return (
    <div>
      <div className="toolbar"><div><div className="big">{(overall * 100).toFixed(1)}%</div><div className="muted small">overall conversion</div></div></div>
      <div className="funnel">
        {steps.map((s, i) => {
          const prev = i > 0 ? steps[i - 1].users : 0;
          const drop = i > 0 && prev > 0 ? 1 - s.users / prev : 0;
          return (
            <div className="step" key={i}>
              <div className="name" title={s.event_name}>{i + 1}. {s.event_name}</div>
              <div className="bar" title={`${fmt(s.users)} users`}>
                <div style={{ width: `${Math.max(s.rate * 100, 0.5)}%`, background: ramp[Math.min(i, ramp.length - 1)] }} />
              </div>
              <div className="num">
                <b>{fmt(s.users)}</b> <span className="muted">· {(s.rate * 100).toFixed(1)}%</span>
                {i > 0 && <div className="muted small">−{(drop * 100).toFixed(1)}% from prev</div>}
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}

export function RetentionGrid({ cohorts, period }: { cohorts: RetentionCohort[]; period: "day" | "week" | "month" }) {
  if (!cohorts.length) return <div className="empty">No users fired the start event in this range.</div>;
  const n = cohorts[0].retained.length;
  const unit = period[0].toUpperCase() + period.slice(1);
  return (
    <div className="scroll-x">
      <table className="data ret">
        <thead>
          <tr><th>Cohort</th><th>Users</th>{Array.from({ length: n }, (_, i) => <th key={i} style={{ textAlign: "center" }}>{unit} {i}</th>)}</tr>
        </thead>
        <tbody>
          {cohorts.map((c) => (
            <tr key={c.cohort}>
              <td>{bucketLabel(c.cohort, period, true)}</td>
              <td style={{ textAlign: "right" }}>{fmt(c.size)}</td>
              {c.retained.map((v, i) => {
                if (v === null) return <td key={i} className="na">–</td>;
                const rate = c.size ? v / c.size : 0;
                // Single-hue sequential: alpha of the accent over the surface; ink flips once the cell is dark enough.
                return (
                  <td key={i} title={`${fmt(v)} of ${fmt(c.size)} users`}
                    style={{ background: `color-mix(in srgb, var(--accent) ${Math.round(rate * 100)}%, var(--surface))`, color: rate > 0.5 ? "#fff" : "var(--text)" }}>
                    {(rate * 100).toFixed(0)}%
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
