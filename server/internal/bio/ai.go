package bio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// AI page generation.
//
// The transport is injected.
// This file contains no HTTP. It asks a Completer for text and does the work that
// determines whether the feature is any good: building the prompt, extracting
// JSON from a reply that may not be pure JSON, validating it, and repairing it once.
//
// That split is deliberate rather than architectural taste. Every failure mode worth
// testing here (a fenced code block, prose before the object, a hallucinated block
// type, a javascript: URL, an unparseable reply, a repair that fixes it, a repair that
// does not) is reproducible with a fake Completer and no API key, no network and no
// spend. A pipeline that could only be exercised against a live model would be tested
// once by hand and never again.
//
// Nothing from the model is trusted.
// Model output is untrusted input: it is shaped by a brief a user wrote, and a brief can
// ask for anything. So the result of a generation is not "what the model said" but "what
// survived Validate". Failure returns the validator's own errors, and the raw reply is
// handed back to the caller for logging rather than stored.

// Completer performs one model call and returns the reply text.
//
// Narrow. Everything provider-specific (auth, retries, token accounting,
// streaming, the shape of the request body) lives behind this, so switching provider or
// model does not touch a line of the logic in this file.
type Completer func(ctx context.Context, req CompletionRequest) (CompletionReply, error)

// CompletionRequest is one call.
type CompletionRequest struct {
	// System is the cacheable prefix. Held separately from the turns because that is
	// exactly the boundary a provider's prompt cache is set on: mixing it into the
	// conversation would forfeit the discount on several thousand tokens per request.
	System string
	Model  string
	// Turns alternate user/assistant, oldest first. A repair is a third turn on the
	// same conversation rather than a fresh call, so the model can see what it got
	// wrong instead of starting over.
	Turns     []Turn
	MaxTokens int
	// Temperature overrides the transport's default when set.
	//
	// Generation and editing want different things from the same model. Designing a page
	// is a creative task where low temperature produces the same safe layout every time,
	// which is the "looks generated" complaint. Editing is a precision task where
	// variance is a bug. A pointer so a transport can tell "unset" from "0".
	Temperature *float64
}

// Turn is one message.
type Turn struct {
	Role string // "user" or "assistant"
	Text string
}

// CompletionReply is what came back.
type CompletionReply struct {
	Text         string
	InputTokens  int
	OutputTokens int
	// CachedInputTokens is reported separately when the provider tells us. Recorded
	// because the prompt cache is the dominant cost lever for this feature and a
	// -zero value is the signal that the prefix has stopped being stable.
	CachedInputTokens int
}

var (
	aiMu      sync.RWMutex
	completer Completer
)

// SetCompleter installs the model transport. Called at startup when a key is configured.
func SetCompleter(fn Completer) {
	aiMu.Lock()
	completer = fn
	aiMu.Unlock()
}

func currentCompleter() Completer {
	aiMu.RLock()
	defer aiMu.RUnlock()
	return completer
}

// ErrAIUnavailable reports that generation cannot run, with a reason naming what is
// missing so an operator reading the message can act on it.
type ErrAIUnavailable struct{ Reason string }

func (e *ErrAIUnavailable) Error() string { return "AI generation unavailable: " + e.Reason }

// GenerateRequest describes a page to create.
type GenerateRequest struct {
	Brief     string
	Archetype string
	PageTitle string
	// AssetIDs are the uploads the page may reference. Passed explicitly because the
	// prompt forbids inventing ids, so without this list the model cannot legitimately
	// use an image block at all.
	AssetIDs []string
}

// GenerateResult is a validated schema plus what it cost.
type GenerateResult struct {
	Schema *PageSchema
	Usage  Usage
	// Repaired records that the first reply failed validation and the second passed.
	// Surfaced so a rising repair rate is visible: it is the earliest signal that a
	// prompt change or a model change has degraded output.
	Repaired bool
	// PromptID is the prompt fingerprint, stored on the version this produces.
	PromptID string
}

// Usage totals a generation, including retries.
type Usage struct {
	InputTokens       int
	OutputTokens      int
	CachedInputTokens int
	Calls             int
}

func (u *Usage) add(r CompletionReply) {
	u.InputTokens += r.InputTokens
	u.OutputTokens += r.OutputTokens
	u.CachedInputTokens += r.CachedInputTokens
	u.Calls++
}

// GenerateSchema produces a validated page schema from a brief.
func GenerateSchema(ctx context.Context, in GenerateRequest) (*GenerateResult, error) {
	if strings.TrimSpace(in.Brief) == "" {
		return nil, errors.New("describe the page you want before generating")
	}
	return runGeneration(ctx, GenerateUserTurn(in))
}

// EditSchema applies a natural-language instruction to an existing page.
func EditSchema(ctx context.Context, current *PageSchema, instruction string) (*GenerateResult, error) {
	if current == nil {
		return nil, errors.New("no page to edit")
	}
	if strings.TrimSpace(instruction) == "" {
		return nil, errors.New("describe the change you want")
	}
	raw, err := json.Marshal(current)
	if err != nil {
		return nil, err
	}
	return runGeneration(ctx, EditUserTurn(string(raw), instruction))
}

// maxRepairs is one, on purpose.
//
// A second repair almost always fails the same way as the first: if the model did not
// understand a named path and message, repeating the request does not add information. It
// does add latency the user is sitting through and tokens they are paying for. So one
// retry, then report the validator's complaints, which are specific enough to act on.
const maxRepairs = 1

func runGeneration(ctx context.Context, userTurn string) (*GenerateResult, error) {
	if ok, reason := AIEnabled(); !ok {
		return nil, &ErrAIUnavailable{Reason: reason}
	}
	fn := currentCompleter()
	if fn == nil {
		return nil, &ErrAIUnavailable{Reason: "no model transport is configured on this server"}
	}

	cfg := current()
	maxTokens := cfg.AIMaxTokens
	if maxTokens <= 0 {
		maxTokens = 8192
	}

	// 0.9, not the transport's cautious default.
	//
	// Designing a page is the creative half of this feature, and a low temperature made
	// every brief converge on the same safe arrangement, which reads as a template engine
	// rather than a designer. High enough for genuine variety between pages, and the
	// validator plus the repair pass still guarantee the result is well formed.
	temperature := 0.9
	req := CompletionRequest{
		System:      SystemPrompt(currentPhase),
		Model:       AIModel(),
		Turns:       []Turn{{Role: "user", Text: userTurn}},
		MaxTokens:   maxTokens,
		Temperature: &temperature,
	}

	out := &GenerateResult{PromptID: PromptFingerprint(currentPhase)}

	for attempt := 0; ; attempt++ {
		reply, err := fn(ctx, req)
		if err != nil {
			// Wrapped so the tokens already spent survive the failure. On the first attempt
			// there are none, but a transport error during a repair discards a call the
			// provider has already billed, and an allowance that misses those is an
			// allowance a retry loop walks straight through.
			return nil, &ErrModelCallFailed{Err: err, Usage: out.Usage}
		}
		out.Usage.add(reply)

		schema, parseErr := ParseSchemaReply(reply.Text)
		var problems []ValidationError
		if parseErr != nil {
			// An unparseable reply is reported to the model in the same shape as a
			// validation failure, so there is one repair path rather than two.
			problems = []ValidationError{{Path: "response", Message: parseErr.Error()}}
		} else if err := schema.Validate(currentPhase); err != nil {
			var invalid *ErrInvalidSchema
			if errors.As(err, &invalid) {
				problems = invalid.Errors
			} else {
				problems = []ValidationError{{Path: "schema", Message: err.Error()}}
			}
		}

		if len(problems) == 0 {
			out.Schema = schema
			out.Repaired = attempt > 0
			return out, nil
		}
		if attempt >= maxRepairs {
			// The raw reply is not stored. It is returned inside the error for the
			// handler to log, because a rejected generation is the only artefact that
			// explains why, and it must not end up in a page row.
			return nil, &ErrGenerationRejected{Problems: problems, RawReply: reply.Text, Usage: out.Usage}
		}

		// Continue the same conversation: the failed reply stays in the history so the
		// model is correcting its own output rather than being asked afresh.
		req.Turns = append(req.Turns,
			Turn{Role: "assistant", Text: reply.Text},
			Turn{Role: "user", Text: RepairUserTurn(problems)},
		)
	}
}

// ErrGenerationRejected reports output that could not be made valid.
type ErrGenerationRejected struct {
	Problems []ValidationError
	// RawReply is for the server log, never for the user and never for the database.
	RawReply string
	Usage    Usage
}

func (e *ErrGenerationRejected) Error() string {
	parts := make([]string, 0, len(e.Problems))
	for _, p := range e.Problems {
		parts = append(parts, p.Path+": "+p.Message)
	}
	return "the generated page could not be used: " + strings.Join(parts, "; ")
}

// ErrModelCallFailed reports a transport or provider failure, carrying any spend so far.
//
// Unwraps to the underlying error, so the handler's existing checks for a deadline or an
// unavailable transport keep working: errors.Is and errors.As see straight through it.
type ErrModelCallFailed struct {
	Err   error
	Usage Usage
}

func (e *ErrModelCallFailed) Error() string { return e.Err.Error() }
func (e *ErrModelCallFailed) Unwrap() error { return e.Err }

// UsageFromError recovers the token spend from a failed generation.
//
// Exists so the generation log records what a failure cost. A failed call is still a billed
// call, and a cost report that only counts successes understates spend by exactly the amount
// nobody is watching.
func UsageFromError(err error) Usage {
	var rejected *ErrGenerationRejected
	if errors.As(err, &rejected) {
		return rejected.Usage
	}
	var failed *ErrModelCallFailed
	if errors.As(err, &failed) {
		return failed.Usage
	}
	return Usage{}
}

// Getting JSON out of a reply

// ParseSchemaReply extracts a page schema from a model reply.
//
// The prompt asks for bare JSON and the reply is usually bare JSON. "Usually" is the
// problem: models wrap output in ```json fences, or open with a sentence of
// explanation, often enough that treating those as failures would reject good pages for
// a cosmetic reason. So the tolerated shapes are exactly the ones that occur in practice:
//
//   - bare JSON
//   - a fenced block, with or without a language tag
//   - an object with leading and/or trailing prose
//
// Tolerance stops there. This does not repair malformed JSON or guess at truncated
// output: a reply cut off at the token limit is a real failure and must be reported as
// one, not turned into half a page.
func ParseSchemaReply(reply string) (*PageSchema, error) {
	body, err := extractJSONObject(reply)
	if err != nil {
		return nil, err
	}
	var s PageSchema
	dec := json.NewDecoder(strings.NewReader(body))
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("reply was not valid JSON: %w", err)
	}
	return &s, nil
}

// extractJSONObject finds the outermost JSON object in a string.
//
// Brace counting rather than the first "{" to the last "}", because a string value inside
// the schema can legitimately contain braces (a footer text with "{}" in it, or a
// gradient) and naive trimming would cut in the wrong place. Quote and escape state is
// tracked so a brace inside a string is not counted.
func extractJSONObject(reply string) (string, error) {
	s := strings.TrimSpace(reply)
	if s == "" {
		return "", errors.New("the model returned an empty reply")
	}

	// Strip a fence if the whole reply is one. Done before scanning so a fence
	// containing prose-looking text cannot confuse the scan.
	if strings.HasPrefix(s, "```") {
		if i := strings.Index(s, "\n"); i >= 0 {
			s = s[i+1:]
		}
		if j := strings.LastIndex(s, "```"); j >= 0 {
			s = s[:j]
		}
		s = strings.TrimSpace(s)
	}

	start := strings.IndexByte(s, '{')
	if start < 0 {
		return "", errors.New("the model's reply contained no JSON object")
	}

	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1], nil
			}
		}
	}
	// Unbalanced braces mean the reply stopped early, which is nearly always the output
	// token limit. Named explicitly because "invalid JSON" would send someone hunting
	// for a parser bug.
	return "", errors.New("the model's reply ended mid-object, which usually means it hit the output limit")
}
