package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/ai"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/alerts"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

// Asking questions in plain language. The installation's AI connection (a provider, a model and an API key that
// owners, admins, and people they allow manage in Settings → AI) turns a question into report tool calls; the
// server runs each report exactly as the dashboard would, as the person asking, and streams the charts and the
// answer back as server-sent events. Keys never leave the server.

const (
	askMaxTurns      = 10 // model turns per question
	askMaxReports    = 6  // reports per question
	askMaxCalls      = 16 // tool calls per question
	askPerHour       = 60 // questions per person per hour
	askHistoryTurns  = 6
	askTimeout       = 4 * time.Minute
	askResultMaxJSON = 16 << 10
)

// WithAI configures asking questions: allowPrivate lets connections use endpoints on private networks
// (AI_ALLOW_PRIVATE_ENDPOINTS=1, for a model served locally such as Ollama).
func (h *Handler) WithAI(allowPrivate bool) *Handler {
	h.aiPrivate = allowPrivate
	h.aiClient = alerts.GuardedClient(allowPrivate, 0)
	return h
}

func (h *Handler) aiHTTP() *http.Client {
	if h.aiClient == nil {
		h.aiClient = alerts.GuardedClient(h.aiPrivate, 0)
	}
	return h.aiClient
}

// aiManager requires someone who may manage AI connections: owners, admins, and people they allowed.
func (h *Handler) aiManager(next func(http.ResponseWriter, *http.Request, *principal)) http.HandlerFunc {
	return h.signedIn(func(w http.ResponseWriter, r *http.Request, p *principal) {
		if !p.user.CanManageAI {
			http.Error(w, "managing AI connections needs an admin's permission; an admin can allow it on the Team page", http.StatusForbidden)
			return
		}
		next(w, r, p)
	})
}

// ---- connections ----

// handleAIStatus tells the dashboard whether questions can be asked, and through which connections.
func (h *Handler) handleAIStatus(w http.ResponseWriter, r *http.Request, p *principal) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	cs, err := h.meta.AIConnections(ctx)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	type pick struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Provider  string `json:"provider"`
		Model     string `json:"model"`
		IsDefault bool   `json:"is_default"`
	}
	out := []pick{}
	for _, c := range cs {
		out = append(out, pick{c.ID, c.Name, c.Provider, c.Model, c.IsDefault})
	}
	writeJSON(w, map[string]any{"connections": out, "can_manage": p.user.CanManageAI})
}

func (h *Handler) handleAIConnections(w http.ResponseWriter, r *http.Request, _ *principal) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	cs, err := h.meta.AIConnections(ctx)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"connections": cs, "allow_private_endpoints": h.aiPrivate})
}

type aiConnBody struct {
	Name         *string `json:"name"`
	Provider     *string `json:"provider"`
	Model        *string `json:"model"`
	BaseURL      *string `json:"base_url"`
	Key          *string `json:"api_key"`
	ShareResults *bool   `json:"share_results"`
	IsDefault    *bool   `json:"is_default"`
}

var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127}$`)

// check validates a connection as it will be after the change (cur: the stored connection, nil when creating).
func (h *Handler) checkAIConn(b *aiConnBody, cur *meta.AIConnection) error {
	val := func(p *string, old string) string {
		if p != nil {
			return strings.TrimSpace(*p)
		}
		return old
	}
	var oc meta.AIConnection
	if cur != nil {
		oc = *cur
	}
	name, provider, model, base := val(b.Name, oc.Name), val(b.Provider, oc.Provider), val(b.Model, oc.Model), val(b.BaseURL, oc.BaseURL)
	if name == "" || len(name) > 60 {
		return errors.New("give the connection a name of up to 60 characters")
	}
	if provider != ai.Anthropic && provider != ai.OpenAI {
		return errors.New("provider must be anthropic or openai (any OpenAI-compatible endpoint)")
	}
	if !modelRe.MatchString(model) {
		return errors.New("enter the model's id, e.g. claude-opus-5-5 or gpt-5")
	}
	if b.Key != nil && len(*b.Key) > 500 {
		return errors.New("that API key is too long")
	}
	if b.Key != nil && strings.ContainsAny(strings.TrimSpace(*b.Key), " \t\r\n") {
		return errors.New("the API key can't contain spaces or line breaks")
	}
	hasKey := (b.Key != nil && strings.TrimSpace(*b.Key) != "") || (b.Key == nil && oc.HasKey)
	switch provider {
	case ai.Anthropic:
		if base != "" {
			return errors.New("Anthropic connections use Anthropic's API; leave the endpoint empty")
		}
		if !hasKey {
			return errors.New("an Anthropic connection needs an API key")
		}
	case ai.OpenAI:
		if base == "" {
			base = ai.DefaultOpenAIBase
			b.BaseURL = &base
		}
		if err := ai.CheckEndpoint(base, h.aiPrivate); err != nil {
			return err
		}
		if base == ai.DefaultOpenAIBase && !hasKey {
			return errors.New("OpenAI needs an API key")
		}
	}
	return nil
}

func (b aiConnBody) input() meta.AIConnectionInput {
	return meta.AIConnectionInput{Name: b.Name, Provider: b.Provider, Model: b.Model, BaseURL: b.BaseURL, Key: b.Key,
		ShareResults: b.ShareResults, IsDefault: b.IsDefault}
}

func (h *Handler) handleCreateAIConnection(w http.ResponseWriter, r *http.Request, p *principal) {
	var b aiConnBody
	if !decode(w, r, &b) {
		return
	}
	if err := h.checkAIConn(&b, nil); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	c, err := h.meta.CreateAIConnection(ctx, auth.NewID("ai_"), p.userID(), b.input())
	if errors.Is(err, meta.ErrNoSecret) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "ai.connection_created", c.Name, map[string]any{"provider": c.Provider, "model": c.Model, "key": c.KeyHint})
	writeJSON(w, c)
}

func (h *Handler) handleUpdateAIConnection(w http.ResponseWriter, r *http.Request, p *principal) {
	var b aiConnBody
	if !decode(w, r, &b) {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	cur, err := h.meta.AIConnection(ctx, r.PathValue("id"))
	if err != nil {
		h.adminFail(w, err)
		return
	}
	// Switching provider or endpoint without a new key would send the old key somewhere else.
	moved := (b.Provider != nil && strings.TrimSpace(*b.Provider) != cur.Provider) || (b.BaseURL != nil && strings.TrimSpace(*b.BaseURL) != cur.BaseURL)
	if moved && b.Key == nil && cur.HasKey {
		http.Error(w, "enter the API key again when you change the provider or endpoint", http.StatusBadRequest)
		return
	}
	if err := h.checkAIConn(&b, &cur); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	c, err := h.meta.UpdateAIConnection(ctx, cur.ID, b.input())
	if errors.Is(err, meta.ErrNoSecret) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		h.adminFail(w, err)
		return
	}
	detail := map[string]any{"provider": c.Provider, "model": c.Model}
	if b.Key != nil {
		detail["key"] = "changed to " + c.KeyHint
	}
	h.audit(ctx, p, "ai.connection_updated", c.Name, detail)
	writeJSON(w, c)
}

func (h *Handler) handleDeleteAIConnection(w http.ResponseWriter, r *http.Request, p *principal) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	cur, err := h.meta.AIConnection(ctx, r.PathValue("id"))
	if err != nil {
		h.adminFail(w, err)
		return
	}
	if err := h.meta.DeleteAIConnection(ctx, cur.ID); err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "ai.connection_deleted", cur.Name, map[string]any{"provider": cur.Provider, "model": cur.Model})
	w.WriteHeader(http.StatusNoContent)
}

// handleTestAIConnection sends a one-line prompt, to check the key, model and endpoint before anyone asks.
func (h *Handler) handleTestAIConnection(w http.ResponseWriter, r *http.Request, _ *principal) {
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	c, err := h.meta.AIConnection(ctx, r.PathValue("id"))
	if err != nil {
		h.adminFail(w, err)
		return
	}
	key, err := h.meta.AIKey(c)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	start := time.Now()
	chat, err := ai.New(ai.Config{Provider: c.Provider, Model: c.Model, Key: key, BaseURL: c.BaseURL}, h.aiHTTP(),
		[]string{"You are checking that a connection works."}, nil, "Reply with the single word: ok")
	if err == nil {
		var st ai.Step
		st, err = chat.Next(ctx)
		if err == nil {
			writeJSON(w, map[string]any{"ok": true, "reply": truncate(st.Text, 200), "ms": time.Since(start).Milliseconds()})
			return
		}
	}
	writeJSON(w, map[string]any{"ok": false, "error": aiErrorText(err)})
}

func aiErrorText(err error) string {
	var pe *ai.ProviderError
	switch {
	case errors.As(err, &pe):
		return pe.Message
	case errors.Is(err, context.DeadlineExceeded):
		return "the AI provider took too long to answer"
	}
	return err.Error()
}

// ---- asking ----

type askTurn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Reports  []struct {
		Title  string          `json:"title"`
		Report json.RawMessage `json:"report"`
	} `json:"reports"`
}

type askBody struct {
	Question     string    `json:"question"`
	ConnectionID string    `json:"connection_id"`
	History      []askTurn `json:"history"`
}

// sse writes server-sent events; a ticker sends comments while the model thinks, so proxies keep the stream open.
type sse struct {
	mu sync.Mutex
	w  http.ResponseWriter
	f  http.Flusher
}

func (s *sse) send(kind string, v map[string]any) {
	v["type"] = kind
	b, _ := json.Marshal(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.w, "data: %s\n\n", b)
	s.f.Flush()
}

func (s *sse) ping() {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprint(s.w, ": ping\n\n")
	s.f.Flush()
}

func (h *Handler) handleAsk(w http.ResponseWriter, r *http.Request) {
	if !h.usersOnly(w, r) {
		return
	}
	projectID := r.Header.Get("X-Project-Id")
	p, ok := h.can(w, r, projectID, meta.ProjectViewer)
	if !ok {
		return
	}
	var b askBody
	if !decode(w, r, &b) {
		return
	}
	b.Question = strings.TrimSpace(b.Question)
	if b.Question == "" || len(b.Question) > 2000 {
		http.Error(w, "ask a question of up to 2,000 characters", http.StatusBadRequest)
		return
	}
	if len(b.History) > askHistoryTurns {
		b.History = b.History[len(b.History)-askHistoryTurns:]
	}
	ctx, cancel := context.WithTimeout(r.Context(), askTimeout)
	defer cancel()
	n, err := h.meta.AIQuestionsSince(ctx, p.userID(), time.Now().Add(-time.Hour))
	if err != nil {
		h.adminFail(w, err)
		return
	}
	if n >= askPerHour {
		http.Error(w, fmt.Sprintf("you've asked %d questions in the last hour; try again a little later", n), http.StatusTooManyRequests)
		return
	}
	conn, err := h.meta.AIConnection(ctx, b.ConnectionID)
	if errors.Is(err, meta.ErrNotFound) {
		http.Error(w, "no AI connection is set up; an admin can add one in Settings → AI", http.StatusConflict)
		return
	}
	if err != nil {
		h.adminFail(w, err)
		return
	}
	key, err := h.meta.AIKey(conn)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	proj, err := h.meta.Project(ctx, projectID)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming isn't supported here", http.StatusInternalServerError)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(askTimeout + 30*time.Second))
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no") // nginx: pass events through as they come
	w.WriteHeader(http.StatusOK)
	out := &sse{w: w, f: flusher}
	stopPing := make(chan struct{})
	defer close(stopPing)
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stopPing:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				out.ping()
			}
		}
	}()

	run := &askRun{h: h, project: proj, conn: conn, out: out, events: map[string]bool{}, canSave: rank[p.projectRole(projectID)] >= rank[meta.ProjectEditor]}
	for _, t := range b.History {
		for _, r := range t.Reports {
			run.earlier = append(run.earlier, r.Title)
		}
	}
	usage := meta.AIUsage{UserID: p.userID(), ProjectID: projectID, ConnectionID: conn.ID}
	answer, err := run.ask(ctx, key, b, &usage)
	usage.OK = err == nil
	rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer rcancel()
	if rerr := h.meta.RecordAIUsage(rctx, usage); rerr != nil {
		log.Printf("ai usage: %v", rerr)
	}
	h.audit(rctx, p, "ai.asked", projectID, map[string]any{"connection": conn.Name, "model": conn.Model,
		"input_tokens": usage.InputTokens, "output_tokens": usage.OutputTokens, "reports": run.reports, "ok": usage.OK})
	if err != nil {
		out.send("error", map[string]any{"message": aiErrorText(err)})
	} else {
		out.send("answer", map[string]any{"text": answer})
	}
	out.send("done", map[string]any{"input_tokens": usage.InputTokens, "output_tokens": usage.OutputTokens,
		"connection": conn.Name, "model": conn.Model})
}

type askRun struct {
	h       *Handler
	project meta.Project
	conn    meta.AIConnection
	out     *sse
	events  map[string]bool // event names seen in the last 30 days
	reports int
	calls   int
	// Saving: whether the person can save in this project (editor or above), the chart titles shown so far
	// (earlier answers and this one), and how many offers this answer made.
	canSave   bool
	earlier   []string
	charts    []string
	proposals int
}

func (a *askRun) ask(ctx context.Context, key string, b askBody, usage *meta.AIUsage) (string, error) {
	a.out.send("status", map[string]any{"text": "Reading the project's events"})
	system, err := a.projectContext(ctx)
	if err != nil {
		return "", fmt.Errorf("reading the project's events: %w", err)
	}
	prompt := []string{askSystem}
	if !a.conn.ShareResults {
		prompt = append(prompt, askNoNumbers)
	}
	prompt = append(prompt, system)
	chat, err := ai.New(ai.Config{Provider: a.conn.Provider, Model: a.conn.Model, Key: key, BaseURL: a.conn.BaseURL},
		a.h.aiHTTP(), prompt, askTools(), a.userMessage(b))
	if err != nil {
		return "", err
	}
	last := ""
	for turn := 0; turn < askMaxTurns; turn++ {
		a.out.send("status", map[string]any{"text": "Thinking"})
		st, err := chat.Next(ctx)
		usage.InputTokens += st.InputTokens
		usage.OutputTokens += st.OutputTokens
		if err != nil {
			return "", err
		}
		if st.Refused {
			return "", errors.New("the AI provider declined to answer this question")
		}
		if st.Text != "" {
			last = st.Text
		}
		if len(st.Calls) == 0 {
			if st.Text == "" {
				return "", errors.New("the model returned an empty answer")
			}
			return st.Text, nil
		}
		if st.Text != "" {
			a.out.send("note", map[string]any{"text": st.Text})
		}
		results := make([]ai.ToolResult, len(st.Calls))
		for i, c := range st.Calls {
			usage.ToolCalls++
			content, isErr := a.tool(ctx, c)
			results[i] = ai.ToolResult{CallID: c.ID, Content: content, IsError: isErr}
		}
		chat.AddResults(results)
	}
	if last != "" {
		return last, nil
	}
	return "", errors.New("the model didn't finish within the step limit; try a narrower question")
}

// projectContext describes the project: its name, time zone, events and person properties. It changes only when
// the data does, so it stays cached between questions.
func (a *askRun) projectContext(ctx context.Context) (string, error) {
	qctx, cancel := context.WithTimeout(a.h.ReportContext(ctx), 30*time.Second)
	defer cancel()
	events, err := query.EventNames(qctx, a.h.conn, a.project.ID)
	if err != nil {
		return "", err
	}
	defs, err := a.h.meta.Definitions(qctx, a.project.ID)
	if err != nil {
		return "", err
	}
	merges, described, hidden := map[string]string{}, map[string]string{}, map[string]bool{}
	for _, d := range defs {
		if d.Kind != "event" {
			continue
		}
		if d.MergedInto != "" {
			merges[d.Name] = d.MergedInto
		}
		if d.Description != "" {
			described[d.Name] = d.Description
		}
		hidden[d.Name] = d.Hidden
	}
	events = query.FoldMerged(events, merges)
	var sb strings.Builder
	fmt.Fprintf(&sb, "Project: %q. Time zone: %s.\n\nEvents in the last 30 days (name: count", a.project.Name, a.project.Timezone)
	sb.WriteString(", then a description where the team wrote one):\n")
	listed := 0
	for _, e := range events {
		a.events[e.Name] = true
		if hidden[e.Name] || listed >= 300 {
			continue
		}
		listed++
		fmt.Fprintf(&sb, "- %s: %d", e.Name, e.Count)
		if d := described[e.Name]; d != "" {
			fmt.Fprintf(&sb, " (%s)", truncate(d, 120))
		}
		sb.WriteString("\n")
	}
	if listed == 0 {
		sb.WriteString("(none yet: this project has received no events in the last 30 days)\n")
	}
	if groups, err := query.GroupTypes(qctx, a.h.conn, a.project.ID); err == nil && len(groups) > 0 {
		sb.WriteString("\nGroups (count_by values; group.<type>.<key> properties with example values):\n")
		for _, g := range groups {
			fmt.Fprintf(&sb, "- %s: %d in the last 30 days", g.Type, g.Groups)
			for i, p := range g.Properties {
				if i == 15 {
					break
				}
				fmt.Fprintf(&sb, "; group.%s.%s (e.g. %s)", g.Type, p.Key, truncate(strings.Join(p.Samples, ", "), 60))
			}
			sb.WriteString("\n")
		}
	}
	props, err := query.PersonProperties(qctx, a.h.conn, a.project.ID)
	if err != nil {
		return "", err
	}
	if len(props) > 0 {
		sb.WriteString("\nPerson properties (user.<key>: people who have it, example values):\n")
		for i, pp := range props {
			if i == 40 {
				break
			}
			fmt.Fprintf(&sb, "- user.%s: %d (e.g. %s)\n", pp.Key, pp.People, truncate(strings.Join(pp.Samples, ", "), 100))
		}
	}
	return sb.String(), nil
}

func (a *askRun) userMessage(b askBody) string {
	loc := time.UTC
	if l, err := time.LoadLocation(a.project.Timezone); err == nil {
		loc = l
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Today is %s (%s).\n\n", time.Now().In(loc).Format("Monday 2 January 2006"), a.project.Timezone)
	if len(b.History) > 0 {
		sb.WriteString("Earlier in this conversation (for follow-up questions):\n")
		for _, t := range b.History {
			fmt.Fprintf(&sb, "Q: %s\n", truncate(t.Question, 500))
			for _, r := range t.Reports {
				fmt.Fprintf(&sb, "Chart %q: %s\n", truncate(r.Title, 100), truncate(string(r.Report), 1200))
			}
			fmt.Fprintf(&sb, "A: %s\n\n", truncate(t.Answer, 1500))
		}
	}
	if !a.canSave {
		sb.WriteString("The person asking can view this project but can't save dashboards, cohorts or notes in it.\n\n")
	}
	fmt.Fprintf(&sb, "Question: %s", b.Question)
	return sb.String()
}

// tool runs one tool call and returns its result for the model (and whether it is an error).
func (a *askRun) tool(ctx context.Context, c ai.ToolCall) (string, bool) {
	a.calls++
	if a.calls > askMaxCalls {
		return "Tool call limit reached. Answer now with what you have.", true
	}
	fail := func(err error) (string, bool) { return "Error: " + err.Error(), true }
	qctx, cancel := context.WithTimeout(a.h.ReportContext(ctx), time.Duration(a.h.Tuning().QueryTimeoutSeconds)*time.Second)
	defer cancel()
	switch c.Name {
	case "list_properties":
		var in struct{ Event string }
		if err := json.Unmarshal(c.Input, &in); err != nil {
			return fail(errors.New("invalid input"))
		}
		label := "all events"
		if in.Event != "" {
			label = in.Event
		}
		a.out.send("status", map[string]any{"text": "Checking the properties of " + label})
		keys, err := query.PropertyKeys(qctx, a.h.conn, a.project.ID, in.Event)
		if err != nil {
			return fail(err)
		}
		return jsonText(map[string]any{"event": in.Event, "properties": keys}), false
	case "property_values":
		var in struct{ Field, Event string }
		if err := json.Unmarshal(c.Input, &in); err != nil {
			return fail(errors.New("invalid input"))
		}
		a.out.send("status", map[string]any{"text": "Looking up values of " + in.Field})
		vals, err := query.PropertyValues(qctx, a.h.conn, a.project.ID, in.Event, in.Field)
		if err != nil {
			return fail(err)
		}
		if len(vals) > 50 {
			vals = vals[:50]
		}
		return jsonText(map[string]any{"field": in.Field, "values": vals}), false
	case "list_cohorts":
		cs, err := a.h.meta.Cohorts(qctx, a.project.ID)
		if err != nil {
			return fail(err)
		}
		list := []map[string]string{}
		for _, ch := range cs {
			list = append(list, map[string]string{"id": ch.ID, "name": ch.Name})
		}
		return jsonText(map[string]any{"cohorts": list}), false
	case "list_dashboards":
		ds, err := a.h.meta.Dashboards(qctx, a.project.ID)
		if err != nil {
			return fail(err)
		}
		list := []map[string]any{}
		for _, d := range ds {
			var items []json.RawMessage
			_ = json.Unmarshal(d.Items, &items)
			list = append(list, map[string]any{"name": d.Name, "cards": len(items)})
		}
		return jsonText(map[string]any{"dashboards": list}), false
	case "propose_dashboard_save", "propose_cohort", "propose_note":
		return a.propose(qctx, c)
	}
	if !slices.Contains(reportTools, c.Name) {
		return fail(fmt.Errorf("unknown tool %q", c.Name))
	}
	if a.reports >= askMaxReports {
		return "Report limit reached for this question. Answer with the reports you have.", true
	}
	report, title, events, err := savedFromTool(c.Name, c.Input)
	if err != nil {
		return fail(err)
	}
	raw, _ := json.Marshal(report)
	req, saved, err := reportRequest(raw)
	if err != nil {
		return fail(err)
	}
	q := a.h.NewQ(qctx, a.project.ID)
	from, to, err := resolveRange(saved.Range, time.Now(), q.Loc)
	if err != nil {
		return fail(fmt.Errorf("range %q: %w", saved.Range, err))
	}
	a.out.send("status", map[string]any{"text": "Running " + strings.ReplaceAll(c.Name, "_", " ") + ": " + title})
	var result any
	err = retryOnMemoryPressure(qctx, func() (err error) {
		result, err = a.h.runQuery(qctx, q, req, from, to)
		return err
	})
	if err != nil {
		if errors.Is(err, query.ErrInvalid) {
			return fail(err)
		}
		log.Printf("ask: report for %s: %v", a.project.ID, err)
		return fail(errors.New("the report failed to run; try a shorter range or a simpler report"))
	}
	a.reports++
	a.charts = append(a.charts, title)
	a.out.send("report", map[string]any{"title": title, "report": report, "from": from, "to": to, "result": result})
	toModel := map[string]any{"title": title, "from": from.In(q.Loc).Format(time.RFC3339), "to": to.In(q.Loc).Format(time.RFC3339)}
	var unknown []string
	for _, e := range events {
		if e != "" && !a.events[e] {
			unknown = append(unknown, e)
		}
	}
	if len(unknown) > 0 {
		toModel["warning"] = fmt.Sprintf("no events named %s in the last 30 days: check the spelling against the event list", strings.Join(unknown, ", "))
	}
	if a.conn.ShareResults {
		toModel["result"] = compactResult(result)
	} else {
		toModel["shown"] = "The chart is on screen. Its numbers are not shared with you."
	}
	return jsonText(toModel), false
}

const askMaxProposals = 4

// propose validates an offer to save something and shows it to the person with a Save button. The model never
// saves anything: the dashboard saves it with the person's own permissions, only if they click.
func (a *askRun) propose(ctx context.Context, c ai.ToolCall) (string, bool) {
	fail := func(err error) (string, bool) { return "Error: " + err.Error(), true }
	if !a.canSave {
		return fail(errors.New("the person asking can't save in this project (viewers can't); tell them an editor can"))
	}
	if a.proposals >= askMaxProposals {
		return fail(errors.New("enough offers for one answer"))
	}
	offered := "Offered to the person with a Save button. Nothing is saved unless they click it: say it's ready to save, not that it was saved."
	switch c.Name {
	case "propose_dashboard_save":
		var in struct {
			Dashboard     string   `json:"dashboard"`
			Charts        []string `json:"charts"`
			IncludeAnswer bool     `json:"include_answer"`
		}
		if err := json.Unmarshal(c.Input, &in); err != nil {
			return fail(errors.New("invalid input"))
		}
		in.Dashboard = truncate(in.Dashboard, 80)
		if in.Dashboard == "" {
			return fail(errors.New("name the dashboard"))
		}
		known := append(append([]string{}, a.earlier...), a.charts...)
		if len(in.Charts) == 0 {
			in.Charts = append([]string{}, a.charts...)
		}
		var unknown []string
		for _, t := range in.Charts {
			if !slices.Contains(known, t) {
				unknown = append(unknown, t)
			}
		}
		if len(unknown) > 0 {
			return fail(fmt.Errorf("no chart titled %q in this conversation; the charts are: %s", unknown[0], strings.Join(known, "; ")))
		}
		if len(in.Charts) == 0 && !in.IncludeAnswer {
			return fail(errors.New("there's nothing to save yet: run a report first, or include the answer"))
		}
		existing := false
		if ds, err := a.h.meta.Dashboards(ctx, a.project.ID); err == nil {
			for _, d := range ds {
				if strings.EqualFold(d.Name, in.Dashboard) {
					in.Dashboard, existing = d.Name, true
				}
			}
		}
		a.proposals++
		a.out.send("proposal", map[string]any{"kind": "dashboard", "dashboard": in.Dashboard, "existing": existing, "charts": in.Charts, "include_answer": in.IncludeAnswer})
		return offered, false
	case "propose_cohort":
		var in struct {
			Name string `json:"name"`
			query.CohortDef
		}
		if err := json.Unmarshal(c.Input, &in); err != nil {
			return fail(errors.New("invalid input"))
		}
		in.Name = truncate(in.Name, 100)
		if in.Name == "" {
			return fail(errors.New("name the cohort"))
		}
		for i := range in.Conditions {
			cond := &in.Conditions[i]
			if cond.Filters == nil {
				cond.Filters = []query.Filter{}
			}
			if cond.Type != "funnel" { // fields that only belong to funnel conditions
				cond.Steps, cond.WindowDays, cond.Step, cond.Mode = nil, 0, 0, ""
			}
		}
		if err := in.CohortDef.Validate(); err != nil {
			return fail(err)
		}
		pv, err := a.h.NewQ(ctx, a.project.ID).PreviewCohort(ctx, in.CohortDef)
		if err != nil {
			return fail(err)
		}
		a.proposals++
		a.out.send("proposal", map[string]any{"kind": "cohort", "name": in.Name, "definition": in.CohortDef, "size": pv.Size})
		if a.conn.ShareResults {
			return offered + fmt.Sprintf(" It has %d people right now.", pv.Size), false
		}
		return offered, false
	default: // propose_note
		var in struct{ Date, Text string }
		if err := json.Unmarshal(c.Input, &in); err != nil {
			return fail(errors.New("invalid input"))
		}
		loc, err := time.LoadLocation(a.project.Timezone)
		if err != nil {
			loc = time.UTC
		}
		at, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(in.Date), loc)
		if err != nil || at.Year() < 2000 || at.After(time.Now().AddDate(1, 0, 0)) {
			return fail(errors.New("give the date as YYYY-MM-DD"))
		}
		in.Text = strings.TrimSpace(in.Text)
		if in.Text == "" || len(in.Text) > 200 {
			return fail(errors.New("a note needs text of at most 200 characters"))
		}
		a.proposals++
		a.out.send("proposal", map[string]any{"kind": "note", "at": at.UTC(), "date": in.Date, "text": in.Text})
		return offered, false
	}
}

var reportTools = []string{"trends", "funnel", "retention", "active_users", "lifecycle", "frequency", "sessions", "flows", "experiment"}

// savedFromTool turns a report tool's input into a saved report (the dashboard's format), with defaults for
// anything the model left out. It also returns the title and the events it names.
func savedFromTool(name string, input json.RawMessage) (map[string]any, string, []string, error) {
	var in struct {
		Title       string         `json:"title"`
		Range       string         `json:"range"`
		Metrics     []query.Metric `json:"metrics"`
		Formula     string         `json:"formula"`
		Filters     []query.Filter `json:"filters"`
		GroupBy     string         `json:"group_by"`
		Granularity string         `json:"granularity"`
		Compare     bool           `json:"compare"`
		Ranking     bool           `json:"ranking"`
		Steps       []string       `json:"steps"`
		WindowDays  float64        `json:"window_days"`
		Exclude     []string       `json:"exclude"`
		StartEvent  string         `json:"start_event"`
		ReturnEvent string         `json:"return_event"`
		Period      string         `json:"period"`
		Periods     int            `json:"periods"`
		Mode        string         `json:"mode"`
		Events      []string       `json:"events"`
		Event       string         `json:"event"`
		Measure     string         `json:"measure"`
		EntryBy     string         `json:"entry_by"`
		Direction   string         `json:"direction"`
		Depth       int            `json:"depth"`
		Within      string         `json:"within"`
		Exposure    string         `json:"exposure_event"`
		VariantBy   string         `json:"variant_by"`
		Conversion  string         `json:"conversion_event"`
		Control     string         `json:"control"`
		CountBy     string         `json:"count_by"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, "", nil, fmt.Errorf("the input doesn't match this tool's schema (%v); send every field with the type the schema gives", err)
	}
	or := func(v, d string) string {
		if strings.TrimSpace(v) == "" {
			return d
		}
		return v
	}
	if in.Filters == nil {
		in.Filters = []query.Filter{}
	}
	in.Title = truncate(or(in.Title, strings.ReplaceAll(name, "_", " ")), 120)
	r := map[string]any{"range": or(in.Range, "30d")}
	if in.CountBy != "" {
		if !query.ValidGroupType(in.CountBy) {
			return nil, "", nil, fmt.Errorf("count_by %q isn't a group type", in.CountBy)
		}
		r["unit"] = in.CountBy
	}
	var events []string
	switch name {
	case "trends":
		if len(in.Metrics) == 0 || len(in.Metrics) > 5 {
			return nil, "", nil, errors.New("trends needs 1 to 5 metrics")
		}
		for i := range in.Metrics {
			in.Metrics[i].Measure = or(in.Metrics[i].Measure, "total")
			if in.Metrics[i].Filters == nil {
				in.Metrics[i].Filters = []query.Filter{}
			}
			events = append(events, in.Metrics[i].Event)
		}
		view := "line"
		if in.Ranking && in.GroupBy != "" {
			view = "ranking"
		}
		r["type"] = "trends"
		r["trends"] = map[string]any{"series": in.Metrics, "formula": in.Formula, "filters": in.Filters, "group_by": in.GroupBy,
			"granularity": or(in.Granularity, "day"), "compare": in.Compare, "view": view}
	case "funnel":
		if len(in.Steps) < 2 || len(in.Steps) > 10 {
			return nil, "", nil, errors.New("a funnel needs 2 to 10 steps")
		}
		if in.WindowDays <= 0 {
			in.WindowDays = 7
		}
		if in.Exclude == nil {
			in.Exclude = []string{}
		}
		events = append(events, in.Steps...)
		r["type"] = "funnel"
		r["funnel"] = map[string]any{"steps": in.Steps, "window_days": math.Min(in.WindowDays, 90), "filters": in.Filters, "group_by": in.GroupBy, "exclude": in.Exclude}
	case "retention":
		period := or(in.Period, "week")
		if in.Periods <= 0 {
			in.Periods = map[string]int{"day": 7, "week": 8, "month": 6}[period]
		}
		events = append(events, in.StartEvent, in.ReturnEvent)
		r["type"] = "retention"
		r["retention"] = map[string]any{"start_event": in.StartEvent, "return_event": in.ReturnEvent, "period": period,
			"periods": in.Periods, "mode": or(in.Mode, "first_time"), "filters": in.Filters}
	case "active_users":
		if in.Events == nil {
			in.Events = []string{}
		}
		events = append(events, in.Events...)
		r["type"] = "active"
		r["active"] = map[string]any{"events": in.Events, "filters": in.Filters, "compare": in.Compare}
	case "lifecycle":
		if in.Events == nil {
			in.Events = []string{}
		}
		events = append(events, in.Events...)
		r["type"] = "lifecycle"
		r["lifecycle"] = map[string]any{"events": in.Events, "period": or(in.Period, "week"), "filters": in.Filters}
	case "frequency":
		events = append(events, in.Event)
		r["type"] = "frequency"
		r["frequency"] = map[string]any{"event": in.Event, "measure": or(in.Measure, "days"), "filters": in.Filters}
	case "sessions":
		r["type"] = "sessions"
		r["sessions"] = map[string]any{"granularity": or(in.Granularity, "day"), "entry_by": in.EntryBy, "filters": in.Filters}
	case "flows":
		if in.Event == "" {
			return nil, "", nil, errors.New("flows needs an event to start from")
		}
		if in.Depth <= 0 || in.Depth > 5 {
			in.Depth = 3
		}
		events = append(events, in.Event)
		r["type"] = "flows"
		r["flows"] = map[string]any{"event": in.Event, "direction": or(in.Direction, "after"), "depth": in.Depth, "collapse": true,
			"within": or(in.Within, "session"), "filters": in.Filters}
	case "experiment":
		events = append(events, in.Exposure, in.Conversion)
		r["type"] = "experiment"
		r["experiment"] = map[string]any{"exposure_event": in.Exposure, "variant_by": in.VariantBy, "conversion_event": in.Conversion,
			"window_days": max(int(in.WindowDays), 0), "control": in.Control, "filters": in.Filters}
	}
	return r, in.Title, events, nil
}

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// compactResult shrinks a report result for the model: long arrays keep their ends, numbers keep four
// significant digits, long strings are cut. The person sees the full result; the model needs the shape.
func compactResult(result any) any {
	var v any
	raw, _ := json.Marshal(result)
	_ = json.Unmarshal(raw, &v)
	for _, keep := range []int{20, 8, 3} {
		c := compactValue(v, keep)
		if b, _ := json.Marshal(c); len(b) <= askResultMaxJSON || keep == 3 {
			return c
		}
	}
	return v
}

func compactValue(v any, keep int) any {
	switch x := v.(type) {
	case []any:
		if len(x) > 2*keep+1 {
			out := make([]any, 0, 2*keep+1)
			for _, e := range x[:keep] {
				out = append(out, compactValue(e, keep))
			}
			out = append(out, fmt.Sprintf("… %d more items …", len(x)-2*keep))
			for _, e := range x[len(x)-keep:] {
				out = append(out, compactValue(e, keep))
			}
			return out
		}
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = compactValue(e, keep)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = compactValue(e, keep)
		}
		return out
	case float64:
		if x == math.Trunc(x) || math.IsNaN(x) || math.IsInf(x, 0) {
			return x
		}
		mag := math.Pow(10, 3-math.Floor(math.Log10(math.Abs(x))))
		return math.Round(x*mag) / mag
	case string:
		return truncate(x, 200)
	}
	return v
}
