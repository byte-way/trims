package apiquota

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/db"
)

// DefaultLogRetentionDays is how long api_logs rows are kept.
//
// Nothing deleted these rows before, and each one could carry a full response
// body as JSONB, so the table grew in proportion to API success and never shrank.
// A month is enough for debugging an integration; billing totals live in
// api_usage_monthly, which is tiny and permanent.
const DefaultLogRetentionDays = 30

// LogRetentionDays reads API_LOG_RETENTION_DAYS, falling back to the default.
// 0 or negative disables pruning.
func LogRetentionDays() int {
	raw := strings.TrimSpace(os.Getenv("API_LOG_RETENTION_DAYS"))
	if raw == "" {
		return DefaultLogRetentionDays
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return DefaultLogRetentionDays
	}
	return n
}

// StartLogPruner deletes api_logs rows past the retention window, hourly.
//
// Deletes are batched and capped per pass so a large backlog is worked down over
// several runs instead of taking one long lock on the table.
func StartLogPruner(ctx context.Context) {
	days := LogRetentionDays()
	if days <= 0 {
		zap.L().Info("api_logs pruner disabled (API_LOG_RETENTION_DAYS <= 0)")
		return
	}
	go func() {
		// Small initial delay so startup isn't competing with migrations.
		timer := time.NewTimer(2 * time.Minute)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			pruneAPILogs(ctx, days)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func pruneAPILogs(ctx context.Context, days int) {
	if db.Pool == nil {
		return
	}
	const batch = 5000
	const maxBatchesPerPass = 20

	total := int64(0)
	for i := 0; i < maxBatchesPerPass; i++ {
		dbCtx, cancel := db.WithTimeout(ctx)
		tag, err := db.Pool.Exec(dbCtx, `
			DELETE FROM api_logs
			 WHERE ctid IN (
			     SELECT ctid FROM api_logs
			      WHERE created_at < NOW() - ($1 || ' days')::interval
			      LIMIT $2
			 )`, strconv.Itoa(days), batch)
		cancel()
		if err != nil {
			zap.L().Warn("api_logs prune failed", zap.Error(err))
			return
		}
		n := tag.RowsAffected()
		total += n
		if n < batch {
			break
		}
	}
	if total > 0 {
		zap.L().Info("pruned api_logs", zap.Int64("rows", total), zap.Int("retention_days", days))
	}
}
