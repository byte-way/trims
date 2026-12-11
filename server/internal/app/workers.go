package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/addelivery"
	"github.com/byte-way/trims/server/internal/anomaly"
	"github.com/byte-way/trims/server/internal/attribution"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/billing"
	"github.com/byte-way/trims/server/internal/bio"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/email"
	"github.com/byte-way/trims/server/internal/notifprefs"
	"go.uber.org/zap"
)

func startMaintenanceWorkers(parent context.Context, log *zap.Logger) context.CancelFunc {
	ctx, cancel := context.WithCancel(parent)
	run := func(name string, interval time.Duration, fn func(context.Context) error) {
		go func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					jobCtx, jobCancel := context.WithTimeout(ctx, 30*time.Second)
					if err := fn(jobCtx); err != nil && log != nil {
						log.Warn("background worker failed", zap.String("worker", name), zap.Error(err))
					}
					jobCancel()
				}
			}
		}()
	}
	run("expired-links", 15*time.Minute, expireLinksWorker)
	// Subscriptions that ended, recorded as ended: a granted plan past its end
	// date, past_due beyond the grace window, a Paddle subscription whose
	// cancellation or renewal webhook never arrived. The gates already stop
	// granting these; this keeps workspaces.plan and the status every screen
	// shows in line. Also run once at startup (below), so a deploy clears any
	// backlog immediately instead of a quarter of an hour later.
	run("subscription-expiry", 15*time.Minute, billing.ExpireEndedSubscriptions)
	go func() {
		startupCtx, startupCancel := context.WithTimeout(ctx, 60*time.Second)
		defer startupCancel()
		if err := billing.ExpireEndedSubscriptions(startupCtx); err != nil && log != nil {
			log.Warn("background worker failed",
				zap.String("worker", "subscription-expiry-startup"), zap.Error(err))
		}
	}()
	run("campaign-status", 30*time.Minute, campaignStatusWorker)
	// Emails of a message to all users (admin_broadcast_handlers.go). Sending
	// starts as soon as the message is written; this tick resumes one that a
	// restart or deploy interrupted, once its lease runs out.
	run("admin-broadcasts", 20*time.Second, adminBroadcastWorker)
	run("queued-reports", 1*time.Minute, reportWorker)
	run("traffic-spikes", 10*time.Minute, trafficSpikeWorker)
	run("session-cleanup", 1*time.Hour, sessionCleanupWorker)
	run("domain-verification", 30*time.Minute, domainVerificationWorker)
	run("link-health", 6*time.Hour, linkHealthWorker)
	run("weekly-summary", 24*time.Hour, weeklySummaryWorker)
	run("scheduled-reports", 1*time.Hour, scheduledReportsWorker)
	// Ad-platform conversion delivery (Meta CAPI, ...). Reuses this harness rather
	// than owning its own goroutine: deliveries are durable rows retried on a
	// schedule, which is exactly what this ticker provides. 30s so a transient
	// ad-platform failure recovers quickly without hammering.
	run("ad-delivery", 30*time.Second, func(ctx context.Context) error {
		return addelivery.RunOnce(ctx, logger)
	})
	// Ad-spend sync (Meta Insights -> ad_spend), so campaign ROI is computed from a
	// real, self-updating cost instead of a typed budget. Hourly: spend numbers move
	// slowly and Meta rate-limits the Insights API, so there is nothing to gain from
	// polling faster. Each run re-pulls a trailing window and upserts.
	run("ad-spend-sync", 1*time.Hour, func(ctx context.Context) error {
		return addelivery.SyncOnce(ctx, logger)
	})
	// Multi-touch attribution ledger. Builds each conversion's click path in the
	// background.
	//
	// Derived data, non-critical: if this stops, conversions still record,
	// revenue still totals, campaign ROI still computes and ad delivery still fires:
	// only the multi-touch reports go stale. Nothing in the ingestion path waits on it.
	// Five minutes because a marketer reading an attribution report does not need it to
	// reflect the last thirty seconds.
	run("attribution-builder", 5*time.Minute, func(ctx context.Context) error {
		return attribution.RunOnce(ctx, logger)
	})
	// Anomaly detection over yesterday's complete day.
	//
	// Six-hourly rather than daily so a workspace in any timezone sees its alert
	// reasonably soon after its own day closes; the upsert on (workspace, metric, day)
	// makes the repeat runs idempotent, and re-running preserves acknowledgements.
	run("anomaly-detection", 6*time.Hour, func(ctx context.Context) error {
		return anomaly.RunOnce(ctx, logger)
	})
	// Monthly partitions for bio_page_events, created three months ahead.
	//
	// The interval is twelve hours, which means a process that restarts on the 1st of a month
	// could spend half a day writing into the default partition before the first tick. Every
	// other worker here is idempotent catch-up work where that does not matter; this one has a
	// deadline. So it runs once at startup as well.
	//
	// Migration 066 has a DEFAULT partition, so a missed month cannot fail an insert. What it
	// does instead is collapse the partitioning: those events share one table, the
	// per-month pruning is gone, and the analytics queries start scanning all of history.
	// Nothing reports it, which is why the job checks the default partition's row count and
	// warns when it is not empty.
	run("bio-partitions", 12*time.Hour, bioPartitionWorker)
	// Email flow steps that have fallen due.
	//
	// One minute, because the unit of scheduling a creator can express is hours and a minute
	// of lateness is invisible against that. Faster would only mean more empty polls.
	//
	// Returns immediately when no email provider is configured, so on a deployment without
	// one this is a no-op rather than an error every minute. Enrolments still accumulate, and
	// the sequence starts flowing the day a key is added.
	run("bio-email-flows", 1*time.Minute, bioEmailFlowWorker)
	if bio.Enabled() {
		go func() {
			startupCtx, startupCancel := context.WithTimeout(ctx, 30*time.Second)
			defer startupCancel()
			if err := bioPartitionWorker(startupCtx); err != nil && log != nil {
				log.Warn("background worker failed",
					zap.String("worker", "bio-partitions-startup"), zap.Error(err))
			}
		}()
	}
	return cancel
}

// bioEmailFlowWorker sends the email-flow steps that are due.
//
// Logged at info only when it did something. A worker that logs on every empty run
// buries the runs that mattered, and this one runs 1,440 times a day.
func bioEmailFlowWorker(ctx context.Context) error {
	if !bio.Enabled() || db.Pool == nil {
		return nil
	}
	res, err := bio.RunFlowsOnce(ctx)
	if res != nil && (res.Sent > 0 || res.Failed > 0 || res.Skipped > 0) && logger != nil {
		logger.Info("bio email flows",
			zap.Int("considered", res.Considered),
			zap.Int("sent", res.Sent),
			zap.Int("skipped", res.Skipped),
			zap.Int("failed", res.Failed),
			zap.Int("completed", res.Completed))
	}
	return err
}

// bioPartitionWorker keeps bio_page_events partitioned ahead of time.
//
// A non-empty default partition is logged at WARN with its row count, because it means this
// worker was not running when those events arrived. It is the only signal that the lapse
// happened: inserts kept succeeding and queries kept returning correct answers the whole time.
func bioPartitionWorker(ctx context.Context) error {
	if !bio.Enabled() || db.Pool == nil {
		return nil
	}
	created, defaultRows, err := bio.EnsurePartitions(ctx)
	if defaultRows > 0 && logger != nil {
		logger.Warn("bio_page_events default partition is not empty; partition creation has "+
			"lapsed and those events are outside the monthly layout",
			zap.Int64("rows", defaultRows))
	}
	if logger != nil {
		logger.Debug("bio partitions ensured", zap.Int("months_present", created))
	}
	return err
}

// weeklySummaryWorker sends a once-a-week in-app digest to each workspace whose
// members have the Weekly Summary toggle on. It runs daily but only fires for a
// workspace when 7+ days have passed since its last digest (tracked in
// workspaces.last_weekly_summary_at), so restarts don't cause duplicate or
// missed digests. NotifyWorkspace handles the per-member preference gating.
func weeklySummaryWorker(ctx context.Context) error {
	// Ensure the tracking column exists (idempotent).
	if _, err := db.Pool.Exec(ctx,
		`ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS last_weekly_summary_at TIMESTAMPTZ`); err != nil {
		return err
	}

	rows, err := db.Pool.Query(ctx, `
		SELECT id::text FROM workspaces
		WHERE deleted_at IS NULL
		  AND (last_weekly_summary_at IS NULL OR last_weekly_summary_at < NOW() - INTERVAL '7 days')`)
	if err != nil {
		return err
	}
	var wsIDs []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			wsIDs = append(wsIDs, id)
		}
	}
	rows.Close()

	for _, wsID := range wsIDs {
		var links, clicks int
		_ = db.Pool.QueryRow(ctx,
			`SELECT COUNT(*) FROM links WHERE workspace_id = $1::uuid AND deleted_at IS NULL AND created_at >= NOW() - INTERVAL '7 days'`,
			wsID).Scan(&links)
		_ = db.Pool.QueryRow(ctx,
			`SELECT COUNT(*) FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code
			 WHERE l.workspace_id = $1::uuid AND ae.created_at >= NOW() - INTERVAL '7 days'`,
			wsID).Scan(&clicks)

		body := fmt.Sprintf("This week: %d new link(s) and %d click(s).", links, clicks)
		notifprefs.NotifyWorkspace(ctx, wsID, "weeklySummary", "weekly_summary",
			"Your weekly summary", body, "/analytics")

		_, _ = db.Pool.Exec(ctx,
			`UPDATE workspaces SET last_weekly_summary_at = NOW() WHERE id = $1::uuid`, wsID)
	}
	return nil
}

func expireLinksWorker(ctx context.Context) error {
	_, err := db.Pool.Exec(ctx, `UPDATE links SET status = 'expired', updated_at = NOW() WHERE expires_at IS NOT NULL AND expires_at < NOW() AND deleted_at IS NULL AND status != 'expired'`)
	return err
}

func reportWorker(ctx context.Context) error {
	_, err := db.Pool.Exec(ctx, `UPDATE reports SET status = 'ready', generated_at = NOW(), updated_at = NOW(), file_url = COALESCE(file_url, '/api/reports/' || id::text || '/download') WHERE status IN ('queued','generating') AND deleted_at IS NULL`)
	return err
}

// fmtThousands formats an int with comma group separators (e.g. 12345 -> "12,345").
func fmtThousands(n int) string {
	s := strconv.Itoa(n)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var out []byte
	for i := 0; i < len(s); i++ {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, s[i])
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

// emailReportTo builds a report's summary from its own workspace links and
// emails a link (plus headline stats) to the recipient via the configured
// provider (Brevo/Resend). Best-effort: failures are logged, not fatal.
func emailReportTo(reportID, wsID, name, dateRange, toEmail string) {
	if auth.EmailSender == nil || strings.TrimSpace(toEmail) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	since, rangeLabel := reportRangeToSince(dateRange)
	// Scope comes from the stored report so the email covers exactly what the
	// download covers, including a campaign scope.
	params := map[string]any{}
	var paramsStr string
	if db.Pool.QueryRow(ctx, `SELECT COALESCE(parameters,'{}')::text FROM reports WHERE id = $1`, reportID).Scan(&paramsStr) == nil {
		_ = json.Unmarshal([]byte(paramsStr), &params)
	}
	codes, err := reportShortCodes(ctx, wsID, params)
	if err != nil {
		// Never fall back to the whole workspace, and never mail a report of zeros
		// that reads as "no traffic".
		if logger != nil {
			logger.Warn("report email skipped: scope unavailable", zap.Error(err), zap.String("report", reportID))
		}
		return
	}
	since, _ = clampReportSince(ctx, "", wsID, since)
	data := buildReportData(ctx, wsID, codes, since)
	applyReportMetrics(&data, reportMetricSet(params))

	// The app origin, not the API origin. web/src/middleware.ts proxies this path, so
	// the emailed "Open full report" button stays on the brand domain; a raw API
	// hostname in an email reads like a third-party redirect.
	//
	// PUBLIC_APP_ORIGIN, with PUBLIC_API_ORIGIN as a fallback. Setting
	// PUBLIC_APP_ORIGIN to the API host points the link at the API directly with no
	// code change.
	//
	// The link opens the frontend report page (FRONTEND_URL + /reports?open=<id>):
	// the authenticated API download cannot be opened from an inbox without a
	// session.
	openURL := reportOpenURL(reportID)

	// Headline metrics for the email body (guarded so we never show empty ones).
	metrics := []email.Metric{
		{Label: "Total clicks", Value: fmtThousands(data.TotalClicks)},
		{Label: "Unique visitors", Value: fmtThousands(data.UniqueVisitors)},
	}
	if data.LinkCount > 0 {
		metrics = append(metrics, email.Metric{Label: "Links tracked", Value: fmtThousands(data.LinkCount)})
	}
	if len(data.Countries) > 0 && data.Countries[0].Label != "" {
		metrics = append(metrics, email.Metric{Label: "Top country", Value: data.Countries[0].Label})
	}

	if data.Revenue > 0 {
		metrics = append(metrics, email.Metric{Label: "Revenue (" + strings.ToUpper(data.Currency) + ")", Value: formatMoney(data.Revenue, data.Currency)})
	}

	// One email per recipient, each with its own signed unsubscribe link. Stored
	// lists can predate recipient validation, so they are filtered and capped here
	// too (reportRecipientsForSend).
	recipients, skipped := reportRecipientsForSend(toEmail)
	if skipped > 0 && logger != nil {
		logger.Warn("report email: recipients skipped (invalid or over the cap)",
			zap.String("report", reportID), zap.Int("skipped", skipped), zap.Int("cap", maxReportRecipients))
	}
	for _, to := range recipients {
		if err := auth.EmailSender.SendReportWithUnsubscribe(ctx, to, name, rangeLabel, metrics, openURL,
			reportUnsubscribeURL(reportID, to)); err != nil {
			if logger != nil {
				logger.Warn("send report email failed", zap.Error(err), zap.String("report", reportID))
			}
		}
	}
}

// scheduledReportsWorker emails recurring reports on their cadence. Runs hourly;
// a report is "due" once its cadence has elapsed since last_run_at (NULL = never
// run, so it sends on the first tick after creation). last_run_at is stamped
// regardless of send outcome so a bad address can't wedge it into resending.
func scheduledReportsWorker(ctx context.Context) error {
	if _, err := db.Pool.Exec(ctx, `ALTER TABLE reports ADD COLUMN IF NOT EXISTS last_run_at TIMESTAMPTZ`); err != nil {
		return err
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT id::text, workspace_id::text, name, COALESCE(parameters,'{}')::text
		FROM reports
		WHERE deleted_at IS NULL
		  AND parameters->>'schedule' IN ('daily','weekly','monthly')
		  AND COALESCE(NULLIF(parameters->>'email',''), '') <> ''
		  AND (
		    (parameters->>'schedule' = 'daily'   AND (last_run_at IS NULL OR last_run_at < NOW() - INTERVAL '1 day')) OR
		    (parameters->>'schedule' = 'weekly'  AND (last_run_at IS NULL OR last_run_at < NOW() - INTERVAL '7 days')) OR
		    (parameters->>'schedule' = 'monthly' AND (last_run_at IS NULL OR last_run_at < NOW() - INTERVAL '1 month'))
		  )
		ORDER BY last_run_at ASC NULLS FIRST
		LIMIT 20`)
	if err != nil {
		return err
	}
	type dueReport struct{ id, ws, name, params string }
	var list []dueReport
	for rows.Next() {
		var d dueReport
		if rows.Scan(&d.id, &d.ws, &d.name, &d.params) == nil {
			list = append(list, d)
		}
	}
	rows.Close()

	for _, d := range list {
		var p map[string]any
		_ = json.Unmarshal([]byte(d.params), &p)
		toEmail, _ := p["email"].(string)
		dr, _ := p["date_range"].(string)
		emailReportTo(d.id, d.ws, d.name, dr, toEmail)
		_, _ = db.Pool.Exec(ctx,
			`UPDATE reports SET last_run_at = NOW(), generated_at = NOW(), status = 'ready', updated_at = NOW() WHERE id = $1`, d.id)
	}
	return nil
}

func trafficSpikeWorker(ctx context.Context) error {
	// The analytics_summary table is optional (populated by the analytics
	// pipeline when enabled). Skip if it hasn't been provisioned so
	// this maintenance job doesn't log a failure on every tick.
	var exists bool
	if err := db.Pool.QueryRow(ctx, `SELECT to_regclass('public.analytics_summary') IS NOT NULL`).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return nil
	}
	_, err := db.Pool.Exec(ctx, `
		UPDATE analytics_summary 
		SET traffic_spike_detected = false, spike_magnitude = NULL, spike_start_time = NULL, updated_at = NOW()
		WHERE spike_start_time IS NOT NULL AND spike_start_time < NOW() - INTERVAL '1 hour'
	`)
	return err
}

func sessionCleanupWorker(ctx context.Context) error {
	result, err := db.Pool.Exec(ctx, `DELETE FROM auth_refresh_tokens WHERE expires_at < NOW()`)
	if err != nil {
		return err
	}
	logger.Info("Session cleanup complete", zap.Int64("deleted", result.RowsAffected()))
	return nil
}

func domainVerificationWorker(ctx context.Context) error {
	rows, err := db.Pool.Query(ctx,
		`SELECT id, domain, verification_token, workspace_id FROM domains
		 WHERE verified = false AND deleted_at IS NULL
		   AND created_at > NOW() - INTERVAL '7 days'`)
	if err != nil {
		return err
	}
	defer rows.Close()

	// verification_token is nullable, so it must be scanned into a pointer.
	// Scanning NULL into a plain string failed, and because that error was
	// discarded d.token stayed "", which then matched an empty TXT record.
	type domRow struct {
		id, domain, wsID string
		token            *string
	}
	var doms []domRow
	for rows.Next() {
		var d domRow
		if err := rows.Scan(&d.id, &d.domain, &d.token, &d.wsID); err != nil {
			rows.Close()
			return fmt.Errorf("domain verification: scan candidate: %w", err)
		}
		// A domain with no token can never be verified this way.
		if d.token == nil || strings.TrimSpace(*d.token) == "" {
			continue
		}
		doms = append(doms, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("domain verification: iterate candidates: %w", err)
	}
	rows.Close()

	for _, d := range doms {
		// Honour cancellation: this loop sleeps 200ms per domain, so a large batch
		// outlives the job deadline and every later query fails.
		if err := ctx.Err(); err != nil {
			logger.Warn("domain verification: stopping early", zap.Error(err))
			return nil
		}
		txts, err := net.LookupTXT("_trims-verify." + d.domain)
		if err != nil {
			continue
		}
		for _, t := range txts {
			if t != *d.token {
				continue
			}
			// Don't auto-verify if another workspace already claimed this domain. A DB
			// error fails closed, so it cannot allow a duplicate verified domain.
			var claimed int
			if cErr := db.Pool.QueryRow(ctx,
				`SELECT COUNT(*) FROM domains WHERE lower(domain) = lower($1) AND verified = true AND deleted_at IS NULL AND id <> $2`,
				d.domain, d.id).Scan(&claimed); cErr != nil {
				logger.Warn("domain verification: claim check failed",
					zap.String("domain", d.domain), zap.Error(cErr))
				break
			}
			if claimed > 0 {
				break
			}
			// Only log and notify once the write succeeded, so nobody is told a domain
			// was verified when it was not.
			if _, uErr := db.Pool.Exec(ctx,
				`UPDATE domains SET verified = true, verified_at = NOW() WHERE id = $1`,
				d.id); uErr != nil {
				logger.Warn("domain verification: persist failed",
					zap.String("domain", d.domain), zap.Error(uErr))
				break
			}
			invalidateDomainCache(d.domain)
			// Pref-gated, per-user in-app notification. (The previous direct
			// insert wrote to a non-existent `type` column and had no user_id,
			// so it failed and never surfaced in anyone's bell.)
			notifprefs.NotifyWorkspace(ctx, d.wsID, "domainVerified", "domain_verified",
				"Domain verified",
				fmt.Sprintf("%s has been verified and is ready to use.", d.domain),
				"/settings/domains")
			logger.Info("Domain auto-verified", zap.String("domain", d.domain))
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}

func linkHealthWorker(ctx context.Context) error {
	// A query error fails the run; it must not look like "all links healthy,
	// nothing to do".
	rows, err := db.Pool.Query(ctx,
		`SELECT id::text, COALESCE(destination_url, original_url), user_id::text, workspace_id::text
		 FROM links WHERE deleted_at IS NULL AND status = 'active'
		   AND (last_health_check IS NULL OR last_health_check < NOW() - INTERVAL '24 hours')
		 LIMIT 500`)
	if err != nil {
		return fmt.Errorf("link health: query candidates: %w", err)
	}

	// user_id and workspace_id are nullable (anonymous links carry no user), so
	// they must be scanned into pointers. Scanning NULL into a plain string
	// failed, and because that error was discarded the ids came out empty and the
	// notification insert below failed on the uuid cast.
	type lr struct {
		id, url string
		uid     *string
		wsid    *string
	}
	var links []lr
	for rows.Next() {
		var l lr
		if err := rows.Scan(&l.id, &l.url, &l.uid, &l.wsid); err != nil {
			rows.Close()
			return fmt.Errorf("link health: scan candidate: %w", err)
		}
		links = append(links, l)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("link health: iterate candidates: %w", err)
	}
	rows.Close()

	for _, l := range links {
		// Honour cancellation: the loop sleeps 100ms per link across up to 500 links
		// (50s), longer than the 30s job deadline.
		if err := ctx.Err(); err != nil {
			logger.Warn("link health: stopping early", zap.Error(err), zap.Int("checked", len(links)))
			return nil
		}

		// NewRequestWithContext returns a nil request when the URL cannot be parsed.
		// The worker has no recover(), so dereferencing it would let one malformed
		// destination_url row crash the server every cycle.
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodHead, l.url, nil)
		if reqErr != nil {
			logger.Warn("link health: unparseable destination",
				zap.String("link_id", l.id), zap.Error(reqErr))
			if _, err := db.Pool.Exec(ctx,
				`UPDATE links SET last_health_check=NOW(), health_status='broken', health_status_code=0 WHERE id::text=$1`,
				l.id); err != nil {
				logger.Warn("link health: mark unparseable", zap.String("link_id", l.id), zap.Error(err))
			}
			continue
		}
		req.Header.Set("User-Agent", "TRIMSHealthBot/1.0")
		statusCode := 0
		if resp, err := linkHealthClient.Do(req); err == nil {
			statusCode = resp.StatusCode
			resp.Body.Close()
		}
		isHealthy := statusCode >= 200 && statusCode < 400
		healthStr := "healthy"
		if !isHealthy {
			healthStr = "broken"
		}
		if _, err := db.Pool.Exec(ctx,
			`UPDATE links SET last_health_check=NOW(), health_status=$2, health_status_code=$3 WHERE id::text=$1`,
			l.id, healthStr, statusCode); err != nil {
			logger.Warn("link health: record status", zap.String("link_id", l.id), zap.Error(err))
		}
		// Only notify when we know who to notify; a NULL user/workspace (anonymous
		// link) has no inbox.
		if !isHealthy && l.uid != nil && l.wsid != nil {
			if _, err := db.Pool.Exec(ctx,
				`INSERT INTO notifications (id,user_id,workspace_id,notification_type,title,body,href,created_at)
				 VALUES (gen_random_uuid(),$1::uuid,$2::uuid,'link_health','Broken link detected',$3,'/links',NOW())`,
				*l.uid, *l.wsid,
				fmt.Sprintf("A link is returning HTTP %d. The destination may be down.", statusCode)); err != nil {
				logger.Warn("link health: notify", zap.String("link_id", l.id), zap.Error(err))
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}
