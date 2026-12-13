import { createContext, useCallback, useContext, useEffect, useState } from "react";
import { ReferenceLine } from "recharts";
import { api } from "../api";
import type { Annotation } from "../types";
import { getZone, zonedDate, dateStart } from "../zone";

// Notes on charts ("v2.3 shipped"): one list per project, shared by every chart on the page.

const cache = new Map<string, { at: number; p: Promise<Annotation[]> }>();
function load(project: string, force = false): Promise<Annotation[]> {
  const c = cache.get(project);
  if (!force && c && Date.now() - c.at < 30_000) return c.p;
  const p = api.annotations(project).catch(() => [] as Annotation[]);
  cache.set(project, { at: Date.now(), p });
  return p;
}

/** Notes known without asking the server (a shared dashboard brings its own). */
export function primeNotes(key: string, notes: Annotation[]) {
  cache.set(key, { at: Date.now() + 365 * 86_400_000, p: Promise.resolve(notes) });
}

export interface NotesState { project: string; notes: Annotation[]; reload: () => void }
export const NotesContext = createContext<NotesState | null>(null);

export function useProjectNotes(project: string): NotesState {
  const [notes, setNotes] = useState<Annotation[]>([]);
  const reload = useCallback(() => { load(project, true).then(setNotes); }, [project]);
  useEffect(() => {
    let live = true;
    load(project).then((n) => live && setNotes(n));
    return () => { live = false; };
  }, [project]);
  return { project, notes, reload };
}

export const useNotes = () => useContext(NotesContext)?.notes ?? [];

export interface Mark { x: string; text: string }

/** Places notes on a chart's buckets: each goes on the bucket it falls in. */
export function noteMarks(notes: Annotation[], buckets: string[], labels: string[]): Mark[] {
  if (!notes.length || !buckets.length) return [];
  const starts = buckets.map((b) => Date.parse(b));
  const span = starts.length > 1 ? starts[starts.length - 1]! - starts[starts.length - 2]! : 86_400_000;
  const end = starts[starts.length - 1]! + span;
  const by = new Map<number, string[]>();
  for (const n of notes) {
    const t = Date.parse(n.at);
    if (t < starts[0]! || t >= end) continue;
    let i = starts.length - 1;
    while (i > 0 && starts[i]! > t) i--;
    by.set(i, [...(by.get(i) ?? []), n.text]);
  }
  return [...by].map(([i, texts]) => ({ x: labels[i]!, text: texts.join(" · ") }));
}

/** The marks as recharts children (recharts only accepts its own elements directly inside a chart). */
export function noteLines(marks: Mark[]) {
  return marks.map((m) => (
    <ReferenceLine key={"note-" + m.x} x={m.x} stroke="var(--accent)" strokeOpacity={0.7} strokeDasharray="2 3" ifOverflow="extendDomain"
      label={{ value: m.text.length > 22 ? m.text.slice(0, 21) + "…" : m.text, position: "insideTopLeft", fill: "var(--text-2)", fontSize: 10 }} />
  ));
}

const day = (iso: string) => new Date(iso).toLocaleDateString(undefined, { timeZone: getZone(), month: "short", day: "numeric", year: "numeric" });

/** The notes in a chart's range, and (for editors) a form to add one. Shown under charts in Insights. */
export function NotesBar({ from, to, editable }: { from: string; to: string; editable: boolean }) {
  const ctx = useContext(NotesContext);
  const [adding, setAdding] = useState(false);
  const [date, setDate] = useState(() => zonedDate(Date.now()));
  const [text, setText] = useState("");
  const [err, setErr] = useState<string | null>(null);
  if (!ctx) return null;
  const f = Date.parse(from), t = Date.parse(to);
  const shown = ctx.notes.filter((n) => { const x = Date.parse(n.at); return x >= f && x < t; });
  if (!shown.length && !editable) return null;

  const add = async () => {
    setErr(null);
    try {
      await api.createAnnotation(ctx.project, new Date(dateStart(date)).toISOString(), text.trim());
      setText(""); setAdding(false); ctx.reload();
    } catch (e) { setErr((e as Error).message); }
  };
  const remove = async (n: Annotation) => {
    if (!confirm(`Delete the note “${n.text}”?`)) return;
    try { await api.deleteAnnotation(n.id); ctx.reload(); } catch (e) { setErr((e as Error).message); }
  };
  return (
    <div className="notes-bar">
      {shown.map((n) => (
        <span className="note" key={n.id} title={`Added by ${n.author || "someone"}`}>
          <b>{day(n.at)}</b> {n.text}
          {editable && <button className="link small" aria-label={`Delete note ${n.text}`} onClick={() => remove(n)}>✕</button>}
        </span>
      ))}
      {editable && !adding && <button className="link small" onClick={() => setAdding(true)}>+ Add note</button>}
      {adding && (
        <span className="row wrap note-form">
          <input type="date" value={date} onChange={(e) => setDate(e.target.value)} aria-label="Note date" />
          <input value={text} onChange={(e) => setText(e.target.value)} placeholder="e.g. v2.3 shipped" maxLength={200} aria-label="Note"
            onKeyDown={(e) => { if (e.key === "Enter" && text.trim()) add(); }} autoFocus />
          <button className="btn small" onClick={add} disabled={!text.trim()}>Add</button>
          <button className="btn ghost small" onClick={() => setAdding(false)}>Cancel</button>
        </span>
      )}
      {err && <span className="error small">{err}</span>}
    </div>
  );
}
