import { useState, type FormEvent } from "react";
import { api } from "../api";
import type { Project, User } from "../types";

const ROLE_TEXT = {
  owner: "Owner: everything, in every project, including the team",
  admin: "Admin: everything in every project, and the team (except owners)",
  member: "Member: the projects listed below",
};

/** Your account: who you are, what you can access, your password, and signing out everywhere. */
export function Account({ me, projects, onSignedOut, toast }: { me: User; projects: Project[]; onSignedOut: () => void; toast: (m: string) => void }) {
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const change = async (e: FormEvent) => {
    e.preventDefault(); setBusy(true); setErr(null);
    try { await api.changePassword(current, next); setCurrent(""); setNext(""); toast("Password changed; other sessions were signed out"); }
    catch (x) { setErr((x as Error).message); }
    setBusy(false);
  };
  const everywhere = async () => {
    if (!confirm("Sign out on every device, including this one?")) return;
    try { await api.logoutAll(); onSignedOut(); } catch (x) { setErr((x as Error).message); }
  };

  return (
    <>
      <div className="page-head"><h1>Account</h1></div>
      <div className="account">
        <div className="card">
          <h3 style={{ marginBottom: 10 }}>{me.name || me.email}</h3>
          <table className="data kv"><tbody>
            <tr><td>Email</td><td>{me.email}</td></tr>
            <tr><td>Role</td><td>{ROLE_TEXT[me.role]}</td></tr>
          </tbody></table>
          {me.role === "member" && (
            <>
              <div className="label" style={{ margin: "14px 0 6px" }}>Your projects</div>
              {projects.length === 0 ? <p className="muted small">None yet: ask an admin to add you to a project.</p> : (
                <table className="data kv"><tbody>{projects.map((p) => <tr key={p.id}><td>{p.name}</td><td>{p.role}</td></tr>)}</tbody></table>
              )}
            </>
          )}
        </div>
        <form className="card" onSubmit={change}>
          <h3 style={{ marginBottom: 10 }}>Change password</h3>
          <input type="email" value={me.email} autoComplete="username" readOnly hidden />
          <div className="field"><label htmlFor="cur">Current password</label><input id="cur" type="password" value={current} onChange={(e) => setCurrent(e.target.value)} autoComplete="current-password" required /></div>
          <div className="field">
            <label htmlFor="new">New password</label>
            <input id="new" type="password" value={next} onChange={(e) => setNext(e.target.value)} autoComplete="new-password" minLength={10} required />
            <span className="muted small">At least 10 characters. Your other sessions are signed out.</span>
          </div>
          <button className="btn primary" disabled={busy}>Change password</button>
          {err && <p className="error small" style={{ marginTop: 8 }}>{err}</p>}
        </form>
        <div className="card">
          <h3 style={{ marginBottom: 6 }}>Sessions</h3>
          <p className="muted small" style={{ marginTop: 0 }}>Signed in on a shared or lost device? End every session at once.</p>
          <button className="btn danger" onClick={everywhere}>Sign out everywhere</button>
        </div>
      </div>
    </>
  );
}
