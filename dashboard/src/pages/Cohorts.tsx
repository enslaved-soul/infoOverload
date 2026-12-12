import { useCallback, useEffect, useState } from "react";
import { api } from "../api";
import { EventSelect, FilterList, useProjectMeta } from "../components/Builder";
import { fmt } from "../components/Charts";
import { defaultReport, type Cohort, type CohortCondition, type CohortDef, type CohortPreview, type PeopleQuery, type Report } from "../types";

const DAYS = [1, 3, 7, 14, 30, 60, 90, 180, 365];

const cond = (c: Partial<CohortCondition> = {}): CohortCondition => ({ type: "did", event: "", filters: [], op: "gte", count: 1, days: 30, ...c });

const TEMPLATES: { name: string; def: CohortDef }[] = [
  { name: "Power users", def: { match: "all", conditions: [cond({ op: "gte", count: 10, days: 7 })] } },
  { name: "New users (last 7 days)", def: { match: "all", conditions: [cond({ type: "first_seen", days: 7 })] } },
  { name: "At risk of churning", def: { match: "all", conditions: [cond({ days: 30 }), cond({ type: "did_not", days: 7 })] } },
  { name: "One-time visitors", def: { match: "all", conditions: [cond({ op: "eq", count: 1, days: 30 })] } },
  { name: "By a person property (e.g. plan)", def: { match: "all", conditions: [cond({ type: "property", days: 90, filters: [{ field: "", op: "eq", value: "" }] })] } },
];

/** Cohorts saved by the API (or older versions) may omit fields; fill them so the editor never sees null. */
export function normalizeCohortDef(d: Partial<CohortDef> | null | undefined): CohortDef {
  return {
    match: d?.match === "any" ? "any" : "all",
    conditions: (d?.conditions?.length ? d.conditions : [cond()]).map((c) => cond({ ...c, filters: c.filters ?? [] })),
  };
}

/** Plain-English summary of a definition, for the cohort list. */
export function describeCohort(d: CohortDef): string {
  const parts = d.conditions.map((c) => {
    const ev = c.event || "any event";
    const f = c.filters.length ? ` (${c.filters.length} filter${c.filters.length > 1 ? "s" : ""})` : "";
    if (c.type === "first_seen") return `first seen in the last ${c.days} days`;
    if (c.type === "property") {
      const fs = c.filters.map((x) => `${x.field.replace(/^user\./, "")} ${x.op === "eq" ? "=" : x.op} ${x.value}`.trim()).join(", ");
      return `${fs || "has a person property"} (active in the last ${c.days} days)`;
    }
    if (c.type === "funnel") {
      const steps = c.steps ?? [];
      const at = steps[(c.step ?? 1) - 1];
      return c.mode === "dropped"
        ? `did ${at} but not ${steps[c.step ?? 1]} in the funnel ${steps.join(" → ")} (started in the last ${c.days} days)`
        : `reached ${at} in the funnel ${steps.join(" → ")} (started in the last ${c.days} days)`;
    }
    if (c.type === "did_not") return `did not do ${ev}${f} in the last ${c.days} days`;
    const op = c.op === "gte" ? "at least" : c.op === "lte" ? "at most" : "exactly";
    return `did ${ev}${f} ${op} ${c.count}× in the last ${c.days} days`;
  });
  return parts.join(d.match === "all" ? " and " : " or ");
}

function ConditionEditor({ project, c, events, onChange, onRemove }: {
  project: string; c: CohortCondition; events: { name: string; count: number }[]; onChange: (c: CohortCondition) => void; onRemove?: () => void;
}) {
  return (
    <div className="metric">
      <div className="row wrap">
        <select value={c.type} aria-label="Condition" onChange={(e) => onChange({ ...c, type: e.target.value as CohortCondition["type"] })}>
          <option value="did">Did</option><option value="did_not">Did not do</option><option value="first_seen">Was first seen</option>
          <option value="property">Has person property</option>
          {c.type === "funnel" && <option value="funnel">Funnel step</option>}
        </select>
        {c.type === "funnel" && <span className="muted small" style={{ flex: "1 1 160px" }}>{describeCohort({ match: "all", conditions: [c] })}</span>}
        {(c.type === "did" || c.type === "did_not") && <div style={{ flex: "1 1 160px" }}><EventSelect events={events} value={c.event} allLabel="any event" onChange={(v) => onChange({ ...c, event: v })} /></div>}
        {onRemove && <button className="btn ghost danger" aria-label="Remove condition" onClick={onRemove}>✕</button>}
      </div>
      <div className="row wrap" style={{ marginTop: 6 }}>
        {c.type === "did" && (
          <>
            <select value={c.op} aria-label="How many times" onChange={(e) => onChange({ ...c, op: e.target.value as CohortCondition["op"] })}>
              <option value="gte">at least</option><option value="lte">at most</option><option value="eq">exactly</option>
            </select>
            <input type="number" min={0} style={{ width: 80 }} value={c.count} aria-label="Times" onChange={(e) => onChange({ ...c, count: Math.max(0, Number(e.target.value) || 0) })} />
            <span className="muted">times</span>
          </>
        )}
        <span className="muted">{c.type === "property" ? "and active in the last" : c.type === "funnel" ? "started in the last" : "in the last"}</span>
        <select value={c.days} aria-label="Days" onChange={(e) => onChange({ ...c, days: Number(e.target.value) })}>
          {DAYS.map((d) => <option key={d} value={d}>{d} day{d > 1 ? "s" : ""}</option>)}
        </select>
      </div>
      {(c.type === "did" || c.type === "did_not" || c.type === "property") && (
        <div style={{ marginTop: 8 }}>
          <FilterList project={project} event={c.type === "property" ? "" : c.event} filters={c.filters} label={null} personOnly={c.type === "property"}
            addLabel={c.type === "property" ? "+ Person property…" : "+ Where…"} onChange={(f) => onChange({ ...c, filters: f })} />
        </div>
      )}
    </div>
  );
}

function Editor({ project, readOnly, initial, onSaved, onCancel }: {
  project: string; readOnly: boolean; initial: { id?: string; name: string; def: CohortDef }; onSaved: (c: Cohort) => void; onCancel: () => void;
}) {
  const { events } = useProjectMeta(project);
  const [name, setName] = useState(initial.name);
  const [def, setDef] = useState<CohortDef>(initial.def);
  const [preview, setPreview] = useState<CohortPreview | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const key = JSON.stringify(def);

  // Live size as you edit, debounced.
  useEffect(() => {
    let live = true;
    const t = setTimeout(() => {
      api.previewCohort(project, { definition: def })
        .then((p) => { if (live) { setPreview(p); setErr(null); } })
        .catch((e: Error) => { if (live) { setPreview(null); setErr(e.message); } });
    }, 350);
    return () => { live = false; clearTimeout(t); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [project, key]);

  const setCond = (i: number, c: CohortCondition) => setDef({ ...def, conditions: def.conditions.map((x, j) => (j === i ? c : x)) });
  const save = async () => {
    setBusy(true); setErr(null);
    try {
      const c = initial.id ? await api.updateCohort(initial.id, name.trim(), def) : await api.createCohort(project, name.trim(), def);
      onSaved(c);
    } catch (e) { setErr((e as Error).message); setBusy(false); }
  };

  return (
    <div className="card">
      <div className="field">
        <label htmlFor="cname">Name</label>
        <input id="cname" value={name} onChange={(e) => setName(e.target.value)} placeholder="e.g. Repeat buyers" disabled={readOnly} />
      </div>
      <div className="field">
        <label>People who match</label>
        <div className="seg" role="group" aria-label="Match">
          <button aria-pressed={def.match === "all"} onClick={() => setDef({ ...def, match: "all" })}>All conditions</button>
          <button aria-pressed={def.match === "any"} onClick={() => setDef({ ...def, match: "any" })}>Any condition</button>
        </div>
      </div>
      {def.conditions.map((c, i) => (
        <ConditionEditor key={i} project={project} c={c} events={events} onChange={(nc) => setCond(i, nc)}
          onRemove={def.conditions.length > 1 ? () => setDef({ ...def, conditions: def.conditions.filter((_, j) => j !== i) }) : undefined} />
      ))}
      {def.conditions.length < 6 && <button className="btn" onClick={() => setDef({ ...def, conditions: [...def.conditions, cond()] })}>+ Add condition</button>}

      <div className="preview" aria-live="polite">
        {preview ? (
          <>
            <div><span className="big sm">{fmt(preview.size)}</span> <span className="muted">people right now</span></div>
            {preview.sample.length > 0 && <div className="muted small">e.g. {preview.sample.slice(0, 5).join(", ")}</div>}
          </>
        ) : <span className="muted">{err ? "" : "Counting…"}</span>}
        {err && <p className="error small">{err}</p>}
      </div>

      <div className="row" style={{ justifyContent: "flex-end", marginTop: 12 }}>
        <button className="btn" onClick={onCancel}>{readOnly ? "Close" : "Cancel"}</button>
        {!readOnly && <button className="btn primary" disabled={busy || !name.trim()} onClick={save}>{initial.id ? "Save changes" : "Save cohort"}</button>}
      </div>
      {readOnly && <p className="muted small" style={{ marginTop: 8 }}>The demo is read-only: you can build and size any cohort, but not save it.</p>}
    </div>
  );
}

function Size({ project, id }: { project: string; id: string }) {
  const [n, setN] = useState<number | null>(null);
  useEffect(() => { let live = true; api.previewCohort(project, { cohort_id: id }).then((p) => live && setN(p.size)).catch(() => {}); return () => { live = false; }; }, [project, id]);
  return <b>{n === null ? "…" : fmt(n)}</b>;
}

export function Cohorts({ project, readOnly, explore, openPeople, toast }: {
  project: string; readOnly: boolean; explore: (r: Report) => void; openPeople: (q: PeopleQuery) => void; toast: (m: string) => void;
}) {
  const [list, setList] = useState<Cohort[] | null>(null);
  const [editing, setEditing] = useState<{ id?: string; name: string; def: CohortDef } | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const load = useCallback(() => api.cohorts(project)
    .then((cs) => setList(cs.map((c) => ({ ...c, definition: normalizeCohortDef(c.definition) }))))
    .catch((e: Error) => setErr(e.message)), [project]);
  useEffect(() => { setList(null); setEditing(null); load(); }, [load]);

  const analyze = (c: Cohort) => {
    const r = defaultReport();
    r.trends = { ...r.trends, series: [{ event: "", measure: "unique_users", property: "", filters: [] }], filters: [{ field: "cohort", op: "in", value: c.id }], compare: true };
    explore(r);
  };
  const remove = async (c: Cohort) => {
    if (!confirm(`Delete cohort “${c.name}”?`)) return;
    try { await api.deleteCohort(c.id); toast(`Deleted “${c.name}”`); load(); } catch (e) { setErr((e as Error).message); }
  };

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Cohorts</h1>
          <div className="muted small" style={{ marginTop: 4 }}>Groups of people defined by what they did. Use them as a filter in any report.</div>
        </div>
        <div className="row">
          <select value="" aria-label="Start from a template" onChange={(e) => { const t = TEMPLATES[Number(e.target.value)]; if (t) setEditing({ name: t.name, def: structuredClone(t.def) }); }}>
            <option value="">Start from a template…</option>
            {TEMPLATES.map((t, i) => <option key={t.name} value={i}>{t.name}</option>)}
          </select>
          <button className="btn primary" onClick={() => setEditing({ name: "", def: { match: "all", conditions: [cond()] } })}>{readOnly ? "Build a cohort" : "+ New cohort"}</button>
        </div>
      </div>
      {err && <p className="error">{err}</p>}
      <div className="builder">
        <div>
          {list === null && <div className="card empty">Loading…</div>}
          {list && list.length === 0 && <div className="card empty">No saved cohorts yet. Start from a template or build one.</div>}
          {list?.map((c) => (
            <div className="card cohort" key={c.id}>
              <div className="card-head">
                <h3>{c.name}</h3>
                <span className="muted small"><Size project={project} id={c.id} /> people</span>
              </div>
              <p className="muted small" style={{ margin: "0 0 10px" }}>{describeCohort(c.definition)}</p>
              <div className="row">
                <button className="btn small" onClick={() => analyze(c)}>Analyze</button>
                <button className="btn small" onClick={() => openPeople({ range: "90d", filters: [{ field: "cohort", op: "in", value: c.id }], title: `In cohort “${c.name}”` })}>People</button>
                <button className="btn ghost small" onClick={() => setEditing({ id: readOnly ? undefined : c.id, name: c.name, def: structuredClone(c.definition) })}>{readOnly ? "View" : "Edit"}</button>
                {!readOnly && <button className="btn ghost small danger" onClick={() => remove(c)}>Delete</button>}
              </div>
            </div>
          ))}
        </div>
        <div>
          {editing ? (
            <Editor key={JSON.stringify(editing)} project={project} readOnly={readOnly} initial={editing}
              onCancel={() => setEditing(null)}
              onSaved={(c) => { setEditing(null); toast(`Saved “${c.name}”`); load(); }} />
          ) : (
            <div className="card empty">Pick a cohort to see its definition, or build a new one. Sizes are live: a cohort is recomputed every time it is used.</div>
          )}
        </div>
      </div>
    </>
  );
}
