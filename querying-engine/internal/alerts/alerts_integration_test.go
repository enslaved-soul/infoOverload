//go:build integration

// An alert end to end: Postgres holds it, ClickHouse the events, a local receiver the webhook.
//
//	CLICKHOUSE_ADDR=localhost:9001 CLICKHOUSE_PASSWORD=dev go test -tags integration ./internal/alerts/
package alerts

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/pg"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

func TestIntegrationAlertFiresAndResolves(t *testing.T) {
	ctx := context.Background()
	pgURL := os.Getenv("POSTGRES_URL")
	if pgURL == "" {
		pgURL = "postgres://infooverload:dev@localhost:5433/infooverload?sslmode=disable"
	}
	admin, err := pgx.Connect(ctx, pgURL)
	if err != nil {
		t.Skipf("no Postgres: %v", err)
	}
	name := fmt.Sprintf("it_alerts_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	cfg, _ := pgxpool.ParseConfig(pgURL)
	cfg.ConnConfig.Database = name
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name)
		admin.Close(context.Background())
	})
	if err := pg.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	chAddr, chPW := os.Getenv("CLICKHOUSE_ADDR"), os.Getenv("CLICKHOUSE_PASSWORD")
	if chAddr == "" {
		chAddr = "localhost:9001"
	}
	if chPW == "" {
		chPW = "dev"
	}
	ch, err := clickhouse.Open(&clickhouse.Options{Addr: []string{chAddr}, Auth: clickhouse.Auth{Database: "default", Username: "default", Password: chPW}})
	if err != nil || ch.Ping(ctx) != nil {
		t.Skipf("no ClickHouse at %s", chAddr)
	}
	store := meta.New(db, ch)
	p, err := store.CreateProject(ctx, "Alerts test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ch.Exec(context.Background(), "ALTER TABLE events DELETE WHERE project_id = ?", p.ID) })

	// 10 signups a day for the 7 days before yesterday, 2 yesterday: an 80% drop.
	today := time.Now().UTC().Truncate(24 * time.Hour)
	insert := func(day time.Time, n int, tag string) {
		b, err := ch.PrepareBatch(ctx, "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props)")
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("%s-%s-%d", tag, day.Format("0102"), i)
			if err := b.Append(p.ID, id, "track", "signup", day.Add(time.Duration(i)*time.Minute+time.Hour), "u"+id, "a"+id, "", "web", "", "", "", "{}"); err != nil {
				t.Fatal(err)
			}
		}
		if err := b.Send(); err != nil {
			t.Fatal(err)
		}
	}
	for d := 2; d <= 8; d++ {
		insert(today.AddDate(0, 0, -d), 10, "base")
	}
	insert(today.AddDate(0, 0, -1), 2, "low")

	var mu sync.Mutex
	var got []Message
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m Message
		_ = json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		got = append(got, m)
		mu.Unlock()
	}))
	defer recv.Close()

	def, _ := json.Marshal(Definition{Event: "signup", Window: "day", Condition: "drops", Threshold: 50})
	a, err := store.CreateAlert(ctx, meta.Alert{ID: "al_it", ProjectID: p.ID, Name: "Signups dropped", Definition: def, WebhookURL: recv.URL, Enabled: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	if a.WebhookHint == recv.URL+"/x" || a.State != "ok" {
		t.Fatalf("created = %+v", a)
	}
	r := &Runner{
		Store: store, Notifier: NewNotifier(true), AppURL: "https://app.example.com",
		NewQ: func(_ context.Context, project string) *query.Q { return &query.Q{Conn: ch, Project: project} },
		Now:  func() time.Time { return today.Add(time.Hour) },
	}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	a, _ = store.Alert(ctx, a.ID)
	if a.State != "firing" || a.LastValue == nil || *a.LastValue != 2 || a.LastBaseline == nil || *a.LastBaseline != 10 {
		t.Fatalf("after the drop: %+v (value %v baseline %v)", a, a.LastValue, a.LastBaseline)
	}
	if len(got) != 1 || got[0].Alert.State != "firing" || got[0].Alert.Value != 2 {
		t.Fatalf("messages = %+v", got)
	}
	if !a.NextCheckAt.After(today.Add(24 * time.Hour)) {
		t.Errorf("next check %v, want after tomorrow's window closes", a.NextCheckAt)
	}

	// Not due again yet: no second message while it stays firing.
	if err := r.Tick(ctx); err != nil || len(got) != 1 {
		t.Fatalf("second tick: %v, %d messages", err, len(got))
	}

	// Late events bring yesterday back to normal; the next check resolves it.
	insert(today.AddDate(0, 0, -1), 10, "late")
	if _, err := db.Exec(ctx, "UPDATE alerts SET next_check_at = now() WHERE id = $1", a.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	a, _ = store.Alert(ctx, a.ID)
	if a.State != "ok" || len(got) != 2 || got[1].Alert.State != "resolved" {
		t.Fatalf("after recovering: state %s, messages %+v", a.State, got)
	}
	evs, _ := store.AlertEvents(ctx, a.ID, 10)
	if len(evs) != 2 || !evs[0].Delivered || evs[0].State != "resolved" || evs[1].State != "firing" {
		t.Errorf("history = %+v", evs)
	}
}
