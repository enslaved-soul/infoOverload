package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// The OpenAI chat completions protocol, which most providers and local model servers also speak.

type oaMessage struct {
	Role       string       `json:"role"`
	Content    *string      `json:"content"`
	ToolCalls  []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
}

type oaToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type oaTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

type openAIChat struct {
	cfg      Config
	client   *http.Client
	tools    []oaTool
	messages []oaMessage
}

func newOpenAI(cfg Config, hc *http.Client, system []string, tools []Tool, user string) *openAIChat {
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultOpenAIBase
	}
	c := &openAIChat{cfg: cfg, client: hc}
	sys := strings.Join(system, "\n\n")
	c.messages = []oaMessage{{Role: "system", Content: &sys}, {Role: "user", Content: &user}}
	for _, t := range tools {
		var ot oaTool
		ot.Type = "function"
		ot.Function.Name, ot.Function.Description, ot.Function.Parameters = t.Name, t.Description, t.Schema
		c.tools = append(c.tools, ot)
	}
	return c
}

func (c *openAIChat) Next(ctx context.Context) (Step, error) {
	body := map[string]any{"model": c.cfg.Model, "messages": c.messages}
	if len(c.tools) > 0 {
		body["tools"], body["tool_choice"] = c.tools, "auto"
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.cfg.BaseURL, "/")+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return Step{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cfg.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.Key)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return Step{}, fmt.Errorf("couldn't reach the AI endpoint: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return Step{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		return Step{}, explain(resp.StatusCode, e.Error.Message)
	}
	var out struct {
		Choices []struct {
			Message      oaMessage `json:"message"`
			FinishReason string    `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &out); err != nil || len(out.Choices) == 0 {
		return Step{}, &ProviderError{Status: resp.StatusCode, Message: "the AI endpoint's answer wasn't a chat completion; check the base URL"}
	}
	ch := out.Choices[0]
	msg := ch.Message
	msg.Role = "assistant"
	c.messages = append(c.messages, msg)
	st := Step{
		InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens,
		Truncated: ch.FinishReason == "length",
		Refused:   ch.FinishReason == "content_filter",
	}
	if msg.Content != nil {
		st.Text = strings.TrimSpace(*msg.Content)
	}
	for _, tc := range msg.ToolCalls {
		args := tc.Function.Arguments
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		st.Calls = append(st.Calls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Input: json.RawMessage(args)})
	}
	return st, nil
}

func (c *openAIChat) AddResults(results []ToolResult) {
	for _, r := range results {
		content := r.Content
		if r.IsError {
			content = "Error: " + content
		}
		c.messages = append(c.messages, oaMessage{Role: "tool", ToolCallID: r.CallID, Content: &content})
	}
}
