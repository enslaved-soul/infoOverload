import { useCallback, useEffect, useState, type FormEvent } from "react";
import { api, validFilter, emailEnabled, splitEmails } from "../api";
import { EventSelect, FilterList, useProjectMeta } from "../components/Builder";
import { fmt } from "../components/Charts";
import type { Alert, AlertDefinition, AlertEvent } from "../types";

const when = (iso: string | null) => (iso ? new Date(iso).toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" }) : "not yet");

const newDef = (): AlertDefinition => ({ event: "", measure: "total", filters: [], window: "day", condition: "drops", threshold: 30 });

/** The condition in words, e.g. "signup events drop 30% below usual (per day)". */
export function describe(d: AlertDefinition): string {
  const what = d.measure === "unique_users" ? (d.event ? `people doing ${d.event}` : "active people") : `${d.event || "all"} events`;
  const per = `per ${d.window}`;
  switch (d.condition) {
    case "above": return `${what} go above ${fmt(d.threshold)} ${per}`;
    case "below": return `${what} go below ${fmt(d.threshold)} ${per}`;
    case "drops": return `${what} drop ${fmt(d.threshold)}% below usual (${per})`;
    default: return `${what} rise ${fmt(d.threshold)}% above usual (${per})`;
  }
}

function AlertForm({ project, alert, onSaved, onCancel }: { project: string; alert?: Alert; onSaved: (a: Alert) => void; onCancel: () => void }) {
  const { events, cohorts } = useProjectMeta(project);
  const [name, setName] = useState(alert?.name ?? "");
  const [def, setDef] = useState<AlertDefinition>(alert?.definition ?? newDef());
  const [webhook, setWebhook] = useState("");
  const [emails, setEmails] = useState((alert?.emails ?? []).join(", "));
  const [removeHook, setRemoveHook] = useState(false);
  const [mailOn, setMailOn] = useState(false);
  useEffect(() => { emailEnabled().then(setMailOn); }, []);
  const [enabled, setEnabled] = useState(alert?.enabled ?? true);
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const set = (p: Partial<AlertDefinition>) => setDef({ ...def, ...p });
  const relative = def.condition === "drops" || def.condition === "rises";

  const submit = async (e: FormEvent) => {
    e.preventDefault(); setBusy(true); setErr(null);
    const body = {
      name: name.trim(), definition: { ...def, filters: def.filters.filter(validFilter) }, webhook_url: webhook.trim(), enabled,
      ...(mailOn ? { emails: splitEmails(emails) } : {}), remove_webhook: removeHook && !webhook.trim(),
    };
    try { onSaved(alert ? await api.updateAlert(alert.id, body) : await api.createAlert(project, body)); }
    catch (x) { setErr((x as Error).message); setBusy(false); }
  };
  return (
    <form className="card alert-form" onSubmit={submit}>
      <h3 style={{ marginBottom: 12 }}>{alert ? `Edit “${alert.name}”` : "New alert"}</h3>
      <div className="field"><label htmlFor="al-name">Name</label><input id="al-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Signups dropped" required /></div>
      <div className="row wrap">
        <div className="field" style={{ flex: 2, minWidth: 200 }}>
          <label>Measure</label>
          <div className="row">
            <select value={def.measure} onChange={(e) => set({ measure: e.target.value as AlertDefinition["measure"] })} aria-label="Measure">
              <option value="total">Count of</option><option value="unique_users">People doing</option>
            </select>
            <div style={{ flex: 1 }}><EventSelect events={events} value={def.event} allLabel="Any event" label="Alert event" onChange={(v) => set({ event: v })} /></div>
          </div>
        </div>
        <div className="field" style={{ flex: 1, minWidth: 140 }}>
          <label htmlFor="al-window">Each</label>
          <select id="al-window" value={def.window} onChange={(e) => set({ window: e.target.value as AlertDefinition["window"] })}>
            <option value="hour">Hour</option><option value="day">Day</option>
          </select>
        </div>
      </div>
      <div className="row wrap">
        <div className="field" style={{ flex: 2, minWidth: 200 }}>
          <label htmlFor="al-cond">Alert when it</label>
          <select id="al-cond" value={def.condition} onChange={(e) => set({ condition: e.target.value as AlertDefinition["condition"], threshold: e.target.value === "drops" || e.target.value === "rises" ? 30 : def.threshold })}>
            <option value="drops">drops below usual by</option><option value="rises">rises above usual by</option>
            <option value="below">goes below</option><option value="above">goes above</option>
          </select>
        </div>
        <div className="field" style={{ flex: 1, minWidth: 120 }}>
          <label htmlFor="al-th">{relative ? "Percent" : "Value"}</label>
          <input id="al-th" type="number" min={0} step="any" value={def.threshold} onChange={(e) => set({ threshold: Number(e.target.value) })} required />
        </div>
      </div>
      <p className="muted small" style={{ marginTop: -6 }}>
        {relative ? `“Usual” is the average of the same ${def.window === "hour" ? "hour on each of the previous 7 days" : "measure over the previous 7 days"}. ` : ""}
        Checked once each {def.window} has closed (plus 5 minutes for late events). You're told when it starts and when it ends, not every check in between.
      </p>
      <FilterList project={project} event={def.event} filters={def.filters} cohorts={cohorts} onChange={(f) => set({ filters: f })} />
      {mailOn && (
        <div className="field">
          <label htmlFor="al-emails">Email to</label>
          <input id="al-emails" value={emails} onChange={(e) => setEmails(e.target.value)} placeholder="ada@example.com, grace@example.com" />
          <span className="muted small">People with an account here, separated by commas (at most 10). Leave the webhook empty to use email only.</span>
        </div>
      )}
      <div className="field">
        <label htmlFor="al-hook">Webhook URL{mailOn ? " (optional with email)" : ""}</label>
        <input id="al-hook" type="url" value={webhook} onChange={(e) => setWebhook(e.target.value)} required={!alert && !(mailOn && splitEmails(emails).length > 0)}
          placeholder={alert?.webhook ? `${alert.webhook} (leave empty to keep)` : "https://hooks.slack.com/services/…"} />
        {alert?.webhook && mailOn && <label className="check small"><input type="checkbox" checked={removeHook} onChange={(e) => setRemoveHook(e.target.checked)} /> Remove the webhook (email only)</label>}
        <span className="muted small">
          A Slack incoming webhook works as is (so do Mattermost and Google Chat); anything else receives JSON with a <code>text</code> line and an <code>alert</code> object.
          Must be a public https address. It's stored as a secret and shown only as its host.
        </span>
      </div>
      <label className="check"><input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} /> Enabled</label>
      {err && <p className="error small">{err}</p>}
      <div className="row" style={{ marginTop: 12 }}>
        <button className="btn primary" disabled={busy}>{alert ? "Save" : "Create alert"}</button>
        <button type="button" className="btn ghost" onClick={onCancel}>Cancel</button>
      </div>
    </form>
  );
}

function History({ id }: { id: string }) {
  const [evs, setEvs] = useState<AlertEvent[] | null>(null);
  useEffect(() => { api.alertEvents(id).then(setEvs).catch(() => setEvs([])); }, [id]);
  if (!evs) return <p className="muted small">Loading…</p>;
  if (!evs.length) return <p className="muted small">No messages sent yet.</p>;
  return (
    <ul className="audit">
      {evs.map((e, i) => (
        <li key={i}>
          <span className="muted small mono">{when(e.at)}</span>
          <span>
            <b>{e.state}</b>{e.value !== null && <> · value {fmt(e.value)}</>}{e.baseline !== null && <> (usual {fmt(Math.round(e.baseline * 100) / 100)})</>}
            {" · "}{e.delivered ? "delivered" : <span className="error">not delivered: {e.error}</span>}
          </span>
        </li>
      ))}
    </ul>
  );
}

export function Alerts({ project, toast }: { project: string; toast: (m: string) => void }) {
  const [alerts, setAlerts] = useState<Alert[] | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [editing, setEditing] = useState<Alert | "new" | null>(null);
  const [history, setHistory] = useState<string | null>(null);

  const load = useCallback(() => api.alerts(project).then(setAlerts).catch((e: Error) => setErr(e.message)), [project]);
  useEffect(() => { load(); }, [load]);

  const test = async (a: Alert) => {
    try {
      const r = await api.testAlert(a.id);
      toast(r.delivered ? `Test sent. Right now: ${fmt(r.value)}${r.breached ? " (would alert)" : ""}` : `Not delivered: ${r.error}`);
      if (history === a.id) setHistory(null);
    } catch (e) { toast((e as Error).message); }
  };
  const toggle = async (a: Alert) => {
    try { await api.updateAlert(a.id, { name: a.name, definition: a.definition, webhook_url: "", enabled: !a.enabled }); load(); }
    catch (e) { toast((e as Error).message); }
  };
  const remove = async (a: Alert) => {
    if (!confirm(`Delete the alert “${a.name}”?`)) return;
    try { await api.deleteAlert(a.id); toast("Alert deleted"); load(); } catch (e) { toast((e as Error).message); }
  };

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Alerts</h1>
          <div className="muted small" style={{ marginTop: 4 }}>Get a message in Slack (or any webhook) when a metric drops, spikes or crosses a line.</div>
        </div>
        {!editing && <button className="btn primary" onClick={() => setEditing("new")}>New alert</button>}
      </div>
      {err && <p className="error">{err}</p>}
      {editing && (
        <AlertForm project={project} alert={editing === "new" ? undefined : editing} onCancel={() => setEditing(null)}
          onSaved={(a) => { setEditing(null); toast(`Saved “${a.name}”`); load(); }} />
      )}
      {!alerts ? <div className="card empty">Loading…</div> : alerts.length === 0 && !editing ? (
        <div className="card empty">
          <h2 style={{ marginBottom: 8 }}>No alerts yet</h2>
          <p className="muted" style={{ marginTop: 0 }}>For example: tell the team in Slack when signups drop 30% below a normal day.</p>
          <button className="btn primary" onClick={() => setEditing("new")}>Create an alert</button>
        </div>
      ) : (
        <div className="alert-list">
          {alerts.map((a) => (
            <div className={`card alert ${a.state}${a.enabled ? "" : " off"}`} key={a.id}>
              <div className="card-head">
                <h3>
                  {a.name}{" "}
                  <span className={`chip state ${a.enabled ? a.state : "off"}`}>{!a.enabled ? "paused" : a.state === "firing" ? "● firing" : "ok"}</span>
                </h3>
                <div className="row wrap">
                  <button className="btn ghost small" onClick={() => test(a)}>Send test</button>
                  <button className="btn ghost small" onClick={() => toggle(a)}>{a.enabled ? "Pause" : "Resume"}</button>
                  <button className="btn ghost small" onClick={() => setEditing(a)}>Edit</button>
                  <button className="btn ghost small danger" onClick={() => remove(a)}>Delete</button>
                </div>
              </div>
              <p style={{ margin: "4px 0" }}>When {describe(a.definition)}.</p>
              <div className="muted small">
                Last check {when(a.checked_at)}{a.last_value !== null && <>: {fmt(a.last_value)}</>}
                {a.last_baseline !== null && <> (usual {fmt(Math.round(a.last_baseline * 100) / 100)})</>}
                {a.enabled && <> · next {when(a.next_check_at)}</>} · sends to {[a.webhook && <span key="w" className="mono">{a.webhook}</span>, a.emails?.length ? <span key="e">{a.emails.join(", ")}</span> : null].filter(Boolean).flatMap((x, i) => (i ? [" and ", x] : [x]))}
              </div>
              {a.last_error && <p className="error small" style={{ margin: "6px 0 0" }}>Last check failed: {a.last_error}</p>}
              <button className="link small" style={{ marginTop: 6 }} onClick={() => setHistory(history === a.id ? null : a.id)}>{history === a.id ? "Hide history" : "History"}</button>
              {history === a.id && <History id={a.id} />}
            </div>
          ))}
        </div>
      )}
    </>
  );
}
