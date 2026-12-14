package event

import (
	"encoding/json"
	"sort"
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
	// Groups ties the event to accounts (or teams, workspaces…): group type → group key, e.g. {"company": "acme"}.
	// Set by the SDKs' group() call; events of event_type "group" carry one group and its properties in props.
	Groups map[string]string `json:"groups,omitempty"`
}

// Group limits: the SDKs enforce the same, the ingest API drops what breaks them.
const (
	MaxGroups       = 5
	MaxGroupKeyLen  = 200
	maxGroupTypeLen = 32
)

// ValidGroupType reports whether a group type is a short lowercase identifier: [a-z][a-z0-9_]{0,31}.
func ValidGroupType(t string) bool {
	if t == "" || len(t) > maxGroupTypeLen || t[0] < 'a' || t[0] > 'z' {
		return false
	}
	for _, r := range t {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

// CleanGroups drops invalid entries (bad type, empty or long key) and any beyond MaxGroups (in type order, so
// the result doesn't depend on map order). It reports how many it dropped.
func (e *Event) CleanGroups() int {
	if len(e.Groups) == 0 {
		e.Groups = nil
		return 0
	}
	types := make([]string, 0, len(e.Groups))
	for t := range e.Groups {
		types = append(types, t)
	}
	sort.Strings(types)
	clean := make(map[string]string, len(types))
	dropped := 0
	for _, t := range types {
		k := e.Groups[t]
		if !ValidGroupType(t) || k == "" || len(k) > MaxGroupKeyLen || len(clean) == MaxGroups {
			dropped++
			continue
		}
		clean[t] = k
	}
	e.Groups = clean
	if len(clean) == 0 {
		e.Groups = nil
	}
	return dropped
}
