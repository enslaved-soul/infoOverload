import { useEffect, useState } from "react";
import { api } from "../api";
import type { EventInfo, Filter, Op, Report } from "../types";

const COLUMNS = ["platform", "app_version", "os_version", "device_model", "event_type", "user_id"];
const OPS: [Op, string][] = [
  ["eq", "is"], ["neq", "is not"], ["contains", "contains"], ["not_contains", "doesn't contain"],
  ["gt", ">"], ["gte", "≥"], ["lt", "<"], ["lte", "≤"], ["set", "is set"], ["not_set", "not set"],
];

export const PRESETS: [Report["range"], string][] = [["24h", "Last 24 hours"], ["7d", "Last 7 days"], ["14d", "Last 14 days"], ["30d", "Last 30 days"], ["90d", "Last 90 days"]];

function EventSelect({ events, value, onChange, allLabel }: { events: EventInfo[]; value: string; onChange: (v: string) => void; allLabel?: string }) {
  const known = events.some((e) => e.name === value);
  return (
    <select value={value} onChange={(e) => onChange(e.target.value)}>
      {allLabel !== undefined ? <option value="">{allLabel}</option> : <option value="" disabled>Select event…</option>}
      {!known && value && <option value={value}>{value}</option>}
      {events.map((e) => <option key={e.name} value={e.name}>{e.name} ({e.count.toLocaleString()})</option>)}
    </select>
  );
}

function FilterRow({ project, event, f, props, onChange, onRemove }: {
  project: string; event: string; f: Filter; props: string[]; onChange: (f: Filter) => void; onRemove: () => void;
}) {
  const [values, setValues] = useState<string[]>([]);
  useEffect(() => {
    if (!f.field) return;
    let live = true;
    api.values(project, event, f.field).then((v) => live && setValues(v)).catch(() => live && setValues([]));
    return () => { live = false; };
  }, [project, event, f.field]);
  const listId = `vals-${f.field}`;
  const noValue = f.op === "set" || f.op === "not_set";
  return (
    <div className="filter">
      <select value={f.field} onChange={(e) => onChange({ ...f, field: e.target.value })} aria-label="Filter property">
        <option value="" disabled>Property…</option>
        <optgroup label="Context">{COLUMNS.map((c) => <option key={c} value={c}>{c}</option>)}</optgroup>
        <optgroup label="Event properties">{props.map((p) => <option key={p} value={`props.${p}`}>{p}</option>)}</optgroup>
      </select>
      <select value={f.op} onChange={(e) => onChange({ ...f, op: e.target.value as Op })} aria-label="Operator">
        {OPS.map(([o, l]) => <option key={o} value={o}>{l}</option>)}
      </select>
      <div className="full">
        {!noValue && <input list={listId} value={f.value} placeholder="value" onChange={(e) => onChange({ ...f, value: e.target.value })} aria-label="Filter value" />}
        <datalist id={listId}>{values.map((v) => <option key={v} value={v} />)}</datalist>
        <button className="btn ghost danger" onClick={onRemove} aria-label="Remove filter">✕</button>
      </div>
    </div>
  );
}

export function Builder({ project, report, onChange }: { project: string; report: Report; onChange: (r: Report) => void }) {
  const [events, setEvents] = useState<EventInfo[]>([]);
  const [props, setProps] = useState<string[]>([]);
  useEffect(() => {
    let live = true;
    api.events(project).then((e) => live && setEvents(e)).catch(() => live && setEvents([]));
    return () => { live = false; };
  }, [project]);
  const focusEvent = report.type === "trends" ? report.trends.event : report.type === "retention" ? report.retention.start_event : "";
  useEffect(() => {
    let live = true;
    api.properties(project, focusEvent).then((p) => live && setProps(p)).catch(() => live && setProps([]));
    return () => { live = false; };
  }, [project, focusEvent]);

  const set = (patch: Partial<Report>) => onChange({ ...report, ...patch });
  const t = report.trends, fn = report.funnel, rt = report.retention;
  const setT = (p: Partial<typeof t>) => set({ trends: { ...t, ...p } });

  return (
    <div className="card">
      <div className="field">
        <label>Report</label>
        <div className="seg" role="group" aria-label="Report type">
          {(["trends", "funnel", "retention"] as const).map((k) => (
            <button key={k} aria-pressed={report.type === k} onClick={() => set({ type: k })}>{k[0].toUpperCase() + k.slice(1)}</button>
          ))}
        </div>
      </div>

      {report.type === "trends" && (
        <>
          <div className="field"><label>Event</label><EventSelect events={events} value={t.event} onChange={(v) => setT({ event: v })} allLabel="All events" /></div>
          <div className="field">
            <label>Measure</label>
            <select value={t.measure} onChange={(e) => setT({ measure: e.target.value as typeof t.measure })}>
              <option value="total">Total events</option><option value="unique_users">Unique users</option>
            </select>
          </div>
          <div className="field">
            <label>Filters</label>
            {t.filters.map((f, i) => (
              <FilterRow key={i} project={project} event={t.event} f={f} props={props}
                onChange={(nf) => setT({ filters: t.filters.map((x, j) => (j === i ? nf : x)) })}
                onRemove={() => setT({ filters: t.filters.filter((_, j) => j !== i) })} />
            ))}
            <button className="btn" onClick={() => setT({ filters: [...t.filters, { field: "", op: "eq", value: "" }] })}>+ Add filter</button>
          </div>
          <div className="field">
            <label>Break down by</label>
            <select value={t.group_by} onChange={(e) => setT({ group_by: e.target.value })}>
              <option value="">Nothing</option>
              <optgroup label="Context">{COLUMNS.map((c) => <option key={c} value={c}>{c}</option>)}</optgroup>
              <optgroup label="Event properties">{props.map((p) => <option key={p} value={`props.${p}`}>{p}</option>)}</optgroup>
            </select>
          </div>
          <div className="field">
            <label>Interval</label>
            <select value={t.granularity} onChange={(e) => setT({ granularity: e.target.value as typeof t.granularity })}>
              <option value="hour">Hour</option><option value="day">Day</option><option value="week">Week</option><option value="month">Month</option>
            </select>
          </div>
        </>
      )}

      {report.type === "funnel" && (
        <>
          <div className="field">
            <label>Steps (in order)</label>
            {fn.steps.map((s, i) => (
              <div className="row" key={i} style={{ marginBottom: 8 }}>
                <span className="muted" style={{ width: 16 }}>{i + 1}</span>
                <div style={{ flex: 1 }}>
                  <EventSelect events={events} value={s} onChange={(v) => set({ funnel: { ...fn, steps: fn.steps.map((x, j) => (j === i ? v : x)) } })} />
                </div>
                {fn.steps.length > 2 && <button className="btn ghost danger" aria-label="Remove step" onClick={() => set({ funnel: { ...fn, steps: fn.steps.filter((_, j) => j !== i) } })}>✕</button>}
              </div>
            ))}
            {fn.steps.length < 8 && <button className="btn" onClick={() => set({ funnel: { ...fn, steps: [...fn.steps, ""] } })}>+ Add step</button>}
          </div>
          <div className="field">
            <label>Conversion window</label>
            <select value={fn.window_days} onChange={(e) => set({ funnel: { ...fn, window_days: Number(e.target.value) } })}>
              <option value={1}>1 day</option><option value={7}>7 days</option><option value={14}>14 days</option><option value={30}>30 days</option>
            </select>
          </div>
        </>
      )}

      {report.type === "retention" && (
        <>
          <div className="field"><label>Cohort starts with (first time in range)</label>
            <EventSelect events={events} value={rt.start_event} onChange={(v) => set({ retention: { ...rt, start_event: v } })} /></div>
          <div className="field"><label>Counts as returning</label>
            <EventSelect events={events} value={rt.return_event} onChange={(v) => set({ retention: { ...rt, return_event: v } })} /></div>
          <div className="field">
            <label>Period</label>
            <select value={rt.period} onChange={(e) => set({ retention: { ...rt, period: e.target.value as typeof rt.period } })}>
              <option value="day">Day</option><option value="week">Week</option><option value="month">Month</option>
            </select>
          </div>
          <div className="field">
            <label>Periods to show</label>
            <select value={rt.periods} onChange={(e) => set({ retention: { ...rt, periods: Number(e.target.value) } })}>
              {[3, 5, 7, 10, 14, 21, 30].map((n) => <option key={n} value={n}>{n}</option>)}
            </select>
          </div>
        </>
      )}

      <div className="field" style={{ marginBottom: 0 }}>
        <label>Date range</label>
        <select value={report.range} onChange={(e) => set({ range: e.target.value as Report["range"] })}>
          {PRESETS.map(([k, l]) => <option key={k} value={k}>{l}</option>)}
        </select>
      </div>
    </div>
  );
}
