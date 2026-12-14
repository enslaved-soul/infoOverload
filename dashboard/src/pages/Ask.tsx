import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api } from "../api";
import { AIConnections } from "../components/AIConnections";
import { ReportView } from "../components/ReportView";
import { QueryRunner } from "../components/useReport";
import { normalizeReport, type AIStatus, type AskEvent, type AskTurn, type Report } from "../types";

interface Chart { title: string; raw: unknown; report: Report; result: unknown }
interface Turn {
  question: string;
  status: string;
  notes: string[];
  charts: Chart[];
  answer: string;
  error: string;
  done: boolean;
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
export function Ask({ project, projectName, explore, toast }: {
  project: string; projectName: string; explore: (r: Report) => void; toast: (m: string) => void;
}) {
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
    setTurns((ts) => [...ts, { question: q, status: "Starting", notes: [], charts: [], answer: "", error: "", done: false }]);
    setQuestion("");
    const ctl = new AbortController();
    abort.current = ctl;
    const onEvent = (e: AskEvent) => {
      switch (e.type) {
        case "status": update((t) => ({ ...t, status: e.text })); break;
        case "note": update((t) => ({ ...t, notes: [...t.notes, e.text] })); break;
        case "report": update((t) => ({ ...t, charts: [...t.charts, { title: e.title, raw: e.report, report: normalizeReport(e.report), result: e.result }] })); break;
        case "answer": update((t) => ({ ...t, answer: e.text })); break;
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
              {t.charts.map((c, j) => <AnswerChart key={j} project={project} chart={c} explore={explore} />)}
              {!t.done && <div className="ask-status" role="status"><span className="spinner" aria-hidden="true" />{t.status}…</div>}
              {t.answer && <div className="card ask-a"><AnswerText text={t.answer} /></div>}
              {t.error && <p className="error">{t.error}</p>}
              {t.done && t.usage && (
                <div className="muted small ask-meta">{t.usage.model} via {t.usage.connection} · {(t.usage.input_tokens + t.usage.output_tokens).toLocaleString()} tokens</div>
              )}
            </div>
          ))}
          <div ref={bottom} />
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
function AnswerChart({ project, chart, explore }: { project: string; chart: Chart; explore: (r: Report) => void }) {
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
        <button className="btn ghost small" onClick={() => explore(chart.report)}>Open in Insights</button>
      </div>
      <QueryRunner.Provider value={runner}>
        <ReportView project={project} report={chart.report} compact={!wide} />
      </QueryRunner.Provider>
    </div>
  );
}

/** The written answer: paragraphs, and lines starting with "- " or "• " as a list. Plain text only. */
function AnswerText({ text }: { text: string }) {
  const blocks = text.replace(/\*\*(.+?)\*\*/g, "$1").split(/\n{2,}/);
  return (
    <>
      {blocks.map((b, i) => {
        const lines = b.split("\n").map((l) => l.trim()).filter(Boolean);
        if (lines.length > 0 && lines.every((l) => /^[-•*]\s/.test(l))) {
          return <ul key={i}>{lines.map((l, j) => <li key={j}>{l.replace(/^[-•*]\s+/, "")}</li>)}</ul>;
        }
        return <p key={i}>{lines.join(" ")}</p>;
      })}
    </>
  );
}
