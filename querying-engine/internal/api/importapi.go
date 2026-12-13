package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/importer"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
)

// Historical import (project admins): a file of past events goes straight into ClickHouse, with no age limit.
// Events whose id is already stored are skipped, and rows without an id get one from their content, so
// importing the same file again adds nothing. ?dry_run=1 reads and checks the file without storing anything.

const (
	maxImportBytes  = 200 << 20
	importBatch     = 20000
	importDayChunk  = 50 // distinct days per INSERT (the events table is partitioned by day)
	maxImportErrors = 20
	importDeadline  = 15 * time.Minute
)

type importReport struct {
	Format     string               `json:"format"`
	DryRun     bool                 `json:"dry_run"`
	Read       int                  `json:"read"`       // rows that were valid events
	Imported   int                  `json:"imported"`   // stored (or, in a dry run, that would be)
	Duplicates int                  `json:"duplicates"` // already stored, or repeated in the file
	Blocked    int                  `json:"blocked"`    // names the project blocks
	Invalid    int                  `json:"invalid"`    // rows that couldn't be used
	Errors     []importer.LineError `json:"errors"`     // the first few invalid rows
	First      *time.Time           `json:"first"`
	Last       *time.Time           `json:"last"`
	Stopped    string               `json:"stopped,omitempty"` // why reading stopped early
}

func (h *Handler) handleImport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !h.usersOnly(w, r) {
		return
	}
	p, ok := h.can(w, r, id, meta.ProjectAdmin)
	if !ok {
		return
	}
	// Uploads take longer than the server's usual limits.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(importDeadline))
	_ = rc.SetWriteDeadline(time.Now().Add(importDeadline))
	ctx, cancel := context.WithTimeout(r.Context(), importDeadline)
	defer cancel()

	proj, err := h.meta.Project(ctx, id)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	dry := r.URL.Query().Get("dry_run") == "1"
	body := http.MaxBytesReader(w, r.Body, maxImportBytes)
	rd, err := importer.NewReader(body, r.URL.Query().Get("format"), time.Now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rep := importReport{Format: rd.Format(), DryRun: dry, Errors: []importer.LineError{}}
	blocked := map[string]bool{}
	for _, b := range proj.BlockedEvents {
		blocked[b] = true
	}
	batch := make([]importer.Event, 0, importBatch)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		n, dup, err := h.insertImported(ctx, id, batch, dry)
		rep.Imported += n
		rep.Duplicates += dup
		batch = batch[:0]
		return err
	}
	for {
		e, le, err := rd.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var mb *http.MaxBytesError
			if errors.As(err, &mb) {
				rep.Stopped = fmt.Sprintf("the file is larger than %d MB; the rest was not read (split it and import the parts)", maxImportBytes>>20)
			} else {
				rep.Stopped = err.Error()
			}
			break
		}
		if le != nil {
			rep.Invalid++
			if len(rep.Errors) < maxImportErrors {
				rep.Errors = append(rep.Errors, *le)
			}
			continue
		}
		rep.Read++
		if blocked[e.EventName] {
			rep.Blocked++
			continue
		}
		if rep.First == nil || e.TS.Before(*rep.First) {
			t := e.TS
			rep.First = &t
		}
		if rep.Last == nil || e.TS.After(*rep.Last) {
			t := e.TS
			rep.Last = &t
		}
		batch = append(batch, *e)
		if len(batch) == importBatch {
			if err := flush(); err != nil {
				log.Printf("import into %s: %v", id, err)
				rep.Stopped = "storing events failed: " + err.Error()
				break
			}
		}
	}
	if rep.Stopped == "" || len(batch) > 0 {
		if err := flush(); err != nil {
			log.Printf("import into %s: %v", id, err)
			rep.Stopped = "storing events failed: " + err.Error()
		}
	}
	if !dry && rep.Imported > 0 {
		h.audit(ctx, p, "events.imported", id, map[string]any{
			"project": id, "imported": rep.Imported, "duplicates": rep.Duplicates, "invalid": rep.Invalid, "format": rep.Format,
		})
	}
	writeJSON(w, rep)
}

// insertImported stores a batch, skipping events already stored and repeats within the batch. It returns how
// many it stored (or would) and how many were duplicates.
func (h *Handler) insertImported(ctx context.Context, project string, batch []importer.Event, dry bool) (int, int, error) {
	seen := make(map[string]bool, len(batch))
	ids := make([]string, 0, len(batch))
	lo, hi := batch[0].TS, batch[0].TS
	for _, e := range batch {
		ids = append(ids, e.EventID)
		if e.TS.Before(lo) {
			lo = e.TS
		}
		if e.TS.After(hi) {
			hi = e.TS
		}
	}
	rows, err := h.conn.Query(ctx, `SELECT DISTINCT event_id FROM events WHERE project_id = ? AND ts >= ? AND ts <= ? AND event_id IN ?`, project, lo, hi, ids)
	if err != nil {
		return 0, 0, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, 0, err
		}
		seen[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	fresh := make([]importer.Event, 0, len(batch))
	for _, e := range batch {
		if seen[e.EventID] {
			continue
		}
		seen[e.EventID] = true
		fresh = append(fresh, e)
	}
	dup := len(batch) - len(fresh)
	if dry || len(fresh) == 0 {
		return len(fresh), dup, nil
	}
	// Sorted by time and sent a few dozen days at a time: one INSERT may not touch too many daily partitions.
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].TS.Before(fresh[j].TS) })
	for start := 0; start < len(fresh); {
		end, days := start, []string{}
		for end < len(fresh) {
			d := fresh[end].TS.Format("2006-01-02")
			if !slices.Contains(days, d) {
				if len(days) == importDayChunk {
					break
				}
				days = append(days, d)
			}
			end++
		}
		b, err := h.conn.PrepareBatch(ctx, "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props)")
		if err != nil {
			return start, dup, err
		}
		for _, e := range fresh[start:end] {
			if err := b.Append(project, e.EventID, e.EventType, e.EventName, e.TS, e.UserID, e.AnonID, e.SessionID, e.Platform, e.AppVersion, e.OSVersion, e.DeviceModel, e.Props); err != nil {
				_ = b.Abort()
				return start, dup, err
			}
		}
		if err := b.Send(); err != nil {
			return start, dup, err
		}
		start = end
	}
	return len(fresh), dup, nil
}
