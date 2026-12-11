package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/bio"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
)

// The link-provisioning implementation behind bio.LinkProvisioner.
//
// It lives in internal/app because everything it needs does: short-code generation, the
// links table, the redirect cache, and the cross-namespace trigger that stops an alias
// colliding with a bio slug. internal/bio declares the interface and calls it; this
// supplies the one real implementation, so bio pages create links exactly the way the
// rest of the product does rather than through a parallel path free to drift.

// bioEnsureLink creates or retargets the short link behind one bio block destination.
func bioEnsureLink(ctx context.Context, in bio.EnsureLinkInput) (bio.EnsureLinkResult, error) {
	if db.Pool == nil {
		return bio.EnsureLinkResult{}, errors.New("database unavailable")
	}
	url := strings.TrimSpace(in.URL)
	if url == "" {
		return bio.EnsureLinkResult{}, errors.New("no destination")
	}
	// Re-checked here even though PageSchema.Validate already ran. This function is the
	// boundary that writes a row the redirect handler will later send visitors to, and a
	// second cheap check at the write is worth more than trusting a caller.
	if err := validateBioDestination(url); err != nil {
		return bio.EnsureLinkResult{}, err
	}

	title := bioLinkTitle(in.PageSlug, in.Label)

	// Retarget an existing link
	//
	// The short URL is the thing a creator may already have printed, and its click
	// history is the reason the link exists. Changing the destination must keep both, so
	// this is an UPDATE and never a new code.
	if strings.TrimSpace(in.ExistingLinkID) != "" {
		dbCtx, cancel := db.WithTimeout(ctx)
		var alias string
		err := db.Pool.QueryRow(dbCtx, `
			UPDATE links
			   SET original_url = $1, destination_url = $1, title = $2, updated_at = NOW()
			 WHERE id = $3::uuid
			   AND workspace_id = $4::uuid
			   AND deleted_at IS NULL
			RETURNING alias
		`, url, title, in.ExistingLinkID, in.WorkspaceID).Scan(&alias)
		cancel()

		if err == nil {
			// The cached redirect still points at the old destination. Without this the
			// short URL keeps sending visitors to the previous URL until the cache TTL
			// expires, which reads as "editing my bio page did nothing".
			bioEvictRedirect(ctx, alias)
			return bio.EnsureLinkResult{LinkID: in.ExistingLinkID, ShortURL: bioShortURL(alias)}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return bio.EnsureLinkResult{}, err
		}
		// No such link in this workspace any more: deleted from the Links page, most
		// likely. Fall through and mint a new one rather than leaving the block pointing
		// at nothing.
	}

	// Create a new link
	//
	// Retried because two things can collide: the random code (vanishingly unlikely) and
	// the cross-namespace trigger from migration 067, which refuses an alias a live bio
	// page already owns. Both surface as a unique violation, and both are fixed by
	// generating another code.
	var lastErr error
	for attempt := 0; attempt < maxShortCodeRetries; attempt++ {
		code, err := generateShortCode()
		if err != nil {
			return bio.EnsureLinkResult{}, err
		}
		dbCtx, cancel := db.WithTimeout(ctx)
		var linkID string
		err = db.Pool.QueryRow(dbCtx, `
			INSERT INTO links (user_id, workspace_id, short_code, alias,
			                   original_url, destination_url, title, domain_id)
			VALUES ($1::uuid, $2::uuid, $3, $3, $4, $4, $5, NULL)
			RETURNING id::text
		`, in.UserID, in.WorkspaceID, code, url, title).Scan(&linkID)
		cancel()

		if err == nil {
			return bio.EnsureLinkResult{LinkID: linkID, ShortURL: bioShortURL(code)}, nil
		}
		lastErr = err
		if !bioIsUniqueViolation(err) {
			// Not a collision: retrying will not help.
			return bio.EnsureLinkResult{}, err
		}
	}
	return bio.EnsureLinkResult{}, fmt.Errorf("could not allocate a short code after %d attempts: %w",
		maxShortCodeRetries, lastErr)
}

// bioLinkTitle names the link so the Links list is readable.
//
// Auto-created links appear alongside hand-made ones, and a page with twelve blocks would
// otherwise add twelve rows of random seven-character codes with no indication of where
// they came from or why they cannot be deleted safely.
func bioLinkTitle(pageSlug, label string) string {
	l := strings.TrimSpace(label)
	if len(l) > 80 {
		l = l[:80]
	}
	p := strings.TrimSpace(pageSlug)
	switch {
	case p != "" && l != "":
		return "Bio /" + p + ": " + l
	case p != "":
		return "Bio /" + p
	case l != "":
		return "Bio: " + l
	}
	return "Bio page link"
}

// bioShortURL builds the absolute short URL from the public origin.
//
// publicWebOrigin, not BASE_URL: in production BASE_URL is api.trims.app while visitors
// use trims.app, and this value is rendered into a creator's public page. Falls back to a
// root-relative path rather than inventing a host, for the same reason bio.PublicURL does.
func bioShortURL(alias string) string {
	origin := strings.TrimRight(publicWebOrigin(), "/")
	if origin == "" {
		return "/" + alias
	}
	return origin + "/" + alias
}

// bioEvictRedirect clears the cached redirect for a retargeted alias.
//
// Platform namespace only: auto-created bio links always have domain_id NULL, so the
// cache key is the bare alias.
func bioEvictRedirect(ctx context.Context, alias string) {
	if alias == "" {
		return
	}
	cacheCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	if err := cache.DeleteRedirectAndNegative(cacheCtx, redirectCacheKey("", alias)); err != nil && logger != nil {
		logger.Warn("bio link cache evict failed", zap.String("alias", alias), zap.Error(err))
	}
}

// validateBioDestination allows only the schemes a short link can meaningfully redirect
// to. mailto:/tel: never reach here, internal/bio skips them, so this is http(s) only.
func validateBioDestination(u string) error {
	l := strings.ToLower(u)
	if !strings.HasPrefix(l, "http://") && !strings.HasPrefix(l, "https://") {
		return errors.New("destination must be an http or https URL")
	}
	if len(u) > 2048 {
		return errors.New("destination is too long")
	}
	return nil
}

func bioIsUniqueViolation(err error) bool {
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) {
		return pgErr.SQLState() == "23505"
	}
	return false
}
