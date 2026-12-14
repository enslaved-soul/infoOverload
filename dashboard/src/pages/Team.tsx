import { useCallback, useEffect, useState, type FormEvent } from "react";
import { api } from "../api";
import type { AuditEntry, InstanceRole, Invite, Membership, Project, ProjectRole, User } from "../types";

const ROLE_HELP: Record<InstanceRole, string> = {
  owner: "Everything, including managing other owners",
  admin: "Everything in every project, and the team (except owners)",
  member: "Only the projects you give them, with a role in each",
};
const PROJECT_ROLE_HELP: Record<ProjectRole, string> = {
  viewer: "reads reports, dashboards, cohorts and people",
  editor: "also saves dashboards and cohorts",
  admin: "also manages API keys and project settings",
};

const when = (iso: string | null) => (iso ? new Date(iso).toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" }) : "never");
const linkFor = (token: string) => `${location.origin}/?link=${encodeURIComponent(token)}`;

/** Per-project role pickers for a member (also used in the invite form). */
function ProjectAccess({ projects, value, onChange, disabled }: {
  projects: Project[]; value: Membership[]; onChange: (projectId: string, role: ProjectRole | "") => void; disabled?: boolean;
}) {
  return (
    <table className="data kv access">
      <tbody>
        {projects.map((p) => {
          const role = value.find((m) => m.project_id === p.id)?.role ?? "";
          return (
            <tr key={p.id}>
              <td>{p.name}</td>
              <td>
                <select value={role} disabled={disabled} aria-label={`Access to ${p.name}`} onChange={(e) => onChange(p.id, e.target.value as ProjectRole | "")}>
                  <option value="">No access</option><option value="viewer">Viewer</option><option value="editor">Editor</option><option value="admin">Admin</option>
                </select>
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

/** Shows a one-time link with a copy button: invites and password resets are passed on by hand (no email). */
function LinkBox({ title, url, note, onClose }: { title: string; url: string; note: string; onClose: () => void }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="card linkbox" role="status">
      <div className="card-head"><h3>{title}</h3><button className="btn ghost small" onClick={onClose} aria-label="Close">✕</button></div>
      <div className="key"><code className="mono">{url}</code>
        <button className="btn" onClick={() => navigator.clipboard?.writeText(url).then(() => setCopied(true))}>{copied ? "Copied" : "Copy"}</button>
      </div>
      <p className="muted small" style={{ margin: "8px 0 0" }}>{note}</p>
    </div>
  );
}

function InviteForm({ projects, canOwner, onCreated }: { projects: Project[]; canOwner: boolean; onCreated: (inv: Invite, token: string, emailed: boolean) => void }) {
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<InstanceRole>("member");
  const [access, setAccess] = useState<Membership[]>([]);
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const submit = async (e: FormEvent) => {
    e.preventDefault(); setBusy(true); setErr(null);
    try {
      const r = await api.invite(email.trim(), role, role === "member" ? access : []);
      onCreated(r.invite, r.token, !!r.emailed); setEmail(""); setAccess([]);
    } catch (x) { setErr((x as Error).message); }
    setBusy(false);
  };
  return (
    <form className="card" onSubmit={submit}>
      <h3 style={{ marginBottom: 10 }}>Invite someone</h3>
      <div className="field"><label htmlFor="inv-email">Email</label><input id="inv-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} required /></div>
      <div className="field">
        <label htmlFor="inv-role">Role</label>
        <select id="inv-role" value={role} onChange={(e) => setRole(e.target.value as InstanceRole)}>
          <option value="member">Member</option><option value="admin">Admin</option>{canOwner && <option value="owner">Owner</option>}
        </select>
        <span className="muted small">{ROLE_HELP[role]}</span>
      </div>
      {role === "member" && (
        <div className="field">
          <label>Project access</label>
          <ProjectAccess projects={projects} value={access}
            onChange={(pid, r) => setAccess([...access.filter((m) => m.project_id !== pid), ...(r ? [{ project_id: pid, role: r }] : [])])} />
          <span className="muted small">Viewer {PROJECT_ROLE_HELP.viewer}; editor {PROJECT_ROLE_HELP.editor}; admin {PROJECT_ROLE_HELP.admin}.</span>
        </div>
      )}
      <button className="btn primary" disabled={busy || !email}>Create invite link</button>
      {err && <p className="error small" style={{ marginTop: 8 }}>{err}</p>}
    </form>
  );
}

const ACTIONS: Record<string, string> = {
  "login": "signed in", "login.failed": "failed sign-in", "setup.owner_created": "created the owner account",
  "invite.created": "invited", "invite.revoked": "revoked a link", "invite.accepted": "accepted their invite",
  "user.updated": "changed", "user.deleted": "removed", "member.updated": "changed project access of",
  "password.changed": "changed their password", "password.reset_link": "created a password reset link for", "password.reset": "reset their password",
  "logout.everywhere": "signed out everywhere", "project.created": "created project", "project.renamed": "renamed project",
  "project.deleted": "deleted project", "key.created": "created a key in", "key.revoked": "revoked a key in", "demo.rebuilt": "rebuilt the demo",
  "definition.updated": "updated the definition of", "person.deleted": "deleted the data of person",
  "alert.created": "created the alert", "alert.updated": "changed the alert", "alert.deleted": "deleted the alert",
  "data.deleted": "deleted data in project",
};

export function Team({ me, projects, toast }: { me: User; projects: Project[]; toast: (m: string) => void }) {
  const [users, setUsers] = useState<User[] | null>(null);
  const [invites, setInvites] = useState<Invite[]>([]);
  const [audit, setAudit] = useState<AuditEntry[]>([]);
  const [err, setErr] = useState<string | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  const [link, setLink] = useState<{ title: string; url: string; note: string } | null>(null);
  const isOwner = me.role === "owner";

  const load = useCallback(async () => {
    try {
      const [u, a] = await Promise.all([api.users(), api.audit(60)]);
      setUsers(u.users); setInvites(u.invites); setAudit(a);
    } catch (e) { setErr((e as Error).message); }
  }, []);
  useEffect(() => { load(); }, [load]);

  const act = async (fn: () => Promise<unknown>, msg?: string) => {
    setErr(null);
    try { await fn(); if (msg) toast(msg); await load(); } catch (e) { setErr((e as Error).message); }
  };
  const projectName = (id: string) => projects.find((p) => p.id === id)?.name ?? id;
  const canManage = (u: User) => u.id !== me.id && (isOwner || u.role !== "owner");

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Team</h1>
          <div className="muted small" style={{ marginTop: 4 }}>Who can sign in, and what each person can see and change.</div>
        </div>
      </div>
      {err && <p className="error">{err}</p>}
      {link && <LinkBox {...link} onClose={() => setLink(null)} />}

      <div className="team-layout">
        <div className="card" style={{ minWidth: 0 }}>
          <h3 style={{ marginBottom: 10 }}>People</h3>
          {!users ? <div className="empty">Loading…</div> : (
            <div className="scroll-x">
              <table className="data team">
                <thead><tr><th>Person</th><th>Role</th><th>Projects</th><th>Last sign-in</th><th /></tr></thead>
                <tbody>
                  {users.map((u) => (
                    <FragmentRow key={u.id}>
                      <tr className={u.disabled ? "disabled" : undefined}>
                        <td><div className="who"><b>{u.name || u.email}</b>{u.name && <span className="muted small">{u.email}</span>}</div>
                          {u.id === me.id && <span className="chip">you</span>}{u.disabled && <span className="chip">disabled</span>}
                          {u.can_delete_data && u.role !== "owner" && <span className="chip" title="May delete data in projects they administer">can delete data</span>}
                          {u.can_manage_ai && u.role === "member" && <span className="chip" title="May add, change and remove AI connections and their API keys">can manage AI</span>}</td>
                        <td>
                          <select value={u.role} disabled={!canManage(u)} aria-label={`Role of ${u.email}`}
                            onChange={(e) => act(() => api.updateUser(u.id, { role: e.target.value as InstanceRole }), `Updated ${u.email}`)}>
                            {(isOwner || u.role === "owner") && <option value="owner">Owner</option>}<option value="admin">Admin</option><option value="member">Member</option>
                          </select>
                        </td>
                        <td className="projects">
                          {u.role !== "member" ? <span className="muted small">All projects</span>
                            : u.projects.length === 0 ? <span className="muted small">None yet</span>
                              : u.projects.map((m) => <span className="chip" key={m.project_id}>{projectName(m.project_id)}: {m.role}</span>)}
                        </td>
                        <td className="muted small">{when(u.last_login_at)}</td>
                        <td className="actions">
                          {canManage(u) && (
                            <button className="btn ghost small" aria-expanded={open === u.id} onClick={() => setOpen(open === u.id ? null : u.id)}>{open === u.id ? "Done" : "Manage"}</button>
                          )}
                        </td>
                      </tr>
                      {open === u.id && (
                        <tr className="detail">
                          <td colSpan={5}>
                            {u.role === "member" && (
                              <>
                                <div className="label" style={{ marginBottom: 6 }}>Project access</div>
                                <ProjectAccess projects={projects} value={u.projects}
                                  onChange={(pid, r) => act(() => api.setMembership(u.id, pid, r), r ? `${u.email}: ${projectName(pid)} ${r}` : `Removed ${u.email} from ${projectName(pid)}`)} />
                              </>
                            )}
                            {isOwner && u.role !== "owner" && (
                              <label className="check" style={{ marginTop: 10 }}>
                                <input type="checkbox" checked={u.can_delete_data}
                                  onChange={(e) => act(() => api.updateUser(u.id, { can_delete_data: e.target.checked }), e.target.checked ? `${u.email} can now delete data` : `${u.email} can no longer delete data`)} />
                                Can delete data <span className="muted small">(in projects they administer: everything, a time range or some events; owners always can)</span>
                              </label>
                            )}
                            {u.role === "member" && (
                              <label className="check" style={{ marginTop: 10 }}>
                                <input type="checkbox" checked={u.can_manage_ai}
                                  onChange={(e) => act(() => api.updateUser(u.id, { can_manage_ai: e.target.checked }), e.target.checked ? `${u.email} can now manage AI connections` : `${u.email} can no longer manage AI connections`)} />
                                Can manage AI <span className="muted small">(add, change and remove the AI connections and their API keys used for “Ask AI”; owners and admins always can)</span>
                              </label>
                            )}
                            <div className="row wrap" style={{ marginTop: 10 }}>
                              <button className="btn small" disabled={u.disabled} onClick={() => act(async () => {
                                const r = await api.resetLink(u.id);
                                setLink({ title: `Password reset link for ${u.email}`, url: linkFor(r.token), note: (r.emailed ? `We've emailed this link to ${u.email}. ` : "Send it to them privately. ") + "It works once, for 24 hours; opening it lets them choose a new password and signs out their other sessions." });
                              })}>Reset password link</button>
                              <button className="btn small" onClick={() => act(() => api.updateUser(u.id, { disabled: !u.disabled }), u.disabled ? `Enabled ${u.email}` : `Disabled ${u.email}`)}>
                                {u.disabled ? "Enable" : "Disable (signs them out)"}
                              </button>
                              <button className="btn small danger" onClick={() => confirm(`Remove ${u.email}? They lose access immediately.`) && act(() => api.deleteUser(u.id), `Removed ${u.email}`)}>Remove</button>
                            </div>
                          </td>
                        </tr>
                      )}
                    </FragmentRow>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {invites.length > 0 && (
            <>
              <h3 style={{ margin: "18px 0 8px" }}>Open links</h3>
              <table className="data team">
                <tbody>
                  {invites.map((i) => {
                    const what = i.kind === "reset" ? "password reset" : `invite as ${i.role}`;
                    return (
                      <tr key={i.id}>
                        <td>{i.email}</td><td>{what}</td>
                        <td className="muted small">expires {when(i.expires_at)}</td>
                        <td className="actions"><button className="btn ghost small danger" onClick={() => act(() => api.deleteInvite(i.id), `Revoked the ${what} link for ${i.email}`)}>Revoke</button></td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
              <p className="muted small" style={{ margin: "6px 0 0" }}>Links stop working when used, revoked, or when the person's role changes or they are disabled.</p>
            </>
          )}
        </div>
        <InviteForm projects={projects} canOwner={isOwner} onCreated={(inv, token, emailed) => {
          setLink({ title: `Invite link for ${inv.email}`, url: linkFor(token), note: emailed
            ? `We've emailed this link to ${inv.email}; you can also send it yourself. It works once, for 7 days, and they choose their own password.`
            : "Works once, for 7 days. Send it to them; they choose their own password. Email isn't set up on this server, so this is the only copy." });
          load();
        }} />
      </div>

      <div className="card" style={{ marginTop: 16 }}>
        <h3 style={{ marginBottom: 8 }}>Activity</h3>
        {audit.length === 0 ? <p className="muted small">Nothing yet.</p> : (
          <ul className="audit">
            {audit.map((e) => (
              <li key={e.id}>
                <span className="muted small mono">{when(e.at)}</span>
                <span><b>{e.user_email || "someone"}</b> {ACTIONS[e.action] ?? e.action} {e.target && e.target !== e.user_email ? <b>{projects.some((p) => p.id === e.target) ? projectName(e.target) : e.target}</b> : null}</span>
              </li>
            ))}
          </ul>
        )}
      </div>
    </>
  );
}

function FragmentRow({ children }: { children: React.ReactNode }) {
  return <>{children}</>;
}
