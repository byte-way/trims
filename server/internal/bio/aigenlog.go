package bio

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// The AI generation log records every attempt, failures included. It shows what a
// workspace's AI usage costs, why a generation failed (the raw reply is kept on the
// attempt, never on a page row), and whether output quality is changing, since a
// rising repair rate shows here first.
//
// It is also the quota ledger: the daily allowance counts rows here, not AI-sourced
// page versions. A failed call the provider still billed writes a row and no
// version, so counting versions would let a user whose brief keeps failing spend
// without limit.
//
// Logging never fails the request. LogGeneration returns an error for the caller to
// log, and the caller ignores it. If this table stops accepting writes, the
// allowance stops counting, so a sustained insert failure here is a spend incident.

// GenerationType records which button produced the call.
const (
	GenerationFull = "full"
	GenerationEdit = "edit"
)

// GenerationLog is one AI attempt.
type GenerationLog struct {
	WorkspaceID string
	PageID      string
	// VersionID is the version the result was saved as, or "" when nothing was saved.
	VersionID string

	// UserPrompt is the brief or the instruction, whichever produced the call.
	//
	// Stored because a bad generation is nearly always a bad prompt, and without the words
	// that produced it there is nothing to look at. Truncated: this is an audit row, not an
	// archive, and a pasted novel does not become more diagnostic at 40KB.
	UserPrompt string
	Archetype  string
	AssetIDs   []string
	Type       string

	Model             string
	InputTokens       int
	OutputTokens      int
	CachedInputTokens int
	LatencyMS         int
	PromptID          string
	Repaired          bool

	Success bool
	// ErrorMessage is the failure, including the validator's own complaints.
	ErrorMessage string
	// Schema is stored only on success, and only so a version can be compared against what
	// the model returned before any later hand edits.
	Schema *PageSchema
}

// Bounds on stored text.
//
// A generation log row is read by a human debugging one case. Anything longer than this is
// not more useful, and this table gets a row per attempt across every workspace.
const (
	maxLoggedPrompt = 4000
	maxLoggedError  = 2000
)

// LogGeneration records one AI attempt.
//
// The returned error is for the caller's own log. It must never be surfaced to the user or
// used to fail the request; see the note above.
func LogGeneration(ctx context.Context, in GenerationLog) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	if strings.TrimSpace(in.WorkspaceID) == "" {
		return errors.New("workspace is required")
	}

	typ := in.Type
	if typ != GenerationFull && typ != GenerationEdit {
		// The column has a CHECK constraint, and a rejected insert here would look like a
		// database fault rather than a caller passing a value that was never allowed.
		typ = GenerationFull
	}

	var schemaJSON []byte
	if in.Success && in.Schema != nil {
		if b, err := json.Marshal(in.Schema); err == nil {
			schemaJSON = b
		}
	}

	// asset_ids is UUID[], so a value that is not a UUID would abort the insert. Filtered
	// rather than passed through: this list arrives from a request body.
	assets := make([]string, 0, len(in.AssetIDs))
	for _, id := range in.AssetIDs {
		if looksLikeUUID(id) {
			assets = append(assets, id)
		}
	}

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO bio_ai_generations (
			workspace_id, page_id, version_id,
			user_prompt, archetype, asset_ids, generation_type,
			model, input_tokens, output_tokens, cached_input_tokens, latency_ms,
			prompt_id, repaired, success, error_message, schema_json
		) VALUES (
			$1::uuid, NULLIF($2,'')::uuid, NULLIF($3,'')::uuid,
			$4, NULLIF($5,''), $6::uuid[], $7,
			$8, $9, $10, $11, $12,
			NULLIF($13,''), $14, $15, NULLIF($16,''), $17
		)
	`,
		in.WorkspaceID, in.PageID, in.VersionID,
		truncate(in.UserPrompt, maxLoggedPrompt), in.Archetype, assets, typ,
		in.Model, in.InputTokens, in.OutputTokens, in.CachedInputTokens, in.LatencyMS,
		in.PromptID, in.Repaired, in.Success, truncate(in.ErrorMessage, maxLoggedError), schemaJSON,
	)
	return err
}

// looksLikeUUID is a shape check, not a parse.
//
// The value is going into a uuid[] cast, so anything malformed aborts the whole insert and
// takes the audit row with it. Cheaper than importing a parser for a filter.
func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}

// Cost reporting

// AIUsageSummary is a workspace's AI consumption over a window.
type AIUsageSummary struct {
	Generations int64 `json:"generations"`
	// Failed counts attempts that produced nothing usable. These still cost tokens, which is
	// why they are reported next to the successes rather than filtered out.
	Failed   int64 `json:"failed"`
	Repaired int64 `json:"repaired"`

	InputTokens       int64 `json:"inputTokens"`
	OutputTokens      int64 `json:"outputTokens"`
	CachedInputTokens int64 `json:"cachedInputTokens"`

	// CacheHitRate is cached input as a percentage of all input.
	//
	// The one number that says whether the prompt cache is working. The system prompt is
	// built byte-stable specifically so this is high; a collapse here means the cacheable
	// prefix has started varying and every request is paying full rate for several thousand
	// tokens. Nothing else in the product would report that.
	CacheHitRate float64 `json:"cacheHitRate"`

	MedianLatencyMS int `json:"medianLatencyMs"`
}

// AIUsage summarises a workspace's generation log.
func AIUsage(ctx context.Context, workspaceID string, days int) (*AIUsageSummary, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if days <= 0 || days > 730 {
		days = 30
	}
	out := &AIUsageSummary{}
	var median *float64
	err := db.Pool.QueryRow(ctx, `
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE NOT success),
		       COUNT(*) FILTER (WHERE repaired),
		       COALESCE(SUM(input_tokens), 0),
		       COALESCE(SUM(output_tokens), 0),
		       COALESCE(SUM(cached_input_tokens), 0),
		       PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY latency_ms)
		  FROM bio_ai_generations
		 WHERE workspace_id = $1::uuid
		   AND created_at > NOW() - make_interval(days => $2)
	`, workspaceID, days).Scan(
		&out.Generations, &out.Failed, &out.Repaired,
		&out.InputTokens, &out.OutputTokens, &out.CachedInputTokens, &median,
	)
	if err != nil {
		return nil, err
	}
	// Median, not mean. One eight-second outlier drags a mean somewhere nobody experienced,
	// and latency is being read to answer "what does this feel like".
	if median != nil {
		out.MedianLatencyMS = int(*median)
	}
	// Cached input is a subset of input_tokens as providers report it, so the denominator is
	// input alone. Dividing by input+cached would understate the hit rate and make a working
	// cache look broken.
	if out.InputTokens > 0 {
		out.CacheHitRate = (float64(out.CachedInputTokens) / float64(out.InputTokens)) * 100
	}
	return out, nil
}

// Latency helper

// SinceMS returns elapsed milliseconds, for the latency column.
//
// A helper rather than an inline expression at each call site so every logged latency measures
// the same span: the whole generation including repairs, which is what the user waited.
func SinceMS(start time.Time) int {
	ms := time.Since(start).Milliseconds()
	if ms < 0 {
		return 0
	}
	if ms > 1<<31-1 {
		return 1<<31 - 1
	}
	return int(ms)
}
