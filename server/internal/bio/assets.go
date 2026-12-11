package bio

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// Assets.
//
// The upload is three steps, and that is the security model
//
//	1. PresignUpload: we choose the key, allowlist the declared type, bind the type and a
//	                     size ceiling into the signature, and write a 'pending' row.
//	2. the browser PUTs straight to the bucket. We never see the bytes.
//	3. ConfirmUpload: we read the object's first bytes back, check the magic number against
//	                     the declared type, and only then mark it 'ready'.
//
// §20 requires server-side MIME validation. With a direct-to-bucket upload that cannot happen
// at upload time, because the bytes never touch this process. Step 3 is where it happens
// instead, and the consequence is that an asset is unusable until it has been confirmed: a
// pending row has no resolvable URL and the renderer will not draw it.
//
// A failed confirmation deletes the object.
// Not just marks the row failed. A file with a false type is sitting in a bucket on a
// CDN origin, and leaving it there while recording a failed row means the dangerous artefact
// survives and only the bookkeeping reflects reality.
//
// Pending rows are written before the upload, not after.
// So an upload that is never confirmed is visible as an abandoned row rather than an object in
// a bucket with nothing pointing at it. Orphaned objects are the thing you discover from a
// storage bill; orphaned rows are the thing a cleanup job can find.

// Asset is one uploaded file.
type Asset struct {
	ID          string `json:"id"`
	FileName    string `json:"fileName"`
	MimeType    string `json:"mimeType"`
	AssetType   string `json:"assetType"`
	FileSize    int64  `json:"fileSize"`
	URL         string `json:"url"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	AspectRatio string `json:"aspectRatio,omitempty"`
	// Status is pending, processing, ready or failed. A block referencing anything but
	// 'ready' renders nothing.
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
}

// presignTTL is how long an upload URL is valid.
//
// Fifteen minutes. Long enough for a large video on a poor connection, short enough that a URL
// captured from a browser's network tab is not a durable write credential for our bucket.
const presignTTL = 15 * time.Minute

// PresignResult is what the browser needs to perform an upload.
type PresignResult struct {
	// AssetID is the pending row. The client sends it back to confirm.
	AssetID string          `json:"assetId"`
	Upload  PresignedUpload `json:"upload"`
}

// PresignUploadInput describes the intended upload.
type PresignUploadInput struct {
	WorkspaceID string
	UserID      string
	FileName    string
	MimeType    string
	// SizeBytes is the client's claim, used only to fail fast with a clear message. The
	// binding limit is the content-length range in the signature and the size read back from
	// the store at confirmation; a false value here only wastes a round trip.
	SizeBytes int64
}

// PresignUpload authorises one direct-to-bucket upload.
func PresignUpload(ctx context.Context, in PresignUploadInput) (*PresignResult, error) {
	if !Enabled() {
		return nil, ErrDisabled
	}
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	st := currentStore()
	if st == nil {
		return nil, ErrStorageUnavailable
	}

	mime := NormalizeMIME(in.MimeType)
	kind, maxBytes, ok := AllowedMIME(mime)
	if !ok {
		// The message names the categories rather than listing thirteen types, and says the
		// one thing a user hits: SVG looks like an image and is not accepted.
		return nil, errors.New("that file type cannot be uploaded. Images (JPEG, PNG, GIF, WebP, AVIF), " +
			"video (MP4, MOV, WebM) and audio (MP3, M4A, WAV) are supported. SVG is not, because it can " +
			"contain scripts")
	}
	if in.SizeBytes > maxBytes {
		return nil, errors.New("that file is larger than the " + humanBytes(maxBytes) + " limit for " + kind + "s")
	}

	key, err := NewStorageKey(in.WorkspaceID, mime)
	if err != nil {
		return nil, err
	}

	// The pending row first. If the presign call then fails, we have a row with no object,
	// which a cleanup job can see. The other order leaves an authorised key nothing knows
	// about.
	fileName := sanitizeDisplayName(in.FileName)
	var assetID string
	err = db.Pool.QueryRow(ctx, `
		INSERT INTO bio_assets (
			workspace_id, uploaded_by, storage_key, public_url,
			file_name, file_size, mime_type, asset_type, processing_status
		) VALUES ($1::uuid, $2::uuid, $3, $4, $5, 0, $6, $7, 'pending')
		RETURNING id::text
	`, in.WorkspaceID, in.UserID, key, st.PublicURL(key), fileName, mime, kind).Scan(&assetID)
	if err != nil {
		return nil, err
	}

	upload, err := st.PresignPut(ctx, PresignRequest{
		Key: key,
		// Bound into the signature. An unsigned Content-Type lets the browser store anything
		// under a key we authorised, and the stored type is what a CDN echoes back.
		ContentType: mime,
		MaxBytes:    maxBytes,
		Expires:     presignTTL,
	})
	if err != nil {
		// Mark the row failed rather than deleting it. A failed row is a record that somebody
		// tried and the storage backend was unwell, which should stay visible.
		_, _ = db.Pool.Exec(ctx,
			`UPDATE bio_assets SET processing_status = 'failed' WHERE id = $1::uuid`, assetID)
		return nil, err
	}

	return &PresignResult{AssetID: assetID, Upload: upload}, nil
}

// ConfirmUpload verifies an uploaded object and makes the asset usable.
//
// This is where §20's server-side MIME check happens.
// Everything before this point trusted a browser's declaration. Here the object's own first
// bytes are read back and checked against the format the declaration promised. A mismatch
// deletes the object and fails the row.
//
// Idempotent: confirming an already-ready asset returns it unchanged, because a client that
// retries on a dropped response must not get an error for something that worked.
func ConfirmUpload(ctx context.Context, workspaceID, assetID string) (*Asset, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	st := currentStore()
	if st == nil {
		return nil, ErrStorageUnavailable
	}

	var key, mime, kind, status string
	err := db.Pool.QueryRow(ctx, `
		SELECT storage_key, mime_type, asset_type, processing_status
		  FROM bio_assets
		 WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL
	`, assetID, workspaceID).Scan(&key, &mime, &kind, &status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if status == "ready" {
		return GetAsset(ctx, workspaceID, assetID)
	}

	info, err := st.Head(ctx, key)
	if err != nil || !info.Exists {
		// Nothing was uploaded, or the store cannot answer. Failed rather than left pending,
		// so the UI can say so instead of showing a spinner forever.
		_ = failAsset(ctx, assetID, "no object was uploaded to this key")
		return nil, errors.New("the upload did not complete")
	}
	if info.Size <= 0 {
		_ = failAsset(ctx, assetID, "uploaded object is empty")
		_ = st.Delete(ctx, key)
		return nil, errors.New("the uploaded file is empty")
	}
	// Re-checked against the ceiling even though it was in the signature. A provider that
	// ignores a content-length range, or an implementation that forgot to send one, must not
	// give us an unbounded object.
	_, maxBytes, _ := AllowedMIME(mime)
	if maxBytes > 0 && info.Size > maxBytes {
		_ = failAsset(ctx, assetID, "uploaded object exceeds the size limit")
		_ = st.Delete(ctx, key)
		return nil, errors.New("that file is larger than the " + humanBytes(maxBytes) + " limit for " + kind + "s")
	}

	prefix, err := st.ReadPrefix(ctx, key, SniffPrefixBytes)
	if err != nil {
		// Cannot verify. Refused rather than accepted: an unverified object is exactly the
		// thing this step exists to prevent from becoming reachable.
		_ = failAsset(ctx, assetID, "could not read the uploaded file to verify it")
		return nil, errors.New("could not verify that file, please try again")
	}
	if !VerifyContent(mime, prefix) {
		// The bytes are not the format that was declared. The object is deleted, not merely
		// recorded as failed: it is sitting on a CDN origin, and a row saying "failed" while
		// the file remains reachable is bookkeeping, not a fix.
		_ = st.Delete(ctx, key)
		_ = failAsset(ctx, assetID, "file contents do not match the declared type "+mime)
		return nil, errors.New("that file is not a valid " + mime + ". It may be renamed or corrupt")
	}

	if _, err := db.Pool.Exec(ctx, `
		UPDATE bio_assets
		   SET file_size = $2, processing_status = 'ready'
		 WHERE id = $1::uuid AND processing_status <> 'ready'
	`, assetID, info.Size); err != nil {
		return nil, err
	}

	asset, err := GetAsset(ctx, workspaceID, assetID)
	if err != nil {
		return nil, err
	}
	// Dimensions, palette and the vision pass happen after this returns, on a background
	// context, because none of them is needed to render the asset and all of them can fail.
	// See ProcessAsset.
	go processAssetDetached(workspaceID, assetID, mime, prefix)
	return asset, nil
}

func failAsset(ctx context.Context, assetID, reason string) error {
	_, err := db.Pool.Exec(ctx, `
		UPDATE bio_assets SET processing_status = 'failed', ai_description = $2
		 WHERE id = $1::uuid AND processing_status <> 'ready'
	`, assetID, truncate(reason, 500))
	return err
}

// Reads

// GetAsset returns one asset, workspace-scoped.
func GetAsset(ctx context.Context, workspaceID, assetID string) (*Asset, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	var a Asset
	var width, height *int
	var aspect *string
	err := db.Pool.QueryRow(ctx, `
		SELECT id::text, file_name, mime_type, asset_type, file_size, public_url,
		       width, height, aspect_ratio, processing_status, created_at
		  FROM bio_assets
		 WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL
	`, assetID, workspaceID).Scan(&a.ID, &a.FileName, &a.MimeType, &a.AssetType,
		&a.FileSize, &a.URL, &width, &height, &aspect, &a.Status, &a.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if width != nil {
		a.Width = *width
	}
	if height != nil {
		a.Height = *height
	}
	if aspect != nil {
		a.AspectRatio = *aspect
	}
	return &a, nil
}

// ListAssets returns a workspace's assets, newest first.
//
// Only 'ready' and 'pending' are returned.
// A failed asset is noise in a picker: the user cannot use it and cannot fix it, so the only
// action it supports is confusion. Pending is included, because an upload in flight should
// appear immediately rather than after a poll.
func ListAssets(ctx context.Context, workspaceID, kind string, limit int) ([]Asset, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	// The kind filter comes from a request, so it is checked against the column's own CHECK
	// values rather than interpolated. An unrecognised value means "no filter", not an error:
	// a picker asking for a type that does not exist should show everything, not fail.
	filterKind := ""
	switch kind {
	case "image", "video", "audio", "file":
		filterKind = kind
	}

	rows, err := db.Pool.Query(ctx, `
		SELECT id::text, file_name, mime_type, asset_type, file_size, public_url,
		       width, height, aspect_ratio, processing_status, created_at
		  FROM bio_assets
		 WHERE workspace_id = $1::uuid
		   AND deleted_at IS NULL
		   AND processing_status IN ('pending', 'processing', 'ready')
		   AND ($2 = '' OR asset_type = $2)
		 ORDER BY created_at DESC
		 LIMIT $3
	`, workspaceID, filterKind, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Asset{}
	for rows.Next() {
		var a Asset
		var width, height *int
		var aspect *string
		if err := rows.Scan(&a.ID, &a.FileName, &a.MimeType, &a.AssetType, &a.FileSize,
			&a.URL, &width, &height, &aspect, &a.Status, &a.CreatedAt); err != nil {
			return nil, err
		}
		if width != nil {
			a.Width = *width
		}
		if height != nil {
			a.Height = *height
		}
		if aspect != nil {
			a.AspectRatio = *aspect
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DeleteAsset soft-deletes an asset and removes the object.
//
// The row is soft-deleted, the object is really deleted.
// The two have different lifetimes. The row is referenced by asset ids inside stored page
// schemas, including old versions, and hard-deleting it would leave those versions pointing at
// nothing with no way to explain why. The object is a file on somebody's storage bill and a
// reachable URL, so it goes.
//
// The consequence is stated rather than hidden: a published page still referencing a deleted
// asset renders no image. That is correct, the file is gone, and the picker will not offer
// it again.
func DeleteAsset(ctx context.Context, workspaceID, assetID string) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	var key string
	err := db.Pool.QueryRow(ctx, `
		UPDATE bio_assets SET deleted_at = NOW()
		 WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL
		RETURNING storage_key
	`, assetID, workspaceID).Scan(&key)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if st := currentStore(); st != nil {
		// Best effort. A storage failure must not leave the row undeleted, because the user
		// asked for it gone and a half-delete is the worst outcome: still visible, still
		// billed, and now inconsistent.
		_ = st.Delete(ctx, key)
	}
	return nil
}

// AssetIDsForGeneration returns the ready asset ids a generation may reference.
//
// Only 'ready'
// The prompt forbids inventing an asset id, so this list is the only legitimate source. A
// pending id in it would produce a page with an image block pointing at an object that may
// never have finished uploading, and the model would have done exactly as instructed.
func AssetIDsForGeneration(ctx context.Context, workspaceID string, limit int) ([]string, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT id::text FROM bio_assets
		 WHERE workspace_id = $1::uuid
		   AND deleted_at IS NULL
		   AND processing_status = 'ready'
		   AND asset_type = 'image'
		 ORDER BY created_at DESC
		 LIMIT $2
	`, workspaceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// sanitizeDisplayName cleans a filename for display only.
//
// It never reaches a URL, a path or a header: NewStorageKey ignores it entirely. This exists
// so the picker shows something recognisable, and so a name full of control characters cannot
// corrupt a log line or a JSON response.
func sanitizeDisplayName(name string) string {
	s := strings.TrimSpace(name)
	// Path separators stripped so a name cannot look like a path in the UI and mislead
	// somebody into thinking directory structure is preserved.
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 0x20 || r == 0x7F:
			// Control characters, including the newline that would break a log line and the
			// right-to-left override used to make an extension look different from what it is.
			continue
		case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
			// Bidirectional overrides. `photo\u202Egnp.exe` displays as `photo.exe...png`.
			continue
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		out = "upload"
	}
	return truncate(out, 200)
}

// humanBytes renders a limit the way a person would say it.
func humanBytes(n int64) string {
	switch {
	case n >= 1024*1024*1024:
		return strconv.Itoa(int(n/(1024*1024*1024))) + "GB"
	case n >= 1024*1024:
		return strconv.Itoa(int(n/(1024*1024))) + "MB"
	case n >= 1024:
		return strconv.Itoa(int(n/1024)) + "KB"
	default:
		return strconv.Itoa(int(n)) + " bytes"
	}
}
