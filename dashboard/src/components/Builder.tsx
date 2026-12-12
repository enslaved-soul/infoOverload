import { useEffect, useState } from "react";
import { api } from "../api";
import { useColorFor } from "../theme";
import { ColorPick } from "./ColorPick";
import { PROPERTY_MEASURES, newMetric, withColor, type Cohort, type EventInfo, type Filter, type Measure, type Metric, type Op, type Report, type ReportType } from "../types";

export const COLUMNS = ["platform", "app_version", "os_version", "device_model", "event_type", "user_id"];
const OPS: [Op, string][] = [
  ["eq", "is"], ["neq", "is not"], ["contains", "contains"], ["not_contains", "doesn't contain"],
  ["gt", ">"], ["gte", "≥"], ["lt", "<"], ["lte", "≤"], ["set", "is set"], ["not_set", "not set"],
];
const MEASURES: { group: string; items: [Measure, string][] }[] = [
  { group: "Counts", items: [["total", "Total events"], ["unique_users", "Unique users"], ["per_user", "Events per user"], ["sessions", "Sessions"]] },
  { group: "Property value", items: [["sum", "Sum of…"], ["avg", "Average of…"], ["median", "Median of…"], ["p90", "90th percentile of…"], ["p99", "99th percentile of…"], ["min", "Minimum of…"], ["max", "Maximum of…"]] },
];
const LETTERS = "ABCDE";

export const PRESETS: [Report["range"], string][] = [["24h", "Last 24 hours"], ["7d", "Last 7 days"], ["14d", "Last 14 days"], ["30d", "Last 30 days"], ["90d", "Last 90 days"]];
const TYPES: [ReportType, string][] = [["trends", "Trends"], ["funnel", "Funnels"], ["retention", "Retention"], ["flows", "Flows"], ["active", "Active users"]];

/** Event names and saved cohorts for a project, loaded once per builder. */
export function useProjectMeta(project: string) {
  const [events, setEvents] = useState<EventInfo[]>([]);
  const [cohorts, setCohorts] = useState<Cohort[]>([]);
  useEffect(() => {
    let live = true;
    api.events(project).then((e) => live && setEvents(e)).catch(() => live && setEvents([]));
    api.cohorts(project).then((c) => live && setCohorts(c)).catch(() => live && setCohorts([]));
    return () => { live = false; };
  }, [project]);
  return { events, cohorts };
}

// Person-property keys change rarely; one request per project per minute is plenty for every picker on a page.
const personPropsCache = new Map<string, { at: number; keys: Promise<string[]> }>();

/** Keys of the project's person properties (whatever the app sends as identify traits). */
export function usePersonProps(project: string) {
  const [keys, setKeys] = useState<string[]>([]);
  useEffect(() => {
    let live = true;
    let c = personPropsCache.get(project);
    if (!c || Date.now() - c.at > 60_000) {
      c = { at: Date.now(), keys: api.personProperties(project).then((ps) => ps.map((p) => p.key)).catch(() => []) };
      personPropsCache.set(project, c);
    }
    c.keys.then((k) => live && setKeys(k));
    return () => { live = false; };
  }, [project]);
  return keys;
}

function useProps(project: string, event: string) {
  const [props, setProps] = useState<string[]>([]);
  useEffect(() => {
    let live = true;
    api.properties(project, event).then((p) => live && setProps(p)).catch(() => live && setProps([]));
    return () => { live = false; };
  }, [project, event]);
  return props;
}

export function EventSelect({ events, value, onChange, allLabel, label }: { events: EventInfo[]; value: string; onChange: (v: string) => void; allLabel?: string; label?: string }) {
  const known = events.some((e) => e.name === value);
  return (
    <select value={value} onChange={(e) => onChange(e.target.value)} aria-label={label ?? "Event"}>
      {allLabel !== undefined ? <option value="">{allLabel}</option> : <option value="" disabled>Select event…</option>}
      {!known && value && <option value={value}>{value}</option>}
      {events.map((e) => <option key={e.name} value={e.name}>{e.name} ({e.count.toLocaleString()})</option>)}
    </select>
  );
}

function FieldOptions({ props, personProps, withEventName, personOnly }: { props: string[]; personProps: string[]; withEventName?: boolean; personOnly?: boolean }) {
  const person = personProps.length > 0 && <optgroup label="Person properties">{personProps.map((p) => <option key={p} value={`user.${p}`}>{p}</option>)}</optgroup>;
  if (personOnly) return <>{person}</>;
  return (
    <>
      <optgroup label="Context">
        {withEventName && <option value="event_name">event name</option>}
        {COLUMNS.map((c) => <option key={c} value={c}>{c}</option>)}
      </optgroup>
      <optgroup label="Event properties">{props.map((p) => <option key={p} value={`props.${p}`}>{p}</option>)}</optgroup>
      {person}
    </>
  );
}

export function FilterRow({ project, event, f, props, personProps, personOnly, cohorts, onChange, onRemove }: {
  project: string; event: string; f: Filter; props: string[]; personProps: string[]; personOnly?: boolean; cohorts?: Cohort[];
  onChange: (f: Filter) => void; onRemove: () => void;
}) {
  const [values, setValues] = useState<string[]>([]);
  const isCohort = f.field === "cohort";
  useEffect(() => {
    if (!f.field || isCohort) return;
    let live = true;
    api.values(project, event, f.field).then((v) => live && setValues(v)).catch(() => live && setValues([]));
    return () => { live = false; };
  }, [project, event, f.field, isCohort]);
  const listId = `vals-${f.field}`;
  const noValue = f.op === "set" || f.op === "not_set";
  const fieldValue = isCohort ? `cohort:${f.value}` : f.field;
  const pickField = (v: string) => {
    if (v.startsWith("cohort:")) onChange({ field: "cohort", op: "in", value: v.slice(7) });
    else onChange({ field: v, op: isCohort ? "eq" : f.op, value: isCohort ? "" : f.value });
  };
  return (
    <div className="filter">
      <select value={fieldValue} onChange={(e) => pickField(e.target.value)} aria-label="Filter property">
        <option value="" disabled>Property…</option>
        <FieldOptions props={props} personProps={personProps} personOnly={personOnly} withEventName />
        {cohorts && cohorts.length > 0 && <optgroup label="Users in cohort">{cohorts.map((c) => <option key={c.id} value={`cohort:${c.id}`}>{c.name}</option>)}</optgroup>}
      </select>
      {isCohort ? (
        <select value={f.op} onChange={(e) => onChange({ ...f, op: e.target.value as Op })} aria-label="Operator">
          <option value="in">in</option><option value="not_in">not in</option>
        </select>
      ) : (
        <select value={f.op} onChange={(e) => onChange({ ...f, op: e.target.value as Op })} aria-label="Operator">
          {OPS.map(([o, l]) => <option key={o} value={o}>{l}</option>)}
        </select>
      )}
      <div className="full">
        {!noValue && !isCohort && <input list={listId} value={f.value} placeholder="value" onChange={(e) => onChange({ ...f, value: e.target.value })} aria-label="Filter value" />}
        {isCohort && <span className="muted small" style={{ flex: 1, alignSelf: "center" }}>Only people in this cohort{f.op === "not_in" ? " are excluded" : ""}</span>}
        <datalist id={listId}>{values.map((v) => <option key={v} value={v} />)}</datalist>
        <button className="btn ghost danger" onClick={onRemove} aria-label="Remove filter">✕</button>
      </div>
    </div>
  );
}

export function FilterList({ project, event, filters, onChange, cohorts, label = "Filters", addLabel = "+ Add filter", personOnly }: {
  project: string; event: string; filters: Filter[]; onChange: (f: Filter[]) => void; cohorts?: Cohort[]; label?: string | null; addLabel?: string;
  /** Only person properties (user.<key>) can be picked. */
  personOnly?: boolean;
}) {
  const props = useProps(project, event);
  const personProps = usePersonProps(project);
  return (
    <div className="field">
      {label && <label>{label}</label>}
      {filters.map((f, i) => (
        <FilterRow key={i} project={project} event={event} f={f} props={props} personProps={personProps} personOnly={personOnly} cohorts={personOnly ? undefined : cohorts}
          onChange={(nf) => onChange(filters.map((x, j) => (j === i ? nf : x)))}
          onRemove={() => onChange(filters.filter((_, j) => j !== i))} />
      ))}
      <button className="btn" onClick={() => onChange([...filters, { field: "", op: "eq", value: "" }])}>{addLabel}</button>
    </div>
  );
}

function BreakdownSelect({ project, event, value, onChange, withEventName }: { project: string; event: string; value: string; onChange: (v: string) => void; withEventName?: boolean }) {
  const props = useProps(project, event);
  const personProps = usePersonProps(project);
  return (
    <div className="field">
      <label>Break down by</label>
      <select value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="">Nothing</option>
        <FieldOptions props={props} personProps={personProps} withEventName={withEventName} />
      </select>
    </div>
  );
}

function MetricCard({ project, events, m, letter, color, onChange, onRemove }: {
  project: string; events: EventInfo[]; m: Metric; letter: string; onChange: (m: Metric) => void; onRemove?: () => void;
  /** The metric's line colour, with a picker, when the chart draws one line per metric. */
  color?: { current: string; value?: string; pick: (c: string | null) => void };
}) {
  const props = useProps(project, m.event);
  const needsProp = PROPERTY_MEASURES.includes(m.measure);
  const [showFilters, setShowFilters] = useState(m.filters.length > 0);
  return (
    <div className="metric">
      <div className="metric-head">
        {color
          ? <ColorPick className="letter pick" label={`metric ${letter}`} value={color.value} current={color.current} onPick={color.pick}>
              <i style={{ background: color.current }} />{letter}
            </ColorPick>
          : <span className="letter" aria-hidden>{letter}</span>}
        <div style={{ flex: 1 }}><EventSelect events={events} value={m.event} onChange={(v) => onChange({ ...m, event: v })} allLabel="All events" label={`Metric ${letter} event`} /></div>
        {onRemove && <button className="btn ghost danger" aria-label={`Remove metric ${letter}`} onClick={onRemove}>✕</button>}
      </div>
      <div className="row" style={{ marginTop: 6 }}>
        <select style={{ flex: 1 }} value={m.measure} aria-label={`Metric ${letter} measure`}
          onChange={(e) => onChange({ ...m, measure: e.target.value as Measure })}>
          {MEASURES.map((g) => <optgroup key={g.group} label={g.group}>{g.items.map(([k, l]) => <option key={k} value={k}>{l}</option>)}</optgroup>)}
        </select>
        {needsProp && (
          <select style={{ flex: 1 }} value={m.property} aria-label={`Metric ${letter} property`} onChange={(e) => onChange({ ...m, property: e.target.value })}>
            <option value="" disabled>property…</option>
            {props.map((p) => <option key={p} value={`props.${p}`}>{p}</option>)}
          </select>
        )}
      </div>
      {showFilters
        ? <div style={{ marginTop: 8 }}><FilterList project={project} event={m.event} filters={m.filters} label={null} addLabel="+ Filter this metric" onChange={(f) => onChange({ ...m, filters: f })} /></div>
        : <button className="btn ghost small" style={{ marginTop: 4, paddingLeft: 0 }} onClick={() => setShowFilters(true)}>+ Filter this metric</button>}
    </div>
  );
}

export function Builder({ project, report, onChange }: { project: string; report: Report; onChange: (r: Report) => void }) {
  const { events, cohorts } = useProjectMeta(project);
  const set = (patch: Partial<Report>) => onChange({ ...report, ...patch });
  const t = report.trends, fn = report.funnel, rt = report.retention, ac = report.active;
  const setT = (p: Partial<typeof t>) => set({ trends: { ...t, ...p } });
  const setF = (p: Partial<typeof fn>) => set({ funnel: { ...fn, ...p } });
  const setR = (p: Partial<typeof rt>) => set({ retention: { ...rt, ...p } });
  const setA = (p: Partial<typeof ac>) => set({ active: { ...ac, ...p } });
  const fl = report.flows;
  const setFl = (p: Partial<typeof fl>) => set({ flows: { ...fl, ...p } });
  const firstEvent = t.series[0]?.event ?? "";
  const colorFor = useColorFor(report.colors);
  // One line per metric only without a breakdown or formula; then each metric's letter doubles as its colour picker.
  const perMetric = !t.group_by && !t.formula.trim();
  const pick = (k: string) => (c: string | null) => onChange(withColor(report, k, c));

  return (
    <div className="card">
      <div className="field">
        <label>Report</label>
        <div className="seg wrap" role="group" aria-label="Report type">
          {TYPES.map(([k, l]) => <button key={k} aria-pressed={report.type === k} onClick={() => set({ type: k })}>{l}</button>)}
        </div>
      </div>

      {report.type === "trends" && (
        <>
          <div className="field">
            <label>Metrics</label>
            {t.series.map((m, i) => (
              <MetricCard key={i} project={project} events={events} m={m} letter={LETTERS[i]}
                color={perMetric ? { current: colorFor(LETTERS[i], i), value: report.colors[LETTERS[i]], pick: pick(LETTERS[i]) } : undefined}
                onChange={(nm) => setT({ series: t.series.map((x, j) => (j === i ? nm : x)) })}
                onRemove={t.series.length > 1 ? () => setT({ series: t.series.filter((_, j) => j !== i), formula: "" }) : undefined} />
            ))}
            {t.series.length < LETTERS.length && <button className="btn" onClick={() => setT({ series: [...t.series, newMetric()] })}>+ Add metric</button>}
          </div>
          {t.series.length > 1 && (
            <div className="field">
              <label htmlFor="formula">Formula <span className="muted">(optional)</span></label>
              <input id="formula" value={t.formula} placeholder={`e.g. B / A * 100`} onChange={(e) => setT({ formula: e.target.value })} />
              <span className="muted small">Combine metrics by letter, e.g. conversion = B / A * 100, revenue per user = B / A.</span>
            </div>
          )}
          <FilterList project={project} event={firstEvent} filters={t.filters} cohorts={cohorts} label="Filters (all metrics)" onChange={(f) => setT({ filters: f })} />
          <BreakdownSelect project={project} event={firstEvent} value={t.group_by} withEventName onChange={(v) => setT({ group_by: v })} />
          <div className="field">
            <label>Interval</label>
            <select value={t.granularity} onChange={(e) => setT({ granularity: e.target.value as typeof t.granularity })}>
              <option value="hour">Hour</option><option value="day">Day</option><option value="week">Week</option><option value="month">Month</option>
            </select>
          </div>
          <label className="check"><input type="checkbox" checked={t.compare} onChange={(e) => setT({ compare: e.target.checked })} /> Compare to previous period</label>
        </>
      )}

      {report.type === "funnel" && (
        <>
          <div className="field">
            <label>Steps (in order)</label>
            {fn.steps.map((s, i) => (
              <div className="row" key={i} style={{ marginBottom: 8 }}>
                <span className="muted" style={{ width: 16 }}>{i + 1}</span>
                <div style={{ flex: 1 }}><EventSelect events={events} value={s} label={`Step ${i + 1}`} onChange={(v) => setF({ steps: fn.steps.map((x, j) => (j === i ? v : x)) })} /></div>
                {fn.steps.length > 2 && <button className="btn ghost danger" aria-label="Remove step" onClick={() => setF({ steps: fn.steps.filter((_, j) => j !== i) })}>✕</button>}
              </div>
            ))}
            {fn.steps.length < 8 && <button className="btn" onClick={() => setF({ steps: [...fn.steps, ""] })}>+ Add step</button>}
          </div>
          <div className="field">
            <label>Conversion window</label>
            <select value={fn.window_days} onChange={(e) => setF({ window_days: Number(e.target.value) })}>
              <option value={1}>1 day</option><option value={7}>7 days</option><option value={14}>14 days</option><option value={30}>30 days</option>
            </select>
          </div>
          <div className="field">
            <label>Exclude people who did <span className="muted">(optional)</span></label>
            {fn.exclude.length > 0 && (
              <div className="chips">
                {fn.exclude.map((e) => (
                  <span className="chip-x" key={e}>{e}<button aria-label={`Stop excluding ${e}`} onClick={() => setF({ exclude: fn.exclude.filter((x) => x !== e) })}>✕</button></span>
                ))}
              </div>
            )}
            {fn.exclude.length < 5 && (
              <select value="" onChange={(e) => e.target.value && setF({ exclude: [...fn.exclude, e.target.value] })} aria-label="Exclude people who did an event">
                <option value="">+ Exclude an event…</option>
                {events.filter((e) => !fn.exclude.includes(e.name) && !fn.steps.includes(e.name)).map((e) => <option key={e.name} value={e.name}>{e.name}</option>)}
              </select>
            )}
            <span className="muted small">Leaves out anyone who did it between starting the funnel and finishing (e.g. contacted support).</span>
          </div>
          <FilterList project={project} event={fn.steps[0]} filters={fn.filters} cohorts={cohorts} onChange={(f) => setF({ filters: f })} />
          <BreakdownSelect project={project} event={fn.steps[0]} value={fn.group_by} onChange={(v) => setF({ group_by: v })} />
        </>
      )}

      {report.type === "retention" && (
        <>
          <div className="field"><label>Cohort starts with</label>
            <EventSelect events={events} value={rt.start_event} allLabel="Any event (first seen)" onChange={(v) => setR({ start_event: v })} /></div>
          <div className="field"><label>Counts as returning</label>
            <EventSelect events={events} value={rt.return_event} allLabel="Any event" onChange={(v) => setR({ return_event: v })} /></div>
          <div className="field">
            <label>Who starts a cohort</label>
            <select value={rt.mode} onChange={(e) => setR({ mode: e.target.value as typeof rt.mode })}>
              <option value="first_time">First time ever (new users)</option>
              <option value="recurring">First time in this range</option>
            </select>
          </div>
          <div className="row">
            <div className="field" style={{ flex: 1 }}>
              <label>Period</label>
              <select value={rt.period} onChange={(e) => setR({ period: e.target.value as typeof rt.period })}>
                <option value="day">Day</option><option value="week">Week</option><option value="month">Month</option>
              </select>
            </div>
            <div className="field" style={{ flex: 1 }}>
              <label>Periods</label>
              <select value={rt.periods} onChange={(e) => setR({ periods: Number(e.target.value) })}>
                {[3, 5, 7, 10, 14, 21, 30].map((n) => <option key={n} value={n}>{n}</option>)}
              </select>
            </div>
          </div>
          <FilterList project={project} event={rt.start_event} filters={rt.filters} cohorts={cohorts} onChange={(f) => setR({ filters: f })} />
        </>
      )}

      {report.type === "flows" && (
        <>
          <div className="field">
            <label>Show what people did</label>
            <div className="seg" role="group" aria-label="Direction">
              <button aria-pressed={fl.direction === "after"} onClick={() => setFl({ direction: "after" })}>After</button>
              <button aria-pressed={fl.direction === "before"} onClick={() => setFl({ direction: "before" })}>Before</button>
            </div>
          </div>
          <div className="field">
            <label>Event</label>
            <EventSelect events={events} value={fl.event} label="Flows event" onChange={(v) => setFl({ event: v })} />
            <span className="muted small">Starts from each person's first time doing it in the range.</span>
          </div>
          <div className="field">
            <label>Within</label>
            <select value={fl.within} onChange={(e) => setFl({ within: e.target.value as typeof fl.within })}>
              <option value="session">The same session</option>
              <option value="day">24 hours</option>
            </select>
          </div>
          <div className="field">
            <label>Steps to show</label>
            <select value={fl.depth} onChange={(e) => setFl({ depth: Number(e.target.value) })}>
              {[1, 2, 3, 4, 5].map((n) => <option key={n} value={n}>{n}</option>)}
            </select>
          </div>
          <label className="check" style={{ marginBottom: 14 }}>
            <input type="checkbox" checked={fl.collapse} onChange={(e) => setFl({ collapse: e.target.checked })} /> Merge repeats in a row (page_view, page_view)
          </label>
          <FilterList project={project} event={fl.event} filters={fl.filters} cohorts={cohorts} onChange={(f) => setFl({ filters: f })} />
        </>
      )}

      {report.type === "active" && (
        <>
          <div className="field">
            <label>Counts as active</label>
            <div className="chips">
              {ac.events.map((e) => (
                <span className="chip-x" key={e}>{e}<button aria-label={`Remove ${e}`} onClick={() => setA({ events: ac.events.filter((x) => x !== e) })}>✕</button></span>
              ))}
              {ac.events.length === 0 && <span className="muted small">Any event</span>}
            </div>
            <select value="" onChange={(e) => e.target.value && setA({ events: [...ac.events, e.target.value] })} aria-label="Add an active event">
              <option value="">+ Only count specific events…</option>
              {events.filter((e) => !ac.events.includes(e.name)).map((e) => <option key={e.name} value={e.name}>{e.name}</option>)}
            </select>
            <span className="muted small">Pick the events that mean real use (e.g. not background pings). Empty = any event.</span>
          </div>
          <FilterList project={project} event={ac.events[0] ?? ""} filters={ac.filters} cohorts={cohorts} onChange={(f) => setA({ filters: f })} />
          <label className="check"><input type="checkbox" checked={ac.compare} onChange={(e) => setA({ compare: e.target.checked })} /> Compare to previous period</label>
        </>
      )}

      <div className="field" style={{ marginBottom: 0, marginTop: 14 }}>
        <label>Date range</label>
        <select value={report.range} onChange={(e) => set({ range: e.target.value as Report["range"] })}>
          {PRESETS.map(([k, l]) => <option key={k} value={k}>{l}</option>)}
        </select>
      </div>
    </div>
  );
}
