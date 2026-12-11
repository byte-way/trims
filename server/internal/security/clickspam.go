package security

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/byte-way/trims/server/internal/cache"

	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// Click Spam Detection
//
// Per-link rate limit: max 5 unique counts per IP per hour.
// Uses Redis sorted sets for efficient time-windowed counting:
//   Key: link:{shortCode}:clicks:{ip_hash}
//   TTL: 1 hour
//
// The sorted set stores timestamps as scores, allowing us to count
// clicks within the last hour by range query.

const (
	clickSpamMaxPerIPPerHour = 5
	clickSpamWindowDuration  = 1 * time.Hour
	clickSpamKeyPrefix       = "trims:clickspam:"
)

// ClickSpamResult represents the outcome of click spam analysis.
type ClickSpamResult struct {
	IsSpam      bool `json:"is_spam"`
	ClickCount  int  `json:"click_count"`
	MaxAllowed  int  `json:"max_allowed"`
	ShouldCount bool `json:"should_count"` // Whether this click should be counted in analytics
}

// CheckClickSpam checks if a click from a given IP on a given link is spam.
// Returns whether the click should be counted in analytics.
func CheckClickSpam(ctx context.Context, shortCode, ipHash string) ClickSpamResult {
	if cache.Client == nil {
		return ClickSpamResult{ShouldCount: true, MaxAllowed: clickSpamMaxPerIPPerHour}
	}

	key := clickSpamKey(shortCode, ipHash)
	now := time.Now()
	windowStart := now.Add(-clickSpamWindowDuration)

	rCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()

	// Remove expired entries (older than 1 hour)
	_ = cache.Client.ZRemRangeByScore(rCtx, key, "-inf",
		fmt.Sprintf("%d", windowStart.UnixMilli())).Err()

	// Count clicks in the current window
	count, err := cache.Client.ZCard(rCtx, key).Result()
	if err != nil {
		zap.L().Debug("click spam check failed", zap.Error(err))
		return ClickSpamResult{ShouldCount: true, MaxAllowed: clickSpamMaxPerIPPerHour}
	}

	result := ClickSpamResult{
		ClickCount:  int(count),
		MaxAllowed:  clickSpamMaxPerIPPerHour,
		ShouldCount: int(count) < clickSpamMaxPerIPPerHour,
	}

	if int(count) >= clickSpamMaxPerIPPerHour {
		result.IsSpam = true
	}

	return result
}

// RecordClickForSpamDetection records a click in the spam detection sorted set.
func RecordClickForSpamDetection(ctx context.Context, shortCode, ipHash string) {
	if cache.Client == nil || shortCode == "" || ipHash == "" {
		return
	}

	key := clickSpamKey(shortCode, ipHash)
	now := time.Now()

	rCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()

	pipe := cache.Client.Pipeline()
	// Add current timestamp as score, use timestamp+hash prefix as member for uniqueness
	member := fmt.Sprintf("%d:%s", now.UnixNano(), ipHash[:8])
	pipe.ZAdd(rCtx, key, redis.Z{Score: float64(now.UnixMilli()), Member: member})
	pipe.Expire(rCtx, key, clickSpamWindowDuration+time.Minute) // TTL slightly longer than window
	if _, err := pipe.Exec(rCtx); err != nil {
		zap.L().Debug("click spam recording failed", zap.Error(err))
	}
}

func clickSpamKey(shortCode, ipHash string) string {
	return fmt.Sprintf("%s%s:%s", clickSpamKeyPrefix, shortCode, ipHash)
}

// HashIPForSpam creates a consistent hash of an IP for spam detection keys.
func HashIPForSpam(ip, salt string) string {
	sum := sha256.Sum256([]byte(salt + ":" + ip))
	return hex.EncodeToString(sum[:])
}
