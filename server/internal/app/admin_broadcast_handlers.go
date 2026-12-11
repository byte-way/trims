package app

// One message from the operator console to every user.
//
//	GET  /api/admin/broadcasts        audience counts, limits, recent messages (any operator)
//	POST /api/admin/broadcasts        send one (superadmin + fresh 2FA step-up)
//	POST /api/admin/broadcasts/stop   stop the emails of a message still sending (superadmin)
//
// Who gets it:
//
//   - website notification: every account whose email is not banned, inserted in
//     one statement when the message is sent;
//   - email: every such account with a verified address, sent in the background
//     by adminBroadcastWorker, one email per person. Unverified addresses may not
//     belong to the account holder, and mail to them bounces, which hurts the
//     delivery of everyone's sign-in email.
//
// Security model, on top of the rules for messaging one user
// (admin_message_handlers.go):
//
//   - one email broadcast sending at a time (a partial unique index), and at most
//     adminBroadcastsPerDay messages a day;
//   - at most adminBroadcastMaxEmails() emails per message. The email provider's
//     daily quota is shared with sign-in and password-reset mail, and one
//     announcement must not use it up;
//   - each email is its own send to one address, so nobody sees anyone else's;
//   - the security alert address is told about every message, and the audit log
//     keeps its full text.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/email"
)

const (
	adminBroadcastsPerDay = 5

	// adminBroadcastDefaultMaxEmails leaves a third of a free Brevo plan's 300
	// emails a day for sign-in, verification and password-reset mail.
	adminBroadcastDefaultMaxEmails = 200

	adminBroadcastBatch      = 25
	adminBroadcastPause      = 200 * time.Millisecond
	adminBroadcastLease      = 2 * time.Minute
	adminBroadcastFailStreak = 5

	adminBroadcastProviderError = "The email provider refused one or more emails. Details are in the server log."
)

// adminBroadcastNotifyAudience is the FROM/WHERE of the accounts a message goes
// to as a website notification: everyone whose email is not banned.
const adminBroadcastNotifyAudience = `
	FROM users u
	WHERE NOT EXISTS (SELECT 1 FROM banned_emails be WHERE be.email = lower(COALESCE(u.email, '')))`

// adminBroadcastEmailAudience narrows that to accounts with a verified address.
const adminBroadcastEmailAudience = adminBroadcastNotifyAudience + `
	  AND u.email_verified
	  AND COALESCE(u.email, '') <> ''`

// adminBroadcastMaxEmails is the most emails one message may send:
// ADMIN_BROADCAST_MAX_EMAILS when set to a positive number, otherwise the default.
func adminBroadcastMaxEmails() int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("ADMIN_BROADCAST_MAX_EMAILS"))); err == nil && v > 0 {
		return v
	}
	return adminBroadcastDefaultMaxEmails
}

func adminBroadcastsHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		adminBroadcastsList(w, r)
	case http.MethodPost:
		if !requirePlatformRoleAtLeast(w, role, "superadmin") {
			return
		}
		if !requireStepUp(w, r, actorID) {
			return
		}
		adminBroadcastCreate(w, r, actorID)
	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

func adminBroadcastsList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var users, emailable, today int
	if err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) `+adminBroadcastNotifyAudience).Scan(&users); err != nil {
		logger.Error("admin broadcasts: count users", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	if err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) `+adminBroadcastEmailAudience).Scan(&emailable); err != nil {
		logger.Error("admin broadcasts: count emailable users", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM admin_broadcasts WHERE created_at > NOW() - INTERVAL '24 hours'`).Scan(&today); err != nil {
		logger.Error("admin broadcasts: count today", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}

	rows, err := db.Pool.Query(ctx, `
		SELECT id::text, created_by_email, subject, message, send_email, send_notification, status,
		       email_recipients, emails_sent, emails_failed, notifications_created, last_error,
		       created_at, finished_at
		  FROM admin_broadcasts
		 ORDER BY created_at DESC
		 LIMIT 20`)
	if err != nil {
		logger.Error("admin broadcasts: list", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, by, subject, message, status, lastErr string
		var sendEmail, sendNotification bool
		var recipients, sent, failed, notified int
		var createdAt time.Time
		var finishedAt *time.Time
		if err := rows.Scan(&id, &by, &subject, &message, &sendEmail, &sendNotification, &status,
			&recipients, &sent, &failed, &notified, &lastErr, &createdAt, &finishedAt); err != nil {
			logger.Error("admin broadcasts: scan", zap.Error(err))
			errorResponse(w, "Database error", 500)
			return
		}
		item := map[string]any{
			"id": id, "sentBy": by, "subject": subject, "message": message,
			"sendEmail": sendEmail, "sendNotification": sendNotification, "status": status,
			"emailRecipients": recipients, "emailsSent": sent, "emailsFailed": failed,
			"notificationsCreated": notified, "lastError": lastErr,
			"createdAt": createdAt.UTC().Format(time.RFC3339),
		}
		if finishedAt != nil {
			item["finishedAt"] = finishedAt.UTC().Format(time.RFC3339)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		logger.Error("admin broadcasts: rows", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}

	jsonResponse(w, map[string]any{
		"audience":        map[string]any{"users": users, "emailable": emailable},
		"limits":          map[string]any{"perDay": adminBroadcastsPerDay, "sentToday": today, "maxEmails": adminBroadcastMaxEmails()},
		"emailConfigured": auth.EmailSender != nil,
		"broadcasts":      items,
	}, 200)
}

func adminBroadcastCreate(w http.ResponseWriter, r *http.Request, actorID string) {
	ctx := r.Context()
	var req struct {
		Subject          string `json:"subject"`
		Message          string `json:"message"`
		SendEmail        bool   `json:"sendEmail"`
		SendNotification bool   `json:"sendNotification"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, adminMessageBodyLimit)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	if !req.SendEmail && !req.SendNotification {
		errorResponse(w, "Choose email, website notification, or both.", 400)
		return
	}
	subject, message, err := email.CleanOperatorMessage(req.Subject, req.Message)
	if err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	if req.SendEmail && auth.EmailSender == nil {
		errorResponse(w, "Email delivery is not configured on this server.", http.StatusServiceUnavailable)
		return
	}
	operator := actorEmail(ctx, actorID)
	fail := func(what string, err error) {
		logger.Error("admin broadcast: "+what, zap.Error(err))
		errorResponse(w, "Server error. Nothing was sent.", 500)
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		fail("begin", err)
		return
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	// Serialise sends, so two clicks (or two operators) cannot both pass the
	// checks below.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('admin_broadcasts'))`); err != nil {
		fail("lock", err)
		return
	}
	var sending, today int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FILTER (WHERE status = 'sending'),
		       COUNT(*) FILTER (WHERE created_at > NOW() - INTERVAL '24 hours')
		  FROM admin_broadcasts`).Scan(&sending, &today); err != nil {
		fail("count", err)
		return
	}
	if today >= adminBroadcastsPerDay {
		errorResponse(w, fmt.Sprintf("You can send %d messages to all users in 24 hours. Try again later.", adminBroadcastsPerDay),
			http.StatusTooManyRequests)
		return
	}
	emailRecipients := 0
	if req.SendEmail {
		if sending > 0 {
			errorResponse(w, "The last message's emails are still going out. Wait for them to finish, or stop them.", http.StatusConflict)
			return
		}
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) `+adminBroadcastEmailAudience).Scan(&emailRecipients); err != nil {
			fail("count recipients", err)
			return
		}
		if limit := adminBroadcastMaxEmails(); emailRecipients > limit {
			errorResponse(w, fmt.Sprintf("This would send %d emails, more than the limit of %d for one message. "+
				"Send it as a website notification only, or raise ADMIN_BROADCAST_MAX_EMAILS on the server.", emailRecipients, limit), 400)
			return
		}
		if emailRecipients == 0 && !req.SendNotification {
			errorResponse(w, "No user has a verified email address yet.", 400)
			return
		}
	}

	status := "done"
	if emailRecipients > 0 {
		status = "sending"
	}
	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO admin_broadcasts (created_by, created_by_email, subject, message, send_email, send_notification,
		                              status, email_recipients, finished_at)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7::text, $8, CASE WHEN $7::text = 'done' THEN NOW() END)
		RETURNING id::text`,
		actorID, operator, subject, message, req.SendEmail, req.SendNotification, status, emailRecipients).Scan(&id); err != nil {
		fail("insert", err)
		return
	}

	notified := 0
	if req.SendNotification {
		// Same type as a message to one user, so the bell shows it the same way.
		// href stays empty: there is no link to follow.
		tag, err := tx.Exec(ctx, `
			INSERT INTO notifications (id, user_id, notification_type, title, body, href, created_at)
			SELECT gen_random_uuid(), u.id, $1::text, $2::text, $3::text, '', NOW() `+adminBroadcastNotifyAudience,
			adminMessageNotificationType, subject, message)
		if err != nil {
			fail("insert notifications", err)
			return
		}
		notified = int(tag.RowsAffected())
		if _, err := tx.Exec(ctx, `UPDATE admin_broadcasts SET notifications_created = $2 WHERE id = $1::uuid`, id, notified); err != nil {
			fail("record notifications", err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		fail("commit", err)
		return
	}

	ip := getClientIP(r)
	recordAdminAudit(ctx, actorID, operator, "broadcast.send", "broadcast", id, subject, map[string]any{
		"subject": subject, "message": message,
		"sendEmail": req.SendEmail, "sendNotification": req.SendNotification,
		"emailRecipients": emailRecipients, "notificationsCreated": notified,
	}, ip)
	sendAdminAlert(ctx, "TRIMS: message sent to all users", "An operator sent a message to all users",
		"<p><strong>"+htmlEscapeStr(operator)+"</strong> sent <strong>"+htmlEscapeStr(subject)+
			"</strong> from IP "+htmlEscapeStr(ip)+".</p>"+
			fmt.Sprintf("<p>Emails to send: %d. Website notifications: %d.</p>", emailRecipients, notified))
	logger.Info("admin broadcast created", zap.String("actor", actorID), zap.String("broadcast", id),
		zap.Int("emails", emailRecipients), zap.Int("notifications", notified))

	if status == "sending" {
		// Start now rather than at the next worker tick. The lease stops this
		// and the worker from sending the same broadcast.
		go runAdminBroadcastSender(context.WithoutCancel(ctx))
	}

	jsonResponse(w, map[string]any{
		"success":              true,
		"id":                   id,
		"status":               status,
		"emailRecipients":      emailRecipients,
		"notificationsCreated": notified,
	}, 201)
}

// adminBroadcastStopHandler stops the emails of a message that is still
// sending. Website notifications already delivered stay. No step-up: stopping
// only ever reduces what goes out.
func adminBroadcastStopHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requirePlatformRoleAtLeast(w, role, "superadmin") {
		return
	}
	ctx := r.Context()
	var req struct {
		ID string `json:"id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	if !isUUID(req.ID) {
		errorResponse(w, "Message not found", 404)
		return
	}
	operator := actorEmail(ctx, actorID)
	var subject string
	err := db.Pool.QueryRow(ctx, `
		UPDATE admin_broadcasts
		   SET status = 'stopped', finished_at = NOW(), lease_until = NULL,
		       last_error = 'Stopped by ' || $2::text
		 WHERE id = $1::uuid AND status = 'sending'
		RETURNING subject`, strings.TrimSpace(req.ID), operator).Scan(&subject)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "This message is not sending any more.", http.StatusConflict)
		return
	}
	if err != nil {
		logger.Error("admin broadcast: stop", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	recordAdminAudit(ctx, actorID, operator, "broadcast.stop", "broadcast", req.ID, subject, nil, getClientIP(r))
	jsonResponse(w, map[string]any{"success": true}, 200)
}

// runAdminBroadcastSender sends batches until nothing is left to claim or half
// an hour has passed; the worker carries on from there.
func runAdminBroadcastSender(parent context.Context) {
	deadline := time.Now().Add(30 * time.Minute)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		more, err := adminBroadcastStep(ctx)
		cancel()
		if err != nil {
			logger.Warn("admin broadcast sender", zap.Error(err))
			return
		}
		if !more {
			return
		}
	}
}

// adminBroadcastWorker is the maintenance-worker entry point: one batch per tick.
// It also resumes a broadcast that a restart or deploy interrupted, once its
// lease runs out.
func adminBroadcastWorker(ctx context.Context) error {
	_, err := adminBroadcastStep(ctx)
	return err
}

// adminBroadcastStep claims the oldest broadcast that is sending, emails its next
// batch of recipients and reports whether more remain.
//
// Recipients are walked in user-id order from email_cursor, limited to accounts
// that existed when the message was sent. The cursor moves past each person
// before their email goes out, so a crash can skip one email but never sends one
// twice.
func adminBroadcastStep(ctx context.Context) (bool, error) {
	if db.Pool == nil || auth.EmailSender == nil {
		return false, nil
	}
	leaseSecs := adminBroadcastLease.Seconds()
	var id, subject, message string
	var createdAt time.Time
	var cursor *string
	err := db.Pool.QueryRow(ctx, `
		UPDATE admin_broadcasts
		   SET lease_until = NOW() + make_interval(secs => $1)
		 WHERE id = (SELECT id FROM admin_broadcasts
		              WHERE status = 'sending' AND (lease_until IS NULL OR lease_until < NOW())
		              ORDER BY created_at
		              LIMIT 1
		              FOR UPDATE SKIP LOCKED)
		RETURNING id::text, subject, message, created_at, email_cursor::text`, leaseSecs).
		Scan(&id, &subject, &message, &createdAt, &cursor)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Writes that must land even when this run's context has run out.
	bgExec := func(sql string, args ...any) error {
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, err := db.Pool.Exec(bg, sql, args...)
		return err
	}
	release := func() {
		_ = bgExec(`UPDATE admin_broadcasts SET lease_until = NULL WHERE id = $1::uuid`, id)
	}

	after := "00000000-0000-0000-0000-000000000000"
	if cursor != nil && *cursor != "" {
		after = *cursor
	}
	rows, err := db.Pool.Query(ctx, `SELECT u.id::text, u.email `+adminBroadcastEmailAudience+`
		   AND u.created_at <= $1
		   AND u.id > $2::uuid
		 ORDER BY u.id
		 LIMIT $3`, createdAt, after, adminBroadcastBatch)
	if err != nil {
		release()
		return false, err
	}
	type recipient struct{ id, addr string }
	var batch []recipient
	for rows.Next() {
		var rc recipient
		if err := rows.Scan(&rc.id, &rc.addr); err != nil {
			rows.Close()
			release()
			return false, err
		}
		batch = append(batch, rc)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		release()
		return false, err
	}

	if len(batch) == 0 {
		err := bgExec(`UPDATE admin_broadcasts SET status = 'done', finished_at = NOW(), lease_until = NULL
		                WHERE id = $1::uuid AND status = 'sending'`, id)
		return false, err
	}

	streak := 0
	for _, rc := range batch {
		// Keep room for one more send (and its retry) inside this run.
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < 12*time.Second {
			break
		}
		tag, err := db.Pool.Exec(ctx, `
			UPDATE admin_broadcasts
			   SET email_cursor = $2::uuid, lease_until = NOW() + make_interval(secs => $3)
			 WHERE id = $1::uuid AND status = 'sending'`, id, rc.id, leaseSecs)
		if err != nil {
			release()
			return false, err
		}
		if tag.RowsAffected() == 0 {
			// An operator stopped it.
			return false, nil
		}

		sent, failed, lastErr := 1, 0, ""
		if err := sendAdminBroadcastEmail(ctx, rc.addr, subject, message); err != nil {
			sent, failed, lastErr = 0, 1, adminBroadcastProviderError
			streak++
			logger.Warn("admin broadcast: email failed", zap.String("broadcast", id), zap.String("user", rc.id), zap.Error(err))
		} else {
			streak = 0
		}
		if err := bgExec(`
			UPDATE admin_broadcasts
			   SET emails_sent = emails_sent + $2, emails_failed = emails_failed + $3,
			       last_error = CASE WHEN $4::text <> '' THEN $4::text ELSE last_error END
			 WHERE id = $1::uuid`, id, sent, failed, lastErr); err != nil {
			logger.Warn("admin broadcast: record progress", zap.String("broadcast", id), zap.Error(err))
		}

		// Several failures in a row usually mean the provider's quota or sender
		// setup is the problem, and every further attempt would fail the same way.
		if streak >= adminBroadcastFailStreak {
			_ = bgExec(`
				UPDATE admin_broadcasts
				   SET status = 'stopped', finished_at = NOW(), lease_until = NULL,
				       last_error = $2::text
				 WHERE id = $1::uuid AND status = 'sending'`, id,
				fmt.Sprintf("Stopped: %d emails in a row failed. Check the email provider's quota and sender, then send again.", adminBroadcastFailStreak))
			logger.Error("admin broadcast stopped after repeated failures", zap.String("broadcast", id))
			return false, nil
		}

		select {
		case <-ctx.Done():
			release()
			return true, nil
		case <-time.After(adminBroadcastPause):
		}
	}
	release()
	return true, nil
}

// sendAdminBroadcastEmail sends one broadcast email, retrying once after a short
// pause. The send runs on its own clock: the cursor has already moved past this
// person, so cutting the send off halfway would only lose their email.
func sendAdminBroadcastEmail(ctx context.Context, to, subject, message string) error {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return err
			case <-time.After(2 * time.Second):
			}
		}
		sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		err = auth.EmailSender.SendOperatorBroadcast(sendCtx, to, subject, message)
		cancel()
		if err == nil {
			return nil
		}
	}
	return err
}
