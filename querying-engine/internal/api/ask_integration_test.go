//go:build integration

package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/pg"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/store"
)

// A question answered end to end against real ClickHouse and Postgres, with a scripted model behind an
// OpenAI-compatible endpoint: the model asks for a trends report, the server runs it as the dashboard would,
// streams the chart, and sends the model the numbers (or, with results not shared, only that it was shown).
//
//	CLICKHOUSE_ADDR=localhost:9001 CLICKHOUSE_PASSWORD=dev POSTGRES_URL=… go test -tags integration ./internal/api/ -run Ask
func TestIntegrationAsk(t *testing.T) {
	ctx := context.Background()
	h, st, project := askFixture(t)

	var mu sync.Mutex
	var requests []map[string]any
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		_ = json.Unmarshal(raw, &b)
		mu.Lock()
		requests = append(requests, b)
		n := len(requests)
		mu.Unlock()
		if n%2 == 1 { // first turn of each question: look up properties, then run a report
			_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"Checking sign-ups.","tool_calls":[
				{"id":"c1","type":"function","function":{"name":"list_properties","arguments":"{\"event\":\"signup\"}"}},
				{"id":"c2","type":"function","function":{"name":"trends","arguments":"{\"title\":\"Sign-ups, last 7 days\",\"range\":\"7d\",\"metrics\":[{\"event\":\"signup\",\"measure\":\"unique_users\",\"property\":\"\",\"filters\":[]}],\"formula\":\"\",\"filters\":[],\"group_by\":\"\",\"granularity\":\"day\",\"compare\":false,\"ranking\":false}"}},
				{"id":"c3","type":"function","function":{"name":"drop_table","arguments":"{}"}}]}}],"usage":{"prompt_tokens":1200,"completion_tokens":80}}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"3 people signed up in the last 7 days."}}],"usage":{"prompt_tokens":1500,"completion_tokens":20}}`)
	}))
	defer model.Close()

	for _, share := range []bool{true, false} {
		share := share
		str := func(v string) *string { return &v }
		conn, err := st.CreateAIConnection(ctx, fmt.Sprintf("ai_t%v", share), "", meta.AIConnectionInput{
			Name: str("fake"), Provider: str("openai"), Model: str("fake-model"), BaseURL: str(model.URL), ShareResults: &share, IsDefault: boolPtr(true)})
		if err != nil {
			t.Fatal(err)
		}
		proj, _ := st.Project(ctx, project)
		rec := httptest.NewRecorder()
		run := &askRun{h: h, project: proj, conn: conn, out: &sse{w: rec, f: rec}, events: map[string]bool{}}
		var usage meta.AIUsage
		answer, err := run.ask(ctx, "", askBody{Question: "How many people signed up this week?"}, &usage)
		if err != nil {
			t.Fatalf("share=%v: %v", share, err)
		}
		if answer != "3 people signed up in the last 7 days." || usage.InputTokens != 2700 || usage.ToolCalls != 3 || run.reports != 1 {
			t.Errorf("share=%v: answer %q, usage %+v, reports %d", share, answer, usage, run.reports)
		}

		// What the browser got: progress, the chart with its full result, the model's note.
		events := sseEvents(t, rec.Body.String())
		var report map[string]any
		for _, e := range events {
			if e["type"] == "report" {
				report = e
			}
		}
		if report == nil || report["title"] != "Sign-ups, last 7 days" {
			t.Fatalf("share=%v: no report event in %v", share, events)
		}
		series := report["result"].(map[string]any)["series"].([]any)[0].(map[string]any)
		if series["total"].(float64) != 3 {
			t.Errorf("share=%v: chart total = %v, want 3 distinct people", share, series["total"])
		}
		if r := report["report"].(map[string]any); r["type"] != "trends" || r["range"] != "7d" {
			t.Errorf("saved report = %v", r)
		}

		// What the model got back.
		mu.Lock()
		second := requests[len(requests)-1]
		mu.Unlock()
		msgs := second["messages"].([]any)
		tool := map[string]string{}
		for _, m := range msgs {
			mm := m.(map[string]any)
			if mm["role"] == "tool" {
				tool[mm["tool_call_id"].(string)] = mm["content"].(string)
			}
		}
		if !strings.Contains(tool["c1"], `"plan"`) {
			t.Errorf("list_properties result = %s", tool["c1"])
		}
		if !strings.Contains(tool["c3"], "unknown tool") {
			t.Errorf("unknown tool result = %s", tool["c3"])
		}
		if share && !strings.Contains(tool["c2"], `"total":3`) {
			t.Errorf("shared result missing the numbers: %s", tool["c2"])
		}
		if !share && (strings.Contains(tool["c2"], `"total"`) || !strings.Contains(tool["c2"], "not shared")) {
			t.Errorf("unshared result leaked numbers: %s", tool["c2"])
		}
		// The system prompt lists the project's events, and says so when numbers aren't shared.
		sys := msgs[0].(map[string]any)["content"].(string)
		if !strings.Contains(sys, "- signup: 4") || strings.Contains(sys, "secret_test_event") {
			t.Errorf("system prompt events: %.600s", sys)
		}
		if strings.Contains(sys, "doesn't share report numbers") == share {
			t.Errorf("share=%v: no-numbers instruction present=%v", share, !share)
		}
	}
}

func boolPtr(b bool) *bool { return &b }

func sseEvents(t *testing.T, body string) []map[string]any {
	t.Helper()
	var out []map[string]any
	sc := bufio.NewScanner(strings.NewReader(body))
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("bad event %q: %v", line, err)
		}
		out = append(out, e)
	}
	return out
}

// askFixture: a throwaway Postgres database, a project with a few sign-ups in ClickHouse (3 people, 4 events, one
// with a plan property), and a hidden test event the model must not be shown.
func askFixture(t *testing.T) (*Handler, *meta.Store, string) {
	t.Helper()
	ctx := context.Background()
	addr, pw := os.Getenv("CLICKHOUSE_ADDR"), os.Getenv("CLICKHOUSE_PASSWORD")
	if addr == "" {
		addr = "localhost:9001"
	}
	if pw == "" {
		pw = "dev"
	}
	ch, err := store.Connect(addr, "default", "default", pw)
	if err != nil {
		t.Skipf("no ClickHouse at %s: %v", addr, err)
	}
	url := os.Getenv("POSTGRES_URL")
	if url == "" {
		url = "postgres://infooverload:dev@localhost:5433/infooverload?sslmode=disable"
	}
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Skipf("no Postgres: %v", err)
	}
	name := fmt.Sprintf("it_ask_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	cfg, _ := pgxpool.ParseConfig(url)
	cfg.ConnConfig.Database = name
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := pg.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	st := meta.New(db, ch).WithSecret("test secret")
	p, err := st.CreateProject(ctx, "Ask test")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDefinition(ctx, p.ID, "", meta.Definition{Kind: "event", Name: "secret_test_event", Hidden: true}); err != nil {
		t.Fatal(err)
	}
	b, err := ch.PrepareBatch(ctx, "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props)")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i, u := range []string{"u1", "u2", "u3", "u1"} {
		props := "{}"
		if i == 0 {
			props = `{"plan":"pro"}`
		}
		if err := b.Append(p.ID, fmt.Sprintf("%s-e%d", p.ID, i), "track", "signup", now.Add(-time.Duration(i+1)*time.Hour), u, "", "", "web", "", "", "", props); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Append(p.ID, p.ID+"-h", "track", "secret_test_event", now.Add(-time.Hour), "u9", "", "", "web", "", "", "", "{}"); err != nil {
		t.Fatal(err)
	}
	if err := b.Send(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = ch.Exec(context.Background(), "ALTER TABLE events DELETE WHERE project_id = ?", p.ID)
		db.Close()
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name)
		admin.Close(context.Background())
	})
	h := NewHandler(ch, st, nil, nil, "").WithAI(true)
	return h, st, p.ID
}
