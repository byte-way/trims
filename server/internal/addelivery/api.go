package addelivery

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// Management API for ad destinations.
//
// These back the dashboard's "Ad platforms" / "Send conversions" screen. The token
// is write-only from the client's perspective: it is accepted on create/update,
// encrypted immediately, and never returned by a read: a list or detail response
// carries only whether a token is set, so a compromised session or a shoulder-surf
// cannot lift a live Conversions API credential.

// isValidPlatform defers to the capability registry, so a platform cannot be created
// unless it has been registered with a Sender. This is what stops the UI and the
// backend from drifting into offering a connection that transmits nothing.
func isValidPlatform(p string) bool {
	_, ok := CapabilityFor(p)
	return ok
}

// DestinationView is the safe, read-side shape. No token.
type DestinationView struct {
	ID                string     `json:"id"`
	Platform          string     `json:"platform"`
	Name              string     `json:"name"`
	AccountID         string     `json:"accountId"`
	AdAccountID       string     `json:"adAccountId,omitempty"`
	HasToken          bool       `json:"hasToken"`
	TestCode          string     `json:"testCode,omitempty"`
	LoginCustomerID   string     `json:"loginCustomerId,omitempty"`
	Enabled           bool       `json:"enabled"`
	LastStatus        string     `json:"lastStatus,omitempty"`
	LastDeliveredAt   *time.Time `json:"lastDeliveredAt,omitempty"`
	LastSpendSyncedAt *time.Time `json:"lastSpendSyncedAt,omitempty"`
	LastSpendError    string     `json:"lastSpendError,omitempty"`
	LastError         string     `json:"lastError,omitempty"`
	CreatedAt         time.Time  `json:"createdAt"`

	// Connection state
	//
	// HasToken covers both auth models: a pasted access token or an OAuth refresh
	// token. Connected is the question the UI asks ("can this send?"), which
	// for OAuth platforms means a refresh token exists, not merely a cached access
	// token that may already have expired.
	Connected      bool       `json:"connected"`
	OAuthScopes    string     `json:"oauthScopes,omitempty"`
	TokenExpiresAt *time.Time `json:"tokenExpiresAt,omitempty"`

	// Verification state
	LastTestAt     *time.Time `json:"lastTestAt,omitempty"`
	LastTestStatus string     `json:"lastTestStatus,omitempty"`
	LastTestError  string     `json:"lastTestError,omitempty"`

	// Delivery counters for the dashboard, computed on read.
	Delivered int64 `json:"delivered"`
	Pending   int64 `json:"pending"`
	Failed    int64 `json:"failed"`
	Dead      int64 `json:"dead"`

	// Health is a single word summarising the four counters plus the connection and
	// test state, computed server-side so every surface agrees on what "healthy"
	// means rather than each view inventing its own rule.
	Health string `json:"health"`
	// HealthReason explains a non-healthy state in one sentence.
	HealthReason string `json:"healthReason,omitempty"`
}

// ListDestinations returns every live destination for a workspace, with delivery
// counters, and no tokens.
func ListDestinations(ctx context.Context, workspaceID string) ([]DestinationView, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT d.id::text, d.platform, COALESCE(d.name,''), d.account_id,
		       COALESCE(d.ad_account_id,''), COALESCE(d.login_customer_id,''),
		       (d.access_token IS NOT NULL AND d.access_token <> '') AS has_token,
		       (d.refresh_token IS NOT NULL AND d.refresh_token <> '') AS has_refresh,
		       COALESCE(d.oauth_scopes,''), d.token_expires_at,
		       COALESCE(d.test_code,''), d.enabled,
		       COALESCE(d.last_status,''), d.last_delivered_at, d.last_spend_synced_at,
		       COALESCE(d.last_spend_error,''), COALESCE(d.last_error,''),
		       d.last_test_at, COALESCE(d.last_test_status,''), COALESCE(d.last_test_error,''),
		       d.created_at,
		       COALESCE(SUM(CASE WHEN de.status='delivered' THEN 1 ELSE 0 END),0),
		       COALESCE(SUM(CASE WHEN de.status IN ('pending','failed') THEN 1 ELSE 0 END),0),
		       COALESCE(SUM(CASE WHEN de.status='failed' THEN 1 ELSE 0 END),0),
		       COALESCE(SUM(CASE WHEN de.status='dead' THEN 1 ELSE 0 END),0)
		  FROM ad_destinations d
		  LEFT JOIN ad_event_deliveries de ON de.destination_id = d.id
		 WHERE d.workspace_id = $1::uuid AND d.deleted_at IS NULL
		 GROUP BY d.id
		 ORDER BY d.created_at DESC
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []DestinationView{}
	for rows.Next() {
		var v DestinationView
		var hasRefresh bool
		if err := rows.Scan(&v.ID, &v.Platform, &v.Name, &v.AccountID, &v.AdAccountID,
			&v.LoginCustomerID, &v.HasToken, &hasRefresh, &v.OAuthScopes, &v.TokenExpiresAt,
			&v.TestCode, &v.Enabled, &v.LastStatus, &v.LastDeliveredAt, &v.LastSpendSyncedAt,
			&v.LastSpendError, &v.LastError,
			&v.LastTestAt, &v.LastTestStatus, &v.LastTestError,
			&v.CreatedAt, &v.Delivered, &v.Pending, &v.Failed, &v.Dead); err != nil {
			return nil, err
		}
		// Connected means "has a credential that can still be used". For OAuth
		// platforms that is the refresh token, because a cached access token may
		// already have expired; for token platforms it is the access token itself.
		if cap, ok := CapabilityFor(v.Platform); ok && cap.Auth == AuthOAuth {
			v.Connected = hasRefresh
		} else {
			v.Connected = v.HasToken
		}
		v.LastError = humanizeFailure(v.LastError)
		v.LastSpendError = humanizeFailure(v.LastSpendError)
		v.LastTestError = humanizeFailure(v.LastTestError)
		v.Health, v.HealthReason = destinationHealth(v)
		out = append(out, v)
	}
	return out, rows.Err()
}

// CreateDestinationInput is the create payload.
type CreateDestinationInput struct {
	WorkspaceID     string
	Platform        string
	Name            string
	AccountID       string
	AdAccountID     string
	LoginCustomerID string
	AccessToken     string
	TestCode        string
}

// CreateDestination validates, encrypts the token, and inserts. Returns the new id.
//
// Created disabled regardless of input: sending real conversions to an ad platform
// is an explicit action taken after a test event confirms delivery, never a
// side-effect of adding a row.
func CreateDestination(ctx context.Context, in CreateDestinationInput) (string, error) {
	if db.Pool == nil {
		return "", errors.New("database unavailable")
	}
	in.Platform = strings.TrimSpace(strings.ToLower(in.Platform))
	in.AccountID = strings.TrimSpace(in.AccountID)
	if !isValidPlatform(in.Platform) {
		return "", errors.New("invalid platform")
	}
	if in.AccountID == "" {
		return "", errors.New("accountId is required")
	}
	// Per-platform required fields come from the registry, so a Google destination
	// cannot be created without the customer ID it cannot work without: caught here
	// rather than as a confusing failure on the first delivery attempt.
	if cap, ok := CapabilityFor(in.Platform); ok {
		for _, f := range cap.Fields {
			if !f.Required {
				continue
			}
			switch f.Key {
			case "ad_account_id":
				if strings.TrimSpace(in.AdAccountID) == "" {
					return "", errors.New(f.Label + " is required")
				}
			case "access_token":
				// Only enforced for token-auth platforms. OAuth platforms obtain the
				// credential in a later redirect step, so requiring it at create time
				// would make the flow impossible.
				if cap.Auth == AuthToken && strings.TrimSpace(in.AccessToken) == "" {
					return "", errors.New(f.Label + " is required")
				}
			}
		}
	}
	if len(in.AccountID) > 255 || len(in.Name) > 200 || len(in.TestCode) > 100 || len(in.AdAccountID) > 255 ||
		len(in.LoginCustomerID) > 64 || len(in.AccessToken) > maxAccessTokenLen {
		return "", errors.New("field too long")
	}

	// Encrypt before it touches the row. An empty token stays empty (the destination
	// can be created first and the token added on edit).
	var tokenArg any
	if t := strings.TrimSpace(in.AccessToken); t != "" {
		tokenArg = EncryptToken(t)
	}
	var testArg any
	if tc := strings.TrimSpace(in.TestCode); tc != "" {
		testArg = tc
	}
	var adAcctArg any
	if a := strings.TrimSpace(in.AdAccountID); a != "" {
		adAcctArg = a
	}
	var loginArg any
	if l := strings.TrimSpace(in.LoginCustomerID); l != "" {
		loginArg = l
	}

	var id string
	err := db.Pool.QueryRow(ctx, `
		INSERT INTO ad_destinations (workspace_id, platform, name, account_id, ad_account_id,
		                             login_customer_id, access_token, test_code, enabled)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, FALSE)
		RETURNING id::text
	`, in.WorkspaceID, in.Platform, strings.TrimSpace(in.Name), in.AccountID, adAcctArg,
		loginArg, tokenArg, testArg).Scan(&id)
	if err != nil {
		return "", err
	}
	return id, nil
}

// UpdateDestinationInput carries only the fields present; nil means "leave alone".
type UpdateDestinationInput struct {
	Name            *string
	AccountID       *string
	AdAccountID     *string
	LoginCustomerID *string
	AccessToken     *string // when non-nil and non-empty, re-encrypted and replaced
	TestCode        *string
	Enabled         *bool
}

// UpdateDestination applies a partial update. The token is only rewritten when a new
// one is supplied, so editing the name does not require re-pasting the credential.
func UpdateDestination(ctx context.Context, workspaceID, id string, in UpdateDestinationInput) error {
	// The same limits as create. Without them an edit could store a value up to
	// the 1 MB body cap, which is returned to every member and sent to the
	// platforms (account_id is a URL path segment for Meta).
	tooLong := func(p *string, max int) bool { return p != nil && len(strings.TrimSpace(*p)) > max }
	if tooLong(in.Name, 200) || tooLong(in.AccountID, 255) || tooLong(in.AdAccountID, 255) ||
		tooLong(in.LoginCustomerID, 64) || tooLong(in.TestCode, 100) || tooLong(in.AccessToken, maxAccessTokenLen) {
		return errors.New("field too long")
	}
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	sets := []string{}
	args := []any{}
	add := func(expr string, val any) {
		args = append(args, val)
		sets = append(sets, expr)
	}
	if in.Name != nil {
		add("name", strings.TrimSpace(*in.Name))
	}
	if in.AccountID != nil {
		v := strings.TrimSpace(*in.AccountID)
		if v == "" {
			return errors.New("accountId cannot be empty")
		}
		add("account_id", v)
	}
	if in.AdAccountID != nil {
		// Empty is allowed here: clearing the ad account turns spend sync off for
		// this destination while leaving conversion delivery intact.
		add("ad_account_id", strings.TrimSpace(*in.AdAccountID))
	}
	if in.LoginCustomerID != nil {
		add("login_customer_id", strings.TrimSpace(*in.LoginCustomerID))
	}
	if in.AccessToken != nil {
		if t := strings.TrimSpace(*in.AccessToken); t != "" {
			add("access_token", EncryptToken(t))
		}
		// An explicitly empty token is ignored rather than clearing the credential:
		// clearing is a separate, deliberate action (delete the destination), and a
		// blank field on an edit form should not disable delivery.
	}
	if in.TestCode != nil {
		add("test_code", strings.TrimSpace(*in.TestCode))
	}
	if in.Enabled != nil {
		add("enabled", *in.Enabled)
	}
	if len(sets) == 0 {
		return nil
	}

	// Build "col = $N" with a positional index, plus the WHERE args last.
	setSQL := ""
	for i, s := range sets {
		if i > 0 {
			setSQL += ", "
		}
		setSQL += s + " = $" + strconv.Itoa(i+1)
	}
	args = append(args, workspaceID, id)
	tag, err := db.Pool.Exec(ctx,
		"UPDATE ad_destinations SET "+setSQL+", updated_at = NOW() "+
			"WHERE workspace_id = $"+strconv.Itoa(len(args)-1)+"::uuid AND id = $"+strconv.Itoa(len(args))+"::uuid AND deleted_at IS NULL",
		args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// maxAccessTokenLen is well above any platform's token (Meta system-user
// tokens are a few hundred characters).
const maxAccessTokenLen = 4096

// DeleteDestination soft-deletes. Delivery history is kept (the FK is ON DELETE
// CASCADE, but a soft delete leaves the rows for the audit log); the worker's claim
// query excludes disabled/deleted destinations, so delivery stops at once.
//
// The credentials are cleared at the same time. Nothing reads a deleted row's
// token, so keeping a live ad-platform credential in it only meant a database
// dump or a later bug could still use it.
func DeleteDestination(ctx context.Context, workspaceID, id string) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	tag, err := db.Pool.Exec(ctx,
		`UPDATE ad_destinations SET deleted_at = NOW(), enabled = FALSE,
		        access_token = NULL, refresh_token = NULL, token_expires_at = NULL, updated_at = NOW()
		  WHERE workspace_id = $1::uuid AND id = $2::uuid AND deleted_at IS NULL`,
		workspaceID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// destinationHealth reduces a destination's counters and connection state to one
// word plus a reason.
//
// Computed server-side so every surface (the destinations list, the campaign page,
// a future email digest) agrees on what "healthy" means. When each view invents its
// own rule they drift, and a destination shows green on one screen and red on another.
//
// Order matters: the checks run from "cannot possibly work" to "working but worth
// noticing", so the reason a user sees is the first thing they need to fix rather than
// a downstream symptom of it.
func destinationHealth(v DestinationView) (string, string) {
	cap, known := CapabilityFor(v.Platform)
	label := v.Platform
	if known {
		label = cap.Label
	}

	// Blocked on someone else. Reported before anything else, because no amount of
	// user action fixes it and every other symptom is downstream of it.
	if known && cap.RequiresExternalApproval {
		if ok, reason := OAuthConfigured(v.Platform); !ok {
			return "blocked", label + " isn't available yet: " + reason
		}
	}
	if !v.Connected {
		return "setup", "Not connected yet: add credentials to start sending conversions."
	}
	if !v.Enabled {
		if v.LastTestStatus == "passed" {
			return "ready", "Tested successfully. Switch it on to start sending live conversions."
		}
		return "off", "Switched off. Send a test event, then enable it."
	}
	// Enabled and connected: now the delivery record decides.
	if v.Dead > 0 {
		return "error", fmt.Sprintf("%d conversion(s) couldn't be delivered. %s", v.Dead, v.LastError)
	}
	if v.LastStatus == StatusFailed && v.Failed > 0 {
		return "retrying", fmt.Sprintf("%d conversion(s) are being retried. %s", v.Failed, v.LastError)
	}
	if v.Delivered == 0 && v.Pending == 0 {
		return "waiting", "Live, waiting for the first conversion."
	}
	if v.Delivered == 0 && v.Pending > 0 {
		return "waiting", fmt.Sprintf("%d conversion(s) queued for delivery.", v.Pending)
	}
	// Delivering. Spend sync is a separate concern and must not turn the whole
	// destination red, but it does deserve a mention because it breaks ROI.
	if v.AdAccountID != "" && v.LastSpendError != "" {
		return "delivering", "Conversions are being delivered, but ad spend didn't sync: " + v.LastSpendError
	}
	return "delivering", ""
}

// PlatformCapabilities returns the registry for the frontend, with each platform's
// live availability resolved against this deployment's configuration.
//
// Resolved server-side because whether Google is usable depends on an environment
// variable the browser cannot see. Without this the UI would have to guess, and would
// offer a connect form that cannot complete.
func PlatformCapabilities() []Capability {
	out := Capabilities()
	for i := range out {
		if out[i].Auth != AuthOAuth {
			continue
		}
		// An OAuth platform is only offerable when this deployment has its
		// credentials. If it does, the approval has already been obtained and the
		// blocked flag should clear, otherwise a working Google connection would
		// still be labelled "waiting on approval".
		if ok, reason := OAuthConfigured(out[i].Platform); ok {
			out[i].RequiresExternalApproval = false
			out[i].BlockedReason = ""
		} else {
			out[i].RequiresExternalApproval = true
			out[i].BlockedReason = reason
		}
	}
	return out
}
