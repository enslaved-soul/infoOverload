// Package ai talks to the language model that answers plain-language questions about a project's data. The
// model never queries the database itself: it calls tools (defined by the caller) that run the product's own
// validated, read-only, project-scoped reports, and answers from their results.
//
// Two providers cover most models: Anthropic's Messages API (Claude), and any OpenAI-compatible chat
// completions endpoint (OpenAI, Gemini, OpenRouter, Groq, Mistral, Azure OpenAI, and local models through
// Ollama or vLLM).
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/alerts"
)

const (
	Anthropic = "anthropic"
	OpenAI    = "openai" // any OpenAI-compatible endpoint

	DefaultOpenAIBase = "https://api.openai.com/v1"
)

// Config is one connection: which provider and model, with what key.
type Config struct {
	Provider string
	Model    string
	Key      string
	BaseURL  string // OpenAI-compatible endpoints; for Anthropic, only tests override it
}

// Tool is a function the model may call. Schema is a JSON Schema object for its input; every property is
// required and additionalProperties is false. Providers aren't asked to enforce it (strict mode has size limits);
// the caller validates every input.
type Tool struct {
	Name        string
	Description string
	Schema      map[string]any
}

// ToolCall is the model asking to run a tool.
type ToolCall struct {
	ID    string
	Name  string
	Input json.RawMessage
}

// ToolResult answers a ToolCall.
type ToolResult struct {
	CallID  string
	Content string
	IsError bool
}

// Step is one model turn: text, tool calls, or both.
type Step struct {
	Text         string
	Calls        []ToolCall
	Refused      bool // the provider's safety system declined
	Truncated    bool // stopped at the output limit
	InputTokens  int64
	OutputTokens int64
}

// Chat is one conversation with the model. System blocks come first and stay byte-identical between questions,
// so providers can cache them; the last one is cached with everything before it.
type Chat interface {
	// Next sends the conversation so far and returns the model's next turn.
	Next(ctx context.Context) (Step, error)
	// AddResults appends the results of the last turn's tool calls, in one message.
	AddResults(results []ToolResult)
}

// New starts a conversation. client makes the HTTP requests (use a guarded client for addresses people type in).
func New(cfg Config, client *http.Client, system []string, tools []Tool, user string) (Chat, error) {
	switch cfg.Provider {
	case Anthropic:
		return newAnthropic(cfg, client, system, tools, user), nil
	case OpenAI:
		return newOpenAI(cfg, client, system, tools, user), nil
	}
	return nil, fmt.Errorf("unknown AI provider %q", cfg.Provider)
}

// CheckEndpoint validates a custom base URL before it is saved: HTTPS to a public address, unless the server
// allows private endpoints (a model served on the same network, such as Ollama).
func CheckEndpoint(raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || len(raw) > 500 || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("enter the endpoint's full URL, e.g. https://api.openai.com/v1")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("the endpoint URL can't contain credentials, a query or a fragment; put the key in the API key field")
	}
	if allowPrivate {
		return nil
	}
	if u.Scheme != "https" {
		return errors.New("the endpoint must use https (a server operator can allow local endpoints with AI_ALLOW_PRIVATE_ENDPOINTS=1)")
	}
	h := strings.ToLower(u.Hostname())
	if a, err := netip.ParseAddr(h); (err == nil && !alerts.PublicAddr(a)) || h == "localhost" || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return errors.New("that endpoint is on a private network; a server operator can allow it with AI_ALLOW_PRIVATE_ENDPOINTS=1")
	}
	return nil
}

// ProviderError is a request the provider answered with an error. Message is safe to show to the person asking.
type ProviderError struct {
	Status  int
	Message string
}

func (e *ProviderError) Error() string { return e.Message }

// explain turns a provider's HTTP status into a message for the person asking.
func explain(status int, detail string) *ProviderError {
	msg := ""
	switch {
	case status == 401 || status == 403:
		msg = "the AI provider rejected the API key"
	case status == 404:
		msg = "the AI provider doesn't know this model or endpoint"
	case status == 429:
		msg = "the AI provider is rate limiting this key, or its credit has run out"
	case status == 400 || status == 422:
		msg = "the AI provider refused the request"
	case status >= 500:
		msg = "the AI provider had an error; try again"
	default:
		msg = fmt.Sprintf("the AI provider answered %d", status)
	}
	if detail = strings.TrimSpace(detail); detail != "" {
		if len(detail) > 300 {
			detail = detail[:300] + "…"
		}
		msg += ": " + detail
	}
	return &ProviderError{Status: status, Message: msg}
}
