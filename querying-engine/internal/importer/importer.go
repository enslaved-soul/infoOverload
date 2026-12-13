// Package importer reads historical events from files (newline-delimited JSON in infoOverload's own format or
// Mixpanel's export format, a JSON array, or CSV) into rows for the events table.
package importer

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// Event is one row for the events table (the project is added by the caller).
type Event struct {
	EventID     string
	EventType   string
	EventName   string
	TS          time.Time
	UserID      string
	AnonID      string
	SessionID   string
	Platform    string
	AppVersion  string
	OSVersion   string
	DeviceModel string
	Props       string // JSON object
}

// LineError is a row that couldn't be read; the import goes on without it.
type LineError struct {
	Line int    `json:"line"`
	Err  string `json:"error"`
}

// Format names a file layout; "" detects it from the first bytes.
const (
	FormatAuto   = ""
	FormatJSON   = "json" // newline-delimited objects, or one array; infoOverload or Mixpanel shape per object
	FormatCSV    = "csv"
	maxLineBytes = 1 << 20
)

// Limits on what a row may hold, the same as the ingestion API's.
const (
	maxNameLen    = 256
	maxIDLen      = 256
	maxEventIDLen = 128
	maxPropsBytes = 64 << 10
)

// Reader yields events from a file one at a time.
type Reader struct {
	now    time.Time
	next   func() (*Event, *LineError, error)
	format string
}

// NewReader detects (or uses) the format and prepares to read. now bounds timestamps: events may not be more
// than a day in the future.
func NewReader(r io.Reader, format string, now time.Time) (*Reader, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	if format == FormatAuto {
		head, _ := br.Peek(4096)
		head = bytes.TrimLeft(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf")), " \t\r\n")
		if len(head) == 0 {
			return nil, errors.New("the file is empty")
		}
		if head[0] == '{' || head[0] == '[' {
			format = FormatJSON
		} else {
			format = FormatCSV
		}
	}
	rd := &Reader{now: now, format: format}
	switch format {
	case FormatJSON:
		rd.next = rd.jsonReader(br)
	case FormatCSV:
		next, err := rd.csvReader(br)
		if err != nil {
			return nil, err
		}
		rd.next = next
	default:
		return nil, fmt.Errorf("format must be json or csv")
	}
	return rd, nil
}

// Format is the detected format.
func (r *Reader) Format() string { return r.format }

// Next returns the next event, or a LineError for a row that couldn't be used, or io.EOF at the end. Any other
// error means the file can't be read further.
func (r *Reader) Next() (*Event, *LineError, error) { return r.next() }

// ---- JSON ----

func (r *Reader) jsonReader(br *bufio.Reader) func() (*Event, *LineError, error) {
	head, _ := br.Peek(4096)
	if t := bytes.TrimLeft(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf")), " \t\r\n"); len(t) > 0 && t[0] == '[' {
		// One JSON array: decode element by element.
		dec := json.NewDecoder(br)
		started := false
		i := 0
		return func() (*Event, *LineError, error) {
			if !started {
				if _, err := dec.Token(); err != nil {
					return nil, nil, fmt.Errorf("not a JSON array: %w", err)
				}
				started = true
			}
			if !dec.More() {
				return nil, nil, io.EOF
			}
			i++
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return nil, nil, fmt.Errorf("item %d: %w", i, err)
			}
			ev, err := r.fromJSON(raw)
			if err != nil {
				return nil, &LineError{Line: i, Err: err.Error()}, nil
			}
			return ev, nil, nil
		}
	}
	sc := bufio.NewScanner(br)
	sc.Buffer(make([]byte, 64<<10), maxLineBytes)
	line := 0
	return func() (*Event, *LineError, error) {
		for sc.Scan() {
			line++
			b := bytes.TrimSpace(sc.Bytes())
			if line == 1 {
				b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
			}
			if len(b) == 0 {
				continue
			}
			ev, err := r.fromJSON(b)
			if err != nil {
				return nil, &LineError{Line: line, Err: err.Error()}, nil
			}
			return ev, nil, nil
		}
		if err := sc.Err(); err != nil {
			if errors.Is(err, bufio.ErrTooLong) {
				return nil, nil, fmt.Errorf("line %d is longer than 1 MB", line+1)
			}
			return nil, nil, err
		}
		return nil, nil, io.EOF
	}
}

// fromJSON reads one object, in infoOverload's shape or Mixpanel's ({"event", "properties": {...}}).
func (r *Reader) fromJSON(b []byte) (*Event, error) {
	var o map[string]json.RawMessage
	if err := json.Unmarshal(b, &o); err != nil {
		return nil, fmt.Errorf("not a JSON object: %v", err)
	}
	if _, mp := o["properties"]; mp {
		if _, hasEvent := o["event"]; hasEvent {
			return r.fromMixpanel(o)
		}
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := o[k]; ok {
				var s string
				if json.Unmarshal(v, &s) == nil {
					return s
				}
				return strings.Trim(string(v), `"`)
			}
		}
		return ""
	}
	e := &Event{
		EventID: str("event_id", "insert_id"), EventType: str("event_type", "type"), EventName: str("event_name", "event", "name"),
		UserID: str("user_id"), AnonID: str("anon_id", "anonymous_id", "device_id"), SessionID: str("session_id"),
		Platform: str("platform"), AppVersion: str("app_version"), OSVersion: str("os_version"), DeviceModel: str("device_model"),
	}
	if c, ok := o["context"]; ok {
		var ctx map[string]string
		if json.Unmarshal(c, &ctx) == nil {
			e.Platform, e.AppVersion = first(e.Platform, ctx["platform"]), first(e.AppVersion, ctx["app_version"])
			e.OSVersion, e.DeviceModel = first(e.OSVersion, ctx["os_version"]), first(e.DeviceModel, ctx["device_model"])
		}
	}
	ts, err := parseTime(firstRaw(o, "time_stamp", "timestamp", "time", "ts"))
	if err != nil {
		return nil, err
	}
	e.TS = ts
	props := firstRaw(o, "props", "properties")
	if len(props) == 0 || string(props) == "null" {
		props = json.RawMessage("{}")
	}
	e.Props = string(props)
	return r.check(e)
}

// Mixpanel export: distinct_id is the person; $device_id the device; $insert_id the dedup id; time in seconds
// (or milliseconds). Mixpanel's own bookkeeping properties (mp_*, token) are left out.
func (r *Reader) fromMixpanel(o map[string]json.RawMessage) (*Event, error) {
	var name string
	if err := json.Unmarshal(o["event"], &name); err != nil {
		return nil, errors.New("event must be a string")
	}
	var p map[string]any
	dec := json.NewDecoder(bytes.NewReader(o["properties"]))
	dec.UseNumber()
	if err := dec.Decode(&p); err != nil {
		return nil, errors.New("properties must be an object")
	}
	take := func(k string) string {
		v, ok := p[k]
		delete(p, k)
		if !ok || v == nil {
			return ""
		}
		return fmt.Sprint(v)
	}
	timeRaw := take("time")
	distinct, device, user, insert := take("distinct_id"), take("$device_id"), take("$user_id"), take("$insert_id")
	for k := range p {
		if k == "token" || strings.HasPrefix(k, "mp_") {
			delete(p, k)
		}
	}
	e := &Event{EventName: name, EventID: insert, EventType: "track", Platform: str(p["$os"]), AppVersion: str(p["$app_version_string"]),
		OSVersion: str(p["$os_version"]), DeviceModel: str(p["$model"])}
	switch {
	case user != "":
		e.UserID, e.AnonID = user, device
	case strings.HasPrefix(distinct, "$device:"):
		e.AnonID = strings.TrimPrefix(distinct, "$device:")
	case device != "" && distinct == device:
		e.AnonID = device
	default:
		e.UserID, e.AnonID = distinct, device
	}
	ts, err := parseTime(json.RawMessage(timeRaw))
	if err != nil {
		return nil, err
	}
	e.TS = ts
	props, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	e.Props = string(props)
	return r.check(e)
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func firstRaw(o map[string]json.RawMessage, keys ...string) json.RawMessage {
	for _, k := range keys {
		if v, ok := o[k]; ok {
			return v
		}
	}
	return nil
}

// parseTime reads an RFC 3339 / ISO date-time, a date, or a Unix time in seconds or milliseconds (string or number).
func parseTime(raw json.RawMessage) (time.Time, error) {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if s == "" || s == "null" {
		return time.Time{}, errors.New("missing time")
	}
	return parseTimeString(s)
}

func parseTimeString(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(n) {
		if n > 1e11 { // milliseconds
			return time.UnixMilli(int64(n)).UTC(), nil
		}
		sec, frac := math.Modf(n)
		return time.Unix(int64(sec), int64(frac*1e9)).UTC(), nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("can't read the time %q (use ISO 8601 like 2026-03-01T14:05:00Z, or Unix seconds)", s)
}

// check validates an event and fills defaults: the type, and an event id derived from the content when the file
// has none, so importing the same file twice doesn't double anything.
func (r *Reader) check(e *Event) (*Event, error) {
	e.EventName = strings.TrimSpace(e.EventName)
	switch {
	case e.EventName == "":
		return nil, errors.New("missing event name")
	case len(e.EventName) > maxNameLen:
		return nil, errors.New("event name is longer than 256 characters")
	case e.UserID == "" && e.AnonID == "":
		return nil, errors.New("needs a user_id or anon_id (or distinct_id)")
	case len(e.UserID) > maxIDLen || len(e.AnonID) > maxIDLen || len(e.SessionID) > maxIDLen:
		return nil, errors.New("an id is longer than 256 characters")
	case len(e.EventID) > maxEventIDLen:
		return nil, errors.New("event_id is longer than 128 characters")
	case len(e.Props) > maxPropsBytes:
		return nil, errors.New("properties are larger than 64 KB")
	case e.TS.Year() < 2000:
		return nil, errors.New("time is before the year 2000")
	case e.TS.After(r.now.Add(24 * time.Hour)):
		return nil, errors.New("time is in the future")
	}
	if !json.Valid([]byte(e.Props)) || !strings.HasPrefix(strings.TrimSpace(e.Props), "{") {
		return nil, errors.New("properties must be a JSON object")
	}
	switch e.EventType {
	case "":
		e.EventType = "track"
		if e.EventName == "identify" {
			e.EventType = "identify"
		}
	case "track", "page", "screen", "identify":
	default:
		return nil, fmt.Errorf("event_type must be track, page, screen or identify")
	}
	if e.EventID == "" {
		h := sha256.Sum256([]byte(strings.Join([]string{e.EventName, e.TS.Format(time.RFC3339Nano), e.UserID, e.AnonID, e.Props}, "\x00")))
		e.EventID = "imp_" + hex.EncodeToString(h[:12])
	}
	return e, nil
}

// ---- CSV ----

// csvReader takes a header row; known columns (event, time, user_id, anon_id, event_id, event_type, session_id,
// platform, app_version, os_version, device_model) fill the event, every other column becomes a property
// (numbers and true/false as such, empty cells left out).
func (r *Reader) csvReader(br *bufio.Reader) (func() (*Event, *LineError, error), error) {
	cr := csv.NewReader(br)
	cr.FieldsPerRecord = -1
	cr.ReuseRecord = true
	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("reading the CSV header: %w", err)
	}
	cols := make([]string, len(header))
	for i, h := range header {
		h = strings.TrimSpace(strings.TrimPrefix(h, "\xef\xbb\xbf"))
		key := strings.ToLower(h)
		switch key {
		case "event", "event_name", "name":
			cols[i] = "=event"
		case "time", "timestamp", "time_stamp", "ts", "date":
			cols[i] = "=time"
		case "user_id", "userid", "distinct_id":
			cols[i] = "=user"
		case "anon_id", "anonymous_id", "device_id":
			cols[i] = "=anon"
		case "event_id", "insert_id":
			cols[i] = "=id"
		case "event_type", "type":
			cols[i] = "=type"
		case "session_id":
			cols[i] = "=session"
		case "platform", "app_version", "os_version", "device_model":
			cols[i] = "=" + key
		default:
			cols[i] = strings.TrimPrefix(h, "props.")
		}
	}
	hasEvent, hasTime := false, false
	for _, c := range cols {
		hasEvent = hasEvent || c == "=event"
		hasTime = hasTime || c == "=time"
	}
	if !hasEvent || !hasTime {
		return nil, errors.New("the CSV header needs an event column (event or event_name) and a time column (time or timestamp)")
	}
	return func() (*Event, *LineError, error) {
		for {
			rec, err := cr.Read()
			if err == io.EOF {
				return nil, nil, io.EOF
			}
			line, _ := cr.FieldPos(0)
			if err != nil {
				var pe *csv.ParseError
				if errors.As(err, &pe) {
					return nil, &LineError{Line: pe.Line, Err: pe.Err.Error()}, nil
				}
				return nil, nil, err
			}
			e := &Event{}
			props := map[string]any{}
			var timeStr string
			for i, v := range rec {
				if i >= len(cols) {
					break
				}
				v = strings.TrimSpace(v)
				switch cols[i] {
				case "=event":
					e.EventName = v
				case "=time":
					timeStr = v
				case "=user":
					e.UserID = v
				case "=anon":
					e.AnonID = v
				case "=id":
					e.EventID = v
				case "=type":
					e.EventType = v
				case "=session":
					e.SessionID = v
				case "=platform":
					e.Platform = v
				case "=app_version":
					e.AppVersion = v
				case "=os_version":
					e.OSVersion = v
				case "=device_model":
					e.DeviceModel = v
				default:
					if v == "" || cols[i] == "" {
						continue
					}
					props[cols[i]] = cellValue(v)
				}
			}
			if strings.TrimSpace(strings.Join(rec, "")) == "" {
				continue // blank line
			}
			if timeStr == "" {
				return nil, &LineError{Line: line, Err: "missing time"}, nil
			}
			ts, err := parseTimeString(timeStr)
			if err != nil {
				return nil, &LineError{Line: line, Err: err.Error()}, nil
			}
			e.TS = ts
			b, _ := json.Marshal(props)
			e.Props = string(b)
			ev, cerr := r.check(e)
			if cerr != nil {
				return nil, &LineError{Line: line, Err: cerr.Error()}, nil
			}
			return ev, nil, nil
		}
	}, nil
}

func cellValue(v string) any {
	if v == "true" || v == "false" {
		return v == "true"
	}
	// Leading zeros ("007", a postcode) mean an identifier, not a number.
	leadingZero := len(v) > 1 && v[0] == '0' && v[1] != '.'
	if n, err := strconv.ParseFloat(v, 64); err == nil && !leadingZero && !math.IsInf(n, 0) && !math.IsNaN(n) {
		return n
	}
	return v
}
