package bio

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The AI generation log.
//
// This table is three things at once, and each one has a failure mode worth a test:
//
//   * the quota ledger, so a failed-but-billed attempt must consume an allowance slot
//   * the cost report, so a failure's token spend must be recorded, not dropped
//   * the debug trail, so the raw error and the prompt must survive
//
// The first matters most: counting only delivered page versions would let a brief the model
// keeps mishandling cost tokens and consume nothing.

func logGenPage(t *testing.T, h *harness, slug string) string {
	t.Helper()
	page, err := CreatePage(context.Background(), CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: slug, Title: slug,
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	return page.ID
}

func TestPGGenerationLogRecordsSuccessAndFailure(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := logGenPage(t, h, "genlog")

	schema := DefaultSchema("Logged")
	if err := LogGeneration(ctx, GenerationLog{
		WorkspaceID: h.ws, PageID: pageID, Type: GenerationFull,
		UserPrompt: "a page for a potter in Jaipur",
		Archetype:  "creator",
		Model:      "claude-test", PromptID: "abc123",
		InputTokens: 4000, OutputTokens: 900, CachedInputTokens: 3800,
		LatencyMS: 1400, Success: true, Schema: &schema,
	}); err != nil {
		t.Fatalf("LogGeneration success: %v", err)
	}

	if err := LogGeneration(ctx, GenerationLog{
		WorkspaceID: h.ws, PageID: pageID, Type: GenerationEdit,
		UserPrompt:  "make it neon",
		Model:       "claude-test",
		InputTokens: 4100, OutputTokens: 300, CachedInputTokens: 3800,
		LatencyMS: 900, Success: false,
		ErrorMessage: "sections[2].type: unknown block type carousel",
	}); err != nil {
		t.Fatalf("LogGeneration failure: %v", err)
	}

	var total, failed int
	var prompt, errMsg string
	var schemaPresent bool
	if err := h.pool.QueryRow(ctx, `
		SELECT COUNT(*), COUNT(*) FILTER (WHERE NOT success)
		  FROM bio_ai_generations WHERE workspace_id = $1::uuid
	`, h.ws).Scan(&total, &failed); err != nil {
		t.Fatalf("count: %v", err)
	}
	if total != 2 || failed != 1 {
		t.Fatalf("total=%d failed=%d, want 2 and 1", total, failed)
	}

	// The failure row must keep what explains it.
	if err := h.pool.QueryRow(ctx, `
		SELECT user_prompt, COALESCE(error_message,''), schema_json IS NOT NULL
		  FROM bio_ai_generations WHERE NOT success AND workspace_id = $1::uuid
	`, h.ws).Scan(&prompt, &errMsg, &schemaPresent); err != nil {
		t.Fatalf("read failure row: %v", err)
	}
	if prompt != "make it neon" {
		t.Errorf("the prompt that caused the failure was not stored: %q", prompt)
	}
	if !strings.Contains(errMsg, "carousel") {
		t.Errorf("the validator's own complaint was not stored: %q", errMsg)
	}
	if schemaPresent {
		t.Error("a failed generation stored a schema; there was no valid schema to store")
	}

	// The success row must carry the cost fields the allowance was sized against.
	var in, out, cached, latency int
	var promptID string
	if err := h.pool.QueryRow(ctx, `
		SELECT input_tokens, output_tokens, cached_input_tokens, latency_ms, COALESCE(prompt_id,'')
		  FROM bio_ai_generations WHERE success AND workspace_id = $1::uuid
	`, h.ws).Scan(&in, &out, &cached, &latency, &promptID); err != nil {
		t.Fatalf("read success row: %v", err)
	}
	if in != 4000 || out != 900 || cached != 3800 || latency != 1400 {
		t.Errorf("cost fields = in:%d out:%d cached:%d latency:%d; without these the daily "+
			"allowance is a number nobody can audit", in, out, cached, latency)
	}
	if promptID != "abc123" {
		t.Errorf("prompt_id = %q; without it a drop in output quality cannot be traced to a "+
			"prompt change, which is the only reason the fingerprint is computed", promptID)
	}
}

// The allowance must count attempts, so a billed call that produced nothing still consumes one.
// Counting AI-sourced page versions would let two failed validations write no version, cost
// real tokens, and consume no allowance.
func TestPGAllowanceCountsFailedAttempts(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := logGenPage(t, h, "quota")

	for i := 0; i < 3; i++ {
		if err := LogGeneration(ctx, GenerationLog{
			WorkspaceID: h.ws, PageID: pageID, Type: GenerationFull,
			UserPrompt: "attempt", Model: "claude-test",
			Success: false, ErrorMessage: "rejected twice",
		}); err != nil {
			t.Fatalf("LogGeneration: %v", err)
		}
	}

	used, err := AIGenerationsUsed(ctx, h.ws)
	if err != nil {
		t.Fatalf("AIGenerationsUsed: %v", err)
	}
	if used != 3 {
		t.Fatalf("used = %d after three failed attempts, want 3. Counting only delivered "+
			"versions lets a brief the model keeps mishandling spend tokens without limit.", used)
	}

	// And the allowance refuses once the count is reached.
	ent := Entitlements{Plan: "test", AIGenerationsPerDay: 3}
	if err := checkAIQuota(ctx, h.ws, ent); err == nil {
		t.Error("the allowance did not refuse at its limit")
	}
	ent.AIGenerationsPerDay = 4
	if err := checkAIQuota(ctx, h.ws, ent); err != nil {
		t.Errorf("the allowance refused below its limit: %v", err)
	}
}

// Old rows must fall out of the rolling window, or an allowance never recovers.
func TestPGAllowanceWindowIsRolling(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := logGenPage(t, h, "rolling")

	if err := LogGeneration(ctx, GenerationLog{
		WorkspaceID: h.ws, PageID: pageID, Type: GenerationFull,
		UserPrompt: "old", Model: "claude-test", Success: true,
	}); err != nil {
		t.Fatalf("LogGeneration: %v", err)
	}
	// Backdate past the window.
	if _, err := h.pool.Exec(ctx,
		`UPDATE bio_ai_generations SET created_at = NOW() - INTERVAL '25 hours'
		  WHERE workspace_id = $1::uuid`, h.ws); err != nil {
		t.Fatalf("backdate: %v", err)
	}

	used, err := AIGenerationsUsed(ctx, h.ws)
	if err != nil {
		t.Fatalf("AIGenerationsUsed: %v", err)
	}
	if used != 0 {
		t.Errorf("used = %d for a generation 25 hours old; the allowance never recovers", used)
	}
}

// The cost report is what makes per-workspace AI spend attributable at all.
func TestPGAIUsageSummary(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := logGenPage(t, h, "usage")

	rows := []GenerationLog{
		{Success: true, InputTokens: 4000, CachedInputTokens: 3800, OutputTokens: 800, LatencyMS: 1000},
		{Success: true, InputTokens: 4000, CachedInputTokens: 3800, OutputTokens: 900, LatencyMS: 2000, Repaired: true},
		{Success: false, InputTokens: 4000, CachedInputTokens: 3800, OutputTokens: 100, LatencyMS: 3000},
	}
	for _, r := range rows {
		r.WorkspaceID, r.PageID, r.Type, r.Model = h.ws, pageID, GenerationFull, "claude-test"
		r.UserPrompt = "x"
		if err := LogGeneration(ctx, r); err != nil {
			t.Fatalf("LogGeneration: %v", err)
		}
	}

	sum, err := AIUsage(ctx, h.ws, 30)
	if err != nil {
		t.Fatalf("AIUsage: %v", err)
	}
	if sum.Generations != 3 || sum.Failed != 1 || sum.Repaired != 1 {
		t.Errorf("generations=%d failed=%d repaired=%d, want 3/1/1",
			sum.Generations, sum.Failed, sum.Repaired)
	}
	if sum.InputTokens != 12000 || sum.OutputTokens != 1800 || sum.CachedInputTokens != 11400 {
		t.Errorf("tokens in=%d out=%d cached=%d; the failed attempt's spend must be included, "+
			"or the report understates cost by exactly the amount nobody is watching",
			sum.InputTokens, sum.OutputTokens, sum.CachedInputTokens)
	}
	// 11400 of 12000 input tokens were cache reads.
	if sum.CacheHitRate < 94 || sum.CacheHitRate > 96 {
		t.Errorf("cacheHitRate = %.1f%%, want about 95%%. This is the only number that reports "+
			"whether the byte-stable prompt prefix is still being cached.", sum.CacheHitRate)
	}
	// Median of 1000, 2000, 3000.
	if sum.MedianLatencyMS != 2000 {
		t.Errorf("medianLatencyMs = %d, want 2000", sum.MedianLatencyMS)
	}
}

// asset_ids is a uuid[] column, so a malformed id would abort the insert and take the audit
// row with it. The list arrives from a request body, so it is filtered rather than trusted.
func TestPGGenerationLogSurvivesBadAssetIDs(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := logGenPage(t, h, "assets")

	real := "44444444-4444-4444-4444-444444444444"
	if err := LogGeneration(ctx, GenerationLog{
		WorkspaceID: h.ws, PageID: pageID, Type: GenerationFull,
		UserPrompt: "x", Model: "claude-test", Success: true,
		AssetIDs: []string{real, "not-a-uuid", "", "'; DROP TABLE bio_pages; --"},
	}); err != nil {
		t.Fatalf("a malformed asset id destroyed the audit row: %v", err)
	}

	var ids []string
	if err := h.pool.QueryRow(ctx,
		`SELECT asset_ids::text[] FROM bio_ai_generations WHERE workspace_id = $1::uuid`,
		h.ws).Scan(&ids); err != nil {
		t.Fatalf("read asset_ids: %v", err)
	}
	if len(ids) != 1 || ids[0] != real {
		t.Errorf("asset_ids = %v, want just the valid one", ids)
	}
}

// An over-long prompt must be truncated, not rejected. This table gets a row per attempt
// across every workspace, and a pasted novel is not more diagnostic at 40KB.
func TestPGGenerationLogTruncatesLongText(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := logGenPage(t, h, "longtext")

	if err := LogGeneration(ctx, GenerationLog{
		WorkspaceID: h.ws, PageID: pageID, Type: GenerationFull,
		UserPrompt: strings.Repeat("x", 40000), Model: "claude-test",
		Success: false, ErrorMessage: strings.Repeat("e", 40000),
	}); err != nil {
		t.Fatalf("LogGeneration: %v", err)
	}
	var promptLen, errLen int
	if err := h.pool.QueryRow(ctx,
		`SELECT length(user_prompt), length(COALESCE(error_message,''))
		   FROM bio_ai_generations WHERE workspace_id = $1::uuid`, h.ws).Scan(&promptLen, &errLen); err != nil {
		t.Fatalf("read lengths: %v", err)
	}
	if promptLen > maxLoggedPrompt || errLen > maxLoggedError {
		t.Errorf("stored lengths prompt=%d error=%d exceed the caps %d/%d",
			promptLen, errLen, maxLoggedPrompt, maxLoggedError)
	}
}

// A workspace must never see another's generations. This table holds raw prompts, which are
// the most sensitive thing on this surface.
func TestPGGenerationLogIsWorkspaceScoped(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := logGenPage(t, h, "scoped")

	if err := LogGeneration(ctx, GenerationLog{
		WorkspaceID: h.ws, PageID: pageID, Type: GenerationFull,
		UserPrompt: "confidential brief", Model: "claude-test", Success: true,
	}); err != nil {
		t.Fatalf("LogGeneration: %v", err)
	}

	used, err := AIGenerationsUsed(ctx, h.other)
	if err != nil {
		t.Fatalf("AIGenerationsUsed(other): %v", err)
	}
	if used != 0 {
		t.Errorf("another workspace's generation counted against %q", h.other)
	}
	sum, err := AIUsage(ctx, h.other, 30)
	if err != nil {
		t.Fatalf("AIUsage(other): %v", err)
	}
	if sum.Generations != 0 {
		t.Error("another workspace's generations appear in this workspace's cost report")
	}

	// The owning workspace does see it, so the assertions above are not passing
	// because the write failed.
	if own, _ := AIGenerationsUsed(ctx, h.ws); own != 1 {
		t.Fatalf("CONTROL FAILED: the owning workspace sees %d generations, want 1", own)
	}
}

// Partitions

// The generated partition name must match the convention migration 066 hard-coded, or the job
// creates a second parallel set of partitions and splits the data.
func TestPartitionNameMatchesTheMigrationConvention(t *testing.T) {
	cases := map[string]time.Time{
		"bio_page_events_2026_08": time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC),
		"bio_page_events_2026_12": time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC),
		"bio_page_events_2027_01": time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	for want, at := range cases {
		if got := PartitionNameFor(at); got != want {
			t.Errorf("PartitionNameFor(%s) = %q, want %q", at.Format(time.RFC3339), got, want)
		}
	}
	// A local-time input must still land in the UTC month, because the partition key is
	// compared in UTC. Late on the last day of a month is exactly where this goes wrong.
	lateIST := time.Date(2026, 9, 1, 2, 30, 0, 0, time.FixedZone("IST", 5*3600+1800))
	if got := PartitionNameFor(lateIST); got != "bio_page_events_2026_08" {
		t.Errorf("a timestamp that is September locally but August in UTC produced %q; the "+
			"partition key is compared in UTC", got)
	}
}

func TestPGEnsurePartitionsCreatesMonthsAhead(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	created, defaultRows, err := EnsurePartitions(ctx)
	if err != nil {
		t.Fatalf("EnsurePartitions: %v", err)
	}
	if defaultRows != 0 {
		t.Errorf("the default partition already holds %d rows in a fresh schema", defaultRows)
	}
	// The current month plus three ahead must all exist. The migration hard-codes months up
	// to 2026-12, so on a fresh schema some of these already existed and some did not; either
	// way all four must be present afterwards.
	if created < partitionMonthsAhead+1 {
		t.Errorf("only %d partitions exist from this month onwards, want at least %d",
			created, partitionMonthsAhead+1)
	}

	now := time.Now().UTC()
	for i := 0; i <= partitionMonthsAhead; i++ {
		name := PartitionNameFor(now.AddDate(0, i, 0))
		var exists bool
		if err := h.pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM pg_class WHERE relname = $1)`, name).Scan(&exists); err != nil {
			t.Fatalf("check %s: %v", name, err)
		}
		if !exists {
			t.Errorf("partition %s was not created", name)
		}
	}

	// Idempotent: a second run must not fail, and must not create duplicates.
	if _, _, err := EnsurePartitions(ctx); err != nil {
		t.Errorf("a second run failed, so two instances running this concurrently would "+
			"log errors forever: %v", err)
	}
}

// An event written for a future month must land in a real partition rather than the default.
// That is what the job is for, and this assertion proves it works.
func TestPGFutureEventsAvoidTheDefaultPartition(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	if _, _, err := EnsurePartitions(ctx); err != nil {
		t.Fatalf("EnsurePartitions: %v", err)
	}

	pageID := logGenPage(t, h, "partevt")
	// Two months out: beyond the migration's hard-coded range once time has moved on, and
	// within the job's three-month horizon.
	future := time.Now().UTC().AddDate(0, 2, 5)
	if _, err := h.pool.Exec(ctx, `
		INSERT INTO bio_page_events (page_id, workspace_id, event_type, created_at)
		VALUES ($1::uuid, $2::uuid, 'page_view', $3)
	`, pageID, h.ws, future); err != nil {
		t.Fatalf("insert future event: %v", err)
	}

	var inDefault int64
	if err := h.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM bio_page_events_default`).Scan(&inDefault); err != nil {
		t.Fatalf("count default: %v", err)
	}
	if inDefault != 0 {
		t.Errorf("%d events landed in the default partition. Inserts still succeed and queries "+
			"still return correct answers, so nothing else would report this — the monthly "+
			"layout has simply stopped applying.", inDefault)
	}

	// The row really was written, so a zero default count is not just an empty table.
	var total int64
	h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bio_page_events`).Scan(&total)
	if total != 1 {
		t.Fatalf("CONTROL FAILED: %d events in the table, want 1", total)
	}
}
