package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/keys"
)

const (
	maxBodyBytes   = 1 << 20
	maxBatchEvents = 500
	publishTimeout = 10 * time.Second
	maxEventIDLen  = 128

	// DefaultMaxEventAge is how far back an event's time_stamp may be. ClickHouse stores events in one
	// partition per day and refuses inserts that touch too many days at once, so an unbounded client
	// timestamp lets anyone holding a (public) write key stall ingestion. Older events are dropped.
	DefaultMaxEventAge = 30 * 24 * time.Hour
	// maxClockSkew: timestamps further ahead than this are moved to the time the event arrived.
	maxClockSkew = 5 * time.Minute
)

// Publisher is implemented by queue.Publisher.
type Publisher interface {
	Publish(ctx context.Context, projectID string, events []event.Event) error
}

// KeyResolver maps a write key to its project id.
type KeyResolver interface {
	Lookup(key string) (projectID string, ok bool)
}

// RuleSource is implemented by resolvers that also know the projects' ingestion rules (keys.Resolver).
type RuleSource interface {
	Rule(projectID string) keys.Rule
	MaxAge() time.Duration
}

type Handler struct {
	publisher Publisher
	keys      KeyResolver
	maxAge    time.Duration
	now       func() time.Time
}

// NewHandler accepts events up to maxAge old (DefaultMaxEventAge when zero or negative).
func NewHandler(publisher Publisher, keys KeyResolver, maxAge time.Duration) *Handler {
	if maxAge <= 0 {
		maxAge = DefaultMaxEventAge
	}
	return &Handler{publisher: publisher, keys: keys, maxAge: maxAge, now: time.Now}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/event", h.HandleEvent)
	mux.HandleFunc("POST /v1/batch", h.HandleBatch)
	mux.HandleFunc("GET /healthz", h.HandleHealth)
}

func (h *Handler) HandleHealth(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (h *Handler) HandleEvent(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing write key", http.StatusUnauthorized)
		return
	}

	var ev event.Event
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&ev); err != nil {
		http.Error(w, "Wrong body", http.StatusBadRequest)
		return
	}
	h.accept(w, projectID, []event.Event{ev})
}

func (h *Handler) HandleBatch(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing write key", http.StatusUnauthorized)
		return
	}

	var evs []event.Event
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&evs); err != nil {
		http.Error(w, "Wrong body", http.StatusBadRequest)
		return
	}
	if len(evs) == 0 {
		http.Error(w, "empty batch", http.StatusBadRequest)
		return
	}
	if len(evs) > maxBatchEvents {
		http.Error(w, fmt.Sprintf("batch too large, max %d events", maxBatchEvents), http.StatusRequestEntityTooLarge)
		return
	}
	h.accept(w, projectID, evs)
}

func (h *Handler) accept(w http.ResponseWriter, projectID string, evs []event.Event) {
	now := h.now().UTC()
	maxAge := h.maxAge
	var rule keys.Rule
	if rs, ok := h.keys.(RuleSource); ok {
		rule = rs.Rule(projectID)
		if a := rs.MaxAge(); a > 0 {
			maxAge = a
		}
	}
	// A paused project answers as if all went well, so SDKs don't pile events up to resend later.
	if rule.Paused {
		w.Header().Set("X-Events-Dropped", strconv.Itoa(len(evs)))
		w.Header().Set("X-Ingest-Paused", "1")
		w.WriteHeader(http.StatusAccepted)
		return
	}
	oldest := now.Add(-maxAge)
	kept := evs[:0]
	tooOld, blocked := 0, 0
	for i := range evs {
		if evs[i].EventName == "" {
			http.Error(w, fmt.Sprintf("event %d: event_name is required", i), http.StatusBadRequest)
			return
		}
		if evs[i].EventID == "" {
			evs[i].EventID = uuid.NewString()
		}
		if len(evs[i].EventID) > maxEventIDLen {
			http.Error(w, fmt.Sprintf("event %d: event_id too long (max %d)", i, maxEventIDLen), http.StatusBadRequest)
			return
		}
		// Fix the timestamp now so a retried or redelivered event is identical to the original
		// and the worker's duplicate check can bound its lookup by time.
		switch ts := evs[i].TimeStamp; {
		case ts.IsZero(), ts.After(now.Add(maxClockSkew)):
			evs[i].TimeStamp = now
		case ts.Before(oldest):
			// Dropped rather than rejecting the batch: SDKs discard a whole rejected batch, and one device
			// with a wrong clock or a months-old offline queue shouldn't cost the other events.
			tooOld++
			continue
		}
		if rule.Blocked[evs[i].EventName] {
			blocked++
			continue
		}
		evs[i].ProjectID = projectID
		evs[i].CleanGroups() // a bad group entry is dropped, not the event
		kept = append(kept, evs[i])
	}
	if tooOld+blocked > 0 {
		w.Header().Set("X-Events-Dropped", strconv.Itoa(tooOld+blocked))
	}
	if blocked > 0 {
		w.Header().Set("X-Events-Blocked", strconv.Itoa(blocked))
	}
	if len(kept) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	evs = kept

	ctx, cancel := context.WithTimeout(context.Background(), publishTimeout)
	defer cancel()
	if err := h.publisher.Publish(ctx, projectID, evs); err != nil {
		log.Printf("publish failed: %v", err)
		http.Error(w, "broker unavailable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// projectID reads the write key from the X-Write-Key header, falling back to the write_key query param
// because navigator.sendBeacon cannot set headers.
func (h *Handler) projectID(r *http.Request) (string, bool) {
	key := r.Header.Get("X-Write-Key")
	if key == "" {
		key = r.URL.Query().Get("write_key")
	}
	if key == "" {
		return "", false
	}
	return h.keys.Lookup(key)
}
