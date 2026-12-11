package bio

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

// Object storage.
//
// The store is an interface so the asset pipeline can be tested with a fake: a
// refused MIME type, a false Content-Type and the deletion of a rejected upload
// are all checked without a real bucket. internal/app injects the S3 or R2
// implementation when credentials exist.
//
// Browsers upload straight to the bucket with a presigned URL, so the server never
// sees the bytes at upload time. MIME validation therefore happens afterwards, in
// ConfirmUpload, which reads the first bytes back and checks the magic number. An
// asset is not usable until then.

// PresignRequest describes an upload to authorise.
type PresignRequest struct {
	// Key is the object key the service generated. Never derived from a filename.
	Key string
	// ContentType is the type the client declared, already checked against the
	// allowlist. It is bound into the signature: a CDN echoes it back, so an unsigned
	// text/html on our own origin would be stored XSS.
	ContentType string
	// MaxBytes bounds the upload, bound into the signature as a content-length range
	// so the storage provider refuses an oversized upload.
	MaxBytes int64
	// Expires is how long the URL is valid.
	Expires time.Duration
}

// PresignedUpload is what the browser needs to upload.
type PresignedUpload struct {
	// URL is the destination for the PUT.
	URL string `json:"url"`
	// Method is almost always PUT. Reported so a POST-policy implementation can differ
	// without the frontend having to know which provider is configured.
	Method string `json:"method"`
	// Headers must be sent verbatim with the upload. Anything signed but not sent, or sent
	// but not signed, fails the signature check.
	Headers map[string]string `json:"headers"`
	// ExpiresAt is when the URL stops working, so the UI can say so rather than showing a
	// generic failure on a stale form.
	ExpiresAt time.Time `json:"expiresAt"`
}

// ObjectInfo is what the store knows about a stored object.
type ObjectInfo struct {
	Size int64
	// ContentType as stored. Not trusted: it is whatever was signed at presign time, which
	// came from the client. Recorded so a mismatch against the sniffed type is visible.
	ContentType string
	Exists      bool
}

// ObjectStore is the storage backend. Implemented by internal/app against S3 or R2.
type ObjectStore interface {
	// PresignPut authorises a direct browser upload.
	PresignPut(ctx context.Context, req PresignRequest) (PresignedUpload, error)
	// Head reports an object's size and stored content type.
	Head(ctx context.Context, key string) (ObjectInfo, error)
	// ReadPrefix returns the first n bytes, for magic-number detection, with a ranged
	// read rather than a full download.
	ReadPrefix(ctx context.Context, key string, n int64) ([]byte, error)
	// Delete removes an object. Must not error when the object is already gone: the cleanup
	// paths call it on objects that may never have been uploaded.
	Delete(ctx context.Context, key string) error
	// PublicURL is the address the object is served from.
	PublicURL(key string) string
}

var (
	storeMu sync.RWMutex
	store   ObjectStore
)

// SetObjectStore installs the storage backend. Called at startup when credentials exist.
func SetObjectStore(s ObjectStore) {
	storeMu.Lock()
	store = s
	storeMu.Unlock()
}

func currentStore() ObjectStore {
	storeMu.RLock()
	defer storeMu.RUnlock()
	return store
}

// ErrStorageUnavailable reports that uploads cannot run on this deployment. The
// dashboard hides the upload controls when it sees this.
var ErrStorageUnavailable = errors.New("asset storage is not configured on this deployment")

// StorageEnabled reports whether uploads can run.
func StorageEnabled() bool { return currentStore() != nil }

// Object keys

// NewStorageKey builds the object key for an upload: the workspace id, then 16
// random bytes, then an extension looked up from the verified MIME type.
//
// The filename is never used. It is attacker-controlled, so it is stored in a
// column as data and kept out of the URL. The extension comes from the verified
// type, because `photo.jpg.html` served as .html from our origin would be stored
// XSS. The workspace prefix keeps bucket listings and lifecycle rules per
// workspace; it is not access control.
func NewStorageKey(workspaceID, mimeType string) (string, error) {
	ws := strings.TrimSpace(workspaceID)
	if !looksLikeUUID(ws) {
		return "", errors.New("workspace id is required")
	}
	ext, ok := extensionForMIME(mimeType)
	if !ok {
		return "", errors.New("unsupported file type")
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	// Date-partitioned so a bucket does not become one flat directory of millions of objects,
	// which makes both listing and lifecycle rules painful.
	day := time.Now().UTC().Format("2006/01/02")
	return "bio/" + ws + "/" + day + "/" + hex.EncodeToString(b[:]) + ext, nil
}
