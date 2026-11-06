package api

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/ingest"
)

func HandleEvents(w http.ResponseWriter, r *http.Request) {
	var ev event.Event
	if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
		fmt.Print("not nice")
		http.Error(w, "Wrong body", http.StatusBadRequest)
		return
	}

	select {
	case ingest.Ch <- ev:
		fmt.Print("nice")
		w.WriteHeader(http.StatusAccepted)
		return
	default:
		fmt.Print("not nice")
		http.Error(w, "overloaded", http.StatusTooManyRequests)
		return
	}
}
