package meta

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Instance roles. Owners and admins can do everything in every project; admins cannot change owners.
// Members see only the projects they belong to, with a project role.
const (
	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// Project roles, in increasing order of power.
const (
	ProjectViewer = "viewer" // read reports, dashboards, cohorts, people
	ProjectEditor = "editor" // + save dashboards and cohorts
	ProjectAdmin  = "admin"  // + API keys and project settings
)

var ErrExpired = errors.New("link expired or already used")

type Membership struct {
	ProjectID string `json:"project_id"`
	Role      string `json:"role"`
}

type User struct {
	ID          string     `json:"id"`
	Email       string     `json:"email"`
	Name        string     `json:"name"`
	Role        string     `json:"role"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLoginAt *time.Time `json:"last_login_at"`
	Disabled    bool       `json:"disabled"`
	// CanDeleteData: may delete events in bulk (in projects they administer). Always true for owners, who
	// grant it to others.
	CanDeleteData bool `json:"can_delete_data"`
	// CanManageAI: may add, change and remove AI connections (Settings → AI). Always true for owners and
	// admins, who grant it to others.
	CanManageAI bool         `json:"can_manage_ai"`
	Projects    []Membership `json:"projects"`
}

func NormalizeEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

// ValidInstanceRole and ValidProjectRole check role names from requests.
func ValidInstanceRole(r string) bool { return r == RoleOwner || r == RoleAdmin || r == RoleMember }
func ValidProjectRole(r string) bool {
	return r == ProjectViewer || r == ProjectEditor || r == ProjectAdmin
}

const userCols = `u.id, u.email, u.name, u.role, u.created_at, u.last_login_at, u.disabled_at IS NOT NULL, u.can_delete_data OR u.role = 'owner', u.can_manage_ai OR u.role IN ('owner', 'admin')`

func scanUser(row pgx.Row, extra ...any) (User, error) {
	var u User
	dest := append([]any{&u.ID, &u.Email, &u.Name, &u.Role, &u.CreatedAt, &u.LastLoginAt, &u.Disabled, &u.CanDeleteData, &u.CanManageAI}, extra...)
	err := row.Scan(dest...)
	u.Projects = []Membership{}
	return u, err
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// CountActiveOwners guards against removing the last owner.
func (s *Store) CountActiveOwners(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM users WHERE role = 'owner' AND disabled_at IS NULL`).Scan(&n)
	return n, err
}

// CreateFirstOwner creates the first account, as owner, only while there are no users at all (ErrConflict
// otherwise). The table lock makes two simultaneous setups impossible.
func (s *Store) CreateFirstOwner(ctx context.Context, id, email, name, passwordHash string) (User, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return User{}, err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil {
		return User{}, err
	}
	if n > 0 {
		return User{}, ErrConflict
	}
	if err := createUser(ctx, tx, id, email, name, passwordHash, RoleOwner, nil); err != nil {
		return User{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return User{}, err
	}
	return s.User(ctx, id)
}

// CreateUser adds a user with their project memberships. ErrConflict if the email is taken.
func (s *Store) CreateUser(ctx context.Context, id, email, name, passwordHash, role string, projects []Membership) (User, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := createUser(ctx, tx, id, email, name, passwordHash, role, projects); err != nil {
		return User{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return User{}, err
	}
	return s.User(ctx, id)
}

func createUser(ctx context.Context, tx pgx.Tx, id, email, name, passwordHash, role string, projects []Membership) error {
	if _, err := tx.Exec(ctx, `INSERT INTO users (id, email, name, password_hash, role) VALUES ($1, $2, $3, $4, $5)`,
		id, NormalizeEmail(email), strings.TrimSpace(name), passwordHash, role); err != nil {
		return notFound(err)
	}
	for _, m := range projects {
		// Projects deleted since the invite was sent are skipped.
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_members (project_id, user_id, role)
			SELECT $1, $2, $3 WHERE EXISTS (SELECT 1 FROM projects WHERE id = $1)
			ON CONFLICT (project_id, user_id) DO UPDATE SET role = EXCLUDED.role`, m.ProjectID, id, m.Role); err != nil {
			return err
		}
	}
	return nil
}

// UserForLogin returns a user and their password hash by email (disabled users included; the caller checks).
func (s *Store) UserForLogin(ctx context.Context, email string) (User, string, error) {
	var hash string
	u, err := scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+`, u.password_hash FROM users u WHERE lower(u.email) = $1`, NormalizeEmail(email)), &hash)
	return u, hash, notFound(err)
}

func (s *Store) passwordHash(ctx context.Context, id string) (string, error) {
	var h string
	err := s.db.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, id).Scan(&h)
	return h, notFound(err)
}

// User returns a user with their memberships.
func (s *Store) User(ctx context.Context, id string) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM users u WHERE u.id = $1`, id))
	if err != nil {
		return User{}, notFound(err)
	}
	ms, err := s.memberships(ctx, id)
	u.Projects = ms
	return u, err
}

func (s *Store) memberships(ctx context.Context, userID string) ([]Membership, error) {
	rows, err := s.db.Query(ctx, `SELECT project_id, role FROM project_members WHERE user_id = $1 ORDER BY project_id`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Membership, error) {
		var m Membership
		err := r.Scan(&m.ProjectID, &m.Role)
		return m, err
	})
}

// Users lists everyone with their memberships, owners first.
func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+userCols+`, COALESCE((SELECT json_agg(json_build_object('project_id', m.project_id, 'role', m.role) ORDER BY m.project_id)
		                                FROM project_members m WHERE m.user_id = u.id), '[]')::text
		FROM users u
		ORDER BY CASE u.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, lower(u.email)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		var ms string
		u, err := scanUser(rows, &ms)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(ms), &u.Projects); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UserPatch is a change to a user; nil fields stay as they are.
type UserPatch struct {
	Role, Name                           *string
	Disabled, CanDeleteData, CanManageAI *bool
}

// UpdateUser changes a user's role, name, disabled state or permissions. Disabling signs them out everywhere.
func (s *Store) UpdateUser(ctx context.Context, id string, p UserPatch) error {
	role, name, disabled := p.Role, p.Name, p.Disabled
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var oldRole string
	if err := tx.QueryRow(ctx, `SELECT role FROM users WHERE id = $1 FOR UPDATE`, id).Scan(&oldRole); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE users SET role = COALESCE($2, role), name = COALESCE($3, name),
		       disabled_at = CASE WHEN $4::bool IS NULL THEN disabled_at WHEN $4 THEN COALESCE(disabled_at, now()) ELSE NULL END,
		       can_delete_data = COALESCE($5, can_delete_data), can_manage_ai = COALESCE($6, can_manage_ai)
		WHERE id = $1`, id, role, name, disabled, p.CanDeleteData, p.CanManageAI); err != nil {
		return err
	}
	disabling := disabled != nil && *disabled
	if disabling {
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
			return err
		}
	}
	// A role change or disabling voids the person's open links: a reset link made earlier must not become a
	// way into an account that has since been promoted, and links they created must not outlive their access.
	if disabling || (role != nil && *role != oldRole) {
		if err := revokeLinksOf(ctx, tx, id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// revokeLinksOf deletes unused invite and reset links for, or created by, a user.
func revokeLinksOf(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `DELETE FROM invites WHERE used_at IS NULL AND (user_id = $1 OR created_by = $1)`, userID)
	return err
}

// DeleteUser removes the account; sessions and reset links for it cascade, and links it created are revoked.
func (s *Store) DeleteUser(ctx context.Context, id string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := revokeLinksOf(ctx, tx, id); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}

// SetPassword replaces a password and signs out every other session (keep = the session to leave signed in, or "").
func (s *Store) SetPassword(ctx context.Context, id, hash, keep string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	tag, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, id, hash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND id <> $2`, id, keep); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// PasswordHash is used to check the current password before changing it.
func (s *Store) PasswordHash(ctx context.Context, id string) (string, error) {
	return s.passwordHash(ctx, id)
}

// SetMembership adds a user to a project or changes their role there; role "" removes them.
func (s *Store) SetMembership(ctx context.Context, userID, projectID, role string) error {
	if role == "" {
		_, err := s.db.Exec(ctx, `DELETE FROM project_members WHERE user_id = $1 AND project_id = $2`, userID, projectID)
		return err
	}
	_, err := s.db.Exec(ctx, `
		INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, $3)
		ON CONFLICT (project_id, user_id) DO UPDATE SET role = EXCLUDED.role`, projectID, userID, role)
	return notFound(err)
}

// ---- sessions ----

// SessionTTL is how long a sign-in lasts.
const SessionTTL = 14 * 24 * time.Hour

func (s *Store) CreateSession(ctx context.Context, userID, tokenHash, userAgent, ip string) error {
	if len(userAgent) > 300 {
		userAgent = userAgent[:300]
	}
	_, err := s.db.Exec(ctx, `INSERT INTO sessions (id, user_id, expires_at, user_agent, ip) VALUES ($1, $2, $3, $4, $5)`,
		tokenHash, userID, time.Now().Add(SessionTTL), userAgent, ip)
	if err == nil {
		_, err = s.db.Exec(ctx, `UPDATE users SET last_login_at = now() WHERE id = $1`, userID)
	}
	return err
}

// SessionUser returns the signed-in user for a session, or ErrNotFound if the session is unknown, expired, or the
// user is disabled. It notes activity at most every 5 minutes.
func (s *Store) SessionUser(ctx context.Context, tokenHash string) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx, `
		SELECT `+userCols+` FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id = $1 AND s.expires_at > now() AND u.disabled_at IS NULL`, tokenHash))
	if err != nil {
		return User{}, notFound(err)
	}
	_, _ = s.db.Exec(ctx, `UPDATE sessions SET last_seen_at = now() WHERE id = $1 AND last_seen_at < now() - interval '5 minutes'`, tokenHash)
	ms, err := s.memberships(ctx, u.ID)
	u.Projects = ms
	return u, err
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE id = $1`, tokenHash)
	return err
}

// DeleteUserSessions signs a user out everywhere except `keep` ("" = everywhere). Returns how many were ended.
func (s *Store) DeleteUserSessions(ctx context.Context, userID, keep string) (int64, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND id <> $2`, userID, keep)
	return tag.RowsAffected(), err
}

// PruneSessions removes expired sessions and stale links (run occasionally).
func (s *Store) PruneSessions(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE expires_at < now()`); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `DELETE FROM invites WHERE expires_at < now() - interval '30 days'`)
	return err
}

// ---- invites and reset links ----

type Invite struct {
	ID        string       `json:"id"`
	Kind      string       `json:"kind"` // invite | reset
	Email     string       `json:"email"`
	Role      string       `json:"role"`
	Projects  []Membership `json:"projects"`
	UserID    string       `json:"user_id,omitempty"`
	CreatedBy string       `json:"created_by,omitempty"`
	CreatedAt time.Time    `json:"created_at"`
	ExpiresAt time.Time    `json:"expires_at"`
}

const InviteTTL = 7 * 24 * time.Hour
const ResetTTL = 24 * time.Hour

func (s *Store) CreateInvite(ctx context.Context, inv Invite, tokenHash string) error {
	ps, _ := json.Marshal(inv.Projects)
	var userID, createdBy any
	if inv.UserID != "" {
		userID = inv.UserID
	}
	if inv.CreatedBy != "" {
		createdBy = inv.CreatedBy
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if inv.Kind == "reset" {
		// Only the newest reset link for a person works.
		if _, err := tx.Exec(ctx, `DELETE FROM invites WHERE kind = 'reset' AND user_id = $1 AND used_at IS NULL`, inv.UserID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO invites (id, token_hash, kind, email, role, projects, user_id, created_by, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9)`,
		inv.ID, tokenHash, inv.Kind, NormalizeEmail(inv.Email), inv.Role, string(ps), userID, createdBy, inv.ExpiresAt); err != nil {
		return notFound(err)
	}
	return tx.Commit(ctx)
}

const inviteCols = `id, kind, email, role, projects::text, COALESCE(user_id, ''), COALESCE(created_by, ''), created_at, expires_at`

func scanInvite(row pgx.Row) (Invite, error) {
	var inv Invite
	var ps string
	if err := row.Scan(&inv.ID, &inv.Kind, &inv.Email, &inv.Role, &ps, &inv.UserID, &inv.CreatedBy, &inv.CreatedAt, &inv.ExpiresAt); err != nil {
		return inv, err
	}
	err := json.Unmarshal([]byte(ps), &inv.Projects)
	return inv, err
}

// InviteByToken returns a usable (unused, unexpired) link.
func (s *Store) InviteByToken(ctx context.Context, tokenHash string) (Invite, error) {
	inv, err := scanInvite(s.db.QueryRow(ctx, `SELECT `+inviteCols+` FROM invites WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()`, tokenHash))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Invite{}, ErrExpired
		}
		return Invite{}, err
	}
	return inv, nil
}

// PendingInvites lists open links, invitations and password resets alike, so either kind can be revoked.
func (s *Store) PendingInvites(ctx context.Context) ([]Invite, error) {
	rows, err := s.db.Query(ctx, `SELECT `+inviteCols+` FROM invites WHERE used_at IS NULL AND expires_at > now() ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Invite{}
	for rows.Next() {
		inv, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (s *Store) DeleteInvite(ctx context.Context, id string) error {
	return exec(ctx, s.db, `DELETE FROM invites WHERE id = $1 AND used_at IS NULL`, id)
}

// AcceptInvite uses a link once: an invite creates the account (with its project access), a reset sets a new
// password and signs the user out everywhere. Returns the user. The link row is locked so it cannot be used twice.
func (s *Store) AcceptInvite(ctx context.Context, tokenHash, name, passwordHash, newUserID string) (User, Invite, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return User{}, Invite{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	inv, err := scanInvite(tx.QueryRow(ctx, `SELECT `+inviteCols+` FROM invites WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now() FOR UPDATE`, tokenHash))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, Invite{}, ErrExpired
		}
		return User{}, Invite{}, err
	}
	userID := inv.UserID
	switch inv.Kind {
	case "invite":
		userID = newUserID
		if err := createUser(ctx, tx, userID, inv.Email, name, passwordHash, inv.Role, inv.Projects); err != nil {
			return User{}, inv, err
		}
	case "reset":
		tag, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1 AND disabled_at IS NULL`, userID, passwordHash)
		if err != nil {
			return User{}, inv, err
		}
		if tag.RowsAffected() == 0 {
			return User{}, inv, ErrExpired
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID); err != nil {
			return User{}, inv, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE invites SET used_at = now() WHERE id = $1`, inv.ID); err != nil {
		return User{}, inv, err
	}
	if err := tx.Commit(ctx); err != nil {
		return User{}, inv, err
	}
	u, err := s.User(ctx, userID)
	return u, inv, err
}

// ---- audit log ----

type AuditEntry struct {
	ID        int64           `json:"id"`
	At        time.Time       `json:"at"`
	UserID    string          `json:"user_id"`
	UserEmail string          `json:"user_email"`
	Action    string          `json:"action"`
	Target    string          `json:"target"`
	Detail    json.RawMessage `json:"detail"`
}

// Audit records an action. Failures are returned but callers usually only log them.
func (s *Store) Audit(ctx context.Context, userID, userEmail, action, target string, detail map[string]any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	d, _ := json.Marshal(detail)
	var uid any
	if userID != "" {
		uid = userID
	}
	_, err := s.db.Exec(ctx, `INSERT INTO audit_log (user_id, user_email, action, target, detail) VALUES ($1, $2, $3, $4, $5::jsonb)`,
		uid, userEmail, action, target, string(d))
	return err
}

func (s *Store) AuditLog(ctx context.Context, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(ctx, `SELECT id, at, COALESCE(user_id, ''), user_email, action, target, detail::text FROM audit_log ORDER BY at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (AuditEntry, error) {
		var e AuditEntry
		var d string
		err := r.Scan(&e.ID, &e.At, &e.UserID, &e.UserEmail, &e.Action, &e.Target, &d)
		e.Detail = json.RawMessage(d)
		return e, err
	})
}
