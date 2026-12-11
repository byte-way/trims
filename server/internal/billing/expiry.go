package billing

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
)

// Subscriptions that ended, recorded as ended
//
// A workspace's plan is stored twice: subscriptions.{plan,status} and
// workspaces.plan. The feature gates read the first with the expiry rules
// applied (saas.GetWorkspacePlan), so access ended on time. Nothing rewrote
// the stored rows, though, so every screen that reads them (the admin
// overview, workspace list and user page, revenue, growth) kept reporting a
// plan that had ended as "Pro" and "active":
//
//   - a granted plan (promo code, operator override) past current_period_end;
//   - a past_due subscription past the dunning grace window;
//   - a Paddle subscription whose cancellation or renewal webhook never landed
//     (a delivery lost during a deploy, a wrong webhook secret for a while).
//
// ExpireEndedSubscriptions brings the stored rows in line. It runs from the
// maintenance workers every few minutes and once at startup, and is idempotent.

// expiryPaddleBatch caps the Paddle lookups per run, so a long webhook outage
// is worked off over a few runs instead of in one burst against the API.
const expiryPaddleBatch = 25

// expiryLocalCancelAfter is how long after the effective date a scheduled
// cancellation that never got its webhook is ended locally when Paddle cannot
// be asked. Paddle ends the subscription at that date; a day covers its retries.
const expiryLocalCancelAfter = 24 * time.Hour

// ExpireEndedSubscriptions records ended subscriptions as ended. Errors are
// returned for the worker log; each step runs even when another one failed.
func ExpireEndedSubscriptions(ctx context.Context) error {
	if db.Pool == nil {
		return nil
	}
	var errs []error

	if ids, err := expireGrantedPlans(ctx); err != nil {
		errs = append(errs, err)
	} else if len(ids) > 0 {
		logger.Info("subscription expiry: granted plans ended", zap.Int("workspaces", len(ids)))
	}

	if ids, err := downgradePastDueAfterGrace(ctx); err != nil {
		errs = append(errs, err)
	} else if len(ids) > 0 {
		logger.Info("subscription expiry: past_due beyond the grace window", zap.Int("workspaces", len(ids)))
	}

	if err := reconcileOverduePaddleSubscriptions(ctx); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// expireGrantedPlans marks a granted paid plan (no provider subscription) whose
// current_period_end has passed as expired, and returns its workspace to the
// free plan. Returns the workspaces it changed.
func expireGrantedPlans(ctx context.Context) ([]string, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		UPDATE subscriptions
		   SET status = 'expired', cancel_at_period_end = false, updated_at = NOW()
		 WHERE status IN ('active','trialing')
		   AND COALESCE(stripe_subscription_id,'') = ''
		   AND COALESCE(plan,'free') NOT IN ('free','basic')
		   AND current_period_end IS NOT NULL
		   AND current_period_end <= NOW()
		RETURNING workspace_id::text`)
	if err != nil {
		return nil, err
	}
	ids, err := scanIDs(rows)
	if err != nil {
		return nil, err
	}
	if len(ids) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE workspaces SET plan = 'basic', updated_at = NOW()
			 WHERE id = ANY($1::uuid[]) AND COALESCE(plan,'free') NOT IN ('free','basic')`, ids); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	for _, id := range ids {
		invalidateWorkspacePlanCache(ctx, id)
	}
	return ids, nil
}

// downgradePastDueAfterGrace returns a workspace to the free plan once its
// past_due subscription is beyond the dunning grace window (the point where
// the gates stop granting it). The status stays past_due: Paddle may still
// collect, and its subscription.updated then restores the plan.
func downgradePastDueAfterGrace(ctx context.Context) ([]string, error) {
	rows, err := db.Pool.Query(ctx, `
		UPDATE workspaces w
		   SET plan = 'basic', updated_at = NOW()
		  FROM subscriptions s
		 WHERE s.workspace_id = w.id
		   AND s.status = 'past_due'
		   AND ($1::int <= 0 OR (s.current_period_end IS NOT NULL
		                         AND s.current_period_end <= NOW() - make_interval(days => $1::int)))
		   AND COALESCE(w.plan,'free') NOT IN ('free','basic')
		RETURNING w.id::text`, saas.PastDueGraceDays())
	if err != nil {
		return nil, err
	}
	ids, err := scanIDs(rows)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		invalidateWorkspacePlanCache(ctx, id)
	}
	return ids, nil
}

// overduePaddleRow is a Paddle-backed subscription still recorded as live
// although its period has ended: either its scheduled cancellation took effect
// or a renewal should have moved the period on, and no webhook said which.
type overduePaddleRow struct {
	WorkspaceID    string
	SubscriptionID string
	CancelAtEnd    bool
	PeriodEnd      time.Time
}

// reconcileOverduePaddleSubscriptions asks Paddle for the current state of
// each overdue row and applies it. Without an API key, only a scheduled
// cancellation is ended (its date is known); a missed renewal is left alone,
// because ending a paying customer's plan on a guess is worse than a stale row.
// Rows are taken in random order, so a row Paddle cannot answer for never
// keeps the others waiting.
func reconcileOverduePaddleSubscriptions(ctx context.Context) error {
	rows, err := db.Pool.Query(ctx, `
		SELECT workspace_id::text, stripe_subscription_id, cancel_at_period_end, current_period_end
		  FROM subscriptions
		 WHERE stripe_subscription_id LIKE 'sub\_%'
		   AND status IN ('active','trialing')
		   AND current_period_end IS NOT NULL
		   AND ((cancel_at_period_end AND current_period_end <= NOW() - INTERVAL '1 hour')
		        OR current_period_end <= NOW() - INTERVAL '1 day')
		 ORDER BY random()
		 LIMIT $1`, expiryPaddleBatch)
	if err != nil {
		return err
	}
	var overdue []overduePaddleRow
	for rows.Next() {
		var r overduePaddleRow
		if err := rows.Scan(&r.WorkspaceID, &r.SubscriptionID, &r.CancelAtEnd, &r.PeriodEnd); err != nil {
			rows.Close()
			return err
		}
		overdue = append(overdue, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	apiConfigured := paddleAPIKey() != ""
	var errs []error
	var waiting, apiFailures int
	var firstAPIErr error
	for _, r := range overdue {
		if ctx.Err() != nil {
			break
		}
		var live *paddleEvent
		var apiErr error
		if apiConfigured {
			live, apiErr = fetchPaddleSubscription(ctx, r.SubscriptionID)
			if apiErr != nil {
				apiFailures++
				if firstAPIErr == nil {
					firstAPIErr = apiErr
				}
			}
		}
		action := overdueAction(live != nil, liveStatus(live), r.CancelAtEnd, r.PeriodEnd, time.Now())
		switch action {
		case "cancel":
			// Paddle says it ended (canceled or paused).
			if err := paddleCancelSubscription(ctx, live); err != nil {
				errs = append(errs, err)
				continue
			}
			logger.Info("subscription expiry: Paddle reports the subscription ended; webhook was missed",
				zap.String("workspace", r.WorkspaceID), zap.String("subscription", r.SubscriptionID),
				zap.String("status", live.Data.Status))
		case "update":
			// Paddle says it is still live: record its current period and plan.
			if live.customString("workspace_id") == "" {
				if live.Data.CustomData == nil {
					live.Data.CustomData = map[string]any{}
				}
				live.Data.CustomData["workspace_id"] = r.WorkspaceID
			}
			if err := paddleUpsertSubscription(ctx, live); err != nil {
				errs = append(errs, err)
				continue
			}
			logger.Info("subscription expiry: refreshed a live Paddle subscription from the API",
				zap.String("workspace", r.WorkspaceID), zap.String("subscription", r.SubscriptionID),
				zap.String("status", live.Data.Status))
		case "local-cancel":
			if err := endScheduledCancellationLocally(ctx, r); err != nil {
				errs = append(errs, err)
				continue
			}
			logger.Warn("subscription expiry: scheduled cancellation passed with no webhook; ended locally",
				zap.String("workspace", r.WorkspaceID), zap.String("subscription", r.SubscriptionID),
				zap.Time("effective_at", r.PeriodEnd), zap.Bool("api_configured", apiConfigured), zap.Error(apiErr))
		default:
			waiting++
		}
	}
	if apiFailures > 0 {
		// One line per run, not per row: a row Paddle cannot find would
		// otherwise log on every run for as long as it exists.
		logger.Warn("subscription expiry: could not read subscriptions from Paddle; will retry",
			zap.Int("failed", apiFailures), zap.Error(firstAPIErr))
	}
	if waiting > 0 && !apiConfigured {
		logger.Warn("subscription expiry: Paddle subscriptions are past their period end with no webhook; set PADDLE_API_KEY so they can be checked",
			zap.Int("subscriptions", waiting))
	}
	return errors.Join(errs...)
}

// overdueAction decides what to do with an overdue Paddle row:
//
//	"cancel"       Paddle answered and the subscription is canceled or paused
//	"update"       Paddle answered and it is still live
//	"local-cancel" Paddle could not be asked, a cancellation was scheduled for
//	               PeriodEnd, and that is more than expiryLocalCancelAfter ago
//	"skip"         wait for the webhook or the next run
func overdueAction(answered bool, status string, cancelAtEnd bool, periodEnd, now time.Time) string {
	if answered {
		switch status {
		case "canceled", "paused":
			return "cancel"
		case "active", "trialing", "past_due":
			return "update"
		}
		return "skip"
	}
	if cancelAtEnd && !periodEnd.IsZero() && now.Sub(periodEnd) >= expiryLocalCancelAfter {
		return "local-cancel"
	}
	return "skip"
}

func liveStatus(ev *paddleEvent) string {
	if ev == nil {
		return ""
	}
	return strings.TrimSpace(ev.Data.Status)
}

// fetchPaddleSubscription reads one subscription from the Paddle API. The
// response body has the same "data" shape as a webhook, so it decodes into a
// paddleEvent and goes through the same code as a delivery would.
func fetchPaddleSubscription(ctx context.Context, subscriptionID string) (*paddleEvent, error) {
	var ev paddleEvent
	if err := paddleRequest(ctx, http.MethodGet, "/subscriptions/"+url.PathEscape(subscriptionID), nil, &ev); err != nil {
		return nil, err
	}
	if ev.Data.ID != subscriptionID {
		return nil, errors.New("paddle returned a different subscription")
	}
	ev.EventType = "subscription.reconciled"
	return &ev, nil
}

// endScheduledCancellationLocally ends a scheduled cancellation whose date has
// passed, the same way the subscription.canceled webhook would.
func endScheduledCancellationLocally(ctx context.Context, r overduePaddleRow) error {
	tag, err := db.Pool.Exec(ctx, `
		UPDATE subscriptions
		   SET status = 'canceled', cancel_at_period_end = false, updated_at = NOW()
		 WHERE workspace_id = $1::uuid AND stripe_subscription_id = $2
		   AND status IN ('active','trialing') AND cancel_at_period_end`,
		r.WorkspaceID, r.SubscriptionID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	if _, err := db.Pool.Exec(ctx, `UPDATE workspaces SET plan = 'basic' WHERE id = $1::uuid`, r.WorkspaceID); err != nil {
		return err
	}
	invalidateWorkspacePlanCache(ctx, r.WorkspaceID)
	return nil
}

// paddleConfirmsEnded reports whether Paddle says this subscription is canceled
// or paused. False when Paddle is not configured or cannot be reached.
func paddleConfirmsEnded(ctx context.Context, subscriptionID string) bool {
	if paddleAPIKey() == "" || strings.TrimSpace(subscriptionID) == "" {
		return false
	}
	ev, err := fetchPaddleSubscription(ctx, subscriptionID)
	if err != nil {
		logger.Warn("paddle: could not confirm subscription status", zap.String("subscription", subscriptionID), zap.Error(err))
		return false
	}
	return !paddleLiveStatus(ev.Data.Status)
}

type idRows interface {
	Next() bool
	Scan(dest ...any) error
	Close()
	Err() error
}

func scanIDs(rows idRows) ([]string, error) {
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
