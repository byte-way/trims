package bio

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// The asset pipeline.
//
// Every property worth protecting here is about refusal: a hostile type refused, a false
// Content-Type caught, a rejected object deleted rather than left on a CDN origin, a
// filename kept out of the object key. None of that is verifiable against a real bucket without
// provisioning one, and all of it is verifiable against forty lines of fake.
//
// The fake records what it was asked to do, so the tests assert on the calls as well as the
// database. "Was the object deleted" is not a question the database can answer.

type fakeStore struct {
	mu sync.Mutex
	// objects holds what has been "uploaded", keyed by object key.
	objects map[string][]byte
	// presigned records every key an upload was authorised for.
	presigned []PresignRequest
	// deleted records every key Delete was called on, including ones that never existed.
	deleted []string
	// failPresign makes PresignPut return an error, for the storage-unwell path.
	failPresign bool
	// failRead makes ReadPrefix fail, for the cannot-verify path.
	failRead bool
}

func newFakeStore() *fakeStore {
	return &fakeStore{objects: map[string][]byte{}}
}

func (f *fakeStore) PresignPut(_ context.Context, req PresignRequest) (PresignedUpload, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failPresign {
		return PresignedUpload{}, errors.New("storage unavailable")
	}
	f.presigned = append(f.presigned, req)
	return PresignedUpload{
		URL:    "https://fake.example/" + req.Key,
		Method: "PUT",
		// The real implementation binds these into the signature. Echoed here so a test can
		// assert the type was pinned rather than left to the browser.
		Headers:   map[string]string{"Content-Type": req.ContentType},
		ExpiresAt: time.Now().Add(req.Expires),
	}, nil
}

func (f *fakeStore) Head(_ context.Context, key string) (ObjectInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.objects[key]
	if !ok {
		return ObjectInfo{Exists: false}, nil
	}
	return ObjectInfo{Exists: true, Size: int64(len(b))}, nil
}

func (f *fakeStore) ReadPrefix(_ context.Context, key string, n int64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRead {
		return nil, errors.New("read failed")
	}
	b, ok := f.objects[key]
	if !ok {
		return nil, errors.New("not found")
	}
	if int64(len(b)) > n {
		return b[:n], nil
	}
	return b, nil
}

func (f *fakeStore) Delete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, key)
	delete(f.objects, key)
	return nil
}

func (f *fakeStore) PublicURL(key string) string { return "https://cdn.example/" + key }

// put simulates the browser's upload.
func (f *fakeStore) put(key string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = body
}

func (f *fakeStore) wasDeleted(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.deleted {
		if k == key {
			return true
		}
	}
	return false
}

func (f *fakeStore) lastKey(t *testing.T) string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.presigned) == 0 {
		t.Fatal("no upload was authorised")
	}
	return f.presigned[len(f.presigned)-1].Key
}

// withFakeStore installs a fake for the duration of a test.
func withFakeStore(t *testing.T) *fakeStore {
	t.Helper()
	f := newFakeStore()
	SetObjectStore(f)
	t.Cleanup(func() { SetObjectStore(nil) })
	return f
}

// Sample file headers
//
// Real signatures, padded out so the prefix is long enough for the parsers. Constructed rather
// than checked in as binary fixtures, so what makes each one valid is visible in the test.

func pngBytes(w, h int) []byte {
	b := make([]byte, 64)
	copy(b, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})
	copy(b[12:16], []byte("IHDR"))
	putBE32(b[16:20], uint32(w))
	putBE32(b[20:24], uint32(h))
	return b
}

func putBE32(dst []byte, v uint32) {
	dst[0] = byte(v >> 24)
	dst[1] = byte(v >> 16)
	dst[2] = byte(v >> 8)
	dst[3] = byte(v)
}

func gifBytes(w, h int) []byte {
	b := make([]byte, 32)
	copy(b, []byte("GIF89a"))
	b[6], b[7] = byte(w), byte(w>>8)
	b[8], b[9] = byte(h), byte(h>>8)
	return b
}

func jpegBytes(w, h int) []byte {
	// SOI, then an APP0 segment, then SOF0 carrying the dimensions.
	b := []byte{0xFF, 0xD8}
	b = append(b, 0xFF, 0xE0, 0x00, 0x10)
	b = append(b, make([]byte, 14)...)
	b = append(b, 0xFF, 0xC0, 0x00, 0x11, 0x08,
		byte(h>>8), byte(h), byte(w>>8), byte(w))
	b = append(b, make([]byte, 24)...)
	return b
}

func mp4Bytes() []byte {
	b := make([]byte, 32)
	putBE32(b[0:4], 24)
	copy(b[4:8], []byte("ftyp"))
	copy(b[8:12], []byte("isom"))
	copy(b[16:24], []byte("isomavc1"))
	return b
}

// Presign

func TestPGPresignPinsTypeAndLimit(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	res, err := PresignUpload(ctx, PresignUploadInput{
		WorkspaceID: h.ws, UserID: h.user,
		FileName: "holiday snap.PNG", MimeType: "image/png", SizeBytes: 1024,
	})
	if err != nil {
		t.Fatalf("PresignUpload: %v", err)
	}

	req := f.presigned[0]
	// The declared type must be bound into the signature. Unsigned, the browser could store
	// anything under a key we authorised, and the stored type is what a CDN echoes back:
	// text/html on our own origin is stored XSS.
	if req.ContentType != "image/png" {
		t.Errorf("presigned ContentType = %q, want image/png", req.ContentType)
	}
	if res.Upload.Headers["Content-Type"] != "image/png" {
		t.Error("the upload does not require the client to send the signed Content-Type")
	}
	// The ceiling is chosen from the TYPE, never from the request.
	if req.MaxBytes != MaxImageBytes {
		t.Errorf("presigned MaxBytes = %d, want the image limit %d", req.MaxBytes, MaxImageBytes)
	}
	if req.Expires <= 0 || req.Expires > time.Hour {
		t.Errorf("presign TTL is %v; a long-lived URL is a durable write credential for our bucket", req.Expires)
	}
}

// The filename must not reach the object key. It is attacker-controlled text that would end up
// in a URL path on a CDN origin, and the extension is what a browser uses to decide how to
// treat a response.
func TestPGStorageKeyIgnoresTheFilename(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	hostile := []struct{ name, mime string }{
		{"../../etc/passwd", "image/png"},
		{"payload.html", "image/png"},
		{"photo.jpg.html", "image/jpeg"},
		{"a\u202Egnp.exe", "image/png"},
		{strings.Repeat("x", 5000) + ".png", "image/png"},
	}
	for _, c := range hostile {
		if _, err := PresignUpload(ctx, PresignUploadInput{
			WorkspaceID: h.ws, UserID: h.user,
			FileName: c.name, MimeType: c.mime, SizeBytes: 10,
		}); err != nil {
			t.Fatalf("PresignUpload(%q): %v", c.name, err)
		}
		key := f.lastKey(t)
		for _, bad := range []string{"..", "passwd", ".html", ".exe", "\u202E"} {
			if strings.Contains(key, bad) {
				t.Errorf("filename %q leaked %q into the object key %q", c.name, bad, key)
			}
		}
		// The extension must come from the verified type.
		wantExt, _ := extensionForMIME(c.mime)
		if !strings.HasSuffix(key, wantExt) {
			t.Errorf("key %q does not end with the extension for %s (%s)", key, c.mime, wantExt)
		}
	}
}

func TestPGPresignRefusesDisallowedTypes(t *testing.T) {
	h := setup(t)
	withFakeStore(t)
	ctx := context.Background()

	for _, mime := range []string{
		"image/svg+xml", "text/html", "application/pdf", "application/javascript",
		"application/octet-stream", "", "image/PNG.html", "png", "image/",
	} {
		if _, err := PresignUpload(ctx, PresignUploadInput{
			WorkspaceID: h.ws, UserID: h.user,
			FileName: "f", MimeType: mime, SizeBytes: 10,
		}); err == nil {
			t.Errorf("%q was authorised for upload", mime)
		}
	}
}

// A parameterised type must be accepted and its parameters discarded.
//
// Browsers really send `image/jpeg; charset=binary`, so refusing it would reject legitimate
// uploads. What matters is that only the bare type reaches the signature: the signed
// Content-Type is what the provider stores and what a CDN later echoes back, so anything
// appended by a caller must not survive into it.
func TestPGPresignStripsMIMEParameters(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	for _, mime := range []string{
		"image/png; charset=binary",
		"IMAGE/PNG",
		"  image/png  ",
		// A malformed parameter. Normalised away rather than refused, and the assertion below
		// is that it does not reach the signature.
		"image/png; evil",
	} {
		if _, err := PresignUpload(ctx, PresignUploadInput{
			WorkspaceID: h.ws, UserID: h.user,
			FileName: "f.png", MimeType: mime, SizeBytes: 10,
		}); err != nil {
			t.Fatalf("%q was refused: %v", mime, err)
		}
		f.mu.Lock()
		signed := f.presigned[len(f.presigned)-1].ContentType
		f.mu.Unlock()
		if signed != "image/png" {
			t.Errorf("%q was signed as %q; only the bare type may reach the signature, because "+
				"that is what the CDN echoes back", mime, signed)
		}
	}
}

func TestPGPresignRefusesOversizedClaims(t *testing.T) {
	h := setup(t)
	withFakeStore(t)
	ctx := context.Background()

	if _, err := PresignUpload(ctx, PresignUploadInput{
		WorkspaceID: h.ws, UserID: h.user,
		FileName: "big.png", MimeType: "image/png", SizeBytes: MaxImageBytes + 1,
	}); err == nil {
		t.Error("an oversized image was authorised")
	}
	// A video of the same size is fine: the ceiling is per kind.
	if _, err := PresignUpload(ctx, PresignUploadInput{
		WorkspaceID: h.ws, UserID: h.user,
		FileName: "clip.mp4", MimeType: "video/mp4", SizeBytes: MaxImageBytes + 1,
	}); err != nil {
		t.Errorf("a 50MB video was refused; the video limit is %d: %v", MaxVideoBytes, err)
	}
}

// With no store configured the service must say so distinctly, so the handler answers with a
// reason rather than a 500 and the UI hides the control.
func TestPGPresignWithoutStorage(t *testing.T) {
	h := setup(t)
	SetObjectStore(nil)
	_, err := PresignUpload(context.Background(), PresignUploadInput{
		WorkspaceID: h.ws, UserID: h.user, FileName: "a.png", MimeType: "image/png",
	})
	if !errors.Is(err, ErrStorageUnavailable) {
		t.Errorf("err = %v, want ErrStorageUnavailable", err)
	}
	if StorageEnabled() {
		t.Error("StorageEnabled reported true with no store installed")
	}
}

// Confirm, where §20's server-side MIME check happens

func presignAndUpload(t *testing.T, h *harness, f *fakeStore, mime string, body []byte) (assetID, key string) {
	t.Helper()
	res, err := PresignUpload(context.Background(), PresignUploadInput{
		WorkspaceID: h.ws, UserID: h.user,
		FileName: "f", MimeType: mime, SizeBytes: int64(len(body)),
	})
	if err != nil {
		t.Fatalf("PresignUpload: %v", err)
	}
	key = f.lastKey(t)
	if body != nil {
		f.put(key, body)
	}
	return res.AssetID, key
}

func TestPGConfirmMakesAValidUploadUsable(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	assetID, _ := presignAndUpload(t, h, f, "image/png", pngBytes(1600, 900))

	// Pending until confirmed. An unconfirmed asset must not be offered to a page.
	before, err := GetAsset(ctx, h.ws, assetID)
	if err != nil {
		t.Fatalf("GetAsset: %v", err)
	}
	if before.Status != "pending" {
		t.Errorf("status before confirm = %q, want pending", before.Status)
	}
	ids, err := AssetIDsForGeneration(ctx, h.ws, 10)
	if err != nil {
		t.Fatalf("AssetIDsForGeneration: %v", err)
	}
	if len(ids) != 0 {
		t.Error("an unconfirmed asset was offered to the generator; the prompt forbids " +
			"inventing ids, so this list is the only source it trusts")
	}

	asset, err := ConfirmUpload(ctx, h.ws, assetID)
	if err != nil {
		t.Fatalf("ConfirmUpload: %v", err)
	}
	if asset.Status != "ready" {
		t.Errorf("status after confirm = %q, want ready", asset.Status)
	}
	if asset.FileSize == 0 {
		t.Error("file size was not recorded from the stored object")
	}

	ids, _ = AssetIDsForGeneration(ctx, h.ws, 10)
	if len(ids) != 1 || ids[0] != assetID {
		t.Errorf("generator asset ids = %v, want just the confirmed one", ids)
	}
}

// The confirm step exists for this: bytes that are not the declared format are refused, and
// the object is deleted rather than merely recorded as failed.
func TestPGConfirmRejectsContentThatLiesAboutItsType(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	cases := map[string]struct {
		mime string
		body []byte
	}{
		"html declared as png": {"image/png", []byte("<html><script>alert(1)</script></html>")},
		"php declared as jpeg": {"image/jpeg", []byte("<?php system($_GET['c']); ?>")},
		"svg declared as png":  {"image/png", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`)},
		// A real GIF declared as a PNG. Both are allowed types, so only the byte check
		// catches it, and the stored Content-Type would be wrong, which matters for a CDN.
		"gif declared as png": {"image/png", gifBytes(10, 10)},
		// A wav declared as a WebP. Both are RIFF containers, so a naive "RIFF" prefix check
		// would accept this.
		"wav declared as webp": {"image/webp", func() []byte {
			b := make([]byte, 32)
			copy(b[0:4], []byte("RIFF"))
			copy(b[8:12], []byte("WAVE"))
			return b
		}()},
		"empty file": {"image/png", []byte{}},
		"truncated":  {"image/png", []byte{0x89, 'P'}},
	}

	for name, c := range cases {
		assetID, key := presignAndUpload(t, h, f, c.mime, c.body)
		if _, err := ConfirmUpload(ctx, h.ws, assetID); err == nil {
			t.Errorf("%s: confirmed, so the file is now reachable on the CDN", name)
			continue
		}
		if !f.wasDeleted(key) {
			t.Errorf("%s: the object was not deleted from storage. A row marked failed while "+
				"the file stays reachable is bookkeeping, not a fix.", name)
		}
		a, err := GetAsset(ctx, h.ws, assetID)
		if err != nil {
			t.Fatalf("%s: GetAsset: %v", name, err)
		}
		if a.Status != "failed" {
			t.Errorf("%s: status = %q, want failed", name, a.Status)
		}
	}

	// A genuine PNG through the same path must succeed, or every rejection above
	// could be a confirm step that refuses everything.
	okID, _ := presignAndUpload(t, h, f, "image/png", pngBytes(100, 100))
	if _, err := ConfirmUpload(ctx, h.ws, okID); err != nil {
		t.Fatalf("CONTROL FAILED: a genuine PNG was rejected (%v), so the refusals above prove nothing", err)
	}
}

// An upload that was authorised but never performed must fail cleanly, not hang in pending.
func TestPGConfirmWithNothingUploaded(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	assetID, _ := presignAndUpload(t, h, f, "image/png", nil)
	if _, err := ConfirmUpload(ctx, h.ws, assetID); err == nil {
		t.Fatal("confirmed an asset with no uploaded object")
	}
	a, _ := GetAsset(ctx, h.ws, assetID)
	if a.Status != "failed" {
		t.Errorf("status = %q, want failed. Left pending, the UI spins forever.", a.Status)
	}
}

// If the object cannot be read, the asset must be refused rather than accepted unverified:
// an unverified object is what this step exists to keep out.
func TestPGConfirmFailsClosedWhenItCannotVerify(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	assetID, _ := presignAndUpload(t, h, f, "image/png", pngBytes(10, 10))
	f.failRead = true
	if _, err := ConfirmUpload(ctx, h.ws, assetID); err == nil {
		t.Fatal("an unverifiable object was accepted")
	}
	a, _ := GetAsset(ctx, h.ws, assetID)
	if a.Status == "ready" {
		t.Error("an asset became ready without its bytes being checked")
	}
}

// An oversized object must be refused even though the size was in the signature. A provider
// that ignores a content-length range must not hand us an unbounded file.
func TestPGConfirmRechecksSizeFromStorage(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	assetID, key := presignAndUpload(t, h, f, "image/png", pngBytes(10, 10))
	// Simulate a provider that let a huge object through.
	oversized := append(pngBytes(10, 10), bytes.Repeat([]byte{0}, MaxImageBytes+1)...)
	f.put(key, oversized)

	if _, err := ConfirmUpload(ctx, h.ws, assetID); err == nil {
		t.Fatal("an object over the size limit was confirmed")
	}
	if !f.wasDeleted(key) {
		t.Error("the oversized object was left in storage, where it is billed")
	}
}

// Confirming twice must not error. A client retrying on a dropped response is normal.
func TestPGConfirmIsIdempotent(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	assetID, _ := presignAndUpload(t, h, f, "image/jpeg", jpegBytes(800, 600))
	first, err := ConfirmUpload(ctx, h.ws, assetID)
	if err != nil {
		t.Fatalf("first confirm: %v", err)
	}
	second, err := ConfirmUpload(ctx, h.ws, assetID)
	if err != nil {
		t.Fatalf("second confirm: %v", err)
	}
	if first.Status != "ready" || second.Status != "ready" {
		t.Errorf("statuses %q then %q, want ready both times", first.Status, second.Status)
	}
}

// Assets are workspace-scoped. Another tenant must not be able to confirm, read or delete one.
func TestPGAssetsAreWorkspaceScoped(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	assetID, _ := presignAndUpload(t, h, f, "image/png", pngBytes(10, 10))

	if _, err := ConfirmUpload(ctx, h.other, assetID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another workspace confirmed the asset: %v", err)
	}
	if _, err := GetAsset(ctx, h.other, assetID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another workspace read the asset: %v", err)
	}
	if err := DeleteAsset(ctx, h.other, assetID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another workspace deleted the asset: %v", err)
	}
	// The owner can.
	if _, err := ConfirmUpload(ctx, h.ws, assetID); err != nil {
		t.Fatalf("CONTROL FAILED: the owning workspace could not confirm: %v", err)
	}
}

// Delete soft-deletes the row and hard-deletes the object: the row is referenced by asset ids
// inside stored page versions, the object is a file on a bill and a reachable URL.
func TestPGDeleteAssetRemovesTheObject(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	assetID, key := presignAndUpload(t, h, f, "image/png", pngBytes(10, 10))
	if _, err := ConfirmUpload(ctx, h.ws, assetID); err != nil {
		t.Fatalf("ConfirmUpload: %v", err)
	}
	if err := DeleteAsset(ctx, h.ws, assetID); err != nil {
		t.Fatalf("DeleteAsset: %v", err)
	}
	if !f.wasDeleted(key) {
		t.Error("the stored object was not deleted, so it remains reachable and billed")
	}
	if _, err := GetAsset(ctx, h.ws, assetID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a deleted asset is still readable: %v", err)
	}
	// Deleting twice must not error.
	if err := DeleteAsset(ctx, h.ws, assetID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete returned %v, want ErrNotFound", err)
	}
}

// A failed asset must not appear in the picker: the user cannot use it and cannot fix it, so
// the only action it supports is confusion. Pending is listed, so an upload in flight shows up.
func TestPGListAssetsHidesFailures(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	goodID, _ := presignAndUpload(t, h, f, "image/png", pngBytes(10, 10))
	if _, err := ConfirmUpload(ctx, h.ws, goodID); err != nil {
		t.Fatalf("ConfirmUpload: %v", err)
	}
	badID, _ := presignAndUpload(t, h, f, "image/png", []byte("<html>"))
	_, _ = ConfirmUpload(ctx, h.ws, badID)
	pendingID, _ := presignAndUpload(t, h, f, "video/mp4", mp4Bytes())

	list, err := ListAssets(ctx, h.ws, "", 50)
	if err != nil {
		t.Fatalf("ListAssets: %v", err)
	}
	seen := map[string]string{}
	for _, a := range list {
		seen[a.ID] = a.Status
	}
	if _, ok := seen[badID]; ok {
		t.Error("a failed asset appears in the picker")
	}
	if seen[goodID] != "ready" {
		t.Errorf("the ready asset is missing or has status %q", seen[goodID])
	}
	if seen[pendingID] != "pending" {
		t.Error("an in-flight upload does not appear, so the UI shows nothing until a poll")
	}

	// The type filter must work, and an unrecognised filter must mean "everything" rather
	// than an error: a picker asking for a type that does not exist should show all.
	videos, _ := ListAssets(ctx, h.ws, "video", 50)
	if len(videos) != 1 || videos[0].ID != pendingID {
		t.Errorf("video filter returned %d assets, want just the mp4", len(videos))
	}
	all, _ := ListAssets(ctx, h.ws, "'; DROP TABLE bio_assets; --", 50)
	if len(all) != 2 {
		t.Errorf("an unrecognised type filter returned %d assets, want all 2", len(all))
	}
}

// The original filename is kept for display, with control characters and bidi overrides
// stripped so it cannot corrupt a log line or disguise an extension in the UI.
func TestPGDisplayNameIsCleanedNotDropped(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	assetID, _ := presignAndUpload(t, h, f, "image/png", pngBytes(10, 10))
	_ = assetID
	res, err := PresignUpload(ctx, PresignUploadInput{
		WorkspaceID: h.ws, UserID: h.user,
		FileName: "  My Holiday\n\u202Egnp.exe  ", MimeType: "image/png", SizeBytes: 10,
	})
	if err != nil {
		t.Fatalf("PresignUpload: %v", err)
	}
	a, err := GetAsset(ctx, h.ws, res.AssetID)
	if err != nil {
		t.Fatalf("GetAsset: %v", err)
	}
	if strings.ContainsAny(a.FileName, "\n\u202E") {
		t.Errorf("file name %q still contains control or bidi characters", a.FileName)
	}
	if !strings.Contains(a.FileName, "My Holiday") {
		t.Errorf("file name %q lost the part a human would recognise", a.FileName)
	}
}

// Post-confirmation processing

func TestPGProcessAssetFillsDimensions(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	cases := []struct {
		mime      string
		body      []byte
		w, h      int
		wantRatio string
	}{
		{"image/png", pngBytes(1920, 1080), 1920, 1080, "16/9"},
		{"image/jpeg", jpegBytes(1080, 1350), 1080, 1350, "4/5"},
		{"image/gif", gifBytes(500, 500), 500, 500, "1/1"},
	}
	for _, c := range cases {
		assetID, _ := presignAndUpload(t, h, f, c.mime, c.body)
		if _, err := ConfirmUpload(ctx, h.ws, assetID); err != nil {
			t.Fatalf("%s: ConfirmUpload: %v", c.mime, err)
		}
		// Run synchronously rather than racing the goroutine ConfirmUpload started.
		if err := ProcessAsset(ctx, h.ws, assetID, c.mime, c.body); err != nil {
			t.Fatalf("%s: ProcessAsset: %v", c.mime, err)
		}
		a, err := GetAsset(ctx, h.ws, assetID)
		if err != nil {
			t.Fatalf("%s: GetAsset: %v", c.mime, err)
		}
		if a.Width != c.w || a.Height != c.h {
			t.Errorf("%s: dimensions %dx%d, want %dx%d", c.mime, a.Width, a.Height, c.w, c.h)
		}
		if a.AspectRatio != c.wantRatio {
			t.Errorf("%s: aspect ratio %q, want %q", c.mime, a.AspectRatio, c.wantRatio)
		}
	}
}

// A format whose header this does not parse must leave the columns null and the asset usable.
// Guessing an aspect ratio is worse than not knowing one: the renderer would size a cell
// confidently and wrongly.
func TestPGProcessAssetLeavesUnknownFormatsAlone(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	assetID, _ := presignAndUpload(t, h, f, "video/mp4", mp4Bytes())
	if _, err := ConfirmUpload(ctx, h.ws, assetID); err != nil {
		t.Fatalf("ConfirmUpload: %v", err)
	}
	if err := ProcessAsset(ctx, h.ws, assetID, "video/mp4", mp4Bytes()); err != nil {
		t.Fatalf("ProcessAsset: %v", err)
	}
	a, _ := GetAsset(ctx, h.ws, assetID)
	if a.Status != "ready" {
		t.Errorf("status = %q; an unparsed header must not un-publish a verified file", a.Status)
	}
	if a.Width != 0 || a.AspectRatio != "" {
		t.Errorf("dimensions were guessed for a video: %dx%d %q", a.Width, a.Height, a.AspectRatio)
	}
}

// A classifier that fails must leave the asset usable. By this point the file is verified.
func TestPGClassifierFailureDoesNotBreakTheAsset(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	SetAssetClassifier(func(context.Context, string, string) (string, string, error) {
		return "", "", errors.New("vision model unavailable")
	})
	t.Cleanup(func() { SetAssetClassifier(nil) })

	assetID, _ := presignAndUpload(t, h, f, "image/png", pngBytes(10, 10))
	if _, err := ConfirmUpload(ctx, h.ws, assetID); err != nil {
		t.Fatalf("ConfirmUpload: %v", err)
	}
	if err := ProcessAsset(ctx, h.ws, assetID, "image/png", pngBytes(10, 10)); err != nil {
		t.Fatalf("ProcessAsset returned an error for a failed classifier: %v", err)
	}
	a, _ := GetAsset(ctx, h.ws, assetID)
	if a.Status != "ready" {
		t.Errorf("status = %q after a classifier failure, want ready", a.Status)
	}
}

func TestPGClassifierResultIsStored(t *testing.T) {
	h := setup(t)
	f := withFakeStore(t)
	ctx := context.Background()

	SetAssetClassifier(func(_ context.Context, url, mime string) (string, string, error) {
		if url == "" || mime == "" {
			return "", "", errors.New("classifier was called without a url or type")
		}
		return "avatar", "A person smiling in front of a bookshelf", nil
	})
	t.Cleanup(func() { SetAssetClassifier(nil) })

	assetID, _ := presignAndUpload(t, h, f, "image/png", pngBytes(400, 400))
	if _, err := ConfirmUpload(ctx, h.ws, assetID); err != nil {
		t.Fatalf("ConfirmUpload: %v", err)
	}
	if err := ProcessAsset(ctx, h.ws, assetID, "image/png", pngBytes(400, 400)); err != nil {
		t.Fatalf("ProcessAsset: %v", err)
	}
	var purpose, description string
	if err := h.pool.QueryRow(ctx,
		`SELECT COALESCE(ai_purpose,''), COALESCE(ai_description,'') FROM bio_assets WHERE id = $1::uuid`,
		assetID).Scan(&purpose, &description); err != nil {
		t.Fatalf("read: %v", err)
	}
	if purpose != "avatar" || !strings.Contains(description, "bookshelf") {
		t.Errorf("classifier output not stored: purpose=%q description=%q", purpose, description)
	}
}

// Unit-level checks that need no database

func TestAspectRatioSnapsToKnownRatios(t *testing.T) {
	cases := map[string][2]int{
		"16/9": {1920, 1080},
		"4/5":  {1080, 1350},
		"1/1":  {800, 800},
		"9/16": {1080, 1920},
		"3/2":  {3000, 2000},
		// Nothing recognisable falls back to the reduced fraction rather than being forced
		// into a nearby ratio, which would size a layout wrongly and confidently.
		//
		// 10/3 (3.33) not 7/3: 7/3 reduces to the same value as the 21/9 in the known list,
		// so it is not an unrecognised ratio at all.
		"10/3": {1000, 300},
	}
	for want, d := range cases {
		if got := aspectRatioLabel(d[0], d[1]); got != want {
			t.Errorf("aspectRatioLabel(%d, %d) = %q, want %q", d[0], d[1], got, want)
		}
	}
	if got := aspectRatioLabel(0, 100); got != "" {
		t.Errorf("aspectRatioLabel(0, 100) = %q, want empty", got)
	}
}

// A header can claim anything, and the value is used to compute a layout.
func TestDimensionParsersRejectAbsurdValues(t *testing.T) {
	huge := pngBytes(1, 1)
	putBE32(huge[16:20], 4_000_000_000)
	putBE32(huge[20:24], 4_000_000_000)
	if _, _, ok := imageDimensions("image/png", huge); ok {
		t.Error("a PNG claiming four billion pixels of width was accepted")
	}
	zero := pngBytes(0, 0)
	if _, _, ok := imageDimensions("image/png", zero); ok {
		t.Error("a PNG claiming zero dimensions was accepted")
	}
	if _, _, ok := imageDimensions("image/png", []byte{0x89}); ok {
		t.Error("a one-byte PNG was parsed")
	}
}
