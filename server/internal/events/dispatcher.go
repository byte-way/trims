// Package events ships workspace events (link.created, lead.created, sale.created...)
// to every active webhook configured for that workspace.
//
// The dispatcher mirrors the design of Dub's `lib/webhook/qstash.ts` adapted to
// the TRIMS Go runtime:
//
//   - Each `webhook_configs` row carries a `receiver` (user, slack, zapier,
//     make, segment, discord). The dispatcher transforms the canonical event
//     into the receiver's native shape before signing.
//   - Outbound payloads are signed with HMAC-SHA256 in `Trims-Signature` so
//     receivers can verify integrity.
//   - Delivery results land in `webhook_deliveries` for observability.
//   - Consecutive failures bump `consecutive_failures`; reaching the disable
//     threshold flips `disabled_at`. A successful delivery resets the count.
//
// The dispatcher is lightweight (per-event goroutine fan-out, no
// Kafka/QStash): at the volumes a link product sees this is plenty.
package events

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/security"
)

// deliveryClient is SSRF-hardened: it refuses to connect to private/reserved
// IPs at dial time (incl. each redirect hop), so a webhook URL that resolves or
// redirects to internal infrastructure cannot be used to pivot inward.
var deliveryClient = security.NewSafeHTTPClient(httpTimeout)

// Event is the canonical envelope dispatched to every webhook for a workspace.
// Per-receiver transforms wrap or mutate the body but always start from this
// shape.
type Event struct {
	ID          string         `json:"id"`   // evt_<uuid>
	Type        string         `json:"type"` // e.g. "link.created"
	WorkspaceID string         `json:"workspaceId"`
	Timestamp   time.Time      `json:"timestamp"`
	Data        map[string]any `json:"data"`
}

const (
	// SignatureHeader names the HMAC-SHA256 hex header outbound webhooks carry.
	SignatureHeader = "Trims-Signature"
	// EventHeader carries the trigger name for routers that switch on header.
	EventHeader = "Trims-Event"
	// EventIDHeader carries the unique event id for idempotency on the receiver.
	EventIDHeader = "Trims-Event-Id"

	// FailureNotifyThreshold is the count at which we email workspace owners.
	FailureNotifyThreshold = 5
	// FailureDisableThreshold automatically disables a webhook after this many
	// consecutive failures. Mirrors Dub's `WEBHOOK_FAILURE_DISABLE_THRESHOLD`.
	FailureDisableThreshold = 20

	httpTimeout = 10 * time.Second
)

// Receiver categorises a webhook endpoint so we know how to format its body.
type Receiver string

const (
	ReceiverUser    Receiver = "user"
	ReceiverSlack   Receiver = "slack"
	ReceiverZapier  Receiver = "zapier"
	ReceiverMake    Receiver = "make"
	ReceiverSegment Receiver = "segment"
	ReceiverDiscord Receiver = "discord"
)

// IdentifyReceiver returns the inferred receiver for a URL when the row's
// receiver column is missing or "user". Mirrors Dub's `identifyWebhookReceiver`.
func IdentifyReceiver(rawURL, stored string) Receiver {
	if v := Receiver(strings.TrimSpace(strings.ToLower(stored))); v != "" && v != ReceiverUser {
		return v
	}
	host := strings.ToLower(extractHost(rawURL))
	switch {
	case host == "hooks.zapier.com" || strings.HasSuffix(host, ".zapier.com"):
		return ReceiverZapier
	case host == "hook.eu1.make.com" || strings.HasSuffix(host, ".make.com"):
		return ReceiverMake
	case host == "hooks.slack.com":
		return ReceiverSlack
	case host == "api.segment.io":
		return ReceiverSegment
	case host == "discord.com" || strings.HasSuffix(host, ".discord.com") || strings.HasSuffix(host, ".discordapp.com"):
		return ReceiverDiscord
	}
	return ReceiverUser
}

// OnDispatch is invoked on every Dispatch call. main wires it to the workflow
// engine, so any event sent as a webhook also fires matching workflows. It is a
// hook rather than an import to keep this package free of workflows.
var OnDispatch func(workspaceID, eventType string, data map[string]any)

// OnConversion is invoked for lead.created and sale.created. main wires it to
// postbacks.FirePostbacks; the postbacks package imports this one, so calling it
// directly would be an import cycle.
var OnConversion func(workspaceID, eventType string, data map[string]any)

// Dispatch sends an event to every active, non-disabled webhook configured for
// the workspace, and to the hooks above. It returns at once; delivery happens in
// goroutines.
func Dispatch(workspaceID, eventType string, data map[string]any) {
	if workspaceID == "" || eventType == "" {
		return
	}
	// Workflows first: any workflow whose trigger and conditions match runs its
	// action (notification, webhook, Slack, tag, archive and so on).
	if OnDispatch != nil {
		go OnDispatch(workspaceID, eventType, data)
	}
	if OnConversion != nil && (eventType == "lead.created" || eventType == "sale.created") {
		go OnConversion(workspaceID, eventType, data)
	}
	// Webhooks carry only the documented event set; other internal events
	// (e.g. customer.created) still reach workflows above.
	if !IsSupportedEvent(eventType) || db.Pool == nil {
		return
	}
	ensureRetryWorker()

	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()

	rows, err := db.Pool.Query(ctx,
		`SELECT id::text,
		        url,
		        COALESCE(secret, ''),
		        COALESCE(receiver, 'user'),
		        COALESCE(events, '{}'::TEXT[])
		   FROM webhook_configs
		  WHERE workspace_id = $1
		    AND enabled = TRUE
		    AND disabled_at IS NULL
		    -- The workspace-level "Webhooks" switch in Settings. It was stored but
		    -- never read here, so turning it off stopped nothing.
		    AND `+workspaceSendsWebhooksSQL,
		workspaceID)
	if err != nil {
		zap.L().Error("events: query webhook configs", zap.Error(err))
		return
	}
	defer rows.Close()

	event := Event{
		ID:          "evt_" + uuid.NewString(),
		Type:        eventType,
		WorkspaceID: workspaceID,
		Timestamp:   time.Now().UTC(),
		Data:        data,
	}

	for rows.Next() {
		var (
			id       string
			url      string
			secret   string
			receiver string
			events   []string
		)
		if err := rows.Scan(&id, &url, &secret, &receiver, &events); err != nil {
			continue
		}
		// Secrets are encrypted at rest; decrypt (tolerant of legacy plaintext)
		// before they're used as the HMAC key / Segment basic-auth credential.
		secret = cryptobox.MaybeDecrypt(secret)
		// `events: []` (or NULL) means subscribe to everything, matches Dub.
		if len(events) > 0 && !slices.Contains(events, eventType) {
			continue
		}
		go deliver(workspaceID, id, url, secret, IdentifyReceiver(url, receiver), event)
	}
}

// Delivery

// RetryDelays is the backoff schedule after a failed delivery (network error
// or 5xx): up to three retries, 1s, 5s and 25s after the previous failure.
// Variable so tests can shorten it. Pending retries are queued in Redis when
// available (see retry.go) and otherwise held in an in-process timer.
var RetryDelays = []time.Duration{1 * time.Second, 5 * time.Second, 25 * time.Second}

// retryableStatus reports whether a delivery outcome is worth retrying:
// network errors (status 0), 5xx, and 429. Other 4xx answers mean the receiver
// rejected the payload and a retry would get the same answer.
func retryableStatus(status int) bool {
	return status == 0 || status >= 500 || status == http.StatusTooManyRequests
}

// DeliveryHeader carries a delivery id that is stable across retries of the
// same event to the same webhook, for receiver-side idempotency.
const DeliveryHeader = "Trims-Delivery"

// DeliveryID derives the stable delivery id for (event, webhook).
func DeliveryID(eventID, configID string) string {
	sum := sha256.Sum256([]byte(eventID + "|" + configID))
	return "dlv_" + hex.EncodeToString(sum[:12])
}

// afterFunc is swapped in tests.
var afterFunc = func(d time.Duration, f func()) { time.AfterFunc(d, f) }

func deliver(workspaceID, configID, url, secret string, receiver Receiver, event Event) {
	deliverAttempt(workspaceID, configID, url, secret, receiver, event, 1)
}

// deliverAttempt performs one delivery attempt (1-based) and schedules the next
// retry on failure. Every attempt is recorded in webhook_deliveries.
func deliverAttempt(workspaceID, configID, url, secret string, receiver Receiver, event Event, attempt int) {
	defer func() {
		if r := recover(); r != nil {
			zap.L().Error("webhook delivery panic", zap.Any("recover", r))
		}
	}()

	body, err := transform(receiver, event)
	if err != nil {
		zap.L().Error("transform webhook payload", zap.Error(err), zap.String("receiver", string(receiver)))
		return
	}

	failed := func(status int, msg string) {
		recordDelivery(workspaceID, configID, url, event, status, msg, attempt)
		if retryableStatus(status) && attempt-1 < len(RetryDelays) && stillActive(configID) {
			scheduleRetry(workspaceID, configID, event, attempt+1, RetryDelays[attempt-1])
			return
		}
		// Only the final failed attempt counts towards auto-disable.
		recordFailure(configID, workspaceID)
	}

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		// A malformed URL will never succeed; do not retry.
		recordDelivery(workspaceID, configID, url, event, 0, err.Error(), attempt)
		recordFailure(configID, workspaceID)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Trims-Webhooks/1.0")
	req.Header.Set(EventHeader, event.Type)
	req.Header.Set(EventIDHeader, event.ID)
	req.Header.Set(DeliveryHeader, DeliveryID(event.ID, configID))
	if attempt > 1 {
		req.Header.Set("Trims-Attempt", strconv.Itoa(attempt))
	}
	if secret != "" {
		req.Header.Set(SignatureHeader, SignatureHeaderValue(secret, time.Now().Unix(), body))
	}
	if receiver == ReceiverSegment && secret != "" {
		// Segment authenticates with HTTP Basic where the username is the
		// write-key and the password is empty.
		req.SetBasicAuth(secret, "")
	}

	resp, err := deliveryClient.Do(req)
	if err != nil {
		failed(0, err.Error())
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		recordDelivery(workspaceID, configID, url, event, resp.StatusCode, "", attempt)
		recordSuccess(configID)
		return
	}
	// Zapier signals an unsubscribed hook with 410 Gone. Drop the row so we
	// stop trying. Same trick Dub uses in `app/api/webhooks/callback`.
	if receiver == ReceiverZapier && resp.StatusCode == http.StatusGone {
		recordDelivery(workspaceID, configID, url, event, resp.StatusCode, "", attempt)
		_, _ = db.Pool.Exec(context.Background(),
			`DELETE FROM webhook_configs WHERE id = $1`, configID)
		zap.L().Info("zapier webhook unsubscribed (410 Gone)",
			zap.String("config_id", configID))
		return
	}
	failed(resp.StatusCode, "")
}

// stillActive reports whether a webhook config may still receive retries
// (exists, enabled, not auto-disabled).
func stillActive(configID string) bool {
	if db.Pool == nil {
		return false
	}
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()
	var ok bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM webhook_configs WHERE id::text = $1 AND enabled = TRUE AND disabled_at IS NULL
		                 AND `+workspaceSendsWebhooksSQL+`)`,
		configID).Scan(&ok); err != nil {
		return false
	}
	return ok
}

// workspaceSendsWebhooksSQL is the workspace condition every send path shares:
// the Settings "Webhooks" switch, and a workspace that is not deleted. Retries
// only checked the row, so switching webhooks off still let queued retries out.
const workspaceSendsWebhooksSQL = `EXISTS (SELECT 1 FROM workspaces ws
		                 WHERE ws.id = webhook_configs.workspace_id
		                   AND ws.deleted_at IS NULL
		                   AND COALESCE(ws.webhooks_enabled, TRUE))`

// Signing

// SupportedEvents is the exact set of webhook event names the platform emits.
var SupportedEvents = []string{"link.created", "link.updated", "link.deleted", "lead.created", "sale.created"}

// IsSupportedEvent reports whether name is one of SupportedEvents.
func IsSupportedEvent(name string) bool {
	return slices.Contains(SupportedEvents, name)
}

// signPayload returns the lowercase hex HMAC-SHA256 of "<t>.<body>" keyed by
// the webhook's secret. Empty secret -> empty signature.
func signPayload(secret string, ts int64, body []byte) string {
	if secret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(ts, 10)))
	mac.Write([]byte("."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// SignatureHeaderValue builds the Trims-Signature header value:
//
//	t=<unix seconds>,v1=<hex HMAC-SHA256(secret, "<t>.<body>")>
//
// Shared by real deliveries, test deliveries and postbacks.
func SignatureHeaderValue(secret string, ts int64, body []byte) string {
	if secret == "" {
		return ""
	}
	return "t=" + strconv.FormatInt(ts, 10) + ",v1=" + signPayload(secret, ts, body)
}

// VerifySignature checks a Trims-Signature header (t=...,v1=...) against body with
// a constant-time comparison. tolerance <= 0 disables the timestamp age check.
func VerifySignature(secret string, body []byte, header string, tolerance time.Duration) bool {
	if secret == "" || header == "" {
		return false
	}
	var ts int64
	var v1 string
	for _, part := range strings.Split(header, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			n, err := strconv.ParseInt(kv[1], 10, 64)
			if err != nil {
				return false
			}
			ts = n
		case "v1":
			v1 = kv[1]
		}
	}
	if ts == 0 || v1 == "" {
		return false
	}
	if tolerance > 0 {
		age := time.Since(time.Unix(ts, 0))
		if age > tolerance || age < -tolerance {
			return false
		}
	}
	expected := signPayload(secret, ts, body)
	return hmac.Equal([]byte(expected), []byte(v1))
}

// Failure handling

func recordSuccess(configID string) {
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()
	_, _ = db.Pool.Exec(ctx,
		`UPDATE webhook_configs
		    SET consecutive_failures = 0,
		        failure_count = 0,
		        last_failed_at = NULL,
		        updated_at = NOW()
		  WHERE id = $1
		    AND consecutive_failures > 0`, configID)
}

func recordFailure(configID, workspaceID string) {
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()

	var failures int
	err := db.Pool.QueryRow(ctx, `
		UPDATE webhook_configs
		   SET consecutive_failures = consecutive_failures + 1,
		       failure_count = failure_count + 1,
		       last_failed_at = NOW(),
		       updated_at = NOW()
		 WHERE id = $1
		 RETURNING consecutive_failures
	`, configID).Scan(&failures)
	if err != nil {
		return
	}

	if failures >= FailureDisableThreshold {
		// Only the call that disables it notifies, so concurrent failures
		// past the threshold send one "Webhook disabled", not one each.
		tag, err := db.Pool.Exec(ctx,
			`UPDATE webhook_configs SET disabled_at = NOW(), enabled = FALSE WHERE id = $1 AND disabled_at IS NULL`,
			configID)
		if err != nil || tag.RowsAffected() == 0 {
			return
		}
		zap.L().Warn("webhook disabled after consecutive failures",
			zap.String("config_id", configID),
			zap.String("workspace_id", workspaceID),
			zap.Int("failures", failures))
		writeNotification(workspaceID,
			"Webhook disabled",
			fmt.Sprintf("A webhook was disabled after %d consecutive failures.", failures))
		return
	}
	if failures == FailureNotifyThreshold {
		writeNotification(workspaceID,
			"Webhook failing",
			fmt.Sprintf("A webhook has failed %d times in a row.", failures))
	}
}

func writeNotification(workspaceID, title, message string) {
	if workspaceID == "" {
		return
	}
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()
	// Insert for the workspace owner with the notification columns and a user_id,
	// which the bell filters on.
	_, _ = db.Pool.Exec(ctx, `
		INSERT INTO notifications (id, user_id, workspace_id, notification_type, title, body, href, created_at)
		SELECT gen_random_uuid(), owner_id, id, 'webhook', $2, $3, '/webhooks', NOW()
		FROM workspaces WHERE id = $1::uuid
	`, workspaceID, title, message)
}

// Audit log

func recordDelivery(workspaceID, configID, url string, event Event, statusCode int, errMsg string, attempt int) {
	if db.Pool == nil {
		return
	}
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()
	// attempt / config_id / event_id columns come from migration 081.
	_, _ = db.Pool.Exec(ctx,
		`INSERT INTO webhook_deliveries (workspace_id, url, event_type, status_code, error_message, attempt, config_id, event_id)
		 VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, NULLIF($7, '')::uuid, NULLIF($8, ''))`,
		workspaceID, url, event.Type, statusCode, errMsg, attempt, configID, event.ID)
}

func extractHost(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	// Cheap parser to avoid pulling net/url just for hostname extraction.
	if i := strings.Index(rawURL, "://"); i >= 0 {
		rawURL = rawURL[i+3:]
	}
	if i := strings.IndexAny(rawURL, "/?#"); i >= 0 {
		rawURL = rawURL[:i]
	}
	return rawURL
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
