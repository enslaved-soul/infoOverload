import { useMemo, useState } from "react";
import { Bar, BarChart, CartesianGrid, Line, LineChart, ReferenceLine, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import type { ExperimentResult, FrequencyResult, Granularity, LeaderRow, LifecycleResult, SessionsResult } from "../types";
import { useColorFor } from "../theme";
import { noteLines, noteMarks, useNotes } from "./Notes";
import { Delta, Key, Tile, Tip, bucketLabel, duration, fmt, pct, type Paint } from "./Charts";

const axis = { tickLine: false, axisLine: false, tick: { fill: "var(--text-2)", fontSize: 11 } } as const;

type TipArgs = { active?: boolean; label?: string; payload?: { name: string; value: number; color: string }[] };
/** Lifecycle draws dormant people below zero; the tooltip shows the count. */
const AbsTip = ({ payload, ...rest }: TipArgs) => <Tip {...rest} payload={payload?.map((p) => ({ ...p, value: Math.abs(p.value) }))} />;
const unitTip = (unit: string) => ({ label, ...rest }: TipArgs) => <Tip {...rest} label={`${label} ${unit}`} />;

// ---- breakdown ranking ----

type SortKey = "group" | "value" | "events" | "people" | "avg" | "change";

/**
 * Every value of a breakdown, ranked: the "which video is watched most" view. `perPerson` adds the metric per
 * person (meaningful for counts and sums, not for averages or unique counts).
 */
export function Leaderboard({ rows, more, valueLabel, perPerson, groupLabel, compact }: {
  rows: LeaderRow[]; more?: boolean; valueLabel: string; perPerson: boolean; groupLabel: string; compact?: boolean;
}) {
  const [q, setQ] = useState("");
  const [sort, setSort] = useState<{ key: SortKey; desc: boolean }>({ key: "value", desc: true });
  const total = rows.reduce((a, r) => a + r.value, 0);
  const withPrev = rows.some((r) => r.prev !== undefined);
  const keyOf = (r: LeaderRow, k: SortKey): number | string => {
    switch (k) {
      case "group": return r.group.toLowerCase();
      case "avg": return r.people ? r.value / r.people : 0;
      case "change": return r.prev ? (r.value - r.prev) / r.prev : r.value > 0 ? Infinity : 0;
      default: return r[k];
    }
  };
  const shown = useMemo(() => {
    const needle = q.trim().toLowerCase();
    const list = rows.map((r, i) => ({ r, rank: i + 1 })).filter(({ r }) => !needle || r.group.toLowerCase().includes(needle));
    return list.sort((a, b) => {
      const x = keyOf(a.r, sort.key), y = keyOf(b.r, sort.key);
      const c = x < y ? -1 : x > y ? 1 : 0;
      return sort.desc ? -c : c;
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rows, q, sort]);
  const th = (k: SortKey, label: string, hint?: string) => (
    <th aria-sort={sort.key === k ? (sort.desc ? "descending" : "ascending") : "none"} title={hint}>
      <button className="sort" onClick={() => setSort({ key: k, desc: sort.key === k ? !sort.desc : k !== "group" })}>
        {label}{sort.key === k ? (sort.desc ? " ▾" : " ▴") : ""}
      </button>
    </th>
  );
  if (!rows.length) return <div className="empty">No matching events in this range.</div>;
  return (
    <div>
      {!compact && <div className="toolbar">
        <input type="search" placeholder={`Search ${groupLabel}…`} value={q} onChange={(e) => setQ(e.target.value)} aria-label={`Search ${groupLabel}`} />
        <span className="muted small">{fmt(rows.length)}{more ? "+" : ""} values{more ? " (the top 500 are listed)" : ""}</span>
      </div>}
      <div className="scroll-x">
        <table className="data ranking">
          <thead>
            <tr>
              <th className="num">#</th>{th("group", groupLabel)}{th("value", valueLabel)}
              <th title="Share of the total">Share</th>
              {perPerson && th("avg", "Per person", `${valueLabel} divided by people`)}
              {th("people", "People", "Distinct people")}{th("events", "Events")}
              {withPrev && th("change", "Change", "Against the previous period of the same length")}
            </tr>
          </thead>
          <tbody>
            {shown.map(({ r, rank }) => (
              <tr key={r.group}>
                <td className="num muted">{rank}</td>
                <td className="grp" title={r.group}>{r.group}</td>
                <td><b>{fmt(r.value)}</b></td>
                <td>
                  <div className="cov" title={pct(total ? r.value / total : 0)}>
                    <div><i style={{ width: `${Math.max(total ? (r.value / total) * 100 : 0, 1)}%` }} /></div>
                    <span>{pct(total ? r.value / total : 0, 1)}</span>
                  </div>
                </td>
                {perPerson && <td>{fmt(r.people ? Math.round((r.value / r.people) * 100) / 100 : 0)}</td>}
                <td>{fmt(r.people)}</td>
                <td>{fmt(r.events)}</td>
                {withPrev && <td><Delta now={r.value} prev={r.prev} /></td>}
              </tr>
            ))}
            {shown.length === 0 && <tr><td colSpan={8} className="muted" style={{ textAlign: "center" }}>Nothing matches “{q}”.</td></tr>}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// ---- lifecycle ----

const LIFECYCLE = [
  { key: "new", label: "New", slot: 2, hint: "First time ever" },
  { key: "returning", label: "Returning", slot: 0, hint: "Also active the period before" },
  { key: "resurrected", label: "Resurrected", slot: 3, hint: "Back after at least one quiet period" },
  { key: "dormant", label: "Dormant", slot: 1, hint: "Active the period before, not this one (drawn below zero)" },
] as const;

export function LifecycleChart({ data, compact, colors: picks, onColor }: { data: LifecycleResult; compact?: boolean } & Paint) {
  const colorFor = useColorFor(picks);
  const rows = data.points.map((p) => ({
    label: bucketLabel(p.bucket, data.period), New: p.new, Returning: p.returning, Resurrected: p.resurrected, Dormant: -p.dormant,
  }));
  const marks = noteMarks(useNotes(), data.points.map((p) => p.bucket), rows.map((r) => r.label));
  const sum = (k: "new" | "returning" | "resurrected" | "dormant") => data.points.reduce((a, p) => a + p[k], 0);
  const empty = data.points.every((p) => !p.new && !p.returning && !p.resurrected && !p.dormant);
  return (
    <div>
      {!compact && (
        <div className="tiles">
          <Tile label="Quick ratio" hint="(new + resurrected) ÷ dormant: above 1 the active base is growing" value={data.quick_ratio ?? 0}
            format={(n) => (data.quick_ratio === undefined ? "–" : n.toFixed(2))} />
          {LIFECYCLE.map((l) => <Tile key={l.key} label={l.label} hint={l.hint} value={sum(l.key)} color={colorFor(l.key, l.slot)} />)}
        </div>
      )}
      {empty && <div className="muted small">No activity in this range.</div>}
      <div className={compact ? "chart-wrap sm" : "chart-wrap"}>
        <ResponsiveContainer width="100%" height="100%">
          <BarChart data={rows} stackOffset="sign" margin={{ top: 8, right: 8, bottom: 0, left: -8 }}>
            <CartesianGrid vertical={false} stroke="var(--grid)" />
            <XAxis dataKey="label" {...axis} minTickGap={24} />
            <YAxis {...axis} allowDecimals={false} tickFormatter={(v: number) => fmt(Math.abs(v))} />
            <ReferenceLine y={0} stroke="var(--text-3)" />
            <Tooltip content={<AbsTip />} cursor={{ fill: "var(--surface-2)" }} />
            {noteLines(marks)}
            {LIFECYCLE.map((l) => (
              <Bar key={l.key} dataKey={l.label} stackId="a" fill={colorFor(l.key, l.slot)} stroke="var(--surface)" strokeWidth={1} maxBarSize={36} isAnimationActive={false} />
            ))}
          </BarChart>
        </ResponsiveContainer>
      </div>
      <ul className="legend">
        {LIFECYCLE.map((l) => <Key key={l.key} name={l.label} k={l.key} color={colorFor(l.key, l.slot)} colors={picks} onColor={onColor}>{l.label} <span className="muted">· {l.hint.toLowerCase()}</span></Key>)}
      </ul>
    </div>
  );
}

// ---- frequency ----

export function FrequencyChart({ data, compact, colors: picks, onColor }: { data: FrequencyResult; compact?: boolean } & Paint) {
  const colorFor = useColorFor(picks);
  const color = colorFor("people", 0);
  const unit = data.measure === "days" ? "days" : "times";
  const rows = data.buckets.map((b) => ({ label: b.label, People: b.people }));
  const FreqTip = useMemo(() => unitTip(unit), [unit]);
  return (
    <div>
      {!compact && (
        <div className="tiles">
          <Tile label="People" value={data.people} />
          <Tile label={`Average ${unit}`} value={Math.round(data.average * 100) / 100} />
          <Tile label={`Median ${unit}`} value={data.median} />
          {data.measure === "days" && <Tile label="Days in range" value={data.days} />}
        </div>
      )}
      {data.people === 0 && <div className="muted small">No matching events in this range.</div>}
      <div className={compact ? "chart-wrap sm" : "chart-wrap"}>
        <ResponsiveContainer width="100%" height="100%">
          <BarChart data={rows} margin={{ top: 8, right: 8, bottom: 0, left: -8 }}>
            <CartesianGrid vertical={false} stroke="var(--grid)" />
            <XAxis dataKey="label" {...axis} interval="preserveStartEnd" />
            <YAxis {...axis} allowDecimals={false} />
            <Tooltip content={<FreqTip />} cursor={{ fill: "var(--surface-2)" }} />
            <Bar dataKey="People" fill={color} radius={[4, 4, 0, 0]} maxBarSize={36} isAnimationActive={false} />
          </BarChart>
        </ResponsiveContainer>
      </div>
      <ul className="legend">
        <Key name="People" k="people" color={color} colors={picks} onColor={onColor}>
          People by {data.measure === "days" ? "how many days they did it" : "how many times they did it"}
        </Key>
      </ul>
    </div>
  );
}

// ---- sessions ----

export function SessionsView({ data, granularity, entryLabel, compact, colors: picks, onColor }: {
  data: SessionsResult; granularity: Granularity; entryLabel: string; compact?: boolean;
} & Paint) {
  const colorFor = useColorFor(picks);
  const s = data.summary, p = data.previous;
  const color = colorFor("sessions", 0);
  const rows = data.points.map((x) => ({ label: bucketLabel(x.bucket, granularity), Sessions: x.sessions }));
  const marks = noteMarks(useNotes(), data.points.map((x) => x.bucket), rows.map((r) => r.label));
  const ends = (title: string, list: SessionsResult["entries"]) => (
    <div className="card flat" style={{ minWidth: 0 }}>
      <h3 style={{ marginBottom: 6 }}>{title}</h3>
      {list.length === 0 ? <p className="muted small">None.</p> : (
        <table className="data kv">
          <thead><tr><th>{entryLabel}</th><th>Sessions</th><th title="Sessions with a single event">Bounce</th></tr></thead>
          <tbody>
            {list.map((e) => (
              <tr key={e.name}>
                <td className="grp" title={e.name}>{e.name}</td>
                <td>{fmt(e.sessions)} <span className="muted small">{pct(s.sessions ? e.sessions / s.sessions : 0, 0)}</span></td>
                <td>{pct(e.bounce_rate, 0)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
  return (
    <div>
      <div className="tiles">
        <Tile label="Sessions" value={s.sessions} prev={p?.sessions} color={compact ? undefined : color} />
        {!compact && <>
          <Tile label="Median length" value={s.median_seconds} prev={p?.median_seconds} format={duration} />
          <Tile label="Average length" value={s.avg_seconds} prev={p?.avg_seconds} format={duration} />
          <Tile label="Events per session" value={Math.round(s.events_per_session * 10) / 10} prev={p ? Math.round(p.events_per_session * 10) / 10 : undefined} />
          <div className="tile">
            <div className="tile-label" title="Sessions with a single event">Bounce rate</div>
            <div className="tile-value">{pct(s.bounce_rate)}</div>
            <Delta now={s.bounce_rate} prev={p?.bounce_rate} invert />
          </div>
        </>}
      </div>
      {s.sessions === 0 && <div className="muted small">No sessions in this range. Sessions need a session_id, which the SDKs send.</div>}
      <div className={compact ? "chart-wrap sm" : "chart-wrap"}>
        <ResponsiveContainer width="100%" height="100%">
          <LineChart data={rows} margin={{ top: 8, right: 8, bottom: 0, left: -8 }}>
            <CartesianGrid vertical={false} stroke="var(--grid)" />
            <XAxis dataKey="label" {...axis} minTickGap={24} />
            <YAxis {...axis} allowDecimals={false} />
            <Tooltip content={<Tip />} cursor={{ stroke: "var(--text-3)", strokeDasharray: "3 3" }} />
            {noteLines(marks)}
            <Line type="linear" dataKey="Sessions" stroke={color} strokeWidth={2} dot={rows.length <= 14 ? { r: 3, strokeWidth: 0, fill: color } : false} isAnimationActive={false} />
          </LineChart>
        </ResponsiveContainer>
      </div>
      {onColor && <ul className="legend"><Key name="Sessions" k="sessions" color={color} colors={picks} onColor={onColor}>Sessions started</Key></ul>}
      {!compact && <div className="grid-2" style={{ marginTop: 14 }}>{ends("Sessions start with", data.entries)}{ends("Sessions end with", data.exits)}</div>}
    </div>
  );
}

// ---- experiments ----

export function ExperimentView({ data, conversion, compact }: { data: ExperimentResult; conversion: string; compact?: boolean }) {
  if (!data.variants.length) {
    return <div className="empty">Nobody was exposed in this range. Check the exposure event and that it carries the variant property.</div>;
  }
  const hi = Math.max(...data.variants.map((v) => v.rate_high), 0.0001);
  const best = data.variants.find((v) => v.variant === data.winner);
  const losers = data.variants.filter((v) => v.significant && v.variant !== data.control && v.rate < (data.variants[0]?.rate ?? 0));
  const verdict = best
    ? <><b>{best.variant}</b> beats <b>{data.control}</b>: {best.lift! > 0 ? "+" : ""}{pct(best.lift!)} {conversion} rate (p = {best.p_value!.toPrecision(2)}).</>
    : losers.length
      ? <><b>{losers.map((l) => l.variant).join(", ")}</b> converts worse than <b>{data.control}</b>.</>
      : <>No significant difference from <b>{data.control}</b> yet. Keep the test running, or accept that the change makes little difference.</>;
  return (
    <div>
      <p className={`verdict ${best ? "good" : losers.length ? "bad" : ""}`} role="status">{verdict}</p>
      <div className="scroll-x">
        <table className="data experiment">
          <thead>
            <tr>
              <th>Variant</th><th>People</th><th>Converted</th><th>Rate</th>
              {!compact && <th style={{ minWidth: 160 }} title="95% confidence interval of the rate">Range (95%)</th>}
              <th>Lift</th><th title="Chance of a difference this big if the variants were really the same">p-value</th>
            </tr>
          </thead>
          <tbody>
            {data.variants.map((v) => {
              const control = v.variant === data.control;
              return (
                <tr key={v.variant}>
                  <td className="grp">{v.variant}{control && <span className="chip">control</span>}</td>
                  <td>{fmt(v.exposed)}</td>
                  <td>{fmt(v.converted)}</td>
                  <td><b>{pct(v.rate)}</b></td>
                  {!compact && (
                    <td>
                      <div className="ci" title={`${pct(v.rate_low)} to ${pct(v.rate_high)}`}>
                        <i className="range" style={{ left: `${(v.rate_low / hi) * 100}%`, width: `${Math.max(((v.rate_high - v.rate_low) / hi) * 100, 0.5)}%` }} />
                        <i className="mid" style={{ left: `${(v.rate / hi) * 100}%` }} />
                      </div>
                      <span className="muted small">{pct(v.rate_low)} – {pct(v.rate_high)}</span>
                    </td>
                  )}
                  <td>{control ? <span className="muted">–</span> : v.lift === undefined ? "–" : <span className={v.significant ? (v.lift > 0 ? "delta up" : "delta down") : ""}>{v.lift > 0 ? "+" : ""}{pct(v.lift)}</span>}</td>
                  <td>{control ? <span className="muted">–</span> : <>{v.p_value!.toPrecision(2)}{v.significant && <span className="chip">significant</span>}</>}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      {!compact && (
        <p className="muted small" style={{ marginBottom: 0 }}>
          Each person counts once, in the variant they saw first; they converted if they did {conversion} after that. Significant means p &lt; 0.05 against the
          control (a two-proportion z-test). Checking many times while a test runs makes a false “win” more likely; decide the sample size up front.
        </p>
      )}
    </div>
  );
}
