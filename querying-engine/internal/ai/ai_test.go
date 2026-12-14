package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var testTools = []Tool{{
	Name:        "trends",
	Description: "Runs a trends report.",
	Schema: map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"event"},
		"properties": map[string]any{"event": map[string]any{"type": "string"}},
	},
}}

// The Anthropic request carries the tools (not strict: see newAnthropic), a cached system prompt and (on models that have it) the default
// refusal fallback; tool calls come back parsed, and the next request replays the whole conversation.
func TestAnthropicChat(t *testing.T) {
	// Credentials in the server's own environment must never be used for a connection.
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "server-env-token")
	t.Setenv("ANTHROPIC_API_KEY", "server-env-key")
	t.Setenv("ANTHROPIC_CUSTOM_HEADERS", "X-Server-Secret: from-env")
	var bodies []map[string]any
	var headers []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		_ = json.Unmarshal(raw, &b)
		bodies, headers = append(bodies, b), append(headers, r.Header.Clone())
		w.Header().Set("Content-Type", "application/json")
		if len(bodies) == 1 {
			_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5",
				"content":[{"type":"text","text":"Let me check."},{"type":"tool_use","id":"toolu_1","name":"trends","input":{"event":"signup"}}],
				"stop_reason":"tool_use","usage":{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":900,"cache_creation_input_tokens":0}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"msg_2","type":"message","role":"assistant","model":"claude-opus-5-5",
			"content":[{"type":"text","text":"42 sign-ups."}],"stop_reason":"end_turn","usage":{"input_tokens":50,"output_tokens":5}}`)
	}))
	defer srv.Close()

	chat, err := New(Config{Provider: Anthropic, Model: "claude-opus-5-5", Key: "sk-ant-test", BaseURL: srv.URL}, srv.Client(),
		[]string{"rules", "project"}, testTools, "How many sign-ups?")
	if err != nil {
		t.Fatal(err)
	}
	st, err := chat.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Text != "Let me check." || len(st.Calls) != 1 || st.Calls[0].Name != "trends" || string(st.Calls[0].Input) != `{"event":"signup"}` {
		t.Fatalf("step = %+v", st)
	}
	if st.InputTokens != 1000 || st.OutputTokens != 20 {
		t.Errorf("tokens = %d in, %d out; cached input counts too", st.InputTokens, st.OutputTokens)
	}
	b := bodies[0]
	if got := headers[0].Get("Authorization"); got != "Bearer sk-ant-test" {
		t.Errorf("authorization = %q; only the connection's key may be sent", got)
	}
	if headers[0].Get("X-Server-Secret") != "" {
		t.Error("headers from the server's environment were sent to the provider")
	}
	if !strings.Contains(headers[0].Get("Anthropic-Beta"), "server-side-fallback-2026-07-01") || b["fallbacks"] != "default" {
		t.Errorf("refusal fallback not requested: beta %q, fallbacks %v", headers[0].Get("Anthropic-Beta"), b["fallbacks"])
	}
	sys := b["system"].([]any)
	if len(sys) != 2 || sys[0].(map[string]any)["cache_control"] != nil || sys[1].(map[string]any)["cache_control"] == nil {
		t.Errorf("cache breakpoint should be on the last system block: %v", sys)
	}
	tool := b["tools"].([]any)[0].(map[string]any)
	if _, strict := tool["strict"]; strict || tool["input_schema"].(map[string]any)["additionalProperties"] != false {
		t.Errorf("tool should carry its schema without strict mode (too large to compile): %v", tool)
	}
	if _, ok := b["tool_choice"]; ok {
		t.Error("tool_choice should be left at auto")
	}

	chat.AddResults([]ToolResult{{CallID: "toolu_1", Content: `{"total":42}`}})
	st, err = chat.Next(context.Background())
	if err != nil || st.Text != "42 sign-ups." || len(st.Calls) != 0 {
		t.Fatalf("second step = %+v, %v", st, err)
	}
	msgs := bodies[1]["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("second request has %d messages, want user, assistant, tool results", len(msgs))
	}
	result := msgs[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	if result["type"] != "tool_result" || result["tool_use_id"] != "toolu_1" {
		t.Errorf("tool result = %v", result)
	}
}

func TestAnthropicErrorsAndFallbackModels(t *testing.T) {
	var beta string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		beta = r.Header.Get("Anthropic-Beta")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
	}))
	defer srv.Close()
	chat, _ := New(Config{Provider: Anthropic, Model: "claude-haiku-5-5", Key: "bad", BaseURL: srv.URL}, srv.Client(), []string{"s"}, nil, "hi")
	_, err := chat.Next(context.Background())
	var pe *ProviderError
	if !errorsAs(err, &pe) || pe.Status != 401 || !strings.Contains(pe.Message, "rejected the API key") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(beta, "fallback") {
		t.Error("fallbacks requested for a model that has none")
	}
}

func TestOpenAIChat(t *testing.T) {
	var bodies []map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		auth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		_ = json.Unmarshal(raw, &b)
		bodies = append(bodies, b)
		if len(bodies) == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,
				"tool_calls":[{"id":"call_1","type":"function","function":{"name":"trends","arguments":"{\"event\":\"signup\"}"}}]}}],
				"usage":{"prompt_tokens":300,"completion_tokens":12}}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"42 sign-ups."}}],"usage":{"prompt_tokens":350,"completion_tokens":6}}`)
	}))
	defer srv.Close()
	chat, _ := New(Config{Provider: OpenAI, Model: "gpt-test", Key: "sk-test", BaseURL: srv.URL + "/v1/"}, srv.Client(), []string{"rules", "project"}, testTools, "How many?")
	st, err := chat.Next(context.Background())
	if err != nil || len(st.Calls) != 1 || st.Calls[0].ID != "call_1" || string(st.Calls[0].Input) != `{"event":"signup"}` || st.InputTokens != 300 {
		t.Fatalf("step = %+v, %v", st, err)
	}
	if auth != "Bearer sk-test" {
		t.Errorf("Authorization = %q", auth)
	}
	b := bodies[0]
	if b["tool_choice"] != "auto" || b["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)["name"] != "trends" {
		t.Errorf("request = %v", b)
	}
	if sys := b["messages"].([]any)[0].(map[string]any); sys["role"] != "system" || sys["content"] != "rules\n\nproject" {
		t.Errorf("system message = %v", sys)
	}
	chat.AddResults([]ToolResult{{CallID: "call_1", Content: "{}"}})
	st, err = chat.Next(context.Background())
	if err != nil || st.Text != "42 sign-ups." {
		t.Fatalf("second step = %+v, %v", st, err)
	}
	msgs := bodies[1]["messages"].([]any)
	if tm := msgs[3].(map[string]any); tm["role"] != "tool" || tm["tool_call_id"] != "call_1" {
		t.Errorf("tool message = %v", tm)
	}
}

func TestCheckEndpoint(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://api.openai.com/v1":                                true,
		"https://generativelanguage.googleapis.com/v1beta/openai/": true,
		"http://api.openai.com/v1":                                 false,
		"https://localhost:11434/v1":                               false,
		"https://10.0.0.5/v1":                                      false,
		"https://169.254.169.254/latest":                           false,
		"https://user:pw@api.example.com/v1":                       false,
		"https://api.example.com/v1?key=x":                         false,
		"ftp://example.com":                                        false,
		"not a url":                                                false,
	} {
		if err := CheckEndpoint(raw, false); (err == nil) != ok {
			t.Errorf("CheckEndpoint(%q) = %v, want ok=%v", raw, err, ok)
		}
	}
	if err := CheckEndpoint("http://localhost:11434/v1", true); err != nil {
		t.Errorf("a local endpoint should be allowed when the operator allows it: %v", err)
	}
}

func errorsAs(err error, target **ProviderError) bool {
	pe, ok := err.(*ProviderError)
	if ok {
		*target = pe
	}
	return ok
}
