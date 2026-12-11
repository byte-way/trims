package bio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// The Anthropic transport, the only provider-specific file in this package.
// Everything that decides output quality (the prompt, JSON extraction, validation,
// the repair loop) is in ai.go behind Completer, so a change of provider or model
// stays in this file.
//
// The system prefix is several thousand tokens of block catalogue and is
// byte-identical on every request. Sent as a cache_control block, it is billed at
// a fraction of the input rate after the first call. Sent plainly, it is billed in
// full every time, which costs more than the choice of model tier. So the prefix
// goes in `system` as a cacheable block and is never concatenated into the
// conversation.
//
// A cache write costs slightly more than an ordinary input token, so caching pays
// only when the prefix repeats. The prefix is fixed per phase, and
// TestSystemPromptIsByteStable keeps it that way.

const (
	anthropicURL     = "https://api.anthropic.com/v1/messages"
	anthropicVersion = "2023-06-01"
)

// generationTimeout bounds one model call.
//
// Generous compared with the rest of the product because this is a foreground request a
// user is waiting on, having asked for a page to be written. The editor shows
// progress; the alternative, timing out at the usual few seconds, would fail most
// generations on a slow day and look like a broken feature.
const generationTimeout = 120 * time.Second

// anthropicClient is shared so connections are reused across generations.
var anthropicClient = &http.Client{Timeout: generationTimeout}

// NewAnthropicCompleter builds the transport for a given API key.
//
// Returns nil when no key is configured, which is what makes the AI half of this feature
// absent rather than broken on a deployment without one: AIEnabled() already reports the
// missing key, and runGeneration refuses before making any call.
func NewAnthropicCompleter(apiKey string) Completer {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil
	}
	return func(ctx context.Context, req CompletionRequest) (CompletionReply, error) {
		return anthropicCall(ctx, key, req)
	}
}

// anthropicMessage is one turn in the wire format.
type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

type anthropicBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
	// CacheControl marks a cache breakpoint. Everything up to and including the marked
	// block is cached.
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

type anthropicCacheControl struct {
	Type string `json:"type"`
}

type anthropicRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens"`
	System    []anthropicBlock   `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
	// Temperature is low but not zero. Zero makes every page from a similar brief
	// identical, which is a poor look for a design tool; high values start inventing
	// facts the brief did not contain, which is the failure that matters most here.
	Temperature float64 `json:"temperature"`
}

type anthropicResponse struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason string `json:"stop_reason"`
	Usage      struct {
		InputTokens              int `json:"input_tokens"`
		OutputTokens             int `json:"output_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	} `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func anthropicCall(ctx context.Context, key string, in CompletionRequest) (CompletionReply, error) {
	if strings.TrimSpace(in.Model) == "" {
		return CompletionReply{}, errors.New("no model configured")
	}

	msgs := make([]anthropicMessage, 0, len(in.Turns))
	for _, t := range in.Turns {
		role := t.Role
		if role != "assistant" {
			role = "user"
		}
		msgs = append(msgs, anthropicMessage{
			Role:    role,
			Content: []anthropicBlock{{Type: "text", Text: t.Text}},
		})
	}
	if len(msgs) == 0 {
		return CompletionReply{}, errors.New("no turns to send")
	}

	body := anthropicRequest{
		Model:       in.Model,
		MaxTokens:   in.MaxTokens,
		Messages:    msgs,
		Temperature: 0.4,
	}
	if in.System != "" {
		body.System = []anthropicBlock{{
			Type: "text", Text: in.System,
			// The breakpoint. See the note at the top of this file.
			CacheControl: &anthropicCacheControl{Type: "ephemeral"},
		}}
	}

	raw, err := json.Marshal(body)
	if err != nil {
		return CompletionReply{}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, anthropicURL, bytes.NewReader(raw))
	if err != nil {
		return CompletionReply{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", key)
	httpReq.Header.Set("anthropic-version", anthropicVersion)

	resp, err := anthropicClient.Do(httpReq)
	if err != nil {
		return CompletionReply{}, fmt.Errorf("could not reach the AI service: %w", err)
	}
	defer resp.Body.Close()

	// Bounded read. A malformed or hostile response must not be allowed to consume
	// memory proportional to whatever the far end decides to send.
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return CompletionReply{}, err
	}

	var parsed anthropicResponse
	// Decoded before the status check so the provider's own error message can be
	// surfaced. "429" alone is not actionable; "rate limit exceeded" is.
	_ = json.Unmarshal(payload, &parsed)

	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(resp.Status)
		if parsed.Error != nil && parsed.Error.Message != "" {
			msg = parsed.Error.Message
		}
		// The API key is in this request's headers and must never reach a log line or a
		// user-facing message, so only the status and the provider's message are
		// reported and the request body is never echoed.
		return CompletionReply{}, &ErrAIProvider{Status: resp.StatusCode, Message: msg}
	}

	var text strings.Builder
	for _, c := range parsed.Content {
		if c.Type == "text" {
			text.WriteString(c.Text)
		}
	}
	out := CompletionReply{
		Text:         text.String(),
		InputTokens:  parsed.Usage.InputTokens + parsed.Usage.CacheCreationInputTokens,
		OutputTokens: parsed.Usage.OutputTokens,
		// Reported separately. A persistently zero value on a warm deployment is the
		// signal that the prefix has stopped being byte-stable and every request is
		// paying full price.
		CachedInputTokens: parsed.Usage.CacheReadInputTokens,
	}

	// A reply cut off at the token limit is a truncated JSON object. Named here rather
	// than left to the parser, so the message points at the cause instead of at a
	// syntax error partway through a page.
	if parsed.StopReason == "max_tokens" {
		return out, errors.New("the page was too long to finish generating; try a shorter brief")
	}
	if strings.TrimSpace(out.Text) == "" {
		return out, errors.New("the AI service returned an empty reply")
	}
	return out, nil
}

// ErrAIProvider is a non-200 from the provider.
type ErrAIProvider struct {
	Status  int
	Message string
}

func (e *ErrAIProvider) Error() string {
	return fmt.Sprintf("the AI service refused the request (%d): %s", e.Status, e.Message)
}

// Retryable reports whether trying again could plausibly help.
//
// Used by the handler to decide between "try again in a moment" and "this will not work
// until something changes". Retrying a 401 forever is how a misconfigured key turns into
// a bill and a support ticket instead of an error message.
func (e *ErrAIProvider) Retryable() bool {
	return e.Status == http.StatusTooManyRequests || e.Status >= 500
}
