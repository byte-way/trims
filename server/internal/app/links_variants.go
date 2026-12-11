package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
)

func abVariantsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 5 || parts[4] != "ab-variants" {
		errorResponse(w, "Invalid path", 400)
		return
	}
	linkID := parts[3]

	var req struct {
		Enabled  bool `json:"enabled"`
		Variants []struct {
			DestinationURL string `json:"destination_url"`
			Weight         int    `json:"weight"`
			Name           string `json:"name"`
		} `json:"variants"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	// Creator-or-workspace-member access with the editor+ rule.
	if !authorizeLinkWrite(w, r, linkID, userID) {
		return
	}

	// A/B testing is a higher-tier (intermediate+) feature.
	if req.Enabled {
		plan, _ := saas.GetUserPlan(ctx, userID)
		if !saas.HasFeature(plan, saas.FeatureABTesting) {
			saas.WriteUpgradeRequired(w, saas.FeatureABTesting, saas.UpgradeMessage(saas.FeatureABTesting, "A/B testing"))
			return
		}
	}

	// Cap the variant list and validate every destination through the same
	// SSRF/private-IP guard as any other link destination.
	if len(req.Variants) > maxABVariants {
		errorResponse(w, fmt.Sprintf("You can set at most %d variants", maxABVariants), http.StatusUnprocessableEntity)
		return
	}
	type validatedVariant struct {
		URL    string
		Weight int
		Name   string
	}
	variants := make([]validatedVariant, 0, len(req.Variants))
	// Variants are scanned like every other destination a link can serve. They were
	// only validated, so a weight-100 variant was a way around the malicious-URL check.
	scan := linkScanEnabled(ctx, linkID)
	for _, v := range req.Variants {
		if strings.TrimSpace(v.DestinationURL) == "" || v.Weight < 0 || v.Weight > 100 {
			continue
		}
		validated, verr := validateRedirectURLForCreate(ctx, strings.TrimSpace(v.DestinationURL))
		if verr != nil {
			errorResponse(w, "Invalid variant URL: "+verr.Error(), 400)
			return
		}
		if destinationFlagged(ctx, validated, scan) {
			errorResponse(w, "A variant URL has been flagged as potentially dangerous and cannot be used", 400)
			return
		}
		variants = append(variants, validatedVariant{URL: validated, Weight: v.Weight, Name: v.Name})
	}

	// Validate weights sum to 100 if enabled
	if req.Enabled {
		totalWeight := 0
		for _, v := range variants {
			totalWeight += v.Weight
		}
		if totalWeight != 100 {
			errorResponse(w, "Variant weights must sum to 100", 400)
			return
		}
	}

	// Update link ab_enabled flag
	dbCtx, cancel := db.WithTimeout(ctx)
	_, err := db.Pool.Exec(dbCtx, `UPDATE links SET ab_enabled=$1 WHERE id::text=$2`, req.Enabled, linkID)
	cancel()
	if err != nil {
		errorResponse(w, "Failed to update link", 500)
		return
	}

	// Delete existing variants
	dbCtx, cancel = db.WithTimeout(ctx)
	_, err = db.Pool.Exec(dbCtx, `DELETE FROM link_ab_variants WHERE link_id::text=$1`, linkID)
	cancel()
	if err != nil {
		errorResponse(w, "Failed to update variants", 500)
		return
	}

	// Insert new variants
	insCtx, insCancel := db.WithTimeout(ctx)
	defer insCancel()
	for _, v := range variants {
		if _, err := db.Pool.Exec(insCtx,
			`INSERT INTO link_ab_variants (link_id, destination_url, weight, name) VALUES ($1::uuid, $2, $3, $4)`,
			linkID, v.URL, v.Weight, v.Name); err != nil {
			errorResponse(w, "Failed to create variant", 500)
			return
		}
	}

	// A/B routing changes the effective destination, so drop the cached redirect.
	evictRedirectCacheForLink(ctx, linkID)

	jsonResponse(w, map[string]any{"success": true}, 200)
}

// linkRotationHandler handles POST /api/links/:id/rotation
// Stores rotation URLs for round-robin distribution.
func linkRotationHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 5 || parts[4] != "rotation" {
		errorResponse(w, "Invalid path", 400)
		return
	}
	linkID := parts[3]

	// Creator-or-workspace-member access with the editor+ rule (was creator-only).
	if !authorizeLinkWrite(w, r, linkID, userID) {
		return
	}

	var req struct {
		Enabled bool     `json:"enabled"`
		URLs    []string `json:"urls"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	// Link rotation (round-robin A/B distribution) is a higher-tier feature:
	// gate turning it on behind the same entitlement as A/B testing so free/Pro
	// users get an upgrade prompt instead of enabling it.
	if req.Enabled {
		plan, _ := saas.GetUserPlan(ctx, userID)
		if !saas.HasFeature(plan, saas.FeatureABTesting) {
			saas.WriteUpgradeRequired(w, saas.FeatureABTesting, saas.UpgradeMessage(saas.FeatureABTesting, "Link rotation"))
			return
		}
	}

	// Cap the URL list and validate every destination: rotation URLs get the same
	// SSRF, private-IP and blocklist checks as every other link destination.
	if len(req.URLs) > maxRotationURLs {
		errorResponse(w, fmt.Sprintf("You can set at most %d rotation URLs", maxRotationURLs), http.StatusUnprocessableEntity)
		return
	}
	validatedRotationURLs := make([]string, 0, len(req.URLs))
	// Scanned like A/B variants; see abVariantsHandler.
	scan := linkScanEnabled(ctx, linkID)
	for _, u := range req.URLs {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		validated, verr := validateRedirectURLForCreate(ctx, u)
		if verr != nil {
			errorResponse(w, "Invalid rotation URL: "+verr.Error(), 400)
			return
		}
		if destinationFlagged(ctx, validated, scan) {
			errorResponse(w, "A rotation URL has been flagged as potentially dangerous and cannot be used", 400)
			return
		}
		validatedRotationURLs = append(validatedRotationURLs, validated)
	}

	// Update link rotation_enabled flag
	dbCtx, cancel := db.WithTimeout(ctx)
	_, err := db.Pool.Exec(dbCtx, `UPDATE links SET rotation_enabled=$1 WHERE id::text=$2`, req.Enabled, linkID)
	cancel()
	if err != nil {
		errorResponse(w, "Failed to update link", 500)
		return
	}

	// Delete existing rotation URLs
	dbCtx, cancel = db.WithTimeout(ctx)
	_, err = db.Pool.Exec(dbCtx, `DELETE FROM link_rotation_urls WHERE link_id::text=$1`, linkID)
	cancel()
	if err != nil {
		errorResponse(w, "Failed to update rotation URLs", 500)
		return
	}

	// Insert new rotation URLs
	if req.Enabled && len(validatedRotationURLs) > 0 {
		insCtx, insCancel := db.WithTimeout(ctx)
		defer insCancel()
		for i, u := range validatedRotationURLs {
			if _, err := db.Pool.Exec(insCtx,
				`INSERT INTO link_rotation_urls (link_id, destination_url, position) VALUES ($1::uuid, $2, $3)`,
				linkID, u, i); err != nil {
				errorResponse(w, "Failed to create rotation URL", 500)
				return
			}
		}
	}

	// Rotation changes the effective destination, so the cached redirect must go.
	evictRedirectCacheForLink(ctx, linkID)

	jsonResponse(w, map[string]any{"success": true}, 200)
}

// maxRotationURLs and maxABVariants cap user-supplied slices that each drive one
// INSERT.
const (
	maxRotationURLs = 50
	maxABVariants   = 50
)
