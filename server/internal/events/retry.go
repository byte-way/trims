package events

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/db"
)

// Retry queue
//
// A failed delivery is retried on the RetryDelays schedule. Pending retries
// live in a Redis sorted set (score = due time, unix seconds) when Redis is
// available, so they survive a restart and are picked up by whichever replica
// polls first (ZREM decides ownership, so each retry runs once). Without Redis
// the retry falls back to an in-process timer, which a restart drops.
//
// The webhook's URL/secret/receiver are re-read when the retry runs, so a URL
// fix or a disable in the meantime is honoured.

const (
	retryQueueKey     = "trims:webhook:retries"
	retryPollInterval = 20 * time.Second
	retryBatch        = 50
)

type pendingRetry struct {
	WorkspaceID string `json:"w"`
	ConfigID    string `json:"c"`
	Attempt     int    `json:"a"`
	Event       Event  `json:"e"`
}

var retryWorkerOnce sync.Once

// StartRetryWorker starts the Redis retry poller (idempotent). Dispatch calls
// it lazily; main may also call it at boot so retries queued before a restart
// resume without waiting for the next event.
func StartRetryWorker(ctx context.Context) {
	retryWorkerOnce.Do(func() {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					zap.L().Error("webhook retry worker panic", zap.Any("recover", r))
				}
			}()
			t := time.NewTicker(retryPollInterval)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					pollRetries()
				}
			}
		}()
	})
}

// ensureRetryWorker starts the poller once Redis is configured, so retries
// queued before a restart resume on the first dispatched event.
func ensureRetryWorker() {
	if cache.Client != nil {
		StartRetryWorker(context.Background())
	}
}

// scheduleRetry queues attempt `attempt` of the event after delay.
func scheduleRetry(workspaceID, configID string, event Event, attempt int, delay time.Duration) {
	// Delays shorter than the Redis poll interval (the 1s/5s/25s schedule) run
	// on an in-process timer: queuing them would delay a 1s retry by up to 20s.
	if delay >= retryPollInterval && cache.Client != nil && cache.IsAvailable() {
		p := pendingRetry{WorkspaceID: workspaceID, ConfigID: configID, Attempt: attempt, Event: event}
		if b, err := json.Marshal(p); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err = cache.Client.ZAdd(ctx, retryQueueKey, redis.Z{
				Score:  float64(time.Now().Add(delay).Unix()),
				Member: string(b),
			}).Err()
			cancel()
			if err == nil {
				StartRetryWorker(context.Background())
				return
			}
			zap.L().Warn("webhook retry: redis enqueue failed; using in-process timer", zap.Error(err))
		}
	}
	afterFunc(delay, func() { runRetry(workspaceID, configID, event, attempt) })
}

func pollRetries() {
	if cache.Client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	members, err := cache.Client.ZRangeByScore(ctx, retryQueueKey, &redis.ZRangeBy{
		Min:   "-inf",
		Max:   strconv.FormatInt(time.Now().Unix(), 10),
		Count: retryBatch,
	}).Result()
	if err != nil {
		return
	}
	for _, m := range members {
		// Only the replica whose ZREM removes the member runs the retry.
		n, err := cache.Client.ZRem(ctx, retryQueueKey, m).Result()
		if err != nil || n == 0 {
			continue
		}
		var p pendingRetry
		if json.Unmarshal([]byte(m), &p) != nil || p.ConfigID == "" {
			continue
		}
		go runRetry(p.WorkspaceID, p.ConfigID, p.Event, p.Attempt)
	}
}

// runRetry reloads the webhook config and performs the attempt. A webhook that
// was deleted, disabled or auto-disabled in the meantime is skipped.
func runRetry(workspaceID, configID string, event Event, attempt int) {
	if db.Pool == nil {
		return
	}
	ctx, cancel := db.WithTimeout(context.Background())
	var url, secret, receiver string
	// Bound to the workspace the retry was queued for, and subject to the same
	// workspace switch as a first attempt.
	err := db.Pool.QueryRow(ctx,
		`SELECT url, COALESCE(secret, ''), COALESCE(receiver, 'user')
		   FROM webhook_configs
		  WHERE id::text = $1 AND workspace_id::text = $2 AND enabled = TRUE AND disabled_at IS NULL
		    AND `+workspaceSendsWebhooksSQL,
		configID, workspaceID).Scan(&url, &secret, &receiver)
	cancel()
	if err != nil {
		return
	}
	deliverAttempt(workspaceID, configID, url, cryptobox.MaybeDecrypt(secret), IdentifyReceiver(url, receiver), event, attempt)
}
