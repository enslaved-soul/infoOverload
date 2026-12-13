package importer

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)

func readAll(t *testing.T, in, format string) ([]Event, []LineError, string) {
	t.Helper()
	r, err := NewReader(strings.NewReader(in), format, now)
	if err != nil {
		t.Fatal(err)
	}
	var evs []Event
	var bad []LineError
	for {
		e, le, err := r.Next()
		if errors.Is(err, io.EOF) {
			return evs, bad, r.Format()
		}
		if err != nil {
			t.Fatal(err)
		}
		if le != nil {
			bad = append(bad, *le)
			continue
		}
		evs = append(evs, *e)
	}
}

func TestNDJSONInOwnAndMixpanelShapes(t *testing.T) {
	in := "\ufeff" + `{"event_name":"signup","time_stamp":"2026-03-01T10:00:00Z","user_id":"u1","props":{"plan":"pro"},"context":{"platform":"ios"}}

{"event":"Purchase","properties":{"time":1772359200,"distinct_id":"u2","$insert_id":"abc","$device_id":"d2","amount":9.5,"mp_lib":"web","token":"t"}}
{"event":"Viewed","properties":{"time":1772359200123,"distinct_id":"$device:d3"}}
{"event_name":"x","time_stamp":"2026-03-01T10:00:00Z"}
not json
{"event_name":"future","time_stamp":"2027-01-01T00:00:00Z","anon_id":"a"}
`
	evs, bad, format := readAll(t, in, FormatAuto)
	if format != FormatJSON || len(evs) != 3 || len(bad) != 3 {
		t.Fatalf("format %s, %d events, %d bad: %+v", format, len(evs), len(bad), bad)
	}
	a, b, c := evs[0], evs[1], evs[2]
	if a.EventName != "signup" || a.UserID != "u1" || a.Platform != "ios" || a.Props != `{"plan":"pro"}` || a.EventType != "track" || !strings.HasPrefix(a.EventID, "imp_") {
		t.Errorf("own shape = %+v", a)
	}
	if b.EventID != "abc" || b.UserID != "u2" || b.AnonID != "d2" || b.Props != `{"amount":9.5}` || !b.TS.Equal(time.Unix(1772359200, 0)) {
		t.Errorf("mixpanel = %+v", b)
	}
	if c.UserID != "" || c.AnonID != "d3" || c.TS.UnixMilli() != 1772359200123 {
		t.Errorf("mixpanel device = %+v", c)
	}
	if bad[0].Line != 5 || bad[1].Line != 6 || bad[2].Line != 7 {
		t.Errorf("bad lines = %+v", bad)
	}
	// Same content, same id: importing a file twice doesn't double it.
	again, _, _ := readAll(t, in, FormatJSON)
	if again[0].EventID != a.EventID {
		t.Error("derived event ids are not stable")
	}
}

func TestJSONArray(t *testing.T) {
	evs, bad, _ := readAll(t, `[{"event":"a","time":"2026-01-01","anon_id":"x"}, {"event":"b"}]`, FormatAuto)
	if len(evs) != 1 || len(bad) != 1 || bad[0].Line != 2 || !evs[0].TS.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("array: %+v %+v", evs, bad)
	}
}

func TestCSV(t *testing.T) {
	in := "Event,Time,user_id,plan,amount,zip,paid,props.source\n" +
		"signup,2026-03-01 10:00:00,u1,pro,12.5,007,true,ads\n" +
		",2026-03-01,u2,,,,,\n" +
		"buy,yesterday,u3,,,,,\n" +
		"\n" +
		"view,1772359200,u4,,0,,,\n"
	evs, bad, format := readAll(t, in, FormatAuto)
	if format != FormatCSV || len(evs) != 2 || len(bad) != 2 {
		t.Fatalf("format %s: %+v / %+v", format, evs, bad)
	}
	if evs[0].Props != `{"amount":12.5,"paid":true,"plan":"pro","source":"ads","zip":"007"}` || evs[0].UserID != "u1" {
		t.Errorf("row 1 = %+v", evs[0])
	}
	if evs[1].Props != `{"amount":0}` {
		t.Errorf("row 5 = %+v", evs[1])
	}
	if bad[0].Line != 3 || bad[1].Line != 4 {
		t.Errorf("bad = %+v", bad)
	}
	if _, err := NewReader(strings.NewReader("a,b\n1,2\n"), FormatAuto, now); err == nil {
		t.Error("a CSV without event and time columns was accepted")
	}
}
