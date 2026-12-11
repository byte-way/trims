package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/billing"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

// userDataExportHandler streams a CSV of the user's links and per-day click
// analytics across all their links. GET /api/user/export.
func userDataExportHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	// This export gets its own generous deadline rather than the short per-query
	// db.WithTimeout, and both queries are bounded. A query failure must fail the
	// request, not produce a 200 with only the header rows.
	exportCtx, exportCancel := context.WithTimeout(ctx, userExportTimeout)
	defer exportCancel()

	var csvBuf strings.Builder
	csvBuf.WriteString("short_code,original_url,title,clicks,created_at\n")

	codes := []string{}
	// The caller's own links that they can still access: personal links, and links
	// in workspaces they still belong to. A member who left or was removed cannot
	// export the links and click history of their old workspace. $3 keeps an API
	// key to its own workspace (credentialAllowsWorkspace).
	rows, err := db.Pool.Query(exportCtx,
		`SELECT l.short_code, COALESCE(l.original_url,''), COALESCE(l.title,''), l.click_count, l.created_at
		 FROM links l
		 WHERE l.user_id = $1 AND l.deleted_at IS NULL
		   AND (l.workspace_id IS NULL OR l.workspace_id IN (
		         SELECT w.id FROM workspaces w
		         LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id = $1
		         WHERE w.deleted_at IS NULL AND (w.owner_id = $1 OR wm.user_id IS NOT NULL)))
		   AND ($3 = '' OR l.workspace_id IS NULL OR l.workspace_id::text = $3)
		 ORDER BY l.created_at DESC LIMIT $2`,
		userID, maxWorkspaceShortCodes, boundWorkspace(ctx))
	if err != nil {
		logger.Error("user export: links query", zap.Error(err))
		errorResponse(w, "Failed to build export", 500)
		return
	}
	for rows.Next() {
		var sc, linkURL, title string
		var clicks int64
		var createdAt time.Time
		if serr := rows.Scan(&sc, &linkURL, &title, &clicks, &createdAt); serr != nil {
			rows.Close()
			logger.Error("user export: scan link", zap.Error(serr))
			errorResponse(w, "Failed to build export", 500)
			return
		}
		codes = append(codes, sc)
		csvBuf.WriteString(fmt.Sprintf("%s,%s,%s,%d,%s\n",
			csvEscape(sc), csvEscape(linkURL), csvEscape(title), clicks, createdAt.UTC().Format(time.RFC3339)))
	}
	if rerr := rows.Err(); rerr != nil {
		rows.Close()
		logger.Error("user export: iterate links", zap.Error(rerr))
		errorResponse(w, "Failed to build export", 500)
		return
	}
	rows.Close()

	// Per-day click breakdown across all the user's links.
	csvBuf.WriteString("\ndate,short_code,clicks,unique_visitors\n")
	if len(codes) > 0 {
		aRows, aErr := db.Pool.Query(exportCtx,
			`SELECT TO_CHAR(DATE(created_at), 'YYYY-MM-DD'), short_code, COUNT(*), COUNT(DISTINCT ip)
			 FROM analytics_events
			 WHERE short_code = ANY($1)
			 GROUP BY DATE(created_at), short_code
			 ORDER BY DATE(created_at) DESC, COUNT(*) DESC
			 LIMIT $2`, codes, maxExportAnalyticsRows)
		if aErr != nil {
			logger.Error("user export: analytics query", zap.Error(aErr))
			errorResponse(w, "Failed to build export", 500)
			return
		}
		for aRows.Next() {
			var date, sc string
			var clicks, unique int
			if serr := aRows.Scan(&date, &sc, &clicks, &unique); serr != nil {
				aRows.Close()
				logger.Error("user export: scan analytics", zap.Error(serr))
				errorResponse(w, "Failed to build export", 500)
				return
			}
			csvBuf.WriteString(fmt.Sprintf("%s,%s,%d,%d\n", date, csvEscape(sc), clicks, unique))
		}
		if rerr := aRows.Err(); rerr != nil {
			aRows.Close()
			logger.Error("user export: iterate analytics", zap.Error(rerr))
			errorResponse(w, "Failed to build export", 500)
			return
		}
		aRows.Close()
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="trims-data-export.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(csvBuf.String()))
}

// generateDeletionCode returns an 8-char uppercase alphanumeric confirmation
// code using an unambiguous charset (no 0/O/1/I) for easy transcription.
func generateDeletionCode() string {
	const charset = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%08d", time.Now().UnixNano()%100000000)
	}
	for i := range b {
		b[i] = charset[int(b[i])%len(charset)]
	}
	return string(b)
}

// accountDeletionCodeHandler emails a one-time confirmation code required to
// delete the account. POST /api/users/me/delete-code
func accountDeletionCodeHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	// Rate limit: 3 code requests per 15 minutes per user (fails open if Redis down).
	if !cache.AllowN(ctx, "acctdel:"+userID, 3, 15*time.Minute) {
		errorResponse(w, "Too many requests. Please wait a few minutes and try again.", http.StatusTooManyRequests)
		return
	}
	var email string
	if err := db.Pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, userID).Scan(&email); err != nil {
		errorResponse(w, "User not found", 404)
		return
	}
	code := generateDeletionCode()
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO account_deletion_codes (user_id, code_hash, expires_at) VALUES ($1, $2, NOW() + INTERVAL '15 minutes')`,
		userID, tokenHashValue(code)); err != nil {
		errorResponse(w, "Failed to create confirmation code", 500)
		return
	}
	if auth.EmailSender != nil {
		if err := auth.EmailSender.SendAccountDeletionCode(ctx, email, code); err != nil {
			logger.Error("send account deletion code", zap.Error(err), zap.String("email", email))
		}
	} else if auth.DevTokenLoggingAllowed() {
		logger.Warn("email sender not configured: account deletion code logged only (development)", zap.String("code", code))
	} else {
		// Never log the code outside development: with it, log access
		// plus a session is enough to delete the account.
		logger.Error("email sender not configured: account deletion code NOT sent", zap.String("user", userID))
	}
	jsonResponse(w, map[string]any{"success": true, "message": "Confirmation code sent to your email."}, 200)
}

// leaveWorkspacesHandler removes the caller from every workspace they are a
// member of but do not own. You can't "leave" a workspace you own (delete or
// transfer it instead). POST /api/users/me/leave-workspaces
func leaveWorkspacesHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	if !requireSessionAuth(w, r) {
		return
	}
	// The workspaces left take the user's keys and tokens for them along
	// (revokeMemberCredentials), in one transaction.
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		errorResponse(w, "Failed to leave workspaces", 500)
		return
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx,
		`DELETE FROM workspace_members wm
		 USING workspaces w
		 WHERE wm.user_id = $1 AND wm.workspace_id = w.id
		   AND w.owner_id <> $1 AND w.deleted_at IS NULL
		 RETURNING wm.workspace_id::text`,
		userID)
	if err != nil {
		logger.Error("leave workspaces", zap.Error(err))
		errorResponse(w, "Failed to leave workspaces", 500)
		return
	}
	left := []string{}
	for rows.Next() {
		var ws string
		if rows.Scan(&ws) == nil {
			left = append(left, ws)
		}
	}
	rows.Close()
	err = rows.Err()
	for _, ws := range left {
		if err != nil {
			break
		}
		err = revokeMemberCredentials(ctx, tx, ws, userID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		logger.Error("leave workspaces", zap.Error(err))
		errorResponse(w, "Failed to leave workspaces", 500)
		return
	}
	jsonResponse(w, map[string]any{"success": true, "left": len(left)}, 200)
}

// userTimeZone loads the zone a user has chosen, falling back to UTC.
//
// Server-rendered output (PDF reports, scheduled report emails) has no browser
// to ask, so it reads the stored preference. UTC is the fallback rather than the
// server's local zone: the process's zone is an accident of deployment and would
// make the same report render differently after a host migration.
//
// Never returns nil, so callers can format without a guard.
func userTimeZone(ctx context.Context, userID string) *time.Location {
	if userID == "" || db.Pool == nil {
		return time.UTC
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var tz string
	if err := db.Pool.QueryRow(dbCtx,
		`SELECT COALESCE(timezone, '') FROM users WHERE id = $1`, userID).Scan(&tz); err != nil {
		return time.UTC
	}
	if !isValidTimeZone(tz) {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}

// isValidTimeZone reports whether name is a time zone this server can load.
//
// Validated here rather than with a CHECK constraint on the column: the IANA
// database gains and renames zones a few times a year, and a hard-coded list
// would start rejecting legitimate values. time.LoadLocation consults the
// system/embedded tzdb, so it tracks whatever the runtime knows.
//
// The empty string is rejected explicitly. LoadLocation("") succeeds and returns
// UTC, which would store "" as though the user had chosen UTC when they
// meant "clear my preference".
func isValidTimeZone(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	// "Local" is accepted by LoadLocation but means the SERVER's zone, which is
	// meaningless as a stored user preference and would render differently
	// depending on where the process runs.
	if name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

func userUpdateHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	writeUser := func(nameValue *string, avatarValue *string, timezoneValue *string) {
		updates := []string{}
		args := []any{}
		if nameValue != nil {
			trimmed := strings.TrimSpace(*nameValue)
			if n := len([]rune(trimmed)); n < 1 || n > 100 {
				errorResponse(w, "Name must be between 1 and 100 characters", 400)
				return
			}
			args = append(args, trimmed)
			updates = append(updates, fmt.Sprintf("name = $%d", len(args)))
		}
		if avatarValue != nil {
			args = append(args, strings.TrimSpace(*avatarValue))
			updates = append(updates, fmt.Sprintf("avatar_url = $%d", len(args)))
		}
		if timezoneValue != nil {
			tz := strings.TrimSpace(*timezoneValue)
			if tz == "" {
				// Explicitly clearing the preference means "follow my browser".
				args = append(args, nil)
			} else {
				if !isValidTimeZone(tz) {
					errorResponse(w, "Unknown time zone. Use an IANA name such as Europe/London.", 400)
					return
				}
				args = append(args, tz)
			}
			updates = append(updates, fmt.Sprintf("timezone = $%d", len(args)))
		}
		if len(updates) == 0 {
			errorResponse(w, "No fields to update", 400)
			return
		}
		args = append(args, userID)
		query := fmt.Sprintf(`UPDATE users SET %s, updated_at = NOW() WHERE id = $%d RETURNING id::text, email, COALESCE(name,''), COALESCE(avatar_url,''), COALESCE(timezone,'')`, strings.Join(updates, ", "), len(args))
		var id, email, name, avatar, timezone string
		if err := db.Pool.QueryRow(ctx, query, args...).Scan(&id, &email, &name, &avatar, &timezone); err != nil {
			logger.Error("update user profile", zap.Error(err))
			errorResponse(w, "Failed to update user", 500)
			return
		}
		// Answer with the same object GET /auth/me serves (top-level fields:
		// id, email, name, picture, email_verified, platform_role, totp_enabled,
		// has_password, timezone) so the client can drop it straight into its
		// session cache. "user" is kept for existing callers that read
		// res.user.{name,avatar_url,...}.
		resp, perr := auth.UserProfile(ctx, userID)
		if perr != nil || resp == nil {
			resp = map[string]any{
				"id": id, "email": email, "name": name, "picture": avatar, "timezone": timezone,
			}
		}
		resp["user"] = map[string]any{
			"id": id, "email": email, "name": name, "avatar_url": avatar, "picture": avatar, "timezone": timezone,
		}
		jsonResponse(w, resp, 200)
	}
	switch r.Method {
	case http.MethodPatch:
		var req struct {
			Name      *string `json:"name"`
			AvatarURL *string `json:"avatar_url"`
			Timezone  *string `json:"timezone"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		writeUser(req.Name, req.AvatarURL, req.Timezone)
	case http.MethodPost:
		updateUserProfile(w, r, writeUser)
	case http.MethodDelete:
		deleteUserAccount(w, r, ctx, userID)
	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// updateUserProfile answers POST /api/users/me.
func updateUserProfile(w http.ResponseWriter, r *http.Request, writeUser func(nameValue *string, avatarValue *string, timezoneValue *string)) {
	if err := r.ParseMultipartForm(2 << 20); err != nil {
		errorResponse(w, "Invalid multipart form", 400)
		return
	}
	file, _, err := r.FormFile("avatar")
	if err != nil {
		errorResponse(w, "avatar file is required", 400)
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 2<<20+1))
	if err != nil {
		errorResponse(w, "Failed to read avatar", 400)
		return
	}
	if len(data) == 0 || len(data) > 2<<20 {
		errorResponse(w, "Avatar must be between 1 byte and 2MB", 400)
		return
	}
	contentType := http.DetectContentType(data)
	switch contentType {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		errorResponse(w, "Unsupported avatar format", 400)
		return
	}
	avatarDataURL := "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(data)
	writeUser(nil, &avatarDataURL, nil)
}

// deleteUserAccount answers DELETE /api/users/me.
func deleteUserAccount(w http.ResponseWriter, r *http.Request, ctx context.Context, userID string) {
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	// Deletion is confirmed with a one-time code emailed to the account
	// owner (proof of email possession) rather than a password: works
	// uniformly for password and Google accounts.
	code := strings.ToUpper(strings.TrimSpace(req.Code))
	if code == "" {
		errorResponse(w, "Confirmation code is required", 400)
		return
	}
	var codeID string
	err := db.Pool.QueryRow(ctx,
		`SELECT id FROM account_deletion_codes
			 WHERE user_id = $1 AND code_hash = $2 AND used = false AND expires_at > NOW()
			 ORDER BY created_at DESC LIMIT 1`,
		userID, tokenHashValue(code)).Scan(&codeID)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Invalid or expired confirmation code", 400)
		return
	}
	if err != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	// Cancel the paid subscription of every workspace this user owns before
	// anything is deleted. Same rule as deleting a single workspace: if a live
	// subscription cannot be canceled, stop, so the customer is never billed
	// for workspaces that no longer exist. This runs before the code is
	// burned, so the user can retry with the same code.
	// CancelWorkspaceSubscription is idempotent and a no-op for free workspaces.
	ownedIDs := []string{}
	{
		wr, e := db.Pool.Query(ctx,
			`SELECT id::text FROM workspaces WHERE owner_id = $1 AND deleted_at IS NULL`, userID)
		if e != nil {
			logger.Error("account deletion: list owned workspaces for billing cancel", zap.Error(e))
			errorResponse(w, "Could not complete deletion. Please try again.", 500)
			return
		}
		for wr.Next() {
			var wsID string
			if wr.Scan(&wsID) == nil {
				ownedIDs = append(ownedIDs, wsID)
			}
		}
		wr.Close()
		for _, wsID := range ownedIDs {
			if cErr := billing.CancelWorkspaceSubscription(ctx, wsID); cErr != nil {
				logger.Error("account deletion: cancel workspace subscription failed",
					zap.String("user_id", userID), zap.String("workspace_id", wsID), zap.Error(cErr))
				errorResponse(w, "We couldn't cancel a subscription on one of your workspaces with the billing provider, so your account was not deleted. Please try again in a few minutes, or cancel the subscription from Billing first.", http.StatusBadGateway)
				return
			}
		}
	}
	// Burn the one-time code before proceeding. If this fails the code stays
	// replayable, so treat it as fatal rather than discarding the error.
	burn, mErr := db.Pool.Exec(ctx,
		`UPDATE account_deletion_codes SET used = true WHERE id = $1 AND used = false`, codeID)
	if mErr != nil {
		logger.Error("account deletion: consume code", zap.Error(mErr))
		errorResponse(w, "Could not complete deletion. Please try again.", 500)
		return
	}
	// A parallel request already spent this code. Only one may proceed.
	if burn.RowsAffected() == 0 {
		errorResponse(w, "Invalid or expired confirmation code", 400)
		return
	}
	// Collect the user's domain-namespaced redirect cache keys up-front so we
	// can evict them after the account is deactivated.
	linkCodes := []string{}
	if cr, e := db.Pool.Query(ctx, `
			SELECT l.alias, COALESCE(d.domain, '')
			FROM links l
			LEFT JOIN domains d ON d.id = l.domain_id AND d.verified = true AND d.deleted_at IS NULL
			WHERE l.user_id = $1 AND l.deleted_at IS NULL
			  AND (l.workspace_id IS NULL OR l.workspace_id = ANY($2::uuid[]))`, userID, ownedIDs); e == nil {
		for cr.Next() {
			var a, dh string
			if cr.Scan(&a, &dh) == nil {
				linkCodes = append(linkCodes, redirectCacheKey(strings.ToLower(dh), a))
			}
		}
		cr.Close()
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer tx.Rollback(ctx)
	// Soft-delete rather than hard DELETE: a hard delete fails with foreign-key
	// violations the moment the user owns any data, and is irreversible. We
	// revoke all sessions, soft-delete the user's links + owned workspaces,
	// drop memberships, and anonymize the account (which also frees the email
	// address so it can be re-registered later).
	if _, err := tx.Exec(ctx, `UPDATE users SET token_version = token_version + 1, updated_at = NOW() WHERE id = $1`, userID); err != nil {
		errorResponse(w, "Failed to delete account", 500)
		return
	}
	if err := softDeleteAccountLinks(ctx, tx, userID, ownedIDs); err != nil {
		errorResponse(w, "Failed to delete account", 500)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE workspaces SET deleted_at = NOW(), updated_at = NOW() WHERE owner_id = $1 AND deleted_at IS NULL`, userID); err != nil {
		errorResponse(w, "Failed to delete account", 500)
		return
	}
	// Teammates' links and the custom domains of those workspaces go too, as
	// when one workspace is deleted.
	wsCacheKeys, wsHosts, err := workspaceDeletionCleanup(ctx, tx, ownedIDs)
	if err != nil {
		logger.Error("account deletion: workspace links and domains", zap.Error(err))
		errorResponse(w, "Failed to delete account", 500)
		return
	}
	if _, err := tx.Exec(ctx, `DELETE FROM workspace_members WHERE user_id = $1`, userID); err != nil {
		errorResponse(w, "Failed to delete account", 500)
		return
	}
	// API keys and developer tokens authenticate as this user row, which
	// survives (anonymised below). They were left live, so a key made before
	// the deletion kept working after it: a legacy key passes RequireAuth on
	// the user row alone, and a token for a workspace the user did not own
	// keeps its workspace. Revoke both here, in the same transaction.
	if _, err := tx.Exec(ctx, `UPDATE api_keys SET revoked_at = NOW() WHERE user_id = $1 AND revoked_at IS NULL`, userID); err != nil {
		logger.Error("account deletion: revoke api keys", zap.Error(err))
		errorResponse(w, "Failed to delete account", 500)
		return
	}
	if _, err := tx.Exec(ctx, `DELETE FROM api_tokens WHERE user_id = $1`, userID); err != nil {
		logger.Error("account deletion: delete api tokens", zap.Error(err))
		errorResponse(w, "Failed to delete account", 500)
		return
	}
	// Anonymise the email and clear every sign-in credential. A surviving
	// google_id would let "Sign in with Google" match the row and restore the
	// deleted account. Password and TOTP secrets are cleared too, so nothing can
	// authenticate as this row again.
	if _, err := tx.Exec(ctx,
		`UPDATE users SET email = 'deleted+' || id::text || '@deleted.trims.local',
			        name = 'Deleted User', avatar_url = NULL,
			        google_id = NULL, password_hash = NULL,
			        totp_secret = NULL, totp_enabled = false,
			        email_verified = false,
			        updated_at = NOW()
			  WHERE id = $1`,
		userID); err != nil {
		logger.Error("account deletion: anonymise user", zap.Error(err))
		errorResponse(w, "Failed to delete account", 500)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		errorResponse(w, "Failed to delete account", 500)
		return
	}
	// Stop the user's links from redirecting immediately + drop the session.
	for _, c := range linkCodes {
		evictRedirectCache(c)
	}
	evictWorkspaceDeletionCaches(ctx, ownedIDs, wsCacheKeys, wsHosts)
	for _, id := range ownedIDs {
		saas.InvalidateWorkspacePlanCache(id)
	}
	// Revoke every refresh token and session row (token_version was already
	// bumped in the transaction; this also kills the refresh families).
	if err := auth.RevokeAllUserSessions(ctx, userID); err != nil {
		logger.Error("account deletion: revoke sessions", zap.String("user_id", userID), zap.Error(err))
	}
	auth.InvalidateTokenVersionCache(userID)
	jsonResponse(w, map[string]any{"success": true}, 200)
}
