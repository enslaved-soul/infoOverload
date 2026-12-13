package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestValidate(t *testing.T) {
	ok := []Definition{
		{Window: "day", Condition: "below", Threshold: 10},
		{Window: "hour", Condition: "drops", Threshold: 30, Measure: "unique_users"},
	}
	for _, d := range ok {
		if err := d.Validate(); err != nil {
			t.Errorf("%+v: %v", d, err)
		}
	}
	bad := []Definition{
		{Window: "week", Condition: "below", Threshold: 1},
		{Window: "day", Condition: "sideways", Threshold: 1},
		{Window: "day", Condition: "drops", Threshold: 0},
		{Window: "day", Condition: "above", Threshold: -1},
		{Window: "day", Condition: "above", Measure: "sum"},
	}
	for _, d := range bad {
		if d.Validate() == nil {
			t.Errorf("%+v accepted", d)
		}
	}
}

func TestBreached(t *testing.T) {
	b := func(v float64) *float64 { return &v }
	cases := []struct {
		d        Definition
		value    float64
		baseline *float64
		want     bool
	}{
		{Definition{Condition: "above", Threshold: 100}, 101, nil, true},
		{Definition{Condition: "above", Threshold: 100}, 100, nil, false},
		{Definition{Condition: "below", Threshold: 10}, 9, nil, true},
		{Definition{Condition: "drops", Threshold: 30}, 70, b(100), true},
		{Definition{Condition: "drops", Threshold: 30}, 71, b(100), false},
		{Definition{Condition: "drops", Threshold: 30}, 0, b(0), false}, // no usual traffic: nothing to drop from
		{Definition{Condition: "drops", Threshold: 30}, 0, nil, false},
		{Definition{Condition: "rises", Threshold: 50}, 150, b(100), true},
		{Definition{Condition: "rises", Threshold: 50}, 149, b(100), false},
	}
	for _, c := range cases {
		if got := breached(c.d, c.value, c.baseline); got != c.want {
			t.Errorf("%s %v: value %v baseline %v = %v", c.d.Condition, c.d.Threshold, c.value, c.baseline, got)
		}
	}
}

func TestWindow(t *testing.T) {
	d := Definition{Window: "hour"}
	start, end, next := d.window(time.Date(2026, 12, 13, 10, 3, 0, 0, time.UTC), nil)
	// 10:03 is inside the 5-minute grace after 10:00, so the last closed window is 08:00–09:00.
	if start.Hour() != 8 || end.Hour() != 9 || !next.Equal(time.Date(2026, 12, 13, 10, 5, 0, 0, time.UTC)) {
		t.Errorf("hour window = %v..%v next %v", start, end, next)
	}
	d.Window = "day"
	start, end, _ = d.window(time.Date(2026, 12, 13, 0, 10, 0, 0, time.UTC), nil)
	if start.Day() != 12 || end.Day() != 13 {
		t.Errorf("day window = %v..%v", start, end)
	}
	// In India the day closes at 18:30 UTC: at 19:00 UTC on the 13th, "yesterday" is the 13th, local.
	if ist, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		start, end, next := d.window(time.Date(2026, 12, 13, 19, 0, 0, 0, time.UTC), ist)
		if !start.Equal(time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC)) || !end.Equal(time.Date(2026, 12, 13, 18, 30, 0, 0, time.UTC)) ||
			!next.Equal(time.Date(2026, 12, 14, 18, 35, 0, 0, time.UTC)) {
			t.Errorf("IST day window = %v..%v next %v", start, end, next)
		}
	}
}

func TestDescribe(t *testing.T) {
	d := Definition{Event: "signup", Window: "day", Condition: "drops", Threshold: 30}
	if got := d.Describe(); got != "signup events drop 30% below usual (per day)" {
		t.Errorf("describe = %q", got)
	}
	d = Definition{Measure: "unique_users", Window: "hour", Condition: "below", Threshold: 5}
	if got := d.Describe(); got != "active people go below 5 per hour" {
		t.Errorf("describe = %q", got)
	}
}

// Webhooks are called from inside the server's network: internal addresses must be refused.
func TestWebhookAddresses(t *testing.T) {
	n := NewNotifier(false)
	for _, u := range []string{
		"http://hooks.slack.com/x",       // not https
		"https://127.0.0.1/hook",         // loopback
		"https://169.254.169.254/latest", // cloud metadata
		"https://10.0.0.5/x", "https://[::1]/x", "https://[fd00::1]/x", "https://100.64.1.1/x", "https://0.0.0.0/x",
		"https://localhost/x", "https://clickhouse.internal/x",
		"https://user:pw@example.com/x", "not a url", "",
	} {
		if err := n.CheckURL(u); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	for _, u := range []string{"https://hooks.slack.com/services/T0/B0/xyz", "https://example.com:8443/hook?token=1"} {
		if err := n.CheckURL(u); err != nil {
			t.Errorf("%q refused: %v", u, err)
		}
	}
	for _, a := range []string{"8.8.8.8", "2606:4700::1111"} {
		if !PublicAddr(netip.MustParseAddr(a)) {
			t.Errorf("%s should be public", a)
		}
	}
	if PublicAddr(netip.MustParseAddr("::ffff:127.0.0.1")) {
		t.Error("IPv4-mapped loopback counted as public")
	}
}

// The address check runs on the IP actually dialled, so a public-looking hostname that resolves to an
// internal address (DNS rebinding) is refused too.
func TestWebhookDialCheck(t *testing.T) {
	n := NewNotifier(false)
	for _, addr := range []string{"127.0.0.1:443", "169.254.169.254:80", "10.1.2.3:443", "[::1]:443", "[::ffff:10.0.0.1]:443"} {
		if err := n.control("tcp4", addr, nil); !errors.Is(err, errBlocked) {
			t.Errorf("dial %s allowed: %v", addr, err)
		}
	}
	if err := n.control("tcp4", "93.184.216.34:443", nil); err != nil {
		t.Errorf("public address refused: %v", err)
	}
	if err := NewNotifier(true).control("tcp4", "10.1.2.3:443", nil); err != nil {
		t.Errorf("ALERT_WEBHOOK_ALLOW_PRIVATE ignored: %v", err)
	}
}

func TestSend(t *testing.T) {
	var got Message
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		if r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	n := NewNotifier(true) // a local receiver needs the private-address opt-in
	if err := n.Send(context.Background(), srv.URL, Message{Text: "hello", Alert: Payload{Name: "Signups"}}); err != nil {
		t.Fatal(err)
	}
	if got.Text != "hello" || got.Alert.Name != "Signups" {
		t.Errorf("received %+v", got)
	}
	redirect := httptest.NewServer(http.RedirectHandler(srv.URL, http.StatusFound))
	defer redirect.Close()
	if err := n.Send(context.Background(), redirect.URL, Message{Text: "x"}); err == nil {
		t.Error("redirect followed")
	}
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer failing.Close()
	if err := n.Send(context.Background(), failing.URL, Message{}); err == nil {
		t.Error("a 500 counted as delivered")
	}
}
