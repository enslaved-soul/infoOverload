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
)

// Publisher is implemented by queue.Publisher.
type Publisher interface {
	Publish(ctx context.Context, projectID string, events []event.Event) error
}

type Handler struct {
	publisher Publisher
	// writeKeys maps write key to project id. A nil map means dev mode: any key is accepted and used as the project id.
	writeKeys map[string]string
}

func NewHandler(publisher Publisher, writeKeys map[string]string) *Handler {
	return &Handler{publisher: publisher, writeKeys: writeKeys}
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
	for i := range evs {
		if evs[i].EventName == "" {
			http.Error(w, fmt.Sprintf("event %d: event_name is required", i), http.StatusBadRequest)
			return
		}
		if evs[i].EventID == "" {
			evs[i].EventID = uuid.NewString()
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
	if h.writeKeys == nil {
		return key, true
	}
	projectID, ok := h.writeKeys[key]
	return projectID, ok
}
