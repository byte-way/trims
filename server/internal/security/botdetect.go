package security

import (
	"context"
	"fmt"
	"time"

	"github.com/byte-way/trims/server/internal/cache"

	"go.uber.org/zap"
)

// Bot Detection
//
// Enhanced bot detection using:
// 1. UA pattern matching (known bot signatures)
// 2. Rate-based detection: >10 clicks/min from same IP -> bot flag
// 3. No referrer + rapid sequential clicks
// 4. Headless browser fingerprints

// RecordClickForBotDetection increments the click counter for rate-based bot detection.
// ip is the visitor's salted hash (HashIPForSpam), not the raw address; see getIPClickRate.
func RecordClickForBotDetection(ctx context.Context, ip string) {
	if cache.Client == nil || ip == "" {
		return
	}

	key := fmt.Sprintf("trims:bot:rate:%s", ip)
	rCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()

	pipe := cache.Client.Pipeline()
	pipe.Incr(rCtx, key)
	pipe.Expire(rCtx, key, 60*time.Second)
	if _, err := pipe.Exec(rCtx); err != nil {
		zap.L().Debug("bot rate recording failed", zap.Error(err))
	}
}
