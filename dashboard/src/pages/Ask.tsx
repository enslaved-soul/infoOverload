import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api } from "../api";
import { AIConnections } from "../components/AIConnections";
import { ReportView } from "../components/ReportView";
import { QueryRunner } from "../components/useReport";
import { RichText } from "../components/RichText";
import { SaveModal, type NewCard } from "../components/SaveModal";
import { normalizeReport, type AIStatus, type AskEvent, type AskTurn, type CohortDef, type Report } from "../types";

interface Chart { title: string; raw: unknown; report: Report; result: unknown }
/** Something the AI offered to save; nothing is saved until the person clicks. */
type Proposal = (
  | { kind: "dashboard"; dashboard: string; existing: boolean; charts: string[]; include_answer: boolean }
  | { kind: "cohort"; name: string; definition: CohortDef; size: number }
  | { kind: "note"; at: string; date: string; text: string }
) & { state?: "saving" | "saved" | "dismissed"; error?: string };
interface Turn {
  question: string;
  status: string;
  notes: string[];
  charts: Chart[];
  answer: string;
  error: string;
  done: boolean;
  proposals: Proposal[];
  usage?: { input_tokens: number; output_tokens: number; connection: string; model: string };
}

const EXAMPLES = [
  "How many people signed up in the last 30 days, and how does that compare with the month before?",
  "Where do people drop off between signing up and buying?",
  "Which traffic source brings the most sign-ups?",
  "Is weekly retention getting better?",
];

/**
 * Ask questions in plain language. The installation's AI connection picks and runs reports; each chart appears as
 * it is run, then the written answer. People who may manage AI also see the Connections tab.
 */
export function Ask({ project, projectName, canEdit, explore, open, toast }: {
  project: string; projectName: string;
  /** Editors and above can save dashboards, cohorts and notes. */
  canEdit: boolean;
  explore: (r: Report) => void; open: (page: "dashboards" | "cohorts") => void; toast: (m: string) => void;
}) {
  const [saving, setSaving] = useState<{ cards: NewCard[]; preset?: string } | null>(null);
  const [status, setStatus] = useState<AIStatus | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [tab, setTab] = useState<"ask" | "connections">("ask");
  const [turns, setTurns] = useState<Turn[]>([]);
  const [question, setQuestion] = useState("");
  const [conn, setConn] = useState("");
  const abort = useRef<AbortController | null>(null);
  const bottom = useRef<HTMLDivElement | null>(null);

  const loadStatus = useCallback(() => api.aiStatus().then((s) => { setStatus(s); setErr(null); }).catch((e: Error) => setErr(e.message)), []);
  useEffect(() => { loadStatus(); }, [loadStatus]);
  useEffect(() => () => abort.current?.abort(), []);
  useEffect(() => { setTurns([]); }, [project]); // a conversation belongs to one project

  const busy = turns.length > 0 && !turns[turns.length - 1].done;
  const update = (fn: (t: Turn) => Turn) => setTurns((ts) => ts.map((t, i) => (i === ts.length - 1 ? fn(t) : t)));

  const send = async (q: string) => {
    q = q.trim();
    if (!q || busy) return;
    const history: AskTurn[] = turns.filter((t) => t.answer).map((t) => ({ question: t.question, answer: t.answer, reports: t.charts.map((c) => ({ title: c.title, report: c.raw })) }));
    setTurns((ts) => [...ts, { question: q, status: "Starting", notes: [], charts: [], answer: "", error: "", done: false, proposals: [] }]);
    setQuestion("");
    const ctl = new AbortController();
    abort.current = ctl;
    const onEvent = (e: AskEvent) => {
      switch (e.type) {
        case "status": update((t) => ({ ...t, status: e.text })); break;
        case "note": update((t) => ({ ...t, notes: [...t.notes, e.text] })); break;
        case "report": update((t) => ({ ...t, charts: [...t.charts, { title: e.title, raw: e.report, report: normalizeReport(e.report), result: e.result }] })); break;
        case "answer": update((t) => ({ ...t, answer: e.text })); break;
        case "proposal": { const { type: _t, ...p } = e; update((t) => ({ ...t, proposals: [...t.proposals, p as Proposal] })); break; }
        case "error": update((t) => ({ ...t, error: e.message })); break;
        case "done": update((t) => ({ ...t, usage: e })); break;
      }
    };
    try {
      await api.ask(project, { question: q, connection_id: conn || undefined, history }, onEvent, ctl.signal);
    } catch (e) {
      if (!ctl.signal.aborted) update((t) => ({ ...t, error: (e as Error).message }));
    }
    update((t) => ({ ...t, done: true, error: t.error || (t.answer ? "" : ctl.signal.aborted ? "Stopped." : "The answer ended early; try again.") }));
    abort.current = null;
  };
  useEffect(() => { bottom.current?.scrollIntoView({ block: "end", behavior: "smooth" }); }, [turns.length]);

  // Every chart in the conversation, latest first, so an offer's titles find the newest match.
  const chartByTitle = (title: string, upTo: number) => {
    for (let i = upTo; i >= 0; i--) {
      const c = turns[i]?.charts.find((x) => x.title === title);
      if (c) return c;
    }
    return undefined;
  };
  const answerCard = (t: Turn): NewCard => ({ title: t.question.length > 120 ? t.question.slice(0, 119) + "…" : t.question, text: t.answer, report: normalizeReport({}) });
  const chartCard = (c: Chart): NewCard => ({ title: c.title, report: c.report });
  const setProposal = (ti: number, pi: number, patch: Partial<Proposal>) =>
    setTurns((ts) => ts.map((t, i) => i !== ti ? t : { ...t, proposals: t.proposals.map((p, j) => (j === pi ? { ...p, ...patch } as Proposal : p)) }));
  const accept = async (ti: number, pi: number) => {
    const t = turns[ti];
    const p = t.proposals[pi];
    if (p.kind === "dashboard") {
      const cards = p.charts.map((title) => chartByTitle(title, ti)).filter((c): c is Chart => !!c).map(chartCard);
      if (p.include_answer && t.answer) cards.push(answerCard(t));
      setSaving({ cards, preset: p.dashboard });
      return;
    }
    setProposal(ti, pi, { state: "saving", error: undefined });
    try {
      if (p.kind === "cohort") await api.createCohort(project, p.name, p.definition);
      else await api.createAnnotation(project, p.at, p.text);
      setProposal(ti, pi, { state: "saved" });
      toast(p.kind === "cohort" ? `Saved cohort “${p.name}”` : `Added the note on ${p.date}`);
    } catch (e) { setProposal(ti, pi, { state: undefined, error: (e as Error).message }); }
  };

  if (err) return <p className="error">{err}</p>;
  if (!status) return <div className="card empty">Loading…</div>;
  const noConnection = status.connections.length === 0;

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Ask AI</h1>
          <div className="muted small" style={{ marginTop: 4 }}>Ask about {projectName} in plain language. Every answer comes with the charts it is based on.</div>
        </div>
        <div className="row wrap">
          {tab === "ask" && turns.length > 0 && <button className="btn" disabled={busy} onClick={() => setTurns([])}>New conversation</button>}
        </div>
      </div>
      {status.can_manage && (
        <div className="tabs">
          <button aria-pressed={tab === "ask"} onClick={() => setTab("ask")}>Ask</button>
          <button aria-pressed={tab === "connections"} onClick={() => setTab("connections")}>Connections</button>
        </div>
      )}

      {tab === "connections" && status.can_manage ? <AIConnections toast={toast} onChanged={loadStatus} /> : noConnection ? (
        <div className="card empty">
          {status.can_manage
            ? <>No AI connection yet. <button className="btn primary small" style={{ marginLeft: 8 }} onClick={() => setTab("connections")}>Add one</button></>
            : "Asking questions isn't set up yet. An admin can add an AI connection (an Anthropic or OpenAI key) from Ask AI → Connections."}
        </div>
      ) : (
        <>
          {turns.length === 0 && (
            <div className="card ask-start">
              <h3 style={{ marginBottom: 8 }}>Try asking</h3>
              <div className="ask-examples">
                {EXAMPLES.map((x) => <button key={x} className="btn ghost small" onClick={() => send(x)}>{x}</button>)}
              </div>
            </div>
          )}
          {turns.map((t, i) => (
            <div className="ask-turn" key={i}>
              <div className="ask-q">{t.question}</div>
              {t.charts.map((c, j) => <AnswerChart key={j} project={project} chart={c} explore={explore} onSave={canEdit ? () => setSaving({ cards: [chartCard(c)] }) : undefined} />)}
              {!t.done && <div className="ask-status" role="status"><span className="spinner" aria-hidden="true" />{t.status}…</div>}
              {t.answer && <div className="card ask-a"><RichText text={t.answer} /></div>}
              {t.proposals.map((p, j) => p.state === "dismissed" ? null : (
                <ProposalCard key={j} p={p} canEdit={canEdit} onAccept={() => accept(i, j)} onDismiss={() => setProposal(i, j, { state: "dismissed" })}
                  onOpen={() => open(p.kind === "cohort" ? "cohorts" : "dashboards")} />
              ))}
              {t.done && t.answer && canEdit && (
                <div className="ask-actions">
                  <button className="btn ghost small" onClick={() => setSaving({ cards: [...t.charts.map(chartCard), answerCard(t)] })}>
                    Save answer{t.charts.length ? ` and ${t.charts.length === 1 ? "chart" : `${t.charts.length} charts`}` : ""} to a dashboard
                  </button>
                </div>
              )}
              {t.error && <p className="error">{t.error}</p>}
              {t.done && t.usage && (
                <div className="muted small ask-meta">{t.usage.model} via {t.usage.connection} · {(t.usage.input_tokens + t.usage.output_tokens).toLocaleString()} tokens</div>
              )}
            </div>
          ))}
          <div ref={bottom} />
          {saving && <SaveModal project={project} cards={saving.cards} preset={saving.preset} onClose={() => setSaving(null)}
            onSaved={(m) => {
              setTurns((ts) => ts.map((t) => ({ ...t, proposals: t.proposals.map((p) => p.kind === "dashboard" && p.dashboard === saving.preset ? { ...p, state: "saved" } as Proposal : p) })));
              setSaving(null); toast(m);
            }} />}
          <form className="ask-box card" onSubmit={(e) => { e.preventDefault(); send(question); }}>
            <textarea value={question} rows={2} maxLength={2000} disabled={busy} aria-label="Your question"
              placeholder={turns.length ? "Ask a follow-up, e.g. “break that down by platform”" : "Ask a question about this project’s data"}
              onChange={(e) => setQuestion(e.target.value)}
              onKeyDown={(e) => { if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); send(question); } }} />
            <div className="row wrap" style={{ justifyContent: "space-between" }}>
              <span className="muted small">
                {status.connections.length > 1 ? (
                  <select value={conn} onChange={(e) => setConn(e.target.value)} aria-label="AI connection">
                    {status.connections.map((c) => <option key={c.id} value={c.is_default ? "" : c.id}>{c.name} ({c.model})</option>)}
                  </select>
                ) : <>Answered by {status.connections[0].model}. Your question, event names and report results go to {status.connections[0].provider === "anthropic" ? "Anthropic" : "the connection’s endpoint"}.</>}
              </span>
              {busy ? <button type="button" className="btn" onClick={() => abort.current?.abort()}>Stop</button>
                : <button className="btn primary" disabled={!question.trim()}>Ask</button>}
            </div>
          </form>
        </>
      )}
    </>
  );
}

/** A chart from an answer: drawn from the result that came with it, re-run only if it changes. */
function AnswerChart({ project, chart, explore, onSave }: { project: string; chart: Chart; explore: (r: Report) => void; onSave?: () => void }) {
  const first = useRef(true);
  const runner = useMemo(() => (r: Report) => {
    if (first.current && r === chart.report) {
      first.current = false;
      return Promise.resolve(chart.result);
    }
    return api.query(project, r);
  }, [chart, project]);
  const wide = chart.report.type === "retention" || chart.report.type === "active" || chart.report.type === "flows";
  return (
    <div className="card ask-chart">
      <div className="card-head">
        <h3>{chart.title}</h3>
        <div className="row">
          {onSave && <button className="btn ghost small" onClick={onSave}>Save</button>}
          <button className="btn ghost small" onClick={() => explore(chart.report)}>Open in Insights</button>
        </div>
      </div>
      <QueryRunner.Provider value={runner}>
        <ReportView project={project} report={chart.report} compact={!wide} />
      </QueryRunner.Provider>
    </div>
  );
}

/** An offer from the AI to save something, with the person's Save / Dismiss. */
function ProposalCard({ p, canEdit, onAccept, onDismiss, onOpen }: {
  p: Proposal; canEdit: boolean; onAccept: () => void; onDismiss: () => void; onOpen: () => void;
}) {
  const what = p.kind === "dashboard"
    ? <><b>Save to {p.existing ? "dashboard" : "a new dashboard"} “{p.dashboard}”</b>
        {[p.charts.length ? `${p.charts.length} chart${p.charts.length === 1 ? "" : "s"}: ${p.charts.join(", ")}` : "", p.include_answer ? "the answer as a text card" : ""].filter(Boolean).join(", and ")}</>
    : p.kind === "cohort"
      ? <><b>Save cohort “{p.name}”</b>{p.size.toLocaleString()} {p.size === 1 ? "person" : "people"} right now · {p.definition.conditions.length} condition{p.definition.conditions.length === 1 ? "" : "s"}, usable as a filter in every report</>
      : <><b>Add a note on {p.date}</b>“{p.text}”, shown on every time chart</>;
  return (
    <div className="proposal" role="group" aria-label="Offer to save">
      <div className="what small">{what}</div>
      <div className="row">
        {p.state === "saved" ? <><span className="small">✓ Saved</span>{p.kind !== "note" && <button className="btn ghost small" onClick={onOpen}>{p.kind === "cohort" ? "View cohorts" : "View dashboards"}</button>}</>
          : !canEdit ? <span className="muted small">Saving needs the editor role</span>
            : <>
              <button className="btn ghost small" onClick={onDismiss}>Dismiss</button>
              <button className="btn primary small" disabled={p.state === "saving"} onClick={onAccept}>{p.kind === "dashboard" ? "Save…" : "Save"}</button>
            </>}
      </div>
      {p.error && <p className="error small" style={{ flexBasis: "100%", margin: 0 }}>{p.error}</p>}
    </div>
  );
}
