//go:build integration

// Accounts and app data against a real Postgres: each run creates a throwaway database, migrates it and drops it.
//
//	POSTGRES_URL=postgres://infooverload:dev@localhost:5433/infooverload?sslmode=disable go test -tags integration ./internal/meta/
package meta

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/pg"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("POSTGRES_URL")
	if url == "" {
		url = "postgres://infooverload:dev@localhost:5433/infooverload?sslmode=disable"
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Skipf("no Postgres at %s: %v", url, err)
	}
	name := fmt.Sprintf("it_meta_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	cfg, _ := pgxpool.ParseConfig(url)
	cfg.ConnConfig.Database = name
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name)
		admin.Close(context.Background())
	})
	if err := pg.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := pg.Migrate(ctx, db); err != nil { // idempotent
		t.Fatal(err)
	}
	return New(db, nil)
}

func TestIntegrationAccounts(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()

	owner, err := s.CreateFirstOwner(ctx, "u_owner", "Owner@Example.com", "Olive", "hash1")
	if err != nil || owner.Role != RoleOwner || owner.Email != "owner@example.com" {
		t.Fatalf("first owner = %+v, %v", owner, err)
	}
	if _, err := s.CreateFirstOwner(ctx, "u_x", "x@example.com", "", "h"); !errors.Is(err, ErrConflict) {
		t.Fatalf("second first-owner = %v, want ErrConflict", err)
	}
	// Emails are unique regardless of case.
	if _, err := s.CreateUser(ctx, "u_dup", "OWNER@example.com", "", "h", RoleMember, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate email = %v, want ErrConflict", err)
	}

	p, _ := s.CreateProject(ctx, "Shop")
	if _, err := s.CreateDashboard(ctx, p.ID, "Main"); err != nil {
		t.Fatal(err)
	}

	// Invite: used once, creates the account with its project access; a second use fails.
	inv := Invite{ID: "i_1", Kind: "invite", Email: "mia@example.com", Role: RoleMember, Projects: []Membership{{p.ID, ProjectEditor}, {"p_gone", ProjectViewer}},
		CreatedBy: owner.ID, ExpiresAt: time.Now().Add(time.Hour)}
	if err := s.CreateInvite(ctx, inv, "tokhash1"); err != nil {
		t.Fatal(err)
	}
	if pend, _ := s.PendingInvites(ctx); len(pend) != 1 {
		t.Fatalf("pending invites = %d", len(pend))
	}
	mia, _, err := s.AcceptInvite(ctx, "tokhash1", " Mia ", "hash2", "u_mia")
	if err != nil || mia.Name != "Mia" || len(mia.Projects) != 1 || mia.Projects[0].Role != ProjectEditor {
		t.Fatalf("accepted invite = %+v, %v (the deleted project is skipped)", mia, err)
	}
	if _, _, err := s.AcceptInvite(ctx, "tokhash1", "", "h", "u_again"); !errors.Is(err, ErrExpired) {
		t.Fatalf("second use = %v, want ErrExpired", err)
	}
	expired := Invite{ID: "i_2", Kind: "invite", Email: "late@example.com", Role: RoleMember, Projects: []Membership{}, ExpiresAt: time.Now().Add(-time.Minute)}
	_ = s.CreateInvite(ctx, expired, "tokhash2")
	if _, err := s.InviteByToken(ctx, "tokhash2"); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired invite = %v", err)
	}

	// Sessions: valid until removed; a reset or disabling ends them.
	for _, h := range []string{"s1", "s2"} {
		if err := s.CreateSession(ctx, mia.ID, h, "ua", "1.2.3.4"); err != nil {
			t.Fatal(err)
		}
	}
	if u, err := s.SessionUser(ctx, "s1"); err != nil || u.ID != mia.ID || len(u.Projects) != 1 {
		t.Fatalf("session user = %+v, %v", u, err)
	}
	if err := s.SetPassword(ctx, mia.ID, "hash3", "s1"); err != nil { // keep this session, end the other
		t.Fatal(err)
	}
	if _, err := s.SessionUser(ctx, "s2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other session after password change = %v", err)
	}
	reset := Invite{ID: "i_3", Kind: "reset", Email: mia.Email, Role: mia.Role, Projects: []Membership{}, UserID: mia.ID, ExpiresAt: time.Now().Add(time.Hour)}
	_ = s.CreateInvite(ctx, reset, "tokhash3")
	if _, _, err := s.AcceptInvite(ctx, "tokhash3", "", "hash4", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionUser(ctx, "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session after reset = %v, want signed out", err)
	}
	if h, _ := s.PasswordHash(ctx, mia.ID); h != "hash4" {
		t.Fatalf("hash after reset = %q", h)
	}
	_ = s.CreateSession(ctx, mia.ID, "s3", "", "")
	disabled := true
	if err := s.UpdateUser(ctx, mia.ID, UserPatch{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionUser(ctx, "s3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session of a disabled user = %v", err)
	}
	if u, _, _ := s.UserForLogin(ctx, "MIA@example.com"); !u.Disabled {
		t.Fatal("disabled flag not set")
	}
	if n, _ := s.CountActiveOwners(ctx); n != 1 {
		t.Fatalf("active owners = %d", n)
	}

	// Membership changes, and deleting a project removes its memberships, keys and dashboards.
	if err := s.SetMembership(ctx, mia.ID, p.ID, ProjectViewer); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.User(ctx, mia.ID); u.Projects[0].Role != ProjectViewer {
		t.Fatalf("role after change = %+v", u.Projects)
	}
	k, _ := s.CreateKey(ctx, p.ID, "read", "ci")
	if pid, ok := s.LookupReadKey(ctx, k.Key); !ok || pid != p.ID {
		t.Fatalf("read key lookup = %q %v", pid, ok)
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM projects WHERE id = $1`, p.ID); err != nil { // (DeleteProject also clears ClickHouse)
		t.Fatal(err)
	}
	if u, _ := s.User(ctx, mia.ID); len(u.Projects) != 0 {
		t.Fatalf("memberships after project delete = %+v", u.Projects)
	}
	if ks, _ := s.Keys(ctx, p.ID); len(ks) != 0 {
		t.Fatal("keys survived their project")
	}

	// The audit log keeps entries in order.
	_ = s.Audit(ctx, owner.ID, owner.Email, "login", owner.Email, nil)
	_ = s.Audit(ctx, owner.ID, owner.Email, "user.updated", "mia@example.com", map[string]any{"disabled": true})
	es, err := s.AuditLog(ctx, 10)
	if err != nil || len(es) != 2 || es[0].Action != "user.updated" || !strings.Contains(string(es[0].Detail), "disabled") {
		t.Fatalf("audit = %+v, %v", es, err)
	}
}

func TestIntegrationDashboardsAndCohorts(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p, _ := s.EnsureProject(ctx, "p_fixed", "Fixed")
	if again, _ := s.EnsureProject(ctx, "p_fixed", "Other name"); again.Name != "Fixed" {
		t.Fatal("EnsureProject must not rename an existing project")
	}
	d, _ := s.CreateDashboard(ctx, p.ID, "Growth")
	d, err := s.UpdateDashboard(ctx, d.ID, "", []byte(`[{"id":"a"}]`))
	if err != nil || d.Name != "Growth" || string(d.Items) != `[{"id": "a"}]` {
		t.Fatalf("update items only = %+v (%s), %v", d, d.Items, err)
	}
	d, _ = s.UpdateDashboard(ctx, d.ID, "Renamed", nil)
	if d.Name != "Renamed" || string(d.Items) != `[{"id": "a"}]` {
		t.Fatalf("rename keeps items = %+v", d)
	}
	c, _ := s.CreateCohort(ctx, p.ID, "Buyers", []byte(`{"match":"all","conditions":[]}`))
	if _, err := s.Cohort(ctx, "p_other", c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("a cohort must not be readable through another project")
	}
	if err := s.DeleteCohort(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCohort(ctx, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleting twice = %v", err)
	}
}

// Open links can't outlive the situation they were made for: a role change, disabling, or removing the person
// who made them voids them, and only the newest reset link for someone works.
func TestIntegrationLinksAreRevoked(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	owner, _ := s.CreateFirstOwner(ctx, "u_owner", "owner@example.com", "", "h")
	admin, _ := s.CreateUser(ctx, "u_admin", "admin@example.com", "", "h", RoleAdmin, nil)
	member, _ := s.CreateUser(ctx, "u_member", "member@example.com", "", "h", RoleMember, nil)
	reset := func(id, hash string, u User, by string) {
		t.Helper()
		inv := Invite{ID: id, Kind: "reset", Email: u.Email, Role: u.Role, Projects: []Membership{}, UserID: u.ID, CreatedBy: by, ExpiresAt: time.Now().Add(time.Hour)}
		if err := s.CreateInvite(ctx, inv, hash); err != nil {
			t.Fatal(err)
		}
	}
	open := func(hash string) bool {
		_, err := s.InviteByToken(ctx, hash)
		return err == nil
	}

	// Reset links are listed with invites, so they can be revoked; a newer one replaces the older.
	reset("i_r1", "r1", member, admin.ID)
	reset("i_r2", "r2", member, admin.ID)
	if open("r1") || !open("r2") {
		t.Fatalf("older reset link open=%v, newer open=%v", open("r1"), open("r2"))
	}
	if pend, _ := s.PendingInvites(ctx); len(pend) != 1 || pend[0].Kind != "reset" {
		t.Fatalf("pending = %+v, want the reset link", pend)
	}

	// Promoting the member voids the reset link the admin made for them (it would now open an admin account).
	promoted := RoleAdmin
	if err := s.UpdateUser(ctx, member.ID, UserPatch{Role: &promoted}); err != nil {
		t.Fatal(err)
	}
	if open("r2") {
		t.Fatal("reset link survived a role change")
	}
	// Renaming is not a role change: links stay.
	reset("i_r3", "r3", member, owner.ID)
	name := "Mem"
	if err := s.UpdateUser(ctx, member.ID, UserPatch{Name: &name}); err != nil || !open("r3") {
		t.Fatalf("rename: err=%v, link open=%v", err, open("r3"))
	}

	// Links an admin created die with the admin's access: demoted, disabled or removed.
	inv := Invite{ID: "i_inv", Kind: "invite", Email: "new@example.com", Role: RoleAdmin, Projects: []Membership{}, CreatedBy: admin.ID, ExpiresAt: time.Now().Add(time.Hour)}
	_ = s.CreateInvite(ctx, inv, "inv1")
	reset("i_r4", "r4", owner, admin.ID)
	if err := s.DeleteUser(ctx, admin.ID); err != nil {
		t.Fatal(err)
	}
	if open("inv1") || open("r4") {
		t.Fatalf("links by a removed admin still open: invite=%v reset=%v", open("inv1"), open("r4"))
	}
	if !open("r3") {
		t.Fatal("a link made by someone else was revoked")
	}
	disabled := true
	if err := s.UpdateUser(ctx, member.ID, UserPatch{Disabled: &disabled}); err != nil || open("r3") {
		t.Fatalf("disable: err=%v, reset link open=%v", err, open("r3"))
	}
	if err := s.DeleteUser(ctx, "u_nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete unknown user = %v", err)
	}
}

func TestIntegrationDefinitions(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p, _ := s.CreateProject(ctx, "Defs")
	set := func(d Definition) error { return s.SetDefinition(ctx, p.ID, "", d) }

	if err := set(Definition{Kind: "event", Name: "signup", Description: "Account created"}); err != nil {
		t.Fatal(err)
	}
	if err := set(Definition{Kind: "event", Name: "Sign Up", MergedInto: "signup"}); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Merges(ctx, p.ID); len(m) != 1 || m["Sign Up"] != "signup" {
		t.Fatalf("merges = %v", m)
	}
	for _, bad := range []Definition{
		{Kind: "event", Name: "x", MergedInto: "x"},               // into itself
		{Kind: "event", Name: "sign-up", MergedInto: "Sign Up"},   // into a merged-away name (a chain)
		{Kind: "event", Name: "signup", MergedInto: "registered"}, // others are merged into signup
		{Kind: "property", Name: "plan", MergedInto: "tier"},      // properties can't merge
		{Kind: "thing", Name: "x"},
		{Kind: "event", Name: ""},
		{Kind: "event", Name: "y", Description: strings.Repeat("d", 1001)},
	} {
		if err := set(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v, want ErrInvalid", bad, err)
		}
	}
	if err := set(Definition{Kind: "property", Name: "plan", Description: "Billing plan", Hidden: true}); err != nil {
		t.Fatal(err)
	}
	defs, _ := s.Definitions(ctx, p.ID)
	if len(defs) != 3 {
		t.Fatalf("definitions = %+v", defs)
	}
	// Clearing everything removes the row; unmerging updates the cached merges at once.
	if err := set(Definition{Kind: "event", Name: "Sign Up"}); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Merges(ctx, p.ID); len(m) != 0 {
		t.Fatalf("merges after unmerging = %v", m)
	}
	if defs, _ := s.Definitions(ctx, p.ID); len(defs) != 2 {
		t.Fatalf("definitions after clearing = %+v", defs)
	}
}
