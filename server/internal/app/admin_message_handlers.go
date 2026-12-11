package app

// POST /api/admin/users/message
//
// An operator writes to one customer from the console: by email (Brevo), as a
// website notification (the bell), or both.
//
// Security model:
//
//   - Superadmin only, with a fresh 2FA step-up, like the other actions that
//     reach into a customer's account. requirePlatformAdmin already refuses API
//     keys and operators without 2FA.
//   - The address is the account's own, read from the database. The request
//     names a user id and nothing else, so the console cannot be used to mail an
//     arbitrary address.
//   - Plain text only. email.CleanOperatorMessage drops control and
//     direction-override characters and caps the length; the email escapes the
//     text and the website renders it as text.
//   - Capped per operator and per customer, counted before anything is sent, so
//     a hijacked session cannot flood customers or burn the sender's reputation.
//   - Every message is written to the admin audit log in full.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/email"
)

const (
	// adminMessageBodyLimit bounds the request body. A 5,000-character message
	// of four-byte characters is 20 KB, so this leaves room for JSON escaping.
	adminMessageBodyLimit = 64 << 10

	adminMessagePerOperatorHour = 30
	adminMessagePerUserDay      = 10

	// adminMessageNotificationType is the notifications.notification_type the
	// website shows as a message from the TRIMS team.
	adminMessageNotificationType = "admin_message"
)

type adminMessageRequest struct {
	UserID           string `json:"userId"`
	Subject          string `json:"subject"`
	Message          string `json:"message"`
	SendEmail        bool   `json:"sendEmail"`
	SendNotification bool   `json:"sendNotification"`
}

func adminMessageUserHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	// Mail from the official address is trusted by customers, which is exactly
	// what makes it worth abusing. Superadmin only.
	if !requirePlatformRoleAtLeast(w, role, "superadmin") {
		return
	}
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()

	var req adminMessageRequest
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

	// By id only: an email lookup would let the request choose the recipient.
	if !isUUID(req.UserID) {
		errorResponse(w, "User not found", 404)
		return
	}
	targetID, targetEmail, _, err := resolveAdminTargetUser(ctx, req.UserID, "")
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "User not found", 404)
			return
		}
		logger.Error("admin message: resolve user", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	if req.SendEmail && auth.EmailSender == nil {
		errorResponse(w, "Email delivery is not configured on this server.", http.StatusServiceUnavailable)
		return
	}

	if limitMsg, err := reserveAdminMessageQuota(ctx, actorID, targetID); err != nil {
		logger.Warn("admin message: quota store", zap.String("actor", actorID), zap.Error(err))
		errorResponse(w, "Message limits can't be checked right now. Try again shortly.", http.StatusServiceUnavailable)
		return
	} else if limitMsg != "" {
		errorResponse(w, limitMsg, http.StatusTooManyRequests)
		return
	}

	operator := actorEmail(ctx, actorID)
	ip := getClientIP(r)
	audit := func(action string, extra map[string]any) {
		meta := map[string]any{
			"subject":          subject,
			"message":          message,
			"sendEmail":        req.SendEmail,
			"sendNotification": req.SendNotification,
		}
		for k, v := range extra {
			meta[k] = v
		}
		recordAdminAudit(ctx, actorID, operator, action, "user", targetID, targetEmail, meta, ip)
	}

	// Email first: it is the step that can fail for reasons outside our control.
	// When it fails nothing has been delivered, so the operator can retry
	// without the customer seeing a duplicate notification.
	emailSent := false
	if req.SendEmail {
		sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := auth.EmailSender.SendOperatorMessage(sendCtx, targetEmail, subject, message)
		cancel()
		if err != nil {
			// The provider's reply stays in the server log; it can name the
			// sender account and quota, which the console does not need.
			logger.Error("admin message: email send failed", zap.String("target", targetID), zap.Error(err))
			audit("user.message_failed", map[string]any{"failed": "email"})
			errorResponse(w, "The email could not be sent, so nothing was delivered. Try again.", http.StatusBadGateway)
			return
		}
		emailSent = true
	}

	notificationSent := false
	if req.SendNotification {
		// workspace_id stays NULL: the bell lists a user's notifications across
		// all of their workspaces, and this message is about the account. href
		// stays empty, so there is no link to follow.
		_, err := db.Pool.Exec(ctx,
			`INSERT INTO notifications (id, user_id, notification_type, title, body, href, created_at)
			 VALUES (gen_random_uuid(), $1, $2, $3, $4, '', NOW())`,
			targetID, adminMessageNotificationType, subject, message)
		if err != nil {
			logger.Error("admin message: notification insert failed", zap.String("target", targetID), zap.Error(err))
			if !emailSent {
				audit("user.message_failed", map[string]any{"failed": "notification"})
				errorResponse(w, "The notification could not be saved, so nothing was delivered. Try again.", 500)
				return
			}
			// The email already went out. Say so, rather than invite a resend
			// that would mail the customer twice.
		} else {
			notificationSent = true
		}
	}

	audit("user.message", map[string]any{"emailSent": emailSent, "notificationSent": notificationSent})
	logger.Info("admin message sent", zap.String("actor", actorID), zap.String("target", targetID),
		zap.Bool("email", emailSent), zap.Bool("notification", notificationSent))

	resp := map[string]any{
		"success":          true,
		"to":               targetEmail,
		"emailSent":        emailSent,
		"notificationSent": notificationSent,
	}
	if req.SendNotification && !notificationSent {
		resp["warning"] = "The email was sent, but the website notification could not be saved."
	}
	jsonResponse(w, resp, 200)
}

// reserveAdminMessageQuota counts this message against the operator's hourly cap
// and the customer's daily cap before anything is sent, so parallel requests
// cannot slip past either. It returns the refusal to show, or "" when within
// both caps. It fails closed when Redis cannot count.
func reserveAdminMessageQuota(ctx context.Context, actorID, targetID string) (string, error) {
	if cache.Client == nil {
		return "", errors.New("message quota store unavailable")
	}
	caps := []struct {
		key    string
		limit  int64
		window time.Duration
		msg    string
	}{
		{"adminmsg:op:" + actorID, adminMessagePerOperatorHour, time.Hour,
			"You have sent the most messages allowed in one hour. Try again later."},
		{"adminmsg:user:" + targetID, adminMessagePerUserDay, 24 * time.Hour,
			"This customer has had the most messages allowed in one day. Try again tomorrow."},
	}
	for _, c := range caps {
		n, err := cache.Client.Incr(ctx, c.key).Result()
		if err != nil {
			return "", err
		}
		// ExpireNX on every call: a lost Expire on the first one would leave a
		// counter with no TTL and block messages for good.
		cache.Client.ExpireNX(ctx, c.key, c.window)
		if n > c.limit {
			return c.msg, nil
		}
	}
	return "", nil
}
