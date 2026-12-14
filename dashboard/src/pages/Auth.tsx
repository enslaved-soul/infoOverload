import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { api } from "../api";

export const Mark = () => (
  <svg viewBox="0 0 32 32" aria-hidden="true" className="mark">
    <rect x="4" y="15" width="6.5" height="13" rx="3.25" fill="#00b894" />
    <rect x="12.75" y="9" width="6.5" height="19" rx="3.25" fill="#f47230" />
    <rect x="21.5" y="3" width="6.5" height="25" rx="3.25" fill="#257de0" />
  </svg>
);

const MIN_PASSWORD = 10;

function Shell({ children, foot }: { children: ReactNode; foot?: ReactNode }) {
  return (
    <div className="login">
      <div className="card">
        <div className="brand" style={{ marginBottom: 8, padding: 0 }}><Mark />infoOverload</div>
        {children}
        <p className="desktop-note">Best viewed on a desktop or laptop. It works on a phone, but charts and tables have more room on a bigger screen.</p>
        {foot}
      </div>
    </div>
  );
}

function useSubmit(run: () => Promise<void>) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const submit = async (e?: FormEvent) => {
    e?.preventDefault();
    setBusy(true); setErr(null);
    try { await run(); } catch (x) { setErr((x as Error).message); setBusy(false); }
  };
  return { busy, err, submit, setErr };
}

function PasswordField({ id, label, value, onChange, autoComplete = "new-password", hint = true }: {
  id: string; label: string; value: string; onChange: (v: string) => void; autoComplete?: string; hint?: boolean;
}) {
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <input id={id} type="password" value={value} onChange={(e) => onChange(e.target.value)} autoComplete={autoComplete} minLength={hint ? MIN_PASSWORD : undefined} required />
      {hint && <span className="muted small">At least {MIN_PASSWORD} characters. A few words make a strong one.</span>}
    </div>
  );
}

/** Sign-in page: email and password, the public demo, or (on a fresh install) creating the owner account. */
export function Login({ onSignedIn }: { onSignedIn: () => void }) {
  const [cfg, setCfg] = useState<{ demo: boolean; setup_required: boolean; email?: boolean } | null>(null);
  const [forgot, setForgot] = useState(false);
  const [email, setEmail] = useState("");
  const [pw, setPw] = useState("");
  const [showForm, setShowForm] = useState(false);
  const [setup, setSetup] = useState(false);
  useEffect(() => {
    api.authConfig().then((c) => { setCfg(c); setShowForm(!c.demo); }).catch(() => { setCfg({ demo: false, setup_required: false }); setShowForm(true); });
  }, []);
  const signIn = useSubmit(async () => { await api.login(email.trim(), pw); onSignedIn(); });
  const demo = useSubmit(async () => { await api.demoLogin(); onSignedIn(); });

  // A fresh install goes straight to creating the owner, unless the public demo is on: then visitors still get the
  // demo button, and whoever runs the server opens setup from the link below it.
  if (cfg?.setup_required && (setup || !cfg.demo)) return <Setup onDone={onSignedIn} onBack={cfg.demo ? () => setSetup(false) : undefined} />;
  if (forgot) return <Forgot initialEmail={email} onBack={() => setForgot(false)} />;
  return (
    <Shell foot={cfg?.demo && <p className="login-foot"><a href="https://infooverload.in/">What is infoOverload?</a> · <a href="https://github.com/enslaved-soul/infoOverload">Source on GitHub</a></p>}>
      <p className="small muted" style={{ margin: "0 0 16px" }}>Self-hosted product analytics: event trends, funnels and retention.</p>
      {cfg?.demo && (
        <>
          <button className="btn primary" style={{ width: "100%" }} onClick={() => demo.submit()} disabled={demo.busy}>Explore the live demo</button>
          <p className="small muted" style={{ margin: "8px 0 0" }}>No sign-up. Read-only, with sample data.</p>
          {demo.err && <p className="error small" style={{ marginTop: 8 }}>{demo.err}</p>}
        </>
      )}
      {cfg?.demo && !showForm && (
        <div className="row wrap" style={{ marginTop: 16 }}>
          <button className="btn ghost small" onClick={() => setShowForm(true)}>Team sign in</button>
          {cfg.setup_required && <button className="btn ghost small" onClick={() => setSetup(true)}>Set up this server</button>}
        </div>
      )}
      {showForm && (
        <form onSubmit={signIn.submit} style={{ marginTop: cfg?.demo ? 16 : 0, paddingTop: cfg?.demo ? 16 : 0, borderTop: cfg?.demo ? "1px solid var(--border)" : undefined }}>
          <div className="field">
            <label htmlFor="email">Email</label>
            <input id="email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} autoComplete="username" autoFocus={!cfg?.demo} required />
          </div>
          <PasswordField id="pw" label="Password" value={pw} onChange={setPw} autoComplete="current-password" hint={false} />
          <button className="btn primary" style={{ width: "100%" }} disabled={signIn.busy || !email || !pw}>Sign in</button>
          {signIn.err && <p className="error small" style={{ marginTop: 12 }}>{signIn.err}</p>}
          {cfg?.email
            ? <button type="button" className="btn ghost small" style={{ marginTop: 10 }} onClick={() => setForgot(true)}>Forgot your password?</button>
            : <p className="muted small" style={{ margin: "12px 0 0" }}>Forgot your password? Ask an admin of this workspace for a reset link.</p>}
        </form>
      )}
    </Shell>
  );
}

/** "Forgot password?": emails a reset link. The answer is the same whether or not the address has an account. */
function Forgot({ initialEmail, onBack }: { initialEmail: string; onBack: () => void }) {
  const [email, setEmail] = useState(initialEmail);
  const [sent, setSent] = useState(false);
  const s = useSubmit(async () => { await api.forgotPassword(email.trim()); setSent(true); });
  return (
    <Shell>
      <h2 style={{ margin: "4px 0 6px" }}>Reset your password</h2>
      {sent ? (
        <p className="small">If <b>{email.trim()}</b> has an account here, we've emailed it a link to choose a new password. The link works once, for 24 hours. Check your spam folder if it doesn't arrive in a few minutes.</p>
      ) : (
        <form onSubmit={s.submit}>
          <p className="small muted" style={{ marginTop: 0 }}>Enter the email address you sign in with and we'll send you a link.</p>
          <div className="field"><label htmlFor="fp-email">Email</label><input id="fp-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} autoComplete="username" autoFocus required /></div>
          <button className="btn primary" style={{ width: "100%" }} disabled={s.busy || !email.trim()}>Email me a link</button>
          {s.err && <p className="error small" style={{ marginTop: 12 }}>{s.err}</p>}
        </form>
      )}
      <button type="button" className="btn ghost small" style={{ marginTop: 12 }} onClick={onBack}>← Back to sign in</button>
    </Shell>
  );
}

/** First run: whoever runs the server creates the owner account, proving it with the setup code (ADMIN_PASSWORD). */
function Setup({ onDone, onBack }: { onDone: () => void; onBack?: () => void }) {
  const [code, setCode] = useState("");
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [pw, setPw] = useState("");
  const s = useSubmit(async () => { await api.setup(code.trim(), email.trim(), name.trim(), pw); onDone(); });
  return (
    <Shell>
      <h2 style={{ margin: "4px 0 6px" }}>Create the owner account</h2>
      <p className="small muted" style={{ marginTop: 0 }}>
        This server has no accounts yet. The owner can invite the rest of the team and choose what each person can see.
      </p>
      <form onSubmit={s.submit}>
        <div className="field">
          <label htmlFor="code">Setup code</label>
          <input id="code" type="password" value={code} onChange={(e) => setCode(e.target.value)} autoComplete="off" required />
          <span className="muted small"><code>ADMIN_PASSWORD</code> from the server's settings (<code>.env.prod</code>, or <code>admin</code> for a local install).</span>
        </div>
        <div className="field"><label htmlFor="name">Your name</label><input id="name" value={name} onChange={(e) => setName(e.target.value)} autoComplete="name" /></div>
        <div className="field"><label htmlFor="email">Email</label><input id="email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} autoComplete="username" required /></div>
        <PasswordField id="pw" label="Password" value={pw} onChange={setPw} />
        <button className="btn primary" style={{ width: "100%" }} disabled={s.busy}>Create account</button>
        {s.err && <p className="error small" style={{ marginTop: 12 }}>{s.err}</p>}
        {onBack && <button type="button" className="btn ghost small" style={{ marginTop: 12 }} onClick={onBack}>← Back</button>}
      </form>
    </Shell>
  );
}

/** An invite link (create your account) or a reset link (choose a new password). */
export function LinkPage({ token, onDone, onCancel }: { token: string; onDone: () => void; onCancel: () => void }) {
  const [info, setInfo] = useState<{ kind: "invite" | "reset"; email: string } | null>(null);
  const [gone, setGone] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [pw, setPw] = useState("");
  useEffect(() => { api.linkInfo(token).then(setInfo).catch((e: Error) => setGone(e.message)); }, [token]);
  const s = useSubmit(async () => { await api.acceptLink(token, name.trim(), pw); onDone(); });

  if (gone) {
    return (
      <Shell>
        <p className="error" style={{ marginTop: 0 }}>{gone}</p>
        <button className="btn" onClick={onCancel}>Go to sign in</button>
      </Shell>
    );
  }
  if (!info) return <Shell><p className="muted">Checking the link…</p></Shell>;
  const invite = info.kind === "invite";
  return (
    <Shell>
      <h2 style={{ margin: "4px 0 6px" }}>{invite ? "Join infoOverload" : "Choose a new password"}</h2>
      <p className="small muted" style={{ marginTop: 0 }}>{invite ? <>You were invited as <b>{info.email}</b>.</> : <>For <b>{info.email}</b>. Other sign-ins will be signed out.</>}</p>
      <form onSubmit={s.submit}>
        <input type="email" value={info.email} autoComplete="username" readOnly hidden />
        {invite && <div className="field"><label htmlFor="name">Your name</label><input id="name" value={name} onChange={(e) => setName(e.target.value)} autoComplete="name" /></div>}
        <PasswordField id="pw" label={invite ? "Password" : "New password"} value={pw} onChange={setPw} />
        <button className="btn primary" style={{ width: "100%" }} disabled={s.busy}>{invite ? "Create account" : "Set password"}</button>
        {s.err && <p className="error small" style={{ marginTop: 12 }}>{s.err}</p>}
      </form>
    </Shell>
  );
}
