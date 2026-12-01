package event

import (
	"encoding/json"
	"time"
)

type Context struct {
	Platform    string `json:"platform"`
	AppVersion  string `json:"app_version"`
	OSVersion   string `json:"os_version"`
	DeviceModel string `json:"device_model"`
}

type Event struct {
	// ProjectID is stamped server-side from the write key. Included in Kafka so workers can insert it.
	// HTTP handlers always overwrite whatever the client sent.
	ProjectID string          `json:"project_id"`
	EventID   string          `json:"event_id"`
	EventType string          `json:"event_type"`
	EventName string          `json:"event_name"`
	TimeStamp time.Time       `json:"time_stamp"`
	UserID    string          `json:"user_id"`
	AnonID    string          `json:"anon_id"`
	SessionID string          `json:"session_id"`
	Context   Context         `json:"context"`
	Props     json.RawMessage `json:"props"`
}
