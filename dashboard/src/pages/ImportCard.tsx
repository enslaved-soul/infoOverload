import { useState } from "react";
import { api } from "../api";
import type { ImportReport, Project } from "../types";
import { getZone } from "../zone";

const day = (iso: string | null) => (iso ? new Date(iso).toLocaleDateString(undefined, { timeZone: getZone(), year: "numeric", month: "short", day: "numeric" }) : "");
const n = (x: number) => x.toLocaleString();

/** Import past events from a file (project admins): checked first, then stored. */
export function ImportCard({ project, toast }: { project: Project; toast: (m: string) => void }) {
  const [file, setFile] = useState<File | null>(null);
  const [check, setCheck] = useState<ImportReport | null>(null);
  const [done, setDone] = useState<ImportReport | null>(null);
  const [busy, setBusy] = useState<"" | "check" | "import">("");
  const [err, setErr] = useState<string | null>(null);

  const pick = (f: File | null) => { setFile(f); setCheck(null); setDone(null); setErr(null); };
  const run = async (dry: boolean) => {
    if (!file) return;
    setBusy(dry ? "check" : "import"); setErr(null);
    try {
      const r = await api.importEvents(project.id, file, dry);
      if (dry) setCheck(r);
      else { setDone(r); setCheck(null); toast(`Imported ${n(r.imported)} events`); }
    } catch (e) { setErr((e as Error).message); }
    setBusy("");
  };
  const summary = (r: ImportReport) => (
    <div className="preview-box">
      <div>
        <b>{n(r.imported)}</b> {r.dry_run ? "events would be imported" : "events imported"}
        {r.first && <>, dated {day(r.first)} to {day(r.last)}</>}.
      </div>
      <div className="muted small" style={{ marginTop: 4 }}>
        {[
          r.duplicates ? `${n(r.duplicates)} already stored (skipped)` : "",
          r.blocked ? `${n(r.blocked)} blocked by this project's settings` : "",
          r.invalid ? `${n(r.invalid)} rows couldn't be read` : "",
        ].filter(Boolean).join(" · ") || `Read as ${r.format.toUpperCase()}.`}
      </div>
      {r.errors.length > 0 && (
        <ul className="small import-errors">
          {r.errors.map((e, i) => <li key={i}>Line {e.line}: {e.error}</li>)}
          {r.invalid > r.errors.length && <li className="muted">…and {n(r.invalid - r.errors.length)} more</li>}
        </ul>
      )}
      {r.stopped && <p className="error small" style={{ margin: "6px 0 0" }}>Stopped early: {r.stopped}</p>}
    </div>
  );

  return (
    <div className="card" style={{ marginTop: 16 }}>
      <h3 style={{ marginBottom: 6 }}>Import past events</h3>
      <p className="muted small" style={{ marginTop: 0 }}>
        Bring in history from before you installed the SDK, or from another tool: newline-delimited JSON (infoOverload's own format, or
        a Mixpanel export), a JSON array, or CSV with <code>event</code>, <code>time</code> and <code>user_id</code> or <code>anon_id</code> columns
        (other columns become properties). Up to 200 MB per file. Rows already imported are skipped, so running the same file twice is safe.
      </p>
      <div className="row wrap">
        <input type="file" accept=".json,.ndjson,.jsonl,.csv,.txt,application/json,text/csv" onChange={(e) => pick(e.target.files?.[0] ?? null)} aria-label="File to import" />
        <button className="btn" onClick={() => run(true)} disabled={!file || !!busy}>{busy === "check" ? "Checking…" : "Check file"}</button>
        <button className="btn primary" onClick={() => run(false)} disabled={!check || check.imported === 0 || !!busy}>
          {busy === "import" ? "Importing…" : check ? `Import ${n(check.imported)} events` : "Import"}
        </button>
      </div>
      {busy === "import" && <p className="muted small">This can take a few minutes for a large file; keep this page open.</p>}
      {err && <p className="error small">{err}</p>}
      {check && summary(check)}
      {done && summary(done)}
    </div>
  );
}
