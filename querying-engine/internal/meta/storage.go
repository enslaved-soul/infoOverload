package meta

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// firstSeenSelect must match the worker's materialized view (ingestor/internal/store/firstseen.go): it turns events
// into first_seen rows. %s is a WHERE clause on events.
const firstSeenSelect = `
	SELECT project_id, name AS event_name, anon, id, min(t) AS ts FROM (
		SELECT project_id, arrayJoin([toString(event_name), '']) AS name, user_id = '' AS anon,
		       if(user_id != '', user_id, anon_id) AS id, ts AS t
		FROM events%s
	) GROUP BY project_id, name, anon, id`

// firstSeenReady is the table comment the worker sets once first_seen holds every stored event.
const firstSeenReady = "backfilled"

// FirstSeenReady says whether reports can read first times from first_seen. The worker backfills it once; until it
// has, this checks again at most every 30 seconds.
func (s *Store) FirstSeenReady(ctx context.Context) bool {
	s.mu.Lock()
	if s.firstSeen || time.Since(s.firstSeenChecked) < 30*time.Second || s.ch == nil {
		ready := s.firstSeen
		s.mu.Unlock()
		return ready
	}
	s.firstSeenChecked = time.Now()
	s.mu.Unlock()

	var comment string
	err := s.ch.QueryRow(ctx, `SELECT comment FROM system.tables WHERE database = currentDatabase() AND name = 'first_seen'`).Scan(&comment)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Printf("first_seen: %v", err)
	}
	ready := err == nil && comment == firstSeenReady
	s.mu.Lock()
	s.firstSeen = s.firstSeen || ready
	s.mu.Unlock()
	return ready
}

// Event storage layout: events are partitioned by month. Installs from before that partitioned by day, which left
// a 60-day report opening 100+ small parts; MigrateEventPartitions moves them over once.
const (
	monthlyPartitions = "toYYYYMM(ts)"
	dailyPartitions   = "toDate(ts)"
	eventsSortingKey  = "project_id, event_name, ts"
	migratingTable    = "events_migrating"
	migratingComment  = "migrating since "
)

// lateInsertWaits are the pauses before each catch-up copy after the swap: inserts that began before it write to
// the old table, and a worker's batch takes seconds.
var lateInsertWaits = []time.Duration{15 * time.Second, 45 * time.Second}

// MigrateEventPartitions repartitions a day-partitioned events table by month. Run it while nothing else in this
// service writes or deletes events (the startup lock, before serving); workers keep inserting throughout:
//
//  1. copy every event into a new month-partitioned table;
//  2. swap the two tables in one step (EXCHANGE TABLES), so new inserts and the materialized views, which follow
//     the name, go to the new one;
//  3. copy over what reached the old table after the copy began (found by part time, minus what is already
//     there), wait for inserts that were in flight during the swap, copy again, and drop the old table.
//
// A copy interrupted before the swap is dropped and redone on the next start; one interrupted after the swap
// leaves the old table behind, and the next start finishes step 3 using the time stored in its comment.
func (s *Store) MigrateEventPartitions(ctx context.Context) error {
	if s.ch == nil {
		return nil
	}
	var key, sorting, create string
	err := s.ch.QueryRow(ctx, `SELECT partition_key, sorting_key, create_table_query FROM system.tables
		WHERE database = currentDatabase() AND name = 'events'`).Scan(&key, &sorting, &create)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // no events yet: the worker creates the table, already by month
	}
	if err != nil {
		return err
	}
	if key == monthlyPartitions {
		return s.finishPartitionMigration(ctx)
	}
	if key != dailyPartitions || sorting != eventsSortingKey {
		log.Printf("events: partitioned by %q, sorted by %q; leaving the layout alone", key, sorting)
		return nil
	}

	// The column and index definitions, as they are now, with the new partitioning.
	start, end := strings.Index(create, "("), strings.LastIndex(create, ") ENGINE =")
	if start < 0 || end < start {
		return fmt.Errorf("unexpected events table definition: %.200s", create)
	}
	engine := "MergeTree"
	if s.cluster != "" {
		engine = "ReplicatedMergeTree" // inside a Replicated database the Keeper path and replica name are implied
	}
	if err := s.ch.Exec(ctx, `DROP TABLE IF EXISTS `+migratingTable+` SYNC`); err != nil {
		return err
	}
	if err := s.ch.Exec(ctx, `CREATE TABLE `+migratingTable+` `+create[start:end+1]+` ENGINE = `+engine+
		` PARTITION BY `+monthlyPartitions+` ORDER BY (`+eventsSortingKey+`)`); err != nil {
		return fmt.Errorf("creating the month-partitioned table: %w", err)
	}

	var now time.Time
	if err := s.ch.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return err
	}
	// Parts written from here on may hold events the copy misses. The old table carries this time with it.
	since := now.Add(-time.Minute).UTC()
	if err := s.ch.Exec(ctx, fmt.Sprintf(`ALTER TABLE events MODIFY COMMENT '%s%d'`, migratingComment, since.Unix())); err != nil {
		return err
	}
	var total uint64
	if err := s.ch.QueryRow(ctx, `SELECT count() FROM events`).Scan(&total); err != nil {
		return err
	}
	log.Printf("events: moving %d events to monthly partitions", total)
	began := time.Now()
	if err := s.ch.Exec(ctx, `INSERT INTO `+migratingTable+` SELECT * FROM events`); err != nil {
		_ = s.ch.Exec(context.Background(), `DROP TABLE IF EXISTS `+migratingTable+` SYNC`)
		return fmt.Errorf("copying events: %w", err)
	}
	if err := s.ch.Exec(ctx, `EXCHANGE TABLES events AND `+migratingTable); err != nil {
		_ = s.ch.Exec(context.Background(), `DROP TABLE IF EXISTS `+migratingTable+` SYNC`)
		return fmt.Errorf("swapping in the new table: %w", err)
	}
	log.Printf("events: copied in %s and swapped in the month-partitioned table", time.Since(began).Round(time.Second))
	return s.finishPartitionMigration(ctx)
}

// finishPartitionMigration brings over what reached the old table after the copy began, then drops it.
func (s *Store) finishPartitionMigration(ctx context.Context) error {
	var key, comment string
	err := s.ch.QueryRow(ctx, `SELECT partition_key, comment FROM system.tables
		WHERE database = currentDatabase() AND name = '`+migratingTable+`'`).Scan(&key, &comment)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if key != dailyPartitions {
		// A new table from a copy that never got swapped in.
		return s.ch.Exec(ctx, `DROP TABLE IF EXISTS `+migratingTable+` SYNC`)
	}
	var unix int64
	if _, err := fmt.Sscanf(comment, migratingComment+"%d", &unix); err != nil {
		return fmt.Errorf("the old events table (%s) has no migration time; copy what is missing and drop it by hand", migratingTable)
	}
	since := time.Unix(unix, 0).UTC()
	for _, wait := range lateInsertWaits {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		// Parts written (inserted, merged or mutated) since then; rows among them that are already in the new
		// table were copied before.
		late := `_part IN (SELECT name FROM system.parts WHERE database = currentDatabase() AND table = '` + migratingTable + `'
			AND active AND modification_time >= ?)`
		if err := s.ch.Exec(ctx, `
			INSERT INTO events SELECT * FROM `+migratingTable+`
			WHERE `+late+` AND (project_id, event_id) NOT IN (
				SELECT project_id, event_id FROM events WHERE (project_id, event_id) IN (
					SELECT project_id, event_id FROM `+migratingTable+` WHERE `+late+`))`,
			since, since); err != nil {
			return fmt.Errorf("copying late events: %w", err)
		}
	}
	if err := s.ch.Exec(ctx, `DROP TABLE `+migratingTable+` SYNC`); err != nil {
		return err
	}
	log.Print("events: now partitioned by month")
	return nil
}
