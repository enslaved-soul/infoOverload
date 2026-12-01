package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
)

const (
	maxBodyBytes   = 1 << 20
	maxBatchEvents = 500
	publishTimeout = 10 * time.Second
	maxEventIDLen  = 128
)

// Publisher is implemented by queue.Publisher.
type Publisher interface {
	Publish(ctx context.Context, projectID string, events []event.Event) error
}

// KeyResolver maps a write key to its project id.
type KeyResolver interface {
	Lookup(key string) (projectID string, ok bool)
}

type Handler struct {
	publisher Publisher
	keys      KeyResolver
}

func NewHandler(publisher Publisher, keys KeyResolver) *Handler {
	return &Handler{publisher: publisher, keys: keys}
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
	now := time.Now().UTC()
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
		if evs[i].TimeStamp.IsZero() {
			evs[i].TimeStamp = now
		}
		evs[i].ProjectID = projectID
	}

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
