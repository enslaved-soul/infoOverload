import { useCallback, useEffect, useState } from "react";
import { api } from "../api";
import type { AIConnection, AIConnectionInput, AIProvider } from "../types";

/** Model ids offered as suggestions; any id the provider accepts works. */
const SUGGESTED: Record<AIProvider, string[]> = {
  anthropic: ["claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"],
  openai: ["gpt-5", "gpt-5-mini", "gemini-2.5-pro", "llama3.3"],
};
const ENDPOINTS: [string, string][] = [
  ["OpenAI", "https://api.openai.com/v1"],
  ["Google Gemini", "https://generativelanguage.googleapis.com/v1beta/openai"],
  ["OpenRouter", "https://openrouter.ai/api/v1"],
  ["Groq", "https://api.groq.com/openai/v1"],
  ["Ollama on this network", "http://ollama:11434/v1"],
];

interface Draft { id?: string; name: string; provider: AIProvider; model: string; base_url: string; key: string; removeKey: boolean; share_results: boolean; is_default: boolean; key_hint?: string }

const blank = (first: boolean): Draft => ({ name: "Claude", provider: "anthropic", model: "claude-opus-5-5", base_url: "", key: "", removeKey: false, share_results: true, is_default: first });

/**
 * Settings for "Ask AI": the provider accounts that answer questions. Keys are write-only: they are encrypted on
 * the server and only a hint (the first and last characters) ever comes back.
 */
export function AIConnections({ toast, onChanged }: { toast: (m: string) => void; onChanged: () => void }) {
  const [list, setList] = useState<AIConnection[] | null>(null);
  const [allowPrivate, setAllowPrivate] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [busy, setBusy] = useState("");
  const [tests, setTests] = useState<Record<string, string>>({});

  const load = useCallback(() => api.aiConnections().then((r) => { setList(r.connections); setAllowPrivate(r.allow_private_endpoints); setErr(null); }).catch((e: Error) => setErr(e.message)), []);
  useEffect(() => { load(); }, [load]);

  const edit = (c: AIConnection) => setDraft({ id: c.id, name: c.name, provider: c.provider, model: c.model, base_url: c.base_url, key: "", removeKey: false, share_results: c.share_results, is_default: c.is_default, key_hint: c.has_key ? c.key_hint : undefined });

  const save = async () => {
    if (!draft) return;
    const body: AIConnectionInput = { name: draft.name, provider: draft.provider, model: draft.model, base_url: draft.provider === "openai" ? draft.base_url : "", share_results: draft.share_results, is_default: draft.is_default };
    if (draft.key.trim()) body.api_key = draft.key.trim();
    else if (draft.removeKey) body.api_key = "";
    setBusy("save");
    try {
      if (draft.id) await api.updateAIConnection(draft.id, body); else await api.createAIConnection(body);
      toast(draft.id ? `Saved “${draft.name}”` : `Added “${draft.name}”`);
      setDraft(null);
      await load();
      onChanged();
    } catch (e) { toast((e as Error).message); }
    setBusy("");
  };
  const test = async (c: AIConnection) => {
    setBusy("test" + c.id);
    setTests((t) => ({ ...t, [c.id]: "Testing…" }));
    try {
      const r = await api.testAIConnection(c.id);
      setTests((t) => ({ ...t, [c.id]: r.ok ? `✓ Works: “${r.reply}” in ${((r.ms ?? 0) / 1000).toFixed(1)} s` : `✕ ${r.error}` }));
    } catch (e) { setTests((t) => ({ ...t, [c.id]: `✕ ${(e as Error).message}` })); }
    setBusy("");
  };
  const remove = async (c: AIConnection) => {
    if (!confirm(`Remove “${c.name}”? Its API key is deleted from the server.`)) return;
    try { await api.deleteAIConnection(c.id); toast(`Removed “${c.name}”`); await load(); onChanged(); } catch (e) { toast((e as Error).message); }
  };
  const makeDefault = async (c: AIConnection) => {
    try { await api.updateAIConnection(c.id, { is_default: true }); await load(); onChanged(); } catch (e) { toast((e as Error).message); }
  };

  if (err) return <p className="error">{err}</p>;
  if (!list) return <div className="card empty">Loading…</div>;
  const d = draft;
  const keyNeeded = d && !d.key_hint && (d.provider === "anthropic" || !d.base_url || d.base_url.startsWith("https://api.openai.com"));
  return (
    <>
      <div className="card">
        <div className="card-head">
          <h3>AI connections</h3>
          {!draft && <button className="btn primary small" onClick={() => setDraft(blank(list.length === 0))}>Add connection</button>}
        </div>
        <p className="muted small" style={{ marginTop: 0 }}>
          The model and API key that answer questions in Ask AI, used for everyone in this installation and billed to that key’s account.
          Keys are encrypted on the server and never shown again; only their first and last characters are displayed.
        </p>
        {list.length === 0 && !draft && <div className="empty">No connection yet. Add one with your Anthropic or OpenAI key, or any OpenAI-compatible endpoint.</div>}
        {list.length > 0 && (
          <div className="scroll-x">
            <table className="data">
              <thead><tr><th>Connection</th><th>Model</th><th>Key</th><th>Last 30 days</th><th /></tr></thead>
              <tbody>
                {list.map((c) => (
                  <tr key={c.id}>
                    <td><b>{c.name}</b> {c.is_default && <span className="chip">default</span>}
                      <div className="muted small">{c.provider === "anthropic" ? "Anthropic" : c.base_url}{!c.share_results && " · numbers not shared"}</div>
                      {tests[c.id] && <div className={`small ${tests[c.id].startsWith("✕") ? "error" : "muted"}`}>{tests[c.id]}</div>}</td>
                    <td><code>{c.model}</code></td>
                    <td>{c.has_key ? <code>{c.key_hint}</code> : <span className="muted small">none</span>}</td>
                    <td className="muted small">{c.questions_30d} questions<br />{fmtTokens(c.input_tokens_30d)} in · {fmtTokens(c.output_tokens_30d)} out</td>
                    <td className="actions">
                      <div className="row wrap" style={{ justifyContent: "flex-end" }}>
                        <button className="btn ghost small" disabled={busy === "test" + c.id} onClick={() => test(c)}>Test</button>
                        {!c.is_default && <button className="btn ghost small" onClick={() => makeDefault(c)}>Make default</button>}
                        <button className="btn ghost small" onClick={() => edit(c)}>Edit</button>
                        <button className="btn ghost small danger" aria-label={`Remove ${c.name}`} onClick={() => remove(c)}>✕</button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {d && (
        <div className="card" style={{ marginTop: 16 }}>
          <h3 style={{ marginBottom: 12 }}>{d.id ? `Edit “${d.name}”` : "New connection"}</h3>
          <div className="form-grid">
            <div className="field">
              <label htmlFor="ai-provider">Provider</label>
              <select id="ai-provider" value={d.provider} onChange={(e) => {
                const p = e.target.value as AIProvider;
                setDraft({ ...d, provider: p, model: SUGGESTED[p][0], base_url: p === "openai" ? (d.base_url || ENDPOINTS[0][1]) : "", name: d.id ? d.name : p === "anthropic" ? "Claude" : "OpenAI", key: "" });
              }}>
                <option value="anthropic">Anthropic (Claude)</option>
                <option value="openai">OpenAI or OpenAI-compatible</option>
              </select>
            </div>
            <div className="field">
              <label htmlFor="ai-name">Name</label>
              <input id="ai-name" value={d.name} maxLength={60} onChange={(e) => setDraft({ ...d, name: e.target.value })} />
            </div>
            <div className="field">
              <label htmlFor="ai-model">Model</label>
              <input id="ai-model" list="ai-models" value={d.model} onChange={(e) => setDraft({ ...d, model: e.target.value.trim() })} spellCheck={false} />
              <datalist id="ai-models">{SUGGESTED[d.provider].map((m) => <option key={m} value={m} />)}</datalist>
            </div>
            {d.provider === "openai" && (
              <div className="field">
                <label htmlFor="ai-base">Endpoint</label>
                <input id="ai-base" list="ai-endpoints" value={d.base_url} placeholder="https://api.openai.com/v1" spellCheck={false} onChange={(e) => setDraft({ ...d, base_url: e.target.value.trim() })} />
                <datalist id="ai-endpoints">{ENDPOINTS.map(([n, u]) => <option key={u} value={u}>{n}</option>)}</datalist>
                <div className="muted small">{allowPrivate ? "Endpoints on this network (such as Ollama) are allowed." : "HTTPS on the public internet. A server operator can allow local endpoints such as Ollama with AI_ALLOW_PRIVATE_ENDPOINTS=1."}</div>
              </div>
            )}
            <div className="field" style={{ gridColumn: "1 / -1" }}>
              <label htmlFor="ai-key">API key</label>
              <input id="ai-key" type="password" autoComplete="off" spellCheck={false} value={d.key}
                placeholder={d.key_hint ? `Saved (${d.key_hint}). Leave empty to keep it.` : keyNeeded ? "Required" : "Optional for endpoints that need none"}
                onChange={(e) => setDraft({ ...d, key: e.target.value, removeKey: false })} />
              {d.key_hint && d.provider === "openai" && (
                <label className="check small" style={{ marginTop: 6 }}><input type="checkbox" checked={d.removeKey} onChange={(e) => setDraft({ ...d, removeKey: e.target.checked, key: "" })} />Remove the saved key</label>
              )}
            </div>
          </div>
          <label className="check" style={{ marginTop: 6 }}>
            <input type="checkbox" checked={d.share_results} onChange={(e) => setDraft({ ...d, share_results: e.target.checked })} />
            Share report numbers with the model <span className="muted small">(it writes answers from them; off: it only picks the reports, the numbers stay here, and answers describe the charts)</span>
          </label>
          <label className="check" style={{ marginTop: 6 }}>
            <input type="checkbox" checked={d.is_default} onChange={(e) => setDraft({ ...d, is_default: e.target.checked })} />Use for questions by default
          </label>
          <p className="muted small">Sent to the provider with each question: the question, the project’s event and property names{d.share_results ? ", and the results of the reports it runs" : ""}. Never API keys, accounts or raw events.</p>
          <div className="row">
            <button className="btn primary" disabled={busy === "save" || !d.name.trim() || !d.model || (!!keyNeeded && !d.key.trim())} onClick={save}>{d.id ? "Save" : "Add connection"}</button>
            <button className="btn ghost" onClick={() => setDraft(null)}>Cancel</button>
          </div>
        </div>
      )}
    </>
  );
}

function fmtTokens(n: number) {
  return n >= 1e6 ? `${(n / 1e6).toFixed(1)}M` : n >= 1e3 ? `${Math.round(n / 1e3)}k` : String(n);
}
