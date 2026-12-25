package meta

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// DataScope picks the events a bulk deletion removes from a project: those in [From, To) (either end open)
// and, when Events is set, only those names. Nothing set means every event the project has.
type DataScope struct {
	From   *time.Time `json:"from"`
	To     *time.Time `json:"to"`
	Events []string   `json:"events"`
}

const maxDeleteEvents = 100

// Validate checks the scope as requested.
func (sc DataScope) Validate() error {
	if sc.From != nil && sc.To != nil && !sc.From.Before(*sc.To) {
		return fmt.Errorf("%w: the start must be before the end", ErrInvalid)
	}
	if len(sc.Events) > maxDeleteEvents {
		return fmt.Errorf("%w: choose at most %d events", ErrInvalid, maxDeleteEvents)
	}
	for _, e := range sc.Events {
		if e == "" || len(e) > 256 {
			return fmt.Errorf("%w: invalid event name", ErrInvalid)
		}
	}
	return nil
}

// Everything is a scope with no limits: the whole project's data.
func (sc DataScope) Everything() bool { return sc.From == nil && sc.To == nil && len(sc.Events) == 0 }

// touchesPersonProps: person properties come from identify events, so they change only when those go.
func (sc DataScope) touchesPersonProps() bool {
	return len(sc.Events) == 0 || slices.Contains(sc.Events, "identify")
}

// rangeSQL is the time condition alone (for tables without event names).
func (sc DataScope) rangeSQL() (string, []any) {
	sql, args := "", []any{}
	if sc.From != nil {
		sql += " AND ts >= ?"
		args = append(args, sc.From.UTC())
	}
	if sc.To != nil {
		sql += " AND ts < ?"
		args = append(args, sc.To.UTC())
	}
	return sql, args
}

// where is the ClickHouse condition on events for a project.
func (sc DataScope) where(projectID string) (string, []any) {
	r, rargs := sc.rangeSQL()
	sql, args := "project_id = ?"+r, append([]any{projectID}, rargs...)
	if len(sc.Events) > 0 {
		sql += " AND event_name IN ?"
		args = append(args, sc.Events)
	}
	return sql, args
}

// ExpandMerged adds the names merged into the chosen ones, so deleting "signup" also deletes "Sign Up" when
// reports show it as signup. The result is sorted.
func ExpandMerged(names []string, merges map[string]string) []string {
	set := map[string]bool{}
	for _, n := range names {
		set[n] = true
	}
	for from, to := range merges {
		if set[to] {
			set[from] = true
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// DeletionPreview is what a scope would remove right now.
type DeletionPreview struct {
	Events uint64     `json:"events"`
	People uint64     `json:"people"`
	First  *time.Time `json:"first"`
	Last   *time.Time `json:"last"`
	Names  []string   `json:"names"` // the stored event names it covers (merged names included); empty = all
}

func (s *Store) PreviewDeletion(ctx context.Context, projectID string, sc DataScope) (DeletionPreview, error) {
	p := DeletionPreview{Names: sc.Events}
	if p.Names == nil {
		p.Names = []string{}
	}
	if s.ch == nil {
		return p, errors.New("no ClickHouse connection")
	}
	where, args := sc.where(projectID)
	var first, last time.Time
	err := s.ch.QueryRow(ctx, `
		SELECT count(), uniq(if(user_id != '', user_id, anon_id)), min(ts), max(ts)
		FROM events WHERE `+where, args...).Scan(&p.Events, &p.People, &first, &last)
	if err != nil {
		return p, err
	}
	if p.Events > 0 {
		p.First, p.Last = &first, &last
	}
	return p, nil
}

// DataDeletion is one bulk deletion and how it went.
type DataDeletion struct {
	ID         string     `json:"id"`
	ProjectID  string     `json:"project_id"`
	From       *time.Time `json:"from"`
	To         *time.Time `json:"to"`
	Events     []string   `json:"events"`
	Estimated  int64      `json:"estimated"`
	Status     string     `json:"status"` // running | done | failed
	Error      string     `json:"error"`
	Requester  string     `json:"requester"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

func (d DataDeletion) Scope() DataScope { return DataScope{From: d.From, To: d.To, Events: d.Events} }

// ErrBusy: the project already has a deletion running.
var ErrBusy = errors.New("a deletion is already running for this project")

// CreateDeletion records a new deletion as running. It is ErrBusy while another one runs in the project.
func (s *Store) CreateDeletion(ctx context.Context, d DataDeletion, userID string) (DataDeletion, error) {
	if d.Events == nil {
		d.Events = []string{}
	}
	var uid any
	if userID != "" {
		uid = userID
	}
	err := s.db.QueryRow(ctx, `
		INSERT INTO data_deletions (id, project_id, from_ts, to_ts, events, estimated, status, requested_by, requester, heartbeat_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'running', $7, $8, now()) RETURNING created_at`,
		d.ID, d.ProjectID, d.From, d.To, d.Events, d.Estimated, uid, d.Requester).Scan(&d.CreatedAt)
	if errors.Is(notFound(err), ErrConflict) {
		return d, ErrBusy
	}
	d.Status = "running"
	return d, err
}

const deletionCols = `id, project_id, from_ts, to_ts, events, estimated, status, error, requester, created_at, finished_at`

func (s *Store) deletions(ctx context.Context, where string, args ...any) ([]DataDeletion, error) {
	return s.queryDeletions(ctx, `SELECT `+deletionCols+` FROM data_deletions WHERE `+where, args...)
}

func (s *Store) queryDeletions(ctx context.Context, sql string, args ...any) ([]DataDeletion, error) {
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DataDeletion{}
	for rows.Next() {
		var d DataDeletion
		if err := rows.Scan(&d.ID, &d.ProjectID, &d.From, &d.To, &d.Events, &d.Estimated, &d.Status, &d.Error, &d.Requester, &d.CreatedAt, &d.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DataDeletions lists a project's deletions, newest first.
func (s *Store) DataDeletions(ctx context.Context, projectID string, limit int) ([]DataDeletion, error) {
	return s.deletions(ctx, `project_id = $1 ORDER BY created_at DESC LIMIT $2`, projectID, limit)
}

// FinishDeletion marks a deletion done, or failed with the error.
func (s *Store) FinishDeletion(ctx context.Context, id string, failure error) error {
	status, msg := "done", ""
	if failure != nil {
		status, msg = "failed", failure.Error()
		if len(msg) > 1000 {
			msg = msg[:1000]
		}
	}
	_, err := s.db.Exec(ctx, `UPDATE data_deletions SET status = $2, error = $3, finished_at = now() WHERE id = $1`, id, status, msg)
	return err
}

// deletionTimeout bounds one deletion; ClickHouse rewrites every part holding a matching row, which takes a
// while on a big table but not this long.
const deletionTimeout = 6 * time.Hour

// RunDeletion erases the data and records the outcome. It blocks; callers run it in the background. While it
// runs it refreshes the deletion's heartbeat, so other replicas leave it alone.
func (s *Store) RunDeletion(d DataDeletion) {
	ctx, cancel := context.WithTimeout(context.Background(), deletionTimeout)
	defer cancel()
	go func() {
		t := time.NewTicker(heartbeatEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				hctx, hcancel := context.WithTimeout(ctx, 10*time.Second)
				if _, err := s.db.Exec(hctx, `UPDATE data_deletions SET heartbeat_at = now() WHERE id = $1 AND status = 'running'`, d.ID); err != nil {
					log.Printf("data deletion %s: heartbeat: %v", d.ID, err)
				}
				hcancel()
			}
		}
	}()
	err := s.EraseEvents(ctx, d.ProjectID, d.Scope())
	if err != nil {
		log.Printf("data deletion %s (project %s) failed: %v", d.ID, d.ProjectID, err)
	}
	fctx, fcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer fcancel()
	if ferr := s.FinishDeletion(fctx, d.ID, err); ferr != nil {
		log.Printf("data deletion %s: recording the outcome failed: %v", d.ID, ferr)
	}
}

const (
	heartbeatEvery = 30 * time.Second
	// A deletion whose heartbeat is older than this lost its replica (stopped or crashed) and is picked up again.
	heartbeatStale = 2 * time.Minute
)

// ResumeDeletions picks up deletions whose replica stopped while running them, now and then every minute, until
// ctx ends. Claiming one refreshes its heartbeat in the same statement, so only one replica takes it. Running a
// deletion again is harmless: it deletes whatever still matches and rebuilds the same identity links.
func (s *Store) ResumeDeletions(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		for {
			qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			ds, err := s.queryDeletions(qctx, `
				UPDATE data_deletions SET heartbeat_at = now()
				WHERE id = (SELECT id FROM data_deletions WHERE status = 'running'
				              AND (heartbeat_at IS NULL OR heartbeat_at < now() - make_interval(secs => $1))
				            ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
				RETURNING `+deletionCols, heartbeatStale.Seconds())
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("data deletions: could not look for interrupted ones: %v", err)
				}
				break
			}
			if len(ds) == 0 {
				break
			}
			log.Printf("data deletion %s (project %s): resuming; the replica running it stopped", ds[0].ID, ds[0].ProjectID)
			go s.RunDeletion(ds[0])
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// personPropsSelect must match the ingestor's materialized view (ingestor/internal/store/identities.go): it
// turns identify events into person_props rows.
const personPropsSelect = `
	SELECT project_id, if(user_id != '', user_id, anon_id) AS person, kv.1 AS key,
	       multiIf(kv.2 = 'null', '', JSONType(kv.2) = 'String', JSONExtractString(kv.2), kv.2) AS value, ts
	FROM events ARRAY JOIN JSONExtractKeysAndValuesRaw(props) AS kv
	WHERE event_type = 'identify' AND (user_id != '' OR anon_id != '') AND length(kv.1) <= 64`

// EraseEvents deletes a scope's events from ClickHouse and brings what is derived from them up to date:
// identities (which device belongs to which user, from every event carrying both ids) and person_props (from
// identify events). Both are ReplacingMergeTrees whose older versions may already be merged away, so for every
// device or person with a row in the time range:
//
//  1. their latest values are inserted again, computed from all the events that remain;
//  2. rows in the range that no remaining event accounts for are deleted.
//
// Reports never see a gap: until step 2 the old rows still win, after it the rebuilt ones do. Deleting everything
// simply empties all three tables for the project. Mutations are submitted and then waited for (polling
// system.mutations), so a long rewrite does not depend on one connection staying open.
func (s *Store) EraseEvents(ctx context.Context, projectID string, sc DataScope) error {
	if s.ch == nil {
		return errors.New("no ClickHouse connection")
	}
	if err := sc.Validate(); err != nil {
		return err
	}
	where, args := sc.where(projectID)
	if err := s.mutate(ctx, "events", where, args); err != nil {
		return err
	}
	if sc.Everything() {
		for _, t := range []string{"identities", "person_props", "group_props", "first_seen"} {
			if err := s.mutate(ctx, t, "project_id = ?", []any{projectID}); err != nil {
				return err
			}
		}
		return nil
	}
	r, rargs := sc.rangeSQL()
	pr := append([]any{projectID}, rargs...) // project and range
	twice := append(append([]any{}, pr...), pr...)
	// With no event filter, nothing remains in the range, so every row there goes.
	partial := len(sc.Events) > 0

	if err := s.ch.Exec(ctx, `
		INSERT INTO identities
		SELECT project_id, anon_id, argMax(user_id, ts), max(ts) FROM events
		WHERE project_id = ? AND user_id != '' AND anon_id != ''
		  AND anon_id IN (SELECT anon_id FROM identities WHERE project_id = ?`+r+`)
		GROUP BY project_id, anon_id`, append([]any{projectID, projectID}, rargs...)...); err != nil {
		return fmt.Errorf("rebuilding identity links: %w", err)
	}
	stale, sargs := "project_id = ?"+r, pr
	if partial {
		stale += ` AND (anon_id, user_id, ts) NOT IN (
			SELECT anon_id, user_id, ts FROM events WHERE project_id = ?` + r + ` AND user_id != '' AND anon_id != '')`
		sargs = twice
	}
	if err := s.mutate(ctx, "identities", stale, sargs); err != nil {
		return err
	}

	// first_seen keeps a minimum, which only goes down as rows are added: for every id whose first time fell in
	// the range, insert the first time from the events that remain, then delete rows in the range that no remaining
	// event accounts for.
	if err := s.ch.Exec(ctx, `INSERT INTO first_seen `+fmt.Sprintf(firstSeenSelect, `
		WHERE project_id = ? AND if(user_id != '', user_id, anon_id) IN (SELECT id FROM first_seen WHERE project_id = ?`+r+`)`),
		append([]any{projectID, projectID}, rargs...)...); err != nil {
		return fmt.Errorf("rebuilding first times: %w", err)
	}
	stale, sargs = "project_id = ?"+r, pr
	if partial {
		stale += ` AND (event_name, anon, id, ts) NOT IN (
			SELECT name, user_id = '', if(user_id != '', user_id, anon_id), ts
			FROM events ARRAY JOIN [toString(event_name), ''] AS name WHERE project_id = ?` + r + `)`
		sargs = twice
	}
	if err := s.mutate(ctx, "first_seen", stale, sargs); err != nil {
		return err
	}

	if !sc.touchesPersonProps() {
		return nil
	}
	if err := s.ch.Exec(ctx, `
		INSERT INTO person_props
		SELECT project_id, person, key, argMax(value, ts), max(ts) FROM (`+personPropsSelect+`
			AND project_id = ? AND if(user_id != '', user_id, anon_id) IN (SELECT person FROM person_props WHERE project_id = ?`+r+`))
		GROUP BY project_id, person, key`, append([]any{projectID, projectID}, rargs...)...); err != nil {
		return fmt.Errorf("rebuilding person properties: %w", err)
	}
	stale, sargs = "project_id = ?"+r, pr
	if partial {
		stale += ` AND (person, ts) NOT IN (
			SELECT if(user_id != '', user_id, anon_id), ts FROM events WHERE project_id = ?` + r + ` AND event_type = 'identify')`
		sargs = twice
	}
	return s.mutate(ctx, "person_props", stale, sargs)
}

// mutate runs ALTER TABLE … DELETE and waits until ClickHouse has applied it.
func (s *Store) mutate(ctx context.Context, table, where string, args []any) error {
	since := time.Now().Add(-2 * time.Second)
	if err := s.ch.Exec(ctx, `ALTER TABLE `+table+` DELETE WHERE `+where, args...); err != nil {
		return fmt.Errorf("deleting from %s: %w", table, err)
	}
	return s.waitMutations(ctx, table, since)
}

// waitMutations waits until every mutation of a table created since `since` is done. One that keeps failing
// is reported (ClickHouse retries it in the background regardless). On a cluster it waits for every replica
// that is up: the next step's subquery runs on each of them. A replica that is down applies the mutations
// in order when it is back.
func (s *Store) waitMutations(ctx context.Context, table string, since time.Time) error {
	delay := 200 * time.Millisecond
	failingSince := time.Time{}
	from, db, settings := `system.mutations`, `currentDatabase()`, ``
	args := []any{table, since.UTC().Truncate(time.Second)}
	if s.cluster != "" {
		from, db, settings = `clusterAllReplicas('`+s.cluster+`', system.mutations)`, `?`, ` SETTINGS skip_unavailable_shards = 1`
		args = append([]any{s.chDB}, args...)
	}
	for {
		var pending uint64
		var reason string
		if err := s.ch.QueryRow(ctx, `
			SELECT countIf(NOT is_done), anyIf(latest_fail_reason, NOT is_done AND latest_fail_reason != '')
			FROM `+from+`
			WHERE database = `+db+` AND table = ? AND create_time >= ?`+settings, args...).Scan(&pending, &reason); err != nil {
			return fmt.Errorf("checking progress on %s: %w", table, err)
		}
		if pending == 0 {
			return nil
		}
		if reason == "" {
			failingSince = time.Time{}
		} else if failingSince.IsZero() {
			failingSince = time.Now()
		} else if time.Since(failingSince) > 2*time.Minute {
			return fmt.Errorf("ClickHouse could not delete from %s: %s", table, reason)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %s: %w", table, ctx.Err())
		case <-time.After(delay):
		}
		if delay < 5*time.Second {
			delay *= 2
		}
	}
}

// RetentionRequester marks deletions made by a project's retention setting.
const RetentionRequester = "retention policy"

// RunRetention applies each project's retention setting about once a day, until ctx ends: events from before
// midnight (project time) N days ago are deleted, recorded like any other deletion. Claiming a project is a
// single UPDATE, so several replicas never run the same one.
func (s *Store) RunRetention(ctx context.Context) {
	t := time.NewTicker(30 * time.Minute)
	defer t.Stop()
	for {
		s.RetentionPass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RetentionPass applies retention to every project that is due (and to any whose setting just changed).
func (s *Store) RetentionPass(ctx context.Context) {
	for {
		qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		var id, tz string
		var days int
		err := s.db.QueryRow(qctx, `
			UPDATE projects SET retention_ran_at = now()
			WHERE id = (SELECT id FROM projects WHERE retention_days IS NOT NULL
			              AND (retention_ran_at IS NULL OR retention_ran_at < now() - interval '20 hours')
			            ORDER BY retention_ran_at NULLS FIRST LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING id, retention_days, timezone`).Scan(&id, &days, &tz)
		cancel()
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
				log.Printf("retention: %v", err)
			}
			return
		}
		if err := s.applyRetention(ctx, id, days, tz); err != nil {
			log.Printf("retention for %s: %v", id, err)
		}
	}
}

// RetentionCutoff is midnight, in the project's zone, `days` days before now.
func RetentionCutoff(now time.Time, days int, tz string) time.Time {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	t := now.In(loc).AddDate(0, 0, -days)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
}

func (s *Store) applyRetention(ctx context.Context, projectID string, days int, tz string) error {
	cutoff := RetentionCutoff(time.Now(), days, tz)
	sc := DataScope{To: &cutoff}
	pctx, cancel := context.WithTimeout(ctx, time.Minute)
	pv, err := s.PreviewDeletion(pctx, projectID, sc)
	cancel()
	if err != nil || pv.Events == 0 {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	d, err := s.CreateDeletion(cctx, DataDeletion{
		ID: "del_" + randHex(6), ProjectID: projectID, To: &cutoff, Estimated: int64(pv.Events),
		Requester: fmt.Sprintf("%s (%d days)", RetentionRequester, days),
	}, "")
	cancel()
	if errors.Is(err, ErrBusy) {
		return nil // a deletion is running; the next pass tries again
	}
	if err != nil {
		return err
	}
	log.Printf("retention: deleting %d events of %s from before %s", pv.Events, projectID, cutoff.Format(time.RFC3339))
	s.RunDeletion(d)
	return nil
}
