import { useCallback, useEffect, useState } from "react";
import { api, emailEnabled, splitEmails } from "../api";
import type { Dashboard, Digest, DigestInput, Share } from "../types";
import { getZone, zoneLabel } from "../zone";

const when = (iso: string | null) => (iso ? new Date(iso).toLocaleString(undefined, { timeZone: getZone(), month: "short", day: "numeric", hour: "numeric", minute: "2-digit" }) : "never");
const DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
const hourLabel = (h: number) => new Date(Date.UTC(2026, 0, 1, h)).toLocaleTimeString(undefined, { timeZone: "UTC", hour: "numeric" });
export const shareURL = (token: string) => `${location.origin}/?share=${encodeURIComponent(token)}`;

/** Share links (editors) and scheduled digests (project admins) for one dashboard. */
export function SharePanel({ dash, canAdmin, onClose, toast }: { dash: Dashboard; canAdmin: boolean; onClose: () => void; toast: (m: string) => void }) {
  const [shares, setShares] = useState<Share[]>([]);
  const [digests, setDigests] = useState<Digest[]>([]);
  const [fresh, setFresh] = useState<string | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [editing, setEditing] = useState<Digest | "new" | null>(null);

  const load = useCallback(() => {
    api.shares(dash.id).then(setShares).catch((e: Error) => setErr(e.message));
    if (canAdmin) api.digests(dash.id).then(setDigests).catch((e: Error) => setErr(e.message));
  }, [dash.id, canAdmin]);
  useEffect(() => { load(); }, [load]);

  const act = async (fn: () => Promise<unknown>, msg?: string) => {
    setErr(null);
    try { await fn(); if (msg) toast(msg); load(); } catch (e) { setErr((e as Error).message); }
  };
  const create = () => act(async () => { const r = await api.createShare(dash.id); setFresh(shareURL(r.token)); });
  const copy = (t: string) => navigator.clipboard?.writeText(t).then(() => toast("Copied"), () => toast("Copy failed"));

  return (
    <div className="card share-panel">
      <div className="card-head">
        <h3>Share “{dash.name}”</h3>
        <button className="btn ghost small" onClick={onClose}>Close</button>
      </div>
      {err && <p className="error small">{err}</p>}

      <div className="label" style={{ margin: "6px 0" }}>Read-only links</div>
      <p className="muted small" style={{ marginTop: 0 }}>
        Anyone with a link sees this dashboard's charts, without signing in, and can change the time range. They can't open other reports,
        see people or reach anything else in the project. Turn a link off to stop it working.
      </p>
      {fresh && (
        <div className="linkbox">
          <code className="mono">{fresh}</code>
          <button className="btn small" onClick={() => copy(fresh)}>Copy</button>
          <span className="muted small">Shown once: copy it now. It works until you turn it off.</span>
        </div>
      )}
      {shares.length > 0 && (
        <ul className="audit">
          {shares.map((s) => (
            <li key={s.id}>
              <span className="muted small">Made {when(s.created_at)}</span>
              <span>Last opened {when(s.last_viewed_at)}{" · "}
                <button className="link small danger" onClick={() => confirm("Turn this link off? Anyone using it loses access at once.") && act(() => api.deleteShare(s.id), "Link turned off")}>Turn off</button>
              </span>
            </li>
          ))}
        </ul>
      )}
      <button className="btn" style={{ marginTop: 8 }} onClick={create}>Create a link</button>

      {canAdmin && (
        <>
          <div className="label" style={{ margin: "18px 0 6px" }}>Scheduled digest</div>
          <p className="muted small" style={{ marginTop: 0 }}>
            Posts each card's headline number (with the change against the previous period) to Slack or any webhook, every day or week, at an hour in the project's time zone ({zoneLabel()}).
          </p>
          {digests.map((d) => (
            <div className="digest" key={d.id}>
              <span>
                <b>{d.frequency === "daily" ? "Every day" : `Every ${DAYS[d.weekday]}`}</b> at {hourLabel(d.hour)} to {[d.webhook && <span key="w" className="mono">{d.webhook}</span>, d.emails?.length ? <span key="e">{d.emails.join(", ")}</span> : null].filter(Boolean).flatMap((x, i) => (i ? [" and ", x] : [x]))}
                {!d.enabled && <span className="chip">paused</span>}
                <span className="muted small"> · last sent {when(d.last_run_at)}{d.enabled && <> · next {when(d.next_run_at)}</>}</span>
                {d.last_error && <span className="error small"> · last attempt failed: {d.last_error}</span>}
              </span>
              <span className="row">
                <button className="btn ghost small" onClick={() => act(async () => { const r = await api.sendDigest(d.id); toast(r.delivered ? "Sent" : `Not delivered: ${r.error}`); })}>Send now</button>
                <button className="btn ghost small" onClick={() => setEditing(d)}>Edit</button>
                <button className="btn ghost small danger" onClick={() => confirm("Delete this digest?") && act(() => api.deleteDigest(d.id), "Digest deleted")}>Delete</button>
              </span>
            </div>
          ))}
          {editing ? (
            <DigestForm digest={editing === "new" ? undefined : editing} onCancel={() => setEditing(null)}
              onSave={(input) => act(async () => {
                if (editing === "new") await api.createDigest(dash.id, input); else await api.updateDigest(editing.id, input);
                setEditing(null);
              }, "Digest saved")} />
          ) : <button className="btn" style={{ marginTop: 8 }} onClick={() => setEditing("new")}>+ Add a digest</button>}
        </>
      )}
    </div>
  );
}

function DigestForm({ digest, onSave, onCancel }: { digest?: Digest; onSave: (d: DigestInput) => void; onCancel: () => void }) {
  const [d, setD] = useState<DigestInput>({
    webhook_url: "", frequency: digest?.frequency ?? "weekly", hour: digest?.hour ?? 9, weekday: digest?.weekday ?? 1, enabled: digest?.enabled ?? true,
  });
  const [emails, setEmails] = useState((digest?.emails ?? []).join(", "));
  const [removeHook, setRemoveHook] = useState(false);
  const [mailOn, setMailOn] = useState(false);
  useEffect(() => { emailEnabled().then(setMailOn); }, []);
  const set = (p: Partial<DigestInput>) => setD({ ...d, ...p });
  const submit = () => onSave({ ...d, ...(mailOn ? { emails: splitEmails(emails) } : {}), remove_webhook: removeHook && !d.webhook_url.trim() });
  return (
    <form className="digest-form" onSubmit={(e) => { e.preventDefault(); submit(); }}>
      <div className="row wrap">
        <select value={d.frequency} onChange={(e) => set({ frequency: e.target.value as DigestInput["frequency"] })} aria-label="How often">
          <option value="daily">Every day</option><option value="weekly">Every week</option>
        </select>
        {d.frequency === "weekly" && (
          <select value={d.weekday} onChange={(e) => set({ weekday: Number(e.target.value) })} aria-label="Day">
            {DAYS.map((n, i) => <option key={n} value={i}>on {n}</option>)}
          </select>
        )}
        <select value={d.hour} onChange={(e) => set({ hour: Number(e.target.value) })} aria-label="Hour">
          {Array.from({ length: 24 }, (_, h) => <option key={h} value={h}>at {hourLabel(h)}</option>)}
        </select>
      </div>
      {mailOn && <input value={emails} onChange={(e) => setEmails(e.target.value)} aria-label="Email to" placeholder="Email to: ada@example.com, grace@example.com (people with an account here)" style={{ width: "100%", marginTop: 8 }} />}
      <input type="url" value={d.webhook_url} onChange={(e) => set({ webhook_url: e.target.value })} required={!digest && !(mailOn && splitEmails(emails).length > 0)} aria-label="Webhook URL"
        placeholder={digest?.webhook ? `${digest.webhook} (leave empty to keep)` : mailOn ? "Webhook URL (optional with email)" : "https://hooks.slack.com/services/…"} style={{ width: "100%", marginTop: 8 }} />
      {digest?.webhook && mailOn && <label className="check small" style={{ marginTop: 6 }}><input type="checkbox" checked={removeHook} onChange={(e) => setRemoveHook(e.target.checked)} /> Remove the webhook (email only)</label>}
      <label className="check" style={{ marginTop: 8 }}><input type="checkbox" checked={d.enabled} onChange={(e) => set({ enabled: e.target.checked })} /> Enabled</label>
      <div className="row" style={{ marginTop: 8 }}>
        <button className="btn primary small">Save</button>
        <button type="button" className="btn ghost small" onClick={onCancel}>Cancel</button>
      </div>
    </form>
  );
}
