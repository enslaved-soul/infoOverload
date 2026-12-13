import { useMemo, useState } from "react";
import { Bar, BarChart, CartesianGrid, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import type { ActiveResult, ActiveSummary, FunnelResult, FunnelStep, Granularity, RetentionCohort, Series, TrendsResult, TrendsView } from "../types";
import { Leaderboard } from "./Analysis";
import { getZone } from "../zone";
import { noteLines, noteMarks, useNotes } from "./Notes";
import { FUNNEL_SLOT, RETENTION_SLOT, inkOn, mixWithSurface, useColorFor, useDark, type ColorMap, type OnColor } from "../theme";
import { ColorPick } from "./ColorPick";

/** Integers with separators; fractions with up to 2 decimals (averages, ratios, formulas). */
export const fmt = (n: number) => (Number.isInteger(n) ? n.toLocaleString() : n.toLocaleString(undefined, { maximumFractionDigits: 2 }));
export const pct = (n: number, digits = 1) => `${(n * 100).toFixed(digits)}%`;
/** 45s, 12m, 3h 5m, 2d 4h */
export function duration(sec: number): string {
  if (sec < 60) return `${Math.round(sec)}s`;
  if (sec < 3600) return `${Math.round(sec / 60)}m`;
  if (sec < 86400) { const h = Math.floor(sec / 3600), m = Math.round((sec % 3600) / 60); return m ? `${h}h ${m}m` : `${h}h`; }
  const d = Math.floor(sec / 86400), h = Math.round((sec % 86400) / 3600);
  return h ? `${d}d ${h}h` : `${d}d`;
}
const MAX_SHOWN = 8;

export function bucketLabel(iso: string, g: Granularity | "day" | "week" | "month", long = false): string {
  const d = new Date(iso);
  const o: Intl.DateTimeFormatOptions = { timeZone: getZone() };
  if (g === "minute") return d.toLocaleString(undefined, { ...o, month: long ? "short" : undefined, day: long ? "numeric" : undefined, hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  if (g === "hour") return d.toLocaleString(undefined, { ...o, month: "short", day: "numeric", hour: "numeric" });
  if (g === "month") return d.toLocaleDateString(undefined, { ...o, month: "short", year: long ? "numeric" : undefined });
  return d.toLocaleDateString(undefined, { ...o, month: "short", day: "numeric", year: long ? "numeric" : undefined });
}

/** "+12.5%" against the previous period; text and an arrow carry the direction, not colour alone. */
export function Delta({ now, prev, invert = false }: { now: number; prev?: number | null; invert?: boolean }) {
  if (prev === undefined || prev === null) return null;
  if (prev === 0) return <span className="delta flat">{now === 0 ? "no change" : "new"}</span>;
  const change = (now - prev) / prev;
  const good = invert ? change < 0 : change > 0;
  const cls = Math.abs(change) < 0.0005 ? "flat" : good ? "up" : "down";
  return <span className={`delta ${cls}`} title={`previous period: ${fmt(prev)}`}>{change > 0 ? "▲" : change < 0 ? "▼" : "■"} {Math.abs(change * 100).toFixed(1)}%</span>;
}

export function Tile({ label, value, prev, hint, format = fmt, color }: { label: string; value: number; prev?: number | null; hint?: string; format?: (n: number) => string; color?: string }) {
  return (
    <div className="tile">
      <div className="tile-label" title={hint ?? label}>{color && <i className="dot" style={{ background: color }} />}{label}</div>
      <div className="tile-value">{format(value)}</div>
      <Delta now={value} prev={prev} />
    </div>
  );
}

interface TipProps { active?: boolean; label?: string; payload?: { name: string; value: number; color: string; strokeDasharray?: string }[] }

export function Tip({ active, label, payload }: TipProps) {
  if (!active || !payload?.length) return null;
  return (
    <div className="tip">
      <div className="t">{label}</div>
      {payload.map((p) => (
        <div className="r" key={p.name}>
          <span><i style={{ background: p.color, opacity: p.strokeDasharray ? 0.5 : 1 }} />{p.name}</span>
          <b>{fmt(p.value)}</b>
        </div>
      ))}
    </div>
  );
}

const PREV = " (previous)";

/** Which colour a trends series keeps: metrics by letter, breakdown values by name (so colour follows the value). */
export const seriesColorKey = (s: Series) => (s.group ? s.name : s.key);

/** One legend entry; with `onColor` its swatch opens the colour picker. */
export function Key({ name, k, color, colors, onColor, children }: { name: string; k: string; color: string; colors?: ColorMap; onColor?: OnColor; children?: React.ReactNode }) {
  return (
    <li>
      {onColor ? <ColorPick label={name} value={colors?.[k]} current={color} onPick={(c) => onColor(k, c)} /> : <i style={{ background: color }} />}
      {children ?? name}
    </li>
  );
}

export interface Paint { colors?: ColorMap; onColor?: OnColor }

/** With a breakdown, the ranking view lists every value (its labels come from the report). */
export interface Ranking { valueLabel: string; perPerson: boolean; groupLabel: string }

export function TrendChart({ data, granularity, compact, colors: picks, onColor, view: shownView, onView, ranking }: {
  data: TrendsResult; granularity: Granularity; compact?: boolean; view?: TrendsView; onView?: (v: TrendsView) => void; ranking?: Ranking;
} & Paint) {
  const colorFor = useColorFor(picks);
  const [ownView, setOwnView] = useState<TrendsView>("line");
  const view: TrendsView = shownView === "ranking" && !ranking ? "line" : shownView ?? ownView;
  const setView = (v: TrendsView) => (onView ? onView(v) : setOwnView(v));
  const views: TrendsView[] = ranking ? ["line", "bar", "table", "ranking"] : ["line", "bar", "table"];

  // With a formula, the formula is the answer: chart it alone; the metrics behind it stay in the tiles.
  const hasFormula = data.series.some((s) => s.key === "formula");
  const charted = hasFormula ? data.series.filter((s) => s.key === "formula") : data.series;
  const series = charted.slice(0, MAX_SHOWN);
  const hidden = charted.length - series.length + (data.truncated ? 1 : 0);
  const withPrev = series.length <= 3 && series.some((s) => s.prev_points);
  const names = series.map((s) => s.name || "Events");
  const colors = series.map((s, i) => colorFor(seriesColorKey(s), i));
  const tileColor = (s: Series) => { const i = series.indexOf(s); return i >= 0 && series.length > 1 ? colors[i] : undefined; };

  const rows = useMemo(
    () => (series[0]?.points ?? []).map((p, i) => {
      const row: Record<string, string | number> = { label: bucketLabel(p.bucket, granularity), iso: p.bucket };
      series.forEach((s, k) => {
        row[names[k]] = s.points[i]?.value ?? 0;
        if (withPrev && s.prev_points) row[names[k] + PREV] = s.prev_points[i] ?? 0;
      });
      return row;
    }),
    [series, names, granularity, withPrev],
  );
  const notes = useNotes();
  const marks = noteMarks(notes, rows.map((r) => String(r.iso)), rows.map((r) => String(r.label)));
  const allZero = series.every((s) => s.total === 0 && s.points.every((p) => p.value === 0));
  // One tile per metric (no breakdown), so a multi-metric report reads like a KPI row.
  const tiles: Series[] = data.series.filter((s) => !s.group).slice(0, 6);

  if (!data.series.length) return <div className="empty">No matching events in this range.</div>;
  const viewSwitch = (
    <div className="seg" role="group" aria-label="Chart view">
      {views.map((v) => (
        <button key={v} aria-pressed={view === v} onClick={() => setView(v)} title={v === "ranking" ? "Every breakdown value, ranked" : undefined}>{v[0].toUpperCase() + v.slice(1)}</button>
      ))}
    </div>
  );
  if (view === "ranking" && ranking) {
    const rows = data.leaderboard;
    return (
      <div>
        {!compact && <div className="toolbar"><span className="muted small">Ranked over the whole range.</span><span className="grow" />{viewSwitch}</div>}
        {!rows ? <div className="empty">Loading…</div>
          : <Leaderboard rows={compact ? rows.slice(0, 8) : rows} more={data.leaderboard_more} compact={compact} {...ranking} />}
      </div>
    );
  }
  return (
    <div>
      {!compact && tiles.length > 0 && (
        <div className="tiles">
          {tiles.map((s) => <Tile key={s.key + s.name} label={s.key === "formula" ? s.label : `${s.key} · ${s.label}`} value={s.total} prev={s.prev_total} color={tileColor(s)} />)}
        </div>
      )}
      {!compact && (
        <div className="toolbar">
          <span className="muted small">{tiles.length ? "Totals are for the whole range (unique counts are not summed across days)." : ""}</span>
          <span className="grow" />
          {viewSwitch}
        </div>
      )}
      {compact && tiles.length === 1 && (
        <div className="row" style={{ alignItems: "baseline", marginBottom: 4 }}>
          <span className="big sm">{fmt(tiles[0].total)}</span><Delta now={tiles[0].total} prev={tiles[0].prev_total} />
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
              <tr className="total-row"><td>Total for range</td>{series.map((s) => <td key={s.name}>{fmt(s.total)}</td>)}</tr>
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
                <YAxis tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} />
                <Tooltip content={<Tip />} cursor={{ fill: "var(--surface-2)" }} />
              {noteLines(marks)}
                {noteLines(marks)}
                {names.map((n, i) => (
                  <Bar key={n} dataKey={n} stackId={hasFormula || series.some((s) => s.key !== series[0].key) ? undefined : "a"} fill={colors[i]} stroke="var(--surface)" strokeWidth={1}
                    radius={[4, 4, 0, 0]} maxBarSize={36} isAnimationActive={false} />
                ))}
              </BarChart>
            ) : (
              <LineChart data={rows} margin={{ top: 8, right: 8, bottom: 0, left: -8 }}>
                <CartesianGrid vertical={false} stroke="var(--grid)" />
                <XAxis dataKey="label" tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} minTickGap={24} />
                <YAxis tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} />
                <Tooltip content={<Tip />} cursor={{ stroke: "var(--text-3)", strokeDasharray: "3 3" }} />
              {noteLines(marks)}
                {noteLines(marks)}
                {withPrev && names.map((n, i) => (
                  <Line key={n + PREV} type="linear" dataKey={n + PREV} stroke={colors[i]} strokeOpacity={0.45} strokeWidth={1.5} strokeDasharray="4 4" dot={false} isAnimationActive={false} />
                ))}
                {names.map((n, i) => (
                  <Line key={n} type="linear" dataKey={n} stroke={colors[i]} strokeWidth={2} dot={rows.length <= 14 ? { r: 3, strokeWidth: 0, fill: colors[i] } : false}
                    activeDot={{ r: 5, stroke: "var(--surface)", strokeWidth: 2 }} isAnimationActive={false} />
                ))}
              </LineChart>
            )}
          </ResponsiveContainer>
        </div>
      )}
      {(names.length > 1 || withPrev || onColor) && view !== "table" && (
        <ul className="legend">
          {names.map((n, i) => <Key key={n} name={n} k={seriesColorKey(series[i])} color={colors[i]} colors={picks} onColor={onColor} />)}
          {withPrev && <li><i className="dashed" />previous period</li>}
          {hidden > 0 && <li>+ more values not shown (top {MAX_SHOWN} by volume)</li>}
        </ul>
      )}
    </div>
  );
}

/** Opens the people behind a funnel number: who reached step `step` (1-based), or who stopped there. */
export type OnFunnelPeople = (step: number, mode: "reached" | "dropped", group?: string) => void;

function FunnelBars({ steps, colors: picks, onColor, onPeople }: { steps: FunnelStep[]; onPeople?: OnFunnelPeople } & Paint) {
  const colorFor = useColorFor(picks);
  return (
    <div className="funnel">
      {steps.map((s, i) => {
        const prev = i > 0 ? steps[i - 1].users : 0;
        const drop = i > 0 && prev > 0 ? 1 - s.users / prev : 0;
        const k = `step${i + 1}`, color = colorFor(k, FUNNEL_SLOT);
        return (
          <div className="step" key={i}>
            <div className="name" title={s.event_name}>
              {onColor && <ColorPick label={`step ${i + 1}`} value={picks?.[k]} current={color} onPick={(c) => onColor(k, c)} />}
              {i + 1}. {s.event_name}
            </div>
            <div className="bar" title={`${fmt(s.users)} users`}>
              <div style={{ width: `${Math.max(s.rate * 100, 0.5)}%`, background: color }} />
            </div>
            <div className="num">
              {onPeople && s.users > 0
                ? <button className="link strong" title="See these people" onClick={() => onPeople(i + 1, "reached")}>{fmt(s.users)}</button>
                : <b>{fmt(s.users)}</b>}
              <span className="muted"> · {pct(s.rate)}</span>
              {i > 0 && (
                <div className="muted small">
                  {onPeople && prev - s.users > 0
                    ? <button className="link" title="See who stopped at the previous step" onClick={() => onPeople(i, "dropped")}>{fmt(prev - s.users)} dropped</button>
                    : `${fmt(prev - s.users)} dropped`} (−{pct(drop)})
                </div>
              )}
              {s.median_seconds !== undefined && (
                <div className="muted small" title="Time from the previous step, for people who reached this one">
                  median {duration(s.median_seconds)}{s.p90_seconds !== undefined ? ` · p90 ${duration(s.p90_seconds)}` : ""}
                </div>
              )}
            </div>
          </div>
        );
      })}
    </div>
  );
}

export function FunnelChart({ data, colors, onColor, onPeople, compact }: { data: FunnelResult; onPeople?: OnFunnelPeople; compact?: boolean } & Paint) {
  const colorFor = useColorFor(colors);
  const steps = data.steps;
  if (steps.every((s) => s.users === 0)) return <div className="empty">No users completed the first step in this range.</div>;
  const overall = steps.length ? steps[steps.length - 1].rate : 0;
  return (
    <div>
      <div className="toolbar">
        <div>
          <div className="big">{pct(overall)}</div>
          <div className="muted small">
            overall conversion · {fmt(steps[0].users)} people started
            {data.median_seconds !== undefined && <> · median time to convert {duration(data.median_seconds)}</>}
          </div>
        </div>
      </div>
      <FunnelBars steps={steps} colors={colors} onColor={onColor} onPeople={onPeople} />
      {!compact && <FunnelOverTime data={data} color={colorFor("over_time", 0)} />}
      {data.breakdown && data.breakdown.length > 0 && (
        <div className="scroll-x" style={{ marginTop: 18 }}>
          <table className="data">
            <thead><tr><th>Breakdown</th><th>Started</th>{steps.slice(1).map((s, i) => <th key={i}>→ {s.event_name}</th>)}<th>Overall</th></tr></thead>
            <tbody>
              {data.breakdown.map((g) => (
                <tr key={g.group}>
                  <td>{g.group}</td><td>{fmt(g.steps[0].users)}</td>
                  {g.steps.slice(1).map((s, i) => <td key={i}>{fmt(s.users)} <span className="muted">({pct(s.rate, 0)})</span></td>)}
                  <td><b>{pct(g.steps[g.steps.length - 1].rate)}</b></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

/** Conversion rate of the people who started in each day or week. */
function FunnelOverTime({ data, color }: { data: FunnelResult; color: string }) {
  const pts = data.over_time ?? [];
  const notes = useNotes();
  if (pts.filter((p) => p.started > 0).length < 2) return null;
  const g = data.granularity ?? "day";
  const rows = pts.map((p) => ({ label: bucketLabel(p.bucket, g), "Conversion (%)": p.started ? Math.round(p.rate * 1000) / 10 : null, started: p.started, converted: p.converted }));
  const marks = noteMarks(notes, pts.map((p) => p.bucket), rows.map((r) => r.label));
  return (
    <div style={{ marginTop: 20 }}>
      <div className="label" style={{ marginBottom: 6 }}>Conversion by the {g} people started</div>
      <div className="chart-wrap sm">
        <ResponsiveContainer width="100%" height="100%">
          <LineChart data={rows} margin={{ top: 8, right: 8, bottom: 0, left: -8 }}>
            <CartesianGrid vertical={false} stroke="var(--grid)" />
            <XAxis dataKey="label" tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} minTickGap={24} />
            <YAxis tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} unit="%" />
            <Tooltip content={<FunnelTip />} cursor={{ stroke: "var(--text-3)", strokeDasharray: "3 3" }} />
            {noteLines(marks)}
            <Line type="linear" dataKey="Conversion (%)" stroke={color} strokeWidth={2} dot={rows.length <= 14 ? { r: 3, strokeWidth: 0, fill: color } : false}
              connectNulls activeDot={{ r: 5, stroke: "var(--surface)", strokeWidth: 2 }} isAnimationActive={false} />
          </LineChart>
        </ResponsiveContainer>
      </div>
    </div>
  );
}

function FunnelTip({ active, label, payload }: { active?: boolean; label?: string; payload?: { payload: { started: number; converted: number }; value: number }[] }) {
  if (!active || !payload?.length) return null;
  const p = payload[0];
  return (
    <div className="tip">
      <div className="t">{label}</div>
      <div className="r"><span>Converted</span><b>{p.value}%</b></div>
      <div className="r"><span>Started</span><b>{fmt(p.payload.started)}</b></div>
      <div className="r"><span>Finished</span><b>{fmt(p.payload.converted)}</b></div>
    </div>
  );
}

export function ActiveTiles({ s, prev }: { s: ActiveSummary; prev?: ActiveSummary }) {
  return (
    <div className="tiles">
      <Tile label="Active users" hint="Distinct people active in the range" value={s.active_users} prev={prev?.active_users} />
      <Tile label="Avg DAU" hint="Average daily active people" value={Math.round(s.avg_dau)} prev={prev ? Math.round(prev.avg_dau) : undefined} />
      <Tile label="WAU" hint="Distinct people in the 7 days ending on the last day" value={s.wau} prev={prev?.wau} />
      <Tile label="MAU" hint="Distinct people in the 30 days ending on the last day" value={s.mau} prev={prev?.mau} />
      <Tile label="Stickiness" hint="Average DAU / MAU: how many days a month people come back" value={s.stickiness} prev={prev?.stickiness} format={(n) => pct(n)} />
      <Tile label="New users" hint="People whose first-ever event was in the range" value={s.new_users} prev={prev?.new_users} />
    </div>
  );
}

const ACTIVE_SLOTS: Record<string, number> = { DAU: 0, WAU: 1, MAU: 2, Stickiness: 3, "New users": 2 };
const ACTIVE_NOTES: Record<string, string> = { DAU: " (daily)", WAU: " (rolling 7 days)", MAU: " (rolling 30 days)" };

export function ActiveChart({ data, compact, show = "active", colors: picks, onColor }: { data: ActiveResult; compact?: boolean; show?: "active" | "stickiness" | "new" } & Paint) {
  const colorFor = useColorFor(picks);
  const color = (n: string) => colorFor(n, ACTIVE_SLOTS[n]);
  const rows = data.points.map((p) => ({ label: bucketLabel(p.day, "day"), DAU: p.dau, WAU: p.wau, MAU: p.mau, Stickiness: Math.round(p.stickiness * 1000) / 10, "New users": p.new_users }));
  const marks = noteMarks(useNotes(), data.points.map((p) => p.day), rows.map((r) => r.label));
  const lines = show === "active" ? ["DAU", "WAU", "MAU"] : show === "stickiness" ? ["Stickiness"] : [];
  return (
    <div>
      {!compact && <ActiveTiles s={data.summary} prev={data.previous} />}
      <div className={compact ? "chart-wrap sm" : "chart-wrap"}>
        <ResponsiveContainer width="100%" height="100%">
          {show === "new" ? (
            <BarChart data={rows} margin={{ top: 8, right: 8, bottom: 0, left: -8 }}>
              <CartesianGrid vertical={false} stroke="var(--grid)" />
              <XAxis dataKey="label" tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} minTickGap={24} />
              <YAxis tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} allowDecimals={false} />
              <Tooltip content={<Tip />} cursor={{ fill: "var(--surface-2)" }} />
              {noteLines(marks)}
              <Bar dataKey="New users" fill={color("New users")} radius={[4, 4, 0, 0]} maxBarSize={28} isAnimationActive={false} />
            </BarChart>
          ) : (
            <LineChart data={rows} margin={{ top: 8, right: 8, bottom: 0, left: -8 }}>
              <CartesianGrid vertical={false} stroke="var(--grid)" />
              <XAxis dataKey="label" tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} minTickGap={24} />
              <YAxis tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} unit={show === "stickiness" ? "%" : undefined} />
              <Tooltip content={<Tip />} cursor={{ stroke: "var(--text-3)", strokeDasharray: "3 3" }} />
              {noteLines(marks)}
              {lines.map((n) => (
                <Line key={n} type="linear" dataKey={n} stroke={color(n)} strokeWidth={2} dot={false}
                  activeDot={{ r: 5, stroke: "var(--surface)", strokeWidth: 2 }} isAnimationActive={false} />
              ))}
            </LineChart>
          )}
        </ResponsiveContainer>
      </div>
      {(lines.length > 1 || onColor) && (
        <ul className="legend">
          {(show === "new" ? ["New users"] : lines).map((n) => <Key key={n} name={n} k={n} color={color(n)} colors={picks} onColor={onColor}>{n}{ACTIVE_NOTES[n] ?? ""}</Key>)}
        </ul>
      )}
    </div>
  );
}

export function RetentionGrid({ cohorts, period, colors: picks, onColor }: { cohorts: RetentionCohort[]; period: "day" | "week" | "month" } & Paint) {
  const dark = useDark();
  const base = useColorFor(picks)("retention", RETENTION_SLOT);
  if (!cohorts.length) return <div className="empty">No users started a cohort in this range.</div>;
  const n = cohorts[0].retained.length;
  const unit = period[0].toUpperCase() + period.slice(1);
  // Weighted average per period across cohorts that have reached it: the headline retention curve.
  const avg = Array.from({ length: n }, (_, i) => {
    let kept = 0, size = 0;
    cohorts.forEach((c) => { const v = c.retained[i]; if (v !== null && v !== undefined) { kept += v; size += c.size; } });
    return size ? kept / size : null;
  });
  const total = cohorts.reduce((a, c) => a + c.size, 0);
  const cell = (rate: number | null, title: string, key: number) => {
    if (rate === null) return <td key={key} className="na">–</td>;
    const bg = mixWithSurface(base, Math.min(Math.max(rate, 0), 1), dark);
    return <td key={key} title={title} style={{ background: bg, color: inkOn(bg) }}>{pct(rate, 0)}</td>;
  };
  return (
    <div>
    <div className="ret-scale">
      {onColor && <ColorPick label="the retention heatmap" value={picks?.retention} current={base} onPick={(c) => onColor("retention", c)} />}
      <span>0%</span><i style={{ background: `linear-gradient(90deg, ${mixWithSurface(base, 0, dark)}, ${base})` }} /><span>100% retained</span>
    </div>
    <div className="scroll-x">
      <table className="data ret">
        <thead>
          <tr><th>Cohort</th><th>Users</th>{Array.from({ length: n }, (_, i) => <th key={i} style={{ textAlign: "center" }}>{unit} {i}</th>)}</tr>
        </thead>
        <tbody>
          <tr className="total-row">
            <td>All cohorts</td><td style={{ textAlign: "right" }}>{fmt(total)}</td>
            {avg.map((r, i) => cell(r, "weighted average of cohorts that reached this period", i))}
          </tr>
          {cohorts.map((c) => (
            <tr key={c.cohort}>
              <td>{bucketLabel(c.cohort, period, true)}</td>
              <td style={{ textAlign: "right" }}>{fmt(c.size)}</td>
              {c.retained.map((v, i) => cell(v === null ? null : c.size ? v / c.size : 0, v === null ? "" : `${fmt(v)} of ${fmt(c.size)} users`, i))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
    </div>
  );
}
