package app

import (
	"context"
	"net/http"
	"time"

	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/security"
)

// Analytics Click Queue (enriched, batched)

var clickQueue *analytics.ClickQueue

func enqueueAnalytics(shortCode string, r *http.Request, botFilterEnabled ...bool) {
	if clickQueue != nil {
		clickQueue.EnqueueFromRequest(shortCode, getClientIP(r), r, botFilterEnabled...)
	}
}

// enqueueAnalyticsWithSecurity records analytics with bot, VPN, and click-spam detection.
// botFilterEnabled (optional, defaults true) controls whether bot traffic on this
// link is excluded from analytics; when false, bot clicks are counted as normal.
func enqueueAnalyticsWithSecurity(shortCode string, r *http.Request, botFilterEnabled ...bool) {
	// Extract everything we need from the request synchronously: r must not be
	// touched once the handler returns.
	ip := getClientIP(r)

	// Enqueue analytics now (non-blocking channel send). The click is always
	// recorded; the spam flag below is informational and never gated it.
	enqueueAnalytics(shortCode, r, botFilterEnabled...)

	// Bot- and spam-detection each do several Redis round-trips. They don't
	// affect the redirect, so run them off the hot path with a detached context
	// this keeps the redirect response as fast as possible.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		ipHash := security.HashIPForSpam(ip, cfg.IPSalt)
		// The salted hash, not the raw address: the bot counter is a Redis key,
		// and the spam counter beside it already avoided storing raw IPs.
		security.RecordClickForBotDetection(ctx, ipHash)
		if security.CheckClickSpam(ctx, shortCode, ipHash).ShouldCount {
			security.RecordClickForSpamDetection(ctx, shortCode, ipHash)
		}
	}()
}
