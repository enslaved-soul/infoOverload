package api

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"
)

// Tuning is what the control panel can change while the server runs. Values start from the environment
// (QUERY_MAX_MEMORY, DEMO_PROJECT_ID, INGEST_MAX_EVENT_AGE, ...) and are overridden by the settings table.
type Tuning struct {
	QueryMemoryMB         int  `json:"query_memory_mb"`           // per-report ClickHouse memory cap
	QueryTimeoutSeconds   int  `json:"query_timeout_seconds"`     // how long a report may run
	DemoEnabled           bool `json:"demo_enabled"`              // the public demo (needs DEMO_PROJECT_ID)
	IngestMaxEventAgeDays int  `json:"ingest_max_event_age_days"` // oldest event the SDK endpoint accepts; 0 = the ingestor's setting
	AlertsEnabled         bool `json:"alerts_enabled"`
	DigestsEnabled        bool `json:"digests_enabled"`
}

// TuningLimits bound each setting (the API refuses values outside them).
var TuningLimits = map[string][2]int{
	"query_memory_mb":           {128, 16384},
	"query_timeout_seconds":     {5, 110},
	"ingest_max_event_age_days": {0, 3650},
}

type tuningCache struct {
	mu  sync.Mutex
	val Tuning
	at  time.Time
}

// defaults are the environment's values.
func (h *Handler) tuningDefaults() Tuning {
	mem := h.queryMemory
	if mem <= 0 {
		mem = DefaultQueryMemory
	}
	return Tuning{
		QueryMemoryMB: int(mem >> 20), QueryTimeoutSeconds: int(queryTimeout / time.Second),
		DemoEnabled: h.demoProject != "", AlertsEnabled: true, DigestsEnabled: true,
	}
}

// Tuning returns the current settings, re-read from the database at most every 15 seconds.
func (h *Handler) Tuning() Tuning {
	c := &h.tuning
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && time.Since(c.at) < 15*time.Second {
		return c.val
	}
	t := h.tuningDefaults()
	if h.meta != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		values, err := h.meta.Settings(ctx)
		cancel()
		if err != nil {
			if !c.at.IsZero() {
				c.at = time.Now() // keep the last good values; retry later
				return c.val
			}
			log.Printf("settings: %v (using defaults)", err)
		}
		for k, v := range values {
			switch k {
			case "query_memory_mb":
				_ = json.Unmarshal(v, &t.QueryMemoryMB)
			case "query_timeout_seconds":
				_ = json.Unmarshal(v, &t.QueryTimeoutSeconds)
			case "demo_enabled":
				_ = json.Unmarshal(v, &t.DemoEnabled)
			case "ingest_max_event_age_days":
				_ = json.Unmarshal(v, &t.IngestMaxEventAgeDays)
			case "alerts_enabled":
				_ = json.Unmarshal(v, &t.AlertsEnabled)
			case "digests_enabled":
				_ = json.Unmarshal(v, &t.DigestsEnabled)
			}
		}
	}
	if h.demoProject == "" {
		t.DemoEnabled = false
	}
	c.val, c.at = t, time.Now()
	return t
}

// forgetTuning makes the next Tuning call re-read the database (after a change).
func (h *Handler) forgetTuning() {
	h.tuning.mu.Lock()
	h.tuning.at = time.Time{}
	h.tuning.mu.Unlock()
}

// demo is the public demo's project, or "" when it is off.
func (h *Handler) demo() string {
	if h.demoProject == "" || !h.Tuning().DemoEnabled {
		return ""
	}
	return h.demoProject
}
