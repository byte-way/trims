package bio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// The Azure OpenAI transport.
//
// A sibling of anthropic.go behind the same Completer seam, so nothing in ai.go
// (the prompt, JSON extraction, validation, the repair loop) changes with the
// provider. Which provider is active is a deployment decision, not a code path.
//
// Caching is automatic here, not declared.
// Anthropic needs an explicit cache_control breakpoint. Azure caches the longest
// repeated prefix on its own for prompts past ~1024 tokens, so the only requirement is
// that the system message goes first and is byte-identical every time. It is:
// SystemPrompt is deterministic per phase and TestSystemPromptIsByteStable enforces it.
// The discount is reported back as prompt_tokens_details.cached_tokens.
//
// The Azure portal shows several different URLs for one resource: an Azure OpenAI
// endpoint, a Foundry project endpoint ending in /api/projects/<name>, sometimes one
// with an api-version query already attached. All of them identify the same host, and
// only the host matters for this call. Keeping whatever path was pasted is how
// you get a 404 that looks like a bad key, so the path is discarded and the one correct
// path is appended here.

// azureAPIPath is the v1 data-plane surface: version-less, so a working deployment does
// not break when a monthly api-version is retired.
const azureAPIPath = "/openai/v1/chat/completions"

var azureClient = &http.Client{Timeout: generationTimeout}

// AzureChatURL turns anything the portal displays for a resource into the chat
// completions URL.
//
// Exported so a startup check and a smoke test can report the resolved URL. A
// misconfigured endpoint is the most likely failure in this integration and the
// resolved value is the single most useful thing to be able to print.
func AzureChatURL(endpoint string) (string, error) {
	raw := strings.TrimSpace(endpoint)
	if raw == "" {
		return "", errors.New("no Azure OpenAI endpoint configured")
	}
	// A bare host is accepted because that is what people paste.
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("could not parse the Azure OpenAI endpoint: %w", err)
	}
	if u.Host == "" {
		return "", errors.New("the Azure OpenAI endpoint has no host")
	}
	// https only, and not negotiable: the API key travels in a request header, so a
	// plaintext scheme would put a live credential on the wire.
	if !strings.EqualFold(u.Scheme, "https") {
		return "", errors.New("the Azure OpenAI endpoint must use https")
	}
	// A Foundry project endpoint is project-scoped: models live beneath
	// /api/projects/<project>, and dropping that prefix turns a correct endpoint into a
	// 404 that reads like a bad key. So that one path segment pair is preserved and
	// everything after it is replaced. Every other pasted path (/openai/v1/responses,
	// a bare host, a trailing slash) carries no routing information and is discarded.
	prefix := ""
	const projects = "/api/projects/"
	if i := strings.Index(u.Path, projects); i >= 0 {
		name := u.Path[i+len(projects):]
		if slash := strings.Index(name, "/"); slash >= 0 {
			name = name[:slash]
		}
		if name != "" {
			prefix = projects + name
		}
	}
	return "https://" + u.Host + prefix + azureAPIPath, nil
}

// NewAzureOpenAICompleter builds the transport for an Azure OpenAI resource.
//
// Returns nil when the endpoint or key is missing or unusable, which keeps the AI half
// of the feature absent rather than broken: AIEnabled() reports the missing variable by
// name and runGeneration refuses before making a call. Same contract as the Anthropic
// constructor, so internal/app can pick one without special-casing failure.
func NewAzureOpenAICompleter(endpoint, apiKey string) Completer {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil
	}
	callURL, err := AzureChatURL(endpoint)
	if err != nil {
		return nil
	}
	return func(ctx context.Context, req CompletionRequest) (CompletionReply, error) {
		return azureCall(ctx, callURL, key, req)
	}
}

type azureMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type azureResponseFormat struct {
	Type string `json:"type"`
}

type azureRequest struct {
	Model    string         `json:"model"`
	Messages []azureMessage `json:"messages"`
	// max_completion_tokens, not max_tokens: the latter is deprecated and is rejected
	// outright by the reasoning models, which are exactly the ones somebody is most
	// likely to deploy today.
	MaxCompletionTokens int `json:"max_completion_tokens,omitempty"`
	// A pointer so it can be omitted rather than sent as zero. Reasoning models accept
	// only the default temperature and reject the field, and a hard-coded 0.4 would make
	// this integration fail on the newest deployments for a cosmetic reason.
	Temperature *float64 `json:"temperature,omitempty"`
	// The pipeline parses one JSON object. Asking the API to guarantee that removes the
	// fenced-block and prose-preamble failures at the source instead of relying on the
	// extractor to clean them up. The prompt already states "a single JSON object", which
	// is what json_object mode requires.
	ResponseFormat *azureResponseFormat `json:"response_format,omitempty"`
	// Omitted unless configured. See Config.AIReasoningEffort: reasoning tokens bill as
	// output, so on a reasoning deployment this is the difference between a page costing
	// cents and costing a multiple of that for no visible gain.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// A stable routing hint for the prompt cache.
	//
	// Caching keys off the prefix regardless, but requests carrying the same key are
	// routed consistently, which raises the hit rate on a fleet. Derived from the prompt
	// fingerprint rather than hard-coded, so the key changes exactly when the prefix
	// changes: editing the prompt cannot leave requests pointed at a stale cache entry.
	PromptCacheKey string `json:"prompt_cache_key,omitempty"`
}

type azureResponse struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content string `json:"content"`
			Refusal string `json:"refusal"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		// Raw because Azure returns this as a string in some failures and a number in
		// others. Decoding it into a string would fail the whole unmarshal and lose the
		// message, which is the only useful field here.
		Code json.RawMessage `json:"code"`
	} `json:"error"`
}

func azureCall(ctx context.Context, callURL, key string, in CompletionRequest) (CompletionReply, error) {
	if strings.TrimSpace(in.Model) == "" {
		// On Azure this is the deployment name, not a model family id.
		return CompletionReply{}, errors.New("no model deployment configured")
	}

	msgs := make([]azureMessage, 0, len(in.Turns)+1)
	if in.System != "" {
		// First, always. See the caching note at the top of this file.
		msgs = append(msgs, azureMessage{Role: "system", Content: in.System})
	}
	for _, t := range in.Turns {
		role := t.Role
		if role != "assistant" {
			role = "user"
		}
		msgs = append(msgs, azureMessage{Role: role, Content: t.Text})
	}
	if len(in.Turns) == 0 {
		return CompletionReply{}, errors.New("no turns to send")
	}

	// The caller's value wins. Generation asks for creative variety, editing asks for
	// precision, and both arrive through this one transport.
	temperature := 0.4
	if in.Temperature != nil {
		temperature = *in.Temperature
	}
	body := azureRequest{
		Model:               in.Model,
		Messages:            msgs,
		MaxCompletionTokens: in.MaxTokens,
		Temperature:         &temperature,
		ResponseFormat:      &azureResponseFormat{Type: "json_object"},
		ReasoningEffort:     AIReasoningEffort(),
		PromptCacheKey:      "trims-bio-" + PromptFingerprint(currentPhase),
	}

	reply, err := azurePost(ctx, callURL, key, body)

	// One retry with the unsupported knobs removed.
	//
	// Deployments differ in which optional parameters they accept, and the difference is
	// only discoverable from the 400. Retrying once without them is the difference between
	// "works on whatever the operator deployed" and "works on the models that existed when
	// this was written". Not a general retry: only for a parameter rejection, and only once.
	var provider *ErrAIProvider
	if err != nil && errors.As(err, &provider) && provider.Status == http.StatusBadRequest &&
		azureRejectedAParameter(provider.Message) {
		lower := strings.ToLower(provider.Message)
		body.Temperature = nil
		if strings.Contains(lower, "response_format") {
			body.ResponseFormat = nil
		}
		if strings.Contains(lower, "reasoning_effort") {
			body.ReasoningEffort = ""
		}
		if strings.Contains(lower, "prompt_cache_key") {
			body.PromptCacheKey = ""
		}
		return azurePost(ctx, callURL, key, body)
	}
	return reply, err
}

// azureRejectedAParameter reports whether a 400 is about an optional knob rather than
// about the request being wrong in a way a retry cannot fix.
func azureRejectedAParameter(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "temperature") ||
		strings.Contains(m, "response_format") ||
		strings.Contains(m, "reasoning_effort") ||
		strings.Contains(m, "prompt_cache_key")
}

func azurePost(ctx context.Context, callURL, key string, body azureRequest) (CompletionReply, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return CompletionReply{}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, callURL, bytes.NewReader(raw))
	if err != nil {
		return CompletionReply{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	// Azure's own header. Bearer works too, but only with an Entra token rather than a
	// resource key, and mixing those up is a 401 that reads like a bad key.
	httpReq.Header.Set("api-key", key)

	resp, err := azureClient.Do(httpReq)
	if err != nil {
		return CompletionReply{}, fmt.Errorf("could not reach the AI service: %w", err)
	}
	defer resp.Body.Close()

	payload, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return CompletionReply{}, err
	}

	var parsed azureResponse
	// Decoded before the status check so Azure's own message survives. "400" alone sends an
	// operator hunting; "DeploymentNotFound" tells them exactly what to fix.
	_ = json.Unmarshal(payload, &parsed)

	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(resp.Status)
		if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
			msg = parsed.Error.Message
		}
		// The key is in this request's headers. Only the status and the provider's message
		// are reported; the request body is never echoed.
		return CompletionReply{}, &ErrAIProvider{Status: resp.StatusCode, Message: msg}
	}

	out := CompletionReply{
		// Uncached input only, so this means the same thing as it does on the Anthropic
		// path: Azure's prompt_tokens is the total and includes the cached prefix, while
		// Anthropic reports cache reads separately. Subtracting keeps a mixed-provider
		// usage history comparable instead of double-counting the prefix.
		InputTokens:       maxInt(parsed.Usage.PromptTokens-parsed.Usage.PromptTokensDetails.CachedTokens, 0),
		OutputTokens:      parsed.Usage.CompletionTokens,
		CachedInputTokens: parsed.Usage.PromptTokensDetails.CachedTokens,
	}

	if len(parsed.Choices) == 0 {
		return out, errors.New("the AI service returned no choices")
	}
	choice := parsed.Choices[0]
	out.Text = choice.Message.Content

	// A refusal is a deliberate empty answer, not a transport failure. Named so the editor
	// shows why nothing was generated instead of "empty reply".
	if r := strings.TrimSpace(choice.Message.Refusal); r != "" {
		return out, fmt.Errorf("the model declined the request: %s", r)
	}
	switch choice.FinishReason {
	case "length":
		// Truncated JSON. Named here so the error points at the cause rather than at a
		// syntax error partway through a page.
		return out, errors.New("the page was too long to finish generating; try a shorter brief")
	case "content_filter":
		// Azure-specific and not retryable: the same brief will be filtered again.
		return out, errors.New("the brief was blocked by the Azure content filter; try rewording it")
	}
	if strings.TrimSpace(out.Text) == "" {
		return out, errors.New("the AI service returned an empty reply")
	}
	return out, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
