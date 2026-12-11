package app

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"go.uber.org/zap"
)

func csvImportHandler(w http.ResponseWriter, r *http.Request) {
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
	// The operator's creation pause covers imports too: up to 5000 links per request.
	if linkCreationPaused(ctx, w) {
		return
	}

	workspaceID, records, ok := readCSVImport(w, r, userID)
	if !ok {
		return
	}

	colMap := csvImportColumnsFor(records[0])

	// colMap is zero-initialized, so every index starts at 0 and an index check
	// cannot tell "column 0" from "missing". Presence is tracked explicitly, so a
	// CSV with no recognizable URL header is refused instead of reading column 0
	// as the destination, alias and title.
	if !colMap.urlFound {
		errorResponse(w, "Could not find a URL column in the CSV header", 400)
		return
	}

	// Rate limit: 1 import per workspace per hour, enforced via an atomic Redis
	// reservation (fails open if Redis is down). It is checked only after the CSV
	// parses and validates, so a malformed upload never burns the hourly quota.
	// Counting links created in the last hour would block an import whenever any
	// link had been created, not only a prior import.
	if !cache.AcquireRateLimit(ctx, "csv-import:"+workspaceID, time.Hour) {
		errorResponse(w, "Import rate limit exceeded (1 per hour per workspace)", 429)
		return
	}

	// Process rows
	imported := 0
	skipped := 0
	rowErrors := []map[string]any{}
	rejectRow := func(row int, reason string) {
		rowErrors = append(rowErrors, map[string]any{"row": row, "reason": reason})
	}

	// Start the transaction on its own context, with a deadline sized for a bulk
	// import and its cancel deferred immediately. Under db.WithTimeout's short
	// deadline a multi-thousand-row insert loop would time out, every later
	// statement would fail, and Postgres would abort the transaction.
	importCtx, importCancel := context.WithTimeout(ctx, csvImportTimeout)
	defer importCancel()

	tx, err := db.Pool.Begin(importCtx)
	if err != nil {
		errorResponse(w, "Failed to start transaction", 500)
		return
	}
	// Roll back unless we explicitly commit below. The deferred rollback does not
	// depend on an outer `err`, which a `:=` in the loop body would shadow.
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.Background())
		}
	}()

	for i, row := range records[1:] {
		if len(row) <= colMap.urlIdx {
			rejectRow(i+2, "Missing URL")
			continue
		}

		rawURL := strings.TrimSpace(row[colMap.urlIdx])
		if rawURL == "" {
			rejectRow(i+2, "Empty URL")
			continue
		}

		// Validate URL
		validatedURL, verr := validateRedirectURL(rawURL)
		if verr != nil {
			rejectRow(i+2, "Invalid URL: "+verr.Error())
			continue
		}

		// Generate or use provided alias
		var shortCode string
		if colMap.aliasFound && len(row) > colMap.aliasIdx {
			alias := strings.TrimSpace(row[colMap.aliasIdx])
			if alias != "" {
				shortCode = alias
			}
		}

		if shortCode == "" {
			generated, gerr := generateShortCode()
			if gerr != nil {
				rejectRow(i+2, "Failed to generate short code")
				continue
			}
			shortCode = generated
		} else {
			// Reject aliases that aren't valid slugs before they reach the DB.
			// CSV import has no per-row domain, so rows land on the platform domain and
			// the reserved-segment check applies.
			if err := validateAlias(shortCode, true); err != nil {
				rejectRow(i+2, "Invalid alias: "+err.Error())
				continue
			}
			// Check if the alias is taken. A query error fails here rather than passing
			// as "not taken" and failing the insert.
			var exists bool
			if qerr := tx.QueryRow(importCtx,
				`SELECT EXISTS(SELECT 1 FROM links WHERE short_code=$1 AND workspace_id=$2 AND deleted_at IS NULL)`,
				shortCode, workspaceID).Scan(&exists); qerr != nil {
				logger.Error("csv import: alias probe failed", zap.Error(qerr))
				errorResponse(w, "Import failed", 500)
				return
			}
			if exists {
				skipped++
				rejectRow(i+2, "Alias already taken: "+shortCode)
				continue
			}
		}

		// Get title if provided
		var title *string
		if colMap.titleFound && len(row) > colMap.titleIdx {
			t := strings.TrimSpace(row[colMap.titleIdx])
			if t != "" {
				title = &t
			}
		}

		// Insert link. Bulk-imported links use the same value for the internal
		// short_code and the user-facing alias. The destination goes in both
		// original_url and destination_url, as it does for a created link:
		// original_url is NOT NULL, so leaving it out failed every row.
		//
		// A failed insert aborts the whole transaction in Postgres: every later
		// statement would fail too and the final Commit could not succeed. Fail the
		// request instead of continuing the loop.
		if _, ierr := tx.Exec(importCtx,
			`INSERT INTO links (user_id, workspace_id, short_code, alias, original_url, destination_url, title)
			 VALUES ($1, $2, $3, $4, $5, $5, $6)`,
			userID, workspaceID, shortCode, shortCode, validatedURL, title); ierr != nil {
			logger.Error("csv import: insert row failed", zap.Int("row", i+2), zap.Error(ierr))
			errorResponse(w, fmt.Sprintf("Import failed at row %d: %v", i+2, ierr), 500)
			return
		}

		imported++
	}

	// Commit explicitly and surface a failure, so an aborted transaction never
	// returns {"imported": N}.
	if cerr := tx.Commit(context.Background()); cerr != nil {
		logger.Error("csv import: commit failed", zap.Error(cerr))
		errorResponse(w, "Import failed while saving", 500)
		return
	}
	committed = true

	jsonResponse(w, map[string]any{
		"imported": imported,
		"skipped":  skipped,
		"errors":   rowErrors,
	}, 200)
}

// readCSVImport reads the uploaded CSV and the workspace it is for, after
// checking the caller may create links there. It answers the request itself
// when something is wrong.
func readCSVImport(w http.ResponseWriter, r *http.Request, userID string) (workspaceID string, records [][]string, ok bool) {
	// Parse multipart form with CSV file. Kept in step with csvImportMaxBytes,
	// which limitBody applies to this route.
	err := r.ParseMultipartForm(csvImportMaxBytes)
	if err != nil {
		errorResponse(w, "Failed to parse form (CSV uploads are limited to 32 MB)", 400)
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		errorResponse(w, "No file provided", 400)
		return
	}
	defer file.Close()

	// Check file extension
	if !strings.HasSuffix(strings.ToLower(header.Filename), ".csv") {
		errorResponse(w, "Only CSV files are allowed", 400)
		return
	}

	// Get workspace_id from form
	workspaceID = r.FormValue("workspace_id")
	if workspaceID == "" {
		errorResponse(w, "workspace_id is required", 400)
		return
	}

	// Authorize through the standard workspace choke point rather than an owner_id
	// comparison, so admins and editors who can create links can import too, and a
	// denial answers 404/403 like the rest of the app.
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}

	// Read and parse CSV. The row cap is enforced by bounding the reader itself
	// rather than only checking len(records) afterwards, so a huge file can't be
	// fully materialised in memory before being rejected.
	reader := csv.NewReader(io.LimitReader(file, csvImportMaxBytes))
	reader.FieldsPerRecord = -1
	records, err = reader.ReadAll()
	if err != nil {
		errorResponse(w, "Failed to parse CSV", 400)
		return
	}

	if len(records) > 5000 {
		errorResponse(w, "Too many rows (max 5000)", 400)
		return
	}

	if len(records) == 0 {
		errorResponse(w, "CSV is empty", 400)
		return
	}
	return workspaceID, records, true
}

// csvImportColumns says which CSV columns hold the link fields.
//
// Presence is tracked with explicit booleans rather than a -1 sentinel: the
// struct is zero-initialized, so "index 0" and "not found" would look the
// same.
type csvImportColumns struct {
	urlIdx     int
	aliasIdx   int
	titleIdx   int
	tagsIdx    int
	urlFound   bool
	aliasFound bool
	titleFound bool
	tagsFound  bool
}

// csvImportColumnsFor maps a CSV header row to the link fields. A Bitly
// export is recognised by its "Short link" or "Long link" column.
func csvImportColumnsFor(headers []string) (colMap csvImportColumns) {
	// Detect Bitly format or use default mapping
	bitlyFormat := false
	for _, h := range headers {
		if strings.Contains(strings.ToLower(h), "short link") ||
			strings.Contains(strings.ToLower(h), "long link") {
			bitlyFormat = true
			break
		}
	}

	if bitlyFormat {
		for i, h := range headers {
			lh := strings.ToLower(h)
			if !colMap.urlFound && (strings.Contains(lh, "long link") || strings.Contains(lh, "destination")) {
				colMap.urlIdx, colMap.urlFound = i, true
			}
			if !colMap.aliasFound && (strings.Contains(lh, "short link") || strings.Contains(lh, "alias")) {
				colMap.aliasIdx, colMap.aliasFound = i, true
			}
			if !colMap.titleFound && strings.Contains(lh, "title") {
				colMap.titleIdx, colMap.titleFound = i, true
			}
		}
	} else {
		for i, h := range headers {
			lh := strings.ToLower(h)
			if !colMap.urlFound && (strings.Contains(lh, "url") || strings.Contains(lh, "destination")) {
				colMap.urlIdx, colMap.urlFound = i, true
			}
			if !colMap.aliasFound && (strings.Contains(lh, "alias") || strings.Contains(lh, "short")) {
				colMap.aliasIdx, colMap.aliasFound = i, true
			}
			if !colMap.titleFound && (strings.Contains(lh, "title") || strings.Contains(lh, "name")) {
				colMap.titleIdx, colMap.titleFound = i, true
			}
			if !colMap.tagsFound && strings.Contains(lh, "tag") {
				colMap.tagsIdx, colMap.tagsFound = i, true
			}
		}
	}
	return colMap
}
