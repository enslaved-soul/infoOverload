package ai

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Models whose safety declines can be re-served by Anthropic on a fallback model in the same call. Requests to
// them opt in with fallbacks: "default", which picks the fallback by the kind of decline.
var fallbackModels = []string{"claude-fable-5-2", "claude-fable-5-1", "claude-opus-5-5", "claude-opus-5", "claude-sonnet-5-5"}

type anthropicChat struct {
	client anthropic.Client
	params anthropic.BetaMessageNewParams
}

func newAnthropic(cfg Config, hc *http.Client, system []string, tools []Tool, user string) *anthropicChat {
	// Only this connection's key: never credentials, a base URL or headers the server's own environment happens to
	// hold (ANTHROPIC_AUTH_TOKEN, an `ant` profile, ANTHROPIC_BASE_URL…).
	opts := []option.RequestOption{option.WithoutEnvironmentDefaults(), option.WithAPIKey(cfg.Key), option.WithHTTPClient(hc),
		option.WithMaxRetries(2), option.WithRequestTimeout(2 * time.Minute)}
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}
	blocks := make([]anthropic.BetaTextBlockParam, len(system))
	for i, s := range system {
		blocks[i] = anthropic.BetaTextBlockParam{Text: s}
	}
	if len(blocks) > 0 {
		// Tools render before the system prompt, so this caches both: follow-up questions reread them for a tenth
		// of the price.
		blocks[len(blocks)-1].CacheControl = anthropic.NewBetaCacheControlEphemeralParam()
	}
	ts := make([]anthropic.BetaToolUnionParam, len(tools))
	for i, t := range tools {
		props, _ := t.Schema["properties"].(map[string]any)
		req, _ := t.Schema["required"].([]string)
		// Not strict: Anthropic compiles strict schemas into a grammar with a size limit, which a dozen report tools
		// exceed. The server validates every input instead and sends mistakes back for the model to correct.
		ts[i] = anthropic.BetaToolUnionParam{OfTool: &anthropic.BetaToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: anthropic.BetaToolInputSchemaParam{
				Properties:  props,
				Required:    req,
				ExtraFields: map[string]any{"additionalProperties": false},
			},
		}}
	}
	p := anthropic.BetaMessageNewParams{
		Model:     cfg.Model,
		MaxTokens: 16000,
		System:    blocks,
		Tools:     ts,
		Messages:  []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(user))},
	}
	if slices.Contains(fallbackModels, cfg.Model) {
		p.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		p.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}
	return &anthropicChat{client: anthropic.NewClient(opts...), params: p}
}

func (c *anthropicChat) Next(ctx context.Context) (Step, error) {
	resp, err := c.client.Beta.Messages.New(ctx, c.params)
	if err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) {
			return Step{}, explain(apiErr.StatusCode, apiErr.Message)
		}
		return Step{}, err
	}
	// The whole response goes back next turn, thinking blocks included, as the API expects.
	c.params.Messages = append(c.params.Messages, resp.ToParam())
	u := resp.Usage
	st := Step{
		InputTokens:  u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens,
		OutputTokens: u.OutputTokens,
		Refused:      resp.StopReason == anthropic.BetaStopReasonRefusal,
		Truncated:    resp.StopReason == anthropic.BetaStopReasonMaxTokens,
	}
	var text []string
	for _, block := range resp.Content {
		switch b := block.AsAny().(type) {
		case anthropic.BetaTextBlock:
			text = append(text, b.Text)
		case anthropic.BetaToolUseBlock:
			st.Calls = append(st.Calls, ToolCall{ID: b.ID, Name: b.Name, Input: []byte(b.JSON.Input.Raw())})
		}
	}
	st.Text = strings.TrimSpace(strings.Join(text, "\n\n"))
	if st.Refused {
		st.Calls = nil
	}
	return st, nil
}

func (c *anthropicChat) AddResults(results []ToolResult) {
	blocks := make([]anthropic.BetaContentBlockParamUnion, len(results))
	for i, r := range results {
		blocks[i] = anthropic.NewBetaToolResultBlock(r.CallID, r.Content, r.IsError)
	}
	c.params.Messages = append(c.params.Messages, anthropic.NewBetaUserMessage(blocks...))
}
