package api

import (
	"context"
	"encoding/json"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"net/http"
	"sort"
	"strconv"
	"time"
)

// The control panel (owners and admins): how the whole instance is doing, the settings that tune it, and a few
// maintenance actions. Each section is gathered on its own; one failing shows its error instead of blanking the page.

type section[T any] struct {
	Data  T      `json:"data"`
	Error string `json:"error,omitempty"`
}

func fill[T any](s *section[T], v T, err error) {
	s.Data = v
	if err != nil {
		s.Error = err.Error()
	}
}

type systemInfo struct {
	At         time.Time               `json:"at"`
	ClickHouse section[chInfo]         `json:"clickhouse"`
	Postgres   section[pgInfo]         `json:"postgres"`
	Tables     section[[]tableInfo]    `json:"tables"`
	Disks      section[[]diskInfo]     `json:"disks"`
	Projects   section[[]projectUsage] `json:"projects"`
	Hourly     section[[]hourCount]    `json:"hourly"`
	Mutations  section[[]mutationInfo] `json:"mutations"`
	Queries    section[queryStats]     `json:"queries"`
	Jobs       section[jobsInfo]       `json:"jobs"`
	Backup     json.RawMessage         `json:"backup"` // the backup service's last outcome (null: it never ran)
	Email      section[emailInfo]      `json:"email"`
	Cluster    string                  `json:"cluster"` // CLICKHOUSE_CLUSTER; "" on a single server
	Replicas   section[[]replicaInfo]  `json:"replicas"`
	Tuning     Tuning                  `json:"tuning"`
	Defaults   Tuning                  `json:"defaults"`
	Limits     map[string][2]int       `json:"limits"`
	DemoSet    bool                    `json:"demo_configured"`
}

type chInfo struct {
	Version       string `json:"version"`
	UptimeSeconds uint64 `json:"uptime_seconds"`
}
type pgInfo struct {
	Version string `json:"version"`
	Bytes   int64  `json:"bytes"`
}
type tableInfo struct {
	Table string `json:"table"`
	Rows  uint64 `json:"rows"`
	Bytes uint64 `json:"bytes"`
	Parts uint64 `json:"parts"`
}
type diskInfo struct {
	Replica string `json:"replica,omitempty"` // on a cluster: whose disk
	Name    string `json:"name"`
	Free    uint64 `json:"free"`
	Total   uint64 `json:"total"`
}

// emailInfo is the SMTP setup and the outbox.
type emailInfo struct {
	Enabled bool   `json:"enabled"`
	Host    string `json:"host"`
	From    string `json:"from"`
	meta.EmailStats
}

// replicaInfo is one ClickHouse replica's health (cluster mode).
type replicaInfo struct {
	Replica  string `json:"replica"`
	Active   bool   `json:"active"`    // connected to Keeper; false while it is down
	Tables   int    `json:"tables"`    // replicated tables it holds
	ReadOnly int    `json:"read_only"` // tables it can't write to (lost Keeper)
	DelaySec uint64 `json:"delay_seconds"`
	Queue    uint64 `json:"queue"` // parts still to fetch, merge or mutate
}

type projectUsage struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Events    uint64     `json:"events"`
	Last24h   uint64     `json:"last_24h"`
	LastEvent *time.Time `json:"last_event"`
	Bytes     uint64     `json:"bytes"` // estimate: its share of the events table's rows
	Timezone  string     `json:"timezone"`
	Retention *int       `json:"retention_days"`
	Paused    bool       `json:"ingest_paused"`
	Blocked   int        `json:"blocked_events"`
}
type hourCount struct {
	Hour   time.Time `json:"hour"`
	Events uint64    `json:"events"`
}
type mutationInfo struct {
	Table      string    `json:"table"`
	ID         string    `json:"id"`
	Command    string    `json:"command"`
	Created    time.Time `json:"created"`
	PartsToDo  int64     `json:"parts_to_do"`
	FailReason string    `json:"fail_reason"`
}
type slowQuery struct {
	At         time.Time `json:"at"`
	DurationMS uint64    `json:"duration_ms"`
	ReadRows   uint64    `json:"read_rows"`
	Memory     uint64    `json:"memory"`
	Query      string    `json:"query"`
	Error      string    `json:"error"`
}
type queryStats struct {
	Count  uint64      `json:"count"`
	Failed uint64      `json:"failed"`
	P50MS  float64     `json:"p50_ms"`
	P95MS  float64     `json:"p95_ms"`
	Slow   []slowQuery `json:"slowest"`
}
type jobsInfo struct {
	Users            int `json:"users"`
	ActiveSessions   int `json:"active_sessions"`
	Alerts           int `json:"alerts"`
	AlertsFiring     int `json:"alerts_firing"`
	AlertsFailing    int `json:"alerts_failing"`
	Digests          int `json:"digests"`
	DigestsFailing   int `json:"digests_failing"`
	Shares           int `json:"shares"`
	DeletionsRunning int `json:"deletions_running"`
	DeletionsFailed  int `json:"deletions_failed_7d"`
}

func (h *Handler) handleSystem(w http.ResponseWriter, r *http.Request, _ *principal) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	out := systemInfo{At: time.Now().UTC(), Tuning: h.Tuning(), Defaults: h.tuningDefaults(), Limits: TuningLimits, DemoSet: h.demoProject != ""}

	var ch chInfo
	err := h.conn.QueryRow(ctx, `SELECT version(), toUInt64(uptime())`).Scan(&ch.Version, &ch.UptimeSeconds)
	fill(&out.ClickHouse, ch, err)

	var pg pgInfo
	err = h.meta.DB().QueryRow(ctx, `SELECT current_setting('server_version'), pg_database_size(current_database())`).Scan(&pg.Version, &pg.Bytes)
	fill(&out.Postgres, pg, err)

	tables := []tableInfo{}
	err = h.scan(ctx, `
		SELECT table, sum(rows), sum(bytes_on_disk), count() FROM system.parts
		WHERE active AND database = currentDatabase() GROUP BY table ORDER BY sum(bytes_on_disk) DESC`, nil, func(sc func(...any) error) error {
		var t tableInfo
		err := sc(&t.Table, &t.Rows, &t.Bytes, &t.Parts)
		tables = append(tables, t)
		return err
	})
	fill(&out.Tables, tables, err)

	disks := []diskInfo{}
	err = h.scan(ctx, `SELECT `+h.replicaName()+`, name, free_space, total_space FROM `+h.everyReplica("system.disks")+` ORDER BY 1, 2`+h.skipDown(), nil, func(sc func(...any) error) error {
		var d diskInfo
		err := sc(&d.Replica, &d.Name, &d.Free, &d.Total)
		disks = append(disks, d)
		return err
	})
	fill(&out.Disks, disks, err)

	out.Cluster = h.meta.Cluster()
	out.Replicas.Data = []replicaInfo{}
	if out.Cluster != "" {
		out.Replicas.Data, err = h.replicas(ctx)
		fill(&out.Replicas, out.Replicas.Data, err)
	}

	out.Projects.Data, err = h.projectUsage(ctx, tables)
	fill(&out.Projects, out.Projects.Data, err)

	hours := []hourCount{}
	err = h.scan(ctx, `
		SELECT toStartOfHour(ts) AS h, count() FROM events
		WHERE ts >= toStartOfHour(now()) - INTERVAL 23 HOUR GROUP BY h ORDER BY h`, nil, func(sc func(...any) error) error {
		var c hourCount
		err := sc(&c.Hour, &c.Events)
		hours = append(hours, c)
		return err
	})
	fill(&out.Hourly, hours, err)

	muts := []mutationInfo{}
	err = h.scan(ctx, `
		SELECT table, mutation_id, substring(command, 1, 300), create_time, parts_to_do, latest_fail_reason
		FROM system.mutations WHERE database = currentDatabase() AND NOT is_done ORDER BY create_time`, nil, func(sc func(...any) error) error {
		var m mutationInfo
		err := sc(&m.Table, &m.ID, &m.Command, &m.Created, &m.PartsToDo, &m.FailReason)
		muts = append(muts, m)
		return err
	})
	fill(&out.Mutations, muts, err)

	var qs queryStats
	err = h.conn.QueryRow(ctx, `
		SELECT count(), countIf(type = 'ExceptionWhileProcessing'), quantile(0.5)(query_duration_ms), quantile(0.95)(query_duration_ms)
		FROM system.query_log
		WHERE event_time >= now() - INTERVAL 1 DAY AND type IN ('QueryFinish', 'ExceptionWhileProcessing')
		  AND is_initial_query AND query_kind = 'Select' AND NOT has(databases, 'system')`).Scan(&qs.Count, &qs.Failed, &qs.P50MS, &qs.P95MS)
	qs.Slow = []slowQuery{}
	if err == nil {
		err = h.scan(ctx, `
			SELECT event_time, query_duration_ms, read_rows, memory_usage, substring(query, 1, 600), substring(exception, 1, 300)
			FROM system.query_log
			WHERE event_time >= now() - INTERVAL 1 DAY AND type IN ('QueryFinish', 'ExceptionWhileProcessing')
			  AND is_initial_query AND query_kind = 'Select' AND NOT has(databases, 'system')
			ORDER BY query_duration_ms DESC LIMIT 10`, nil, func(sc func(...any) error) error {
			var q slowQuery
			err := sc(&q.At, &q.DurationMS, &q.ReadRows, &q.Memory, &q.Query, &q.Error)
			qs.Slow = append(qs.Slow, q)
			return err
		})
	}
	if qs.Count == 0 {
		qs.P50MS, qs.P95MS = 0, 0 // quantile of nothing is NaN, which JSON can't carry
	}
	fill(&out.Queries, qs, err)

	var j jobsInfo
	err = h.meta.DB().QueryRow(ctx, `
		SELECT (SELECT count(*) FROM users WHERE disabled_at IS NULL),
		       (SELECT count(*) FROM sessions WHERE expires_at > now()),
		       (SELECT count(*) FROM alerts WHERE enabled),
		       (SELECT count(*) FROM alerts WHERE enabled AND state = 'firing'),
		       (SELECT count(*) FROM alerts WHERE enabled AND last_error != ''),
		       (SELECT count(*) FROM digests WHERE enabled),
		       (SELECT count(*) FROM digests WHERE enabled AND last_error != ''),
		       (SELECT count(*) FROM dashboard_shares),
		       (SELECT count(*) FROM data_deletions WHERE status = 'running'),
		       (SELECT count(*) FROM data_deletions WHERE status = 'failed' AND created_at > now() - interval '7 days')`).
		Scan(&j.Users, &j.ActiveSessions, &j.Alerts, &j.AlertsFiring, &j.AlertsFailing, &j.Digests, &j.DigestsFailing, &j.Shares, &j.DeletionsRunning, &j.DeletionsFailed)
	fill(&out.Jobs, j, err)

	ei := emailInfo{Enabled: h.mailOn(), Host: h.mail.Host, From: h.mail.From}
	if ei.Enabled {
		ei.EmailStats, err = h.meta.EmailStats(ctx)
	}
	fill(&out.Email, ei, err)

	out.Backup = json.RawMessage("null")
	if settings, err := h.meta.Settings(ctx); err == nil && settings["backup_status"] != nil {
		out.Backup = settings["backup_status"]
	}

	writeJSON(w, out)
}

// everyReplica reads a system table from every ClickHouse replica that is up (one server: just this one).
func (h *Handler) everyReplica(table string) string {
	if c := h.meta.Cluster(); c != "" {
		return "clusterAllReplicas('" + c + "', " + table + ")"
	}
	return table
}

// skipDown lets everyReplica queries answer while a replica is down.
func (h *Handler) skipDown() string {
	if h.meta.Cluster() != "" {
		return " SETTINGS skip_unavailable_shards = 1"
	}
	return ""
}

// replicaName is the SQL for the answering server's replica name (” on one server).
func (h *Handler) replicaName() string {
	if h.meta.Cluster() != "" {
		return "getMacro('replica')"
	}
	return "''"
}

// replicas lists every replica of the events table, with the health of each one that answers. The list of
// replicas comes from Keeper (via this server), so one that is down still shows, as inactive.
func (h *Handler) replicas(ctx context.Context) ([]replicaInfo, error) {
	var active map[string]uint8
	if err := h.conn.QueryRow(ctx, `SELECT replica_is_active FROM system.replicas WHERE database = currentDatabase() AND table = 'events'`).Scan(&active); err != nil {
		return []replicaInfo{}, err
	}
	byName := map[string]*replicaInfo{}
	out := make([]replicaInfo, 0, len(active))
	for name, up := range active {
		out = append(out, replicaInfo{Replica: name, Active: up == 1})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Replica < out[j].Replica })
	for i := range out {
		byName[out[i].Replica] = &out[i]
	}
	err := h.scan(ctx, `
		SELECT replica_name, toUInt64(count()), toUInt64(countIf(is_readonly)), max(absolute_delay), sum(queue_size)
		FROM `+h.everyReplica("system.replicas")+`
		WHERE database = ? GROUP BY replica_name`+h.skipDown(), []any{h.meta.ClickHouseDB()}, func(sc func(...any) error) error {
		var name string
		var tables, ro, delay, queue uint64
		if err := sc(&name, &tables, &ro, &delay, &queue); err != nil {
			return err
		}
		if r := byName[name]; r != nil {
			r.Tables, r.ReadOnly, r.DelaySec, r.Queue = int(tables), int(ro), delay, queue
		}
		return nil
	})
	return out, err
}

// scan runs a query and hands each row's Scan to fn.
func (h *Handler) scan(ctx context.Context, sql string, args []any, fn func(func(...any) error) error) error {
	rows, err := h.conn.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (h *Handler) projectUsage(ctx context.Context, tables []tableInfo) ([]projectUsage, error) {
	projects, err := h.meta.Projects(ctx)
	if err != nil {
		return []projectUsage{}, err
	}
	var evRows, evBytes uint64
	for _, t := range tables {
		if t.Table == "events" {
			evRows, evBytes = t.Rows, t.Bytes
		}
	}
	byID := map[string]*projectUsage{}
	out := make([]projectUsage, len(projects))
	for i, p := range projects {
		out[i] = projectUsage{ID: p.ID, Name: p.Name, Timezone: p.Timezone, Retention: p.RetentionDays, Paused: p.IngestPaused, Blocked: len(p.BlockedEvents)}
		byID[p.ID] = &out[i]
	}
	err = h.scan(ctx, `
		SELECT project_id, count(), countIf(ts >= now() - INTERVAL 1 DAY), max(ts) FROM events GROUP BY project_id`, nil,
		func(sc func(...any) error) error {
			var id string
			var n, day uint64
			var last time.Time
			if err := sc(&id, &n, &day, &last); err != nil {
				return err
			}
			if u := byID[id]; u != nil {
				u.Events, u.Last24h, u.LastEvent = n, day, &last
				if evRows > 0 {
					u.Bytes = uint64(float64(evBytes) * float64(n) / float64(evRows))
				}
			}
			return nil
		})
	return out, err
}

// handleUpdateTuning changes control-panel settings; null puts one back to its default.
func (h *Handler) handleUpdateTuning(w http.ResponseWriter, r *http.Request, p *principal) {
	var b map[string]any
	if !decode(w, r, &b) {
		return
	}
	set := map[string]any{}
	for k, v := range b {
		switch k {
		case "query_memory_mb", "query_timeout_seconds", "ingest_max_event_age_days":
			if v == nil {
				set[k] = nil
				continue
			}
			f, ok := v.(float64)
			lim := TuningLimits[k]
			if !ok || f != float64(int(f)) || int(f) < lim[0] || int(f) > lim[1] {
				http.Error(w, k+" must be a whole number from "+strconv.Itoa(lim[0])+" to "+strconv.Itoa(lim[1]), http.StatusBadRequest)
				return
			}
			set[k] = int(f)
		case "demo_enabled", "alerts_enabled", "digests_enabled":
			if v == nil {
				set[k] = nil
				continue
			}
			bv, ok := v.(bool)
			if !ok {
				http.Error(w, k+" must be true or false", http.StatusBadRequest)
				return
			}
			set[k] = bv
		default:
			http.Error(w, "unknown setting "+k, http.StatusBadRequest)
			return
		}
	}
	if len(set) == 0 {
		http.Error(w, "nothing to change", http.StatusBadRequest)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.PutSettings(ctx, set, p.email()); err != nil {
		h.adminFail(w, err)
		return
	}
	h.forgetTuning()
	h.audit(ctx, p, "settings.updated", "", set)
	writeJSON(w, h.Tuning())
}

// handleSystemAction runs a maintenance task.
func (h *Handler) handleSystemAction(w http.ResponseWriter, r *http.Request, p *principal) {
	var b struct {
		Action   string `json:"action"`
		Table    string `json:"table"`
		Mutation string `json:"mutation"`
	}
	if !decode(w, r, &b) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	var err error
	switch b.Action {
	case "optimize_people":
		// Collapses old versions of identity links and person properties now rather than whenever ClickHouse
		// merges: reads get a little faster after many identify calls.
		if err = h.conn.Exec(ctx, `OPTIMIZE TABLE identities FINAL`); err == nil {
			err = h.conn.Exec(ctx, `OPTIMIZE TABLE person_props FINAL`)
		}
	case "materialize_event_index":
		// Builds the event_id index for parts stored before it existed (faster duplicate checks), in the background.
		err = h.conn.Exec(ctx, `ALTER TABLE events MATERIALIZE INDEX idx_event_id`)
	case "kill_mutation":
		if !p.owner() {
			http.Error(w, "only owners can stop a deletion in ClickHouse", http.StatusForbidden)
			return
		}
		var n uint64
		if err = h.conn.QueryRow(ctx, `SELECT count() FROM system.mutations WHERE database = currentDatabase() AND table = ? AND mutation_id = ? AND NOT is_done`, b.Table, b.Mutation).Scan(&n); err == nil && n == 0 {
			http.Error(w, "no such running mutation", http.StatusNotFound)
			return
		}
		if err == nil {
			err = h.conn.Exec(ctx, `KILL MUTATION WHERE database = currentDatabase() AND table = ? AND mutation_id = ?`, b.Table, b.Mutation)
		}
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.audit(ctx, p, "maintenance."+b.Action, b.Mutation, map[string]any{"table": b.Table})
	w.WriteHeader(http.StatusNoContent)
}
