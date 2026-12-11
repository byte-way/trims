package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"go.uber.org/zap"
)

func bulkLinksHandler(w http.ResponseWriter, r *http.Request) {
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

	var req struct {
		Action   string   `json:"action"`
		LinkIDs  []string `json:"link_ids"`
		FolderID *string  `json:"folder_id"`
		TagIDs   []string `json:"tag_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	if len(req.LinkIDs) == 0 {
		errorResponse(w, "link_ids required", 400)
		return
	}
	if len(req.LinkIDs) > MaxBulkLinks {
		errorResponse(w, fmt.Sprintf(
			"You can only act on up to %d links per request. Got %d.",
			MaxBulkLinks, len(req.LinkIDs)),
			http.StatusUnprocessableEntity)
		return
	}

	if len(req.TagIDs) > MaxBulkTags {
		errorResponse(w, fmt.Sprintf(
			"You can only act on up to %d tags per request. Got %d.",
			MaxBulkTags, len(req.TagIDs)),
			http.StatusUnprocessableEntity)
		return
	}

	// Resolve which of the requested links the caller may act on. Every action
	// below operates on this filtered set, and `affected` reports the real row
	// count, not the request length. Every bulk action mutates, so it needs write
	// access (editor+ in the link's workspace, or ownership of a personal link).
	linkIDs, err := linksWritableByUser(ctx, req.LinkIDs, userID)
	if err != nil {
		logger.Error("bulk links: resolve accessible links", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	if len(linkIDs) == 0 {
		errorResponse(w, "No matching links found", 404)
		return
	}

	affected := int64(0)
	switch req.Action {
	// archive/unarchive toggle the `archived` column, as archiveLinkHandler does
	// for a single link. deleted_at is a different thing: redirectHandler filters
	// on it, so writing it would take the short URL offline, and clearing it would
	// resurrect deleted links.
	case "archive":
		tag, err := db.Pool.Exec(ctx,
			`UPDATE links SET archived = TRUE, updated_at = NOW() WHERE id = ANY($1::uuid[]) AND deleted_at IS NULL`,
			linkIDs)
		if err != nil {
			errorResponse(w, "Failed to archive links", 500)
			return
		}
		affected = tag.RowsAffected()

	case "unarchive":
		tag, err := db.Pool.Exec(ctx,
			`UPDATE links SET archived = FALSE, updated_at = NOW() WHERE id = ANY($1::uuid[]) AND deleted_at IS NULL`,
			linkIDs)
		if err != nil {
			errorResponse(w, "Failed to unarchive links", 500)
			return
		}
		affected = tag.RowsAffected()

	case "delete":
		tag, err := db.Pool.Exec(ctx,
			`UPDATE links SET deleted_at = NOW(), updated_at = NOW() WHERE id = ANY($1::uuid[]) AND deleted_at IS NULL`,
			linkIDs)
		if err != nil {
			errorResponse(w, "Failed to delete links", 500)
			return
		}
		affected = tag.RowsAffected()
		// Deleted links must stop redirecting from cache, and subscribers get
		// one link.deleted per link.
		for _, id := range linkIDs {
			evictRedirectCacheForLink(ctx, id)
			dispatchLinkEvent(ctx, "link.deleted", id)
		}

	case "move":
		if req.FolderID == nil {
			errorResponse(w, "folder_id required for move action", 400)
			return
		}
		folderID := strings.TrimSpace(*req.FolderID)
		if folderID == "" {
			errorResponse(w, "folder_id required for move action", 400)
			return
		}
		// The destination folder must live in a workspace the caller belongs to, so
		// links cannot be filed into another tenant's folder.
		accessibleFolder, err := folderAccessibleToUser(ctx, folderID, userID)
		if err != nil {
			logger.Error("bulk links: validate folder", zap.Error(err))
			errorResponse(w, "Database error", 500)
			return
		}
		if !accessibleFolder {
			errorResponse(w, "Folder not found", 404)
			return
		}
		// The folder must also be in each link's own workspace. folderAccessibleToUser
		// only checks membership at any role, so a viewer in workspace B could file
		// workspace A's links into B's folders. Links in other workspaces are skipped.
		tag, err := db.Pool.Exec(ctx,
			`UPDATE links l SET folder_id = f.id, updated_at = NOW()
			   FROM folders f
			  WHERE f.id = $1::uuid AND f.workspace_id = l.workspace_id
			    AND l.id = ANY($2::uuid[]) AND l.deleted_at IS NULL`,
			folderID, linkIDs)
		if err != nil {
			errorResponse(w, "Failed to move links", 500)
			return
		}
		affected = tag.RowsAffected()

	case "add_tags":
		if len(req.TagIDs) == 0 {
			errorResponse(w, "tag_ids required for add_tags action", 400)
			return
		}
		tagIDs, err := tagsAccessibleToUser(ctx, req.TagIDs, userID)
		if err != nil {
			logger.Error("bulk links: resolve accessible tags", zap.Error(err))
			errorResponse(w, "Database error", 500)
			return
		}
		if len(tagIDs) == 0 {
			errorResponse(w, "No matching tags found", 404)
			return
		}
		// One set-based statement instead of the previous nested NxM loop of
		// individually-executed inserts with discarded errors. A tag is attached only
		// to links in its own workspace: tagsAccessibleToUser checks membership at any
		// role, so a viewer in workspace B could tag workspace A's links with B's tags.
		tag, err := db.Pool.Exec(ctx,
			`INSERT INTO link_tags (link_id, tag_id)
			 SELECT l.id, t.id
			   FROM links l
			   JOIN tags t ON t.workspace_id = l.workspace_id
			  WHERE l.id = ANY($1::uuid[]) AND t.id = ANY($2::uuid[])
			 ON CONFLICT DO NOTHING`,
			linkIDs, tagIDs)
		if err != nil {
			logger.Error("bulk links: add tags", zap.Error(err))
			errorResponse(w, "Failed to add tags", 500)
			return
		}
		affected = tag.RowsAffected()

	case "remove_tags":
		if len(req.TagIDs) == 0 {
			errorResponse(w, "tag_ids required for remove_tags action", 400)
			return
		}
		tagIDs, err := tagsAccessibleToUser(ctx, req.TagIDs, userID)
		if err != nil {
			logger.Error("bulk links: resolve accessible tags", zap.Error(err))
			errorResponse(w, "Database error", 500)
			return
		}
		if len(tagIDs) == 0 {
			errorResponse(w, "No matching tags found", 404)
			return
		}
		tag, err := db.Pool.Exec(ctx,
			`DELETE FROM link_tags WHERE link_id = ANY($1::uuid[]) AND tag_id = ANY($2::uuid[])`,
			linkIDs, tagIDs)
		if err != nil {
			errorResponse(w, "Failed to remove tags", 500)
			return
		}
		affected = tag.RowsAffected()

	default:
		errorResponse(w, "Invalid action", 400)
		return
	}

	jsonResponse(w, map[string]any{
		"success":  true,
		"affected": affected,
	}, 200)
}

// Bulk Create Links
//
// Mirrors Dub's POST /links/bulk: accept up to MaxBulkLinks items per request
// and create each one through the same pipeline as POST /api/links.
// Returns per-item results so callers can see partial successes.
const MaxBulkLinks = 100

// MaxBulkTags caps the tag_ids array on /api/links/bulk, so a request cannot
// pair 100 links with an unbounded tag list and amplify into an arbitrarily
// large write.
const MaxBulkTags = 100

type bulkCreateLinkResult struct {
	Index   int             `json:"index"`
	Status  int             `json:"status"`
	Success bool            `json:"success"`
	Error   string          `json:"error,omitempty"`
	Link    json.RawMessage `json:"link,omitempty"`
}

func bulkCreateLinksHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}

	// Decode as raw messages so we can re-serialize each item back into a body
	// for createLinkHandler without losing fields it understands.
	var items []json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&items); err != nil {
		errorResponse(w, "Body must be a JSON array of link objects", 400)
		return
	}
	if len(items) == 0 {
		errorResponse(w, "No links provided. Include at least one link.", 400)
		return
	}
	if len(items) > MaxBulkLinks {
		errorResponse(w, fmt.Sprintf(
			"You can only create up to %d links per request. Got %d.",
			MaxBulkLinks, len(items)),
			http.StatusUnprocessableEntity)
		return
	}

	results := make([]bulkCreateLinkResult, len(items))
	createdCount := 0

	for i, raw := range items {
		// Forward the original request context (auth, IP, headers) by cloning the
		// inbound request and replacing only the body.
		sub := r.Clone(r.Context())
		sub.Body = io.NopCloser(bytes.NewReader(raw))
		sub.ContentLength = int64(len(raw))
		sub.Method = http.MethodPost
		sub.URL = &url.URL{Path: "/api/links"}

		rec := httptest.NewRecorder()
		createLinkHandler(rec, sub)

		res := bulkCreateLinkResult{Index: i, Status: rec.Code, Success: rec.Code >= 200 && rec.Code < 300}
		body := rec.Body.Bytes()
		if res.Success {
			res.Link = json.RawMessage(body)
			createdCount++
		} else {
			// Try to extract a "message" field for nicer client UX
			var errBody struct {
				Message string `json:"message"`
				Error   string `json:"error"`
			}
			if json.Unmarshal(body, &errBody) == nil {
				if errBody.Message != "" {
					res.Error = errBody.Message
				} else if errBody.Error != "" {
					res.Error = errBody.Error
				}
			}
			if res.Error == "" {
				res.Error = http.StatusText(rec.Code)
			}
		}
		results[i] = res
	}

	status := http.StatusOK
	if createdCount == 0 {
		// All failed -> return 422 so clients can detect outright failure
		status = http.StatusUnprocessableEntity
	} else if createdCount < len(items) {
		// Partial success
		status = http.StatusMultiStatus
	}

	jsonResponse(w, map[string]any{
		"created": createdCount,
		"failed":  len(items) - createdCount,
		"total":   len(items),
		"results": results,
	}, status)
}
