import { useCallback, useEffect, useState } from "react";
import { Bar, BarChart, ResponsiveContainer, Tooltip, XAxis } from "recharts";
import { api } from "../api";
import { duration, fmt, Tile } from "../components/Charts";
import type { SystemInfo, Tuning } from "../types";

const bytes = (n: number) => {
  const u = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return `${n >= 10 || i === 0 ? Math.round(n) : n.toFixed(1)} ${u[i]}`;
};
const ago = (iso: string | null) => {
  if (!iso) return "never";
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  return s < 90 ? "just now" : s < 5400 ? `${Math.round(s / 60)} min ago` : s < 172800 ? `${Math.round(s / 3600)} h ago` : `${Math.round(s / 86400)} days ago`;
};
const ms = (n: number) => (n < 1000 ? `${Math.round(n)} ms` : n < 60_000 ? `${(n / 1000).toFixed(1)} s` : duration(n / 1000));
const hour = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: "numeric" });

type NumKey = "query_memory_mb" | "query_timeout_seconds" | "ingest_max_event_age_days";
type BoolKey = "demo_enabled" | "alerts_enabled" | "digests_enabled";
const NUMBERS: { key: NumKey; label: string; unit: string; hint: string }[] = [
  { key: "query_memory_mb", label: "Memory per report", unit: "MB", hint: "ClickHouse stops a report that needs more; bigger breakdowns and long ranges need more. Keep the total of a few concurrent reports under the server's memory." },
  { key: "query_timeout_seconds", label: "Report time limit", unit: "seconds", hint: "Longer lets heavy reports finish; shorter keeps the server responsive for everyone." },
  { key: "ingest_max_event_age_days", label: "Oldest event the SDKs may send", unit: "days", hint: "Older events are dropped on arrival (offline devices and wrong clocks). 0 uses the ingest service's INGEST_MAX_EVENT_AGE. Applies within about 10 seconds. Import has no limit." },
];
const SWITCHES: { key: BoolKey; label: string; hint: string }[] = [
  { key: "alerts_enabled", label: "Check alerts", hint: "Off pauses every alert; they stay saved and resume when it's back on." },
  { key: "digests_enabled", label: "Send dashboard digests", hint: "Off holds scheduled digests; when it's back on, any that were due go out once." },
  { key: "demo_enabled", label: "Public demo", hint: "The “Explore the live demo” button on the sign-in page. Needs DEMO_PROJECT_ID on the server." },
];

/** Instance control panel (owners and admins): health, usage, settings that tune the product, and maintenance. */
export function ControlPanel({ isOwner, toast }: { isOwner: boolean; toast: (m: string) => void }) {
  const [info, setInfo] = useState<SystemInfo | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [draft, setDraft] = useState<Partial<Tuning>>({});
  const [busy, setBusy] = useState("");
  const [open, setOpen] = useState<number | null>(null);

  const load = useCallback(() => api.system().then((i) => { setInfo(i); setErr(null); }).catch((e: Error) => setErr(e.message)), []);
  useEffect(() => { load(); const t = setInterval(load, 30_000); return () => clearInterval(t); }, [load]);

  if (!info) return <>{err ? <p className="error">{err}</p> : <div className="card empty">Loading…</div>}</>;
  const t = { ...info.tuning, ...draft };
  const dirty = Object.keys(draft).length > 0;
  const save = async (patch: Record<string, unknown>) => {
    setBusy("save");
    try { await api.updateTuning(patch); setDraft({}); toast("Settings saved; they apply within a few seconds"); await load(); } catch (e) { toast((e as Error).message); }
    setBusy("");
  };
  const action = async (name: string, body: Record<string, string> = {}, confirmText?: string) => {
    if (confirmText && !confirm(confirmText)) return;
    setBusy(name);
    try { await api.systemAction({ action: name, ...body }); toast("Done"); await load(); } catch (e) { toast((e as Error).message); }
    setBusy("");
  };

  // The fullest disk (on a cluster, across replicas) is the one that matters.
  const disk = [...(info.disks.data ?? [])].sort((a, b) => a.free / a.total - b.free / b.total)[0];
  const events = info.tables.data?.find((x) => x.table === "events");
  const day = info.projects.data?.reduce((a, p) => a + p.last_24h, 0) ?? 0;
  const q = info.queries.data;
  const j = info.jobs.data;
  const sectionErr = (e?: string) => e ? <p className="error small">Couldn't load: {e}</p> : null;

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Control panel</h1>
          <div className="muted small" style={{ marginTop: 4 }}>How this installation is doing, and the settings that tune it. Updated every 30 seconds.</div>
        </div>
        <button className="btn" onClick={load}>Refresh</button>
      </div>
      {err && <p className="error">{err}</p>}

      <div className="tiles cp-tiles">
        <Tile label="Events stored" value={events?.rows ?? 0} hint={events ? bytes(events.bytes) + " on disk" : undefined} />
        <Tile label="Events in the last 24 h" value={day} hint="by event time, all projects" />
        <Tile label="Disk free" value={disk ? Math.round((disk.free / disk.total) * 100) : 0} format={(n) => `${n}%`} hint={disk ? `${bytes(disk.free)} of ${bytes(disk.total)}${disk.replica ? ` on ${disk.replica}` : ""}` : undefined} />
        <Tile label="Reports (24 h)" value={q?.count ?? 0} hint={q ? `${fmt(q.failed)} failed · median ${ms(q.p50_ms ?? 0)} · 95% under ${ms(q.p95_ms ?? 0)}` : undefined} />
      </div>
      <div className="cp-grid">
        <div className="card">
          <h3 style={{ marginBottom: 8 }}>Events per hour (last 24 h)</h3>
          {sectionErr(info.hourly.error)}
          <div className="chart-wrap sm">
            <ResponsiveContainer width="100%" height="100%">
              <BarChart data={(info.hourly.data ?? []).map((h) => ({ label: hour(h.hour), Events: h.events }))} margin={{ top: 4, right: 4, bottom: 0, left: 4 }}>
                <XAxis dataKey="label" tickLine={false} axisLine={false} tick={{ fill: "var(--text-2)", fontSize: 11 }} minTickGap={20} />
                <Tooltip cursor={{ fill: "var(--surface-2)" }} contentStyle={{ background: "var(--surface)", border: "1px solid var(--border)", fontSize: 12 }} />
                <Bar dataKey="Events" fill="var(--accent)" radius={[3, 3, 0, 0]} isAnimationActive={false} />
              </BarChart>
            </ResponsiveContainer>
          </div>
        </div>
        <div className="card">
          <h3 style={{ marginBottom: 8 }}>Services</h3>
          <dl className="kv-list">
            <dt>ClickHouse</dt><dd>{info.clickhouse.error ? <span className="error">down: {info.clickhouse.error}</span> : <>● up {duration(info.clickhouse.data.uptime_seconds)} · {info.clickhouse.data.version}</>}</dd>
            {info.cluster && <>
              <dt>Replicas</dt>
              <dd>
                {info.replicas.error ? <span className="error">{info.replicas.error}</span> : (info.replicas.data ?? []).map((r) => (
                  <div key={r.replica}>
                    {r.active ? <>● {r.replica}{r.read_only ? <span className="error"> · read-only ({r.read_only} tables)</span> : null}{r.delay_seconds > 0 ? ` · ${duration(r.delay_seconds)} behind` : ""}{r.queue > 0 ? ` · ${fmt(r.queue)} queued` : ""}</>
                      : <span className="error">○ {r.replica} down: it catches up when it is back</span>}
                  </div>
                ))}
              </dd>
            </>}
            <dt>Backups</dt><dd><BackupStatus b={info.backup} /></dd>
            <dt>Email</dt>
            <dd>
              {info.email.error ? <span className="error">{info.email.error}</span> : !info.email.data.enabled
                ? <span className="muted">not set up: invites and resets are links you pass on (set SMTP_HOST and SMTP_FROM)</span>
                : <>
                  ● {info.email.data.from} via {info.email.data.host} · {fmt(info.email.data.sent_24h ?? 0)} sent today
                  {(info.email.data.pending ?? 0) > 0 && <> · {fmt(info.email.data.pending ?? 0)} waiting</>}
                  {(info.email.data.failed_7d ?? 0) > 0 && <span className="error"> · {fmt(info.email.data.failed_7d ?? 0)} failed this week{info.email.data.last_error ? `: ${info.email.data.last_error}` : ""}</span>}
                </>}
              <div><button className="btn ghost small" style={{ marginTop: 4 }} disabled={busy === "mail"} onClick={async () => {
                setBusy("mail");
                try { const r = await api.testEmail(); toast(r.ok ? `Sent a test email to ${r.to}` : `Email failed: ${r.error}`); } catch (e) { toast((e as Error).message); }
                setBusy("");
              }}>Send me a test email</button></div>
            </dd>
            <dt>Postgres</dt><dd>{info.postgres.error ? <span className="error">down: {info.postgres.error}</span> : <>● up · {info.postgres.data.version} · {bytes(info.postgres.data.bytes)}</>}</dd>
            {j && <>
              <dt>People</dt><dd>{j.users} accounts · {j.active_sessions} signed-in sessions</dd>
              <dt>Alerts</dt><dd>{j.alerts} on{info.tuning.alerts_enabled ? "" : " (paused)"} · {j.alerts_firing} firing{j.alerts_failing ? <span className="error"> · {j.alerts_failing} failing</span> : null}</dd>
              <dt>Digests</dt><dd>{j.digests} scheduled{info.tuning.digests_enabled ? "" : " (paused)"}{j.digests_failing ? <span className="error"> · {j.digests_failing} failing</span> : null}</dd>
              <dt>Share links</dt><dd>{j.shares}</dd>
              <dt>Deletions</dt><dd>{j.deletions_running} running{j.deletions_failed_7d ? <span className="error"> · {j.deletions_failed_7d} failed this week</span> : null}</dd>
            </>}
          </dl>
          {sectionErr(info.jobs.error)}
        </div>
      </div>

      <div className="card" style={{ marginTop: 16 }}>
        <div className="card-head">
          <h3>Settings</h3>
          {dirty && <div className="row"><button className="btn ghost small" onClick={() => setDraft({})}>Discard</button><button className="btn primary small" disabled={busy === "save"} onClick={() => save(draft)}>Save changes</button></div>}
        </div>
        <p className="muted small" style={{ marginTop: 0 }}>Stored in the database and applied without a restart. The defaults come from the server's environment.</p>
        <div className="settings-grid">
          {NUMBERS.map((n) => {
            const [lo, hi] = info.limits[n.key] ?? [0, 0];
            const changed = info.tuning[n.key] !== info.defaults[n.key];
            return (
              <div className="field" key={n.key}>
                <label htmlFor={"cp-" + n.key}>{n.label}</label>
                <div className="row">
                  <input id={"cp-" + n.key} type="number" min={lo} max={hi} value={t[n.key]} style={{ width: 120 }}
                    onChange={(e) => setDraft({ ...draft, [n.key]: Number(e.target.value) })} />
                  <span className="muted small">{n.unit}</span>
                  {changed && <button className="link small" onClick={() => save({ [n.key]: null })}>Reset to {info.defaults[n.key]}</button>}
                </div>
                <span className="muted small">{n.hint} ({lo}–{hi}.)</span>
              </div>
            );
          })}
        </div>
        <div className="cp-switches">
          {SWITCHES.map((s) => (
            <label className="check" key={s.key} title={s.hint}>
              <input type="checkbox" checked={t[s.key]} disabled={s.key === "demo_enabled" && !info.demo_configured}
                onChange={(e) => setDraft({ ...draft, [s.key]: e.target.checked })} />
              <span><b>{s.label}</b> <span className="muted small">{s.hint}</span></span>
            </label>
          ))}
        </div>
        <p className="muted small" style={{ marginBottom: 0 }}>
          Per project (in its Settings): time zone, automatic data retention, pausing ingestion and blocking event names.
          Request rate limits live in nginx (<code>RATE_LIMIT_*</code> in the environment).
        </p>
      </div>

      <div className="card" style={{ marginTop: 16 }}>
        <h3 style={{ marginBottom: 8 }}>Projects</h3>
        {sectionErr(info.projects.error)}
        <div className="scroll-x">
          <table className="data">
            <thead><tr><th>Project</th><th>Events</th><th>Last 24 h</th><th>Last event</th><th title="Its share of the events table on disk">Storage (est.)</th><th>Time zone</th><th>Keeps data</th><th>Ingestion</th></tr></thead>
            <tbody>
              {(info.projects.data ?? []).map((p) => (
                <tr key={p.id}>
                  <td><b>{p.name}</b> <span className="muted small mono">{p.id}</span></td>
                  <td>{fmt(p.events)}</td><td>{fmt(p.last_24h)}</td><td>{ago(p.last_event)}</td><td>{bytes(p.bytes)}</td>
                  <td>{p.timezone}</td><td>{p.retention_days ? `${p.retention_days} days` : "forever"}</td>
                  <td>{p.ingest_paused ? <span className="error">paused</span> : p.blocked_events ? `${p.blocked_events} blocked names` : "open"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>

      <div className="cp-grid" style={{ marginTop: 16 }}>
        <div className="card" style={{ minWidth: 0 }}>
          <h3 style={{ marginBottom: 8 }}>Slowest reports (24 h)</h3>
          {sectionErr(info.queries.error)}
          {q && q.slowest.length === 0 && <p className="muted small">No reports ran in the last day.</p>}
          <ul className="slow">
            {q?.slowest.map((s, i) => (
              <li key={i}>
                <button className="link" onClick={() => setOpen(open === i ? null : i)}>
                  <b>{ms(s.duration_ms)}</b> · {fmt(s.read_rows)} rows · {bytes(s.memory)} · {ago(s.at)}{s.error && <span className="error"> · failed</span>}
                </button>
                {open === i && <pre className="mono small">{s.query}{s.error ? "\n\n" + s.error : ""}</pre>}
              </li>
            ))}
          </ul>
          <p className="muted small">Slow ones usually scan long ranges or break down by a property with many values. Raising the memory or time limit above helps them finish.</p>
        </div>
        <div className="card" style={{ minWidth: 0 }}>
          <h3 style={{ marginBottom: 8 }}>Storage</h3>
          {sectionErr(info.tables.error)}
          <table className="data kv">
            <thead><tr><th>Table</th><th>Rows</th><th>On disk</th><th title="Many parts slow reads; ClickHouse merges them over time">Parts</th></tr></thead>
            <tbody>{(info.tables.data ?? []).slice(0, 8).map((x) => <tr key={x.table}><td className="mono">{x.table}</td><td>{fmt(x.rows)}</td><td>{bytes(x.bytes)}</td><td>{x.parts}</td></tr>)}</tbody>
          </table>
          <h3 style={{ margin: "16px 0 8px" }}>Maintenance</h3>
          <div className="row wrap">
            <button className="btn small" disabled={!!busy} onClick={() => action("optimize_people", {}, "Merge identity links and person properties now? It reads and rewrites those two tables (usually quick).")}>
              {busy === "optimize_people" ? "Working…" : "Compact people data"}</button>
            <button className="btn small" disabled={!!busy} onClick={() => action("materialize_event_index", {}, "Build the duplicate-check index for older events? It runs in the background and uses some CPU for a while.")}>
              {busy === "materialize_event_index" ? "Working…" : "Build event-id index"}</button>
          </div>
          <h3 style={{ margin: "16px 0 8px" }}>Running ClickHouse changes</h3>
          {sectionErr(info.mutations.error)}
          {(info.mutations.data ?? []).length === 0 ? <p className="muted small">None: no deletions are in progress.</p> : (
            <ul className="audit">
              {info.mutations.data.map((m) => (
                <li key={m.table + m.id}>
                  <span className="muted small mono">{m.table}</span>
                  <span>
                    <span className="mono small">{m.command}</span> · {m.parts_to_do} parts left · started {ago(m.created)}
                    {m.fail_reason && <span className="error small"> · failing: {m.fail_reason}</span>}
                    {isOwner && <> · <button className="link small danger" onClick={() => action("kill_mutation", { table: m.table, mutation: m.id }, "Stop this change? Rows it already processed stay changed; the rest are left as they are.")}>Stop</button></>}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
    </>
  );
}

/** The backup service's last outcome. A backup older than a day and a half means the daily run is not happening. */
function BackupStatus({ b }: { b: SystemInfo["backup"] }) {
  if (!b) return <span className="error">none yet: run the backup service (see “Backups” in the README)</span>;
  const lastOk = b.ok ? b.at : b.last_ok_at;
  const age = lastOk ? (Date.now() - new Date(lastOk).getTime()) / 1000 : Infinity;
  const where = b.destination === "s3" ? "S3" : "this machine only";
  const good = lastOk ? <>last good {duration(age)} ago</> : <>never succeeded</>;
  if (!b.ok) return <span className="error">failing: {b.error || "unknown error"} · {good}</span>;
  return (
    <>
      {age > 36 * 3600 ? <span className="error">● {good}: the daily backup isn't running</span> : <>● {good}</>}
      {" "}· {b.kind} · {where}{b.destination === "local" ? <span className="muted"> (copy it off the machine, or set an S3 bucket)</span> : null} · kept {b.keep_days} days
    </>
  );
}
