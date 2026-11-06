package api

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/ingest"
)

const (
	maxBodyBytes   = 1 << 20
	maxBatchEvents = 500
)

type Handler struct {
	batcher *ingest.Batcher
	// writeKeys maps write key to project id. A nil map means dev mode: any key is accepted and used as the project id.
	writeKeys map[string]string
}

func NewHandler(batcher *ingest.Batcher, writeKeys map[string]string) *Handler {
	return &Handler{batcher: batcher, writeKeys: writeKeys}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/event", h.HandleEvent)
	mux.HandleFunc("POST /v1/batch", h.HandleBatch)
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

	if !h.batcher.Enqueue(evs) {
		http.Error(w, "overloaded", http.StatusTooManyRequests)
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
