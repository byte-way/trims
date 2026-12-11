package bio

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// Post-confirmation processing.
//
// None of it is needed to render the asset. Width, height, aspect ratio and an AI description
// improve the experience (a gallery that knows its aspect ratios does not reflow, and an
// alt-text suggestion saves the user typing) but an image with none of them still displays.
// So the upload response returns as soon as the file is verified, and this runs afterwards.
//
// The alternative, doing it inline, means a confirmation request that waits on a vision model
// and fails when the model is slow. That would make a working upload look broken.
//
// It never marks an asset failed.
// By the time this runs the file has been verified and is usable. A dimension parse that does
// not recognise a valid PNG variant, or a vision call with no key, must not un-publish a
// perfectly good image. Failures here leave the columns null, which every consumer already
// treats as "unknown".
//
// Dimensions are parsed from the prefix we already have.
// The 512 bytes read during verification contain the header of every format that carries its
// dimensions there, so this costs no extra storage request. No image decoding library is
// involved: decoding untrusted image data in-process is a class of vulnerability, and a header
// parse that reads fixed offsets and bails out cannot be made to allocate a gigabyte.

// AssetClassifier describes an image for accessibility and for the generator.
//
// Injected, nil by default. A deployment with no vision model leaves ai_purpose and
// ai_description null, which is the same state as before this existed, so the feature is
// absent rather than broken.
//
// It takes a URL rather than bytes: a vision API fetches the image itself, and streaming a
// 50MB file through this process to hand it to an API that would have fetched it is pointless.
type AssetClassifier func(ctx context.Context, imageURL, mimeType string) (purpose, description string, err error)

var (
	classifierMu sync.RWMutex
	classifier   AssetClassifier
)

// SetAssetClassifier installs the vision pass. Called at startup when one is configured.
func SetAssetClassifier(fn AssetClassifier) {
	classifierMu.Lock()
	classifier = fn
	classifierMu.Unlock()
}

func currentClassifier() AssetClassifier {
	classifierMu.RLock()
	defer classifierMu.RUnlock()
	return classifier
}

// processTimeout bounds the whole background pass.
//
// Generous, because a vision call is the slow part and it is nobody's critical path. Bounded at
// all, because a goroutine per upload with no deadline is a leak that only shows up under load.
const processTimeout = 60 * time.Second

// processAssetDetached runs the background pass on its own context.
//
// Detached: the request that triggered it has already responded, so a context tied
// to it would be cancelled immediately and the pass would never run.
func processAssetDetached(workspaceID, assetID, mime string, prefix []byte) {
	// The recover is not defensive padding.
	// An unrecovered panic in any goroutine terminates the whole process, and this one is
	// detached from every request: nothing is waiting on it and nothing supervises it. So a
	// panic here does not fail an upload, it takes the redirect service down with it.
	//
	// It is reachable. This runs after its request has responded, so on a graceful shutdown it
	// can still be mid-flight when the connection pool is closed underneath it, which is a
	// use-after-close inside the driver, not something a db.Pool == nil check catches. It was
	// found exactly that way: the test harness closed its pool while this was running.
	//
	// Nothing is lost by swallowing it. Every column this pass writes is an enhancement to an
	// asset that is already verified and already usable.
	defer func() {
		if rec := recover(); rec != nil {
			_ = rec
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), processTimeout)
	defer cancel()
	// Errors are swallowed on purpose too: there is nowhere to report to, and ProcessAsset is
	// written so that every failure leaves the asset usable.
	_ = ProcessAsset(ctx, workspaceID, assetID, mime, prefix)
}

// ProcessAsset fills in what can be derived about an asset.
//
// Exported so a future backfill or retry job can call it, and so tests can run it
// synchronously rather than racing a goroutine.
func ProcessAsset(ctx context.Context, workspaceID, assetID, mime string, prefix []byte) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}

	// Dimensions first, and committed on their own. They are cheap and certain; the vision
	// call is neither. Writing them separately means a vision failure does not lose them.
	if w, h, ok := imageDimensions(mime, prefix); ok {
		if _, err := db.Pool.Exec(ctx, `
			UPDATE bio_assets SET width = $2, height = $3, aspect_ratio = $4
			 WHERE id = $1::uuid AND processing_status = 'ready'
		`, assetID, w, h, aspectRatioLabel(w, h)); err != nil {
			return err
		}
	}

	fn := currentClassifier()
	if fn == nil {
		return nil
	}

	// The vision pass needs the public URL, which only exists once the object is stored.
	var url, storedMime string
	if err := db.Pool.QueryRow(ctx, `
		SELECT public_url, mime_type FROM bio_assets
		 WHERE id = $1::uuid AND workspace_id = $2::uuid AND processing_status = 'ready'
	`, assetID, workspaceID).Scan(&url, &storedMime); err != nil {
		return err
	}

	purpose, description, err := fn(ctx, url, storedMime)
	if err != nil {
		// Left null. An asset with no description is an asset the user writes alt text for
		// themselves, which is the status quo and is fine.
		return nil
	}
	_, err = db.Pool.Exec(ctx, `
		UPDATE bio_assets SET ai_purpose = NULLIF($2,''), ai_description = NULLIF($3,'')
		 WHERE id = $1::uuid AND processing_status = 'ready'
	`, assetID, truncate(purpose, 100), truncate(description, 1000))
	return err
}

// Dimension parsing

// imageDimensions reads width and height out of a file header.
//
// It uses no image decoder. image.DecodeConfig would handle more formats, but it runs
// format parsers over uploaded bytes in the API process, and a malformed header can make
// a decoder allocate on a declared size. These parsers read fixed offsets, never allocate
// based on file content, and return false the moment anything does not line up.
//
// Formats whose dimensions are not in the first 512 bytes (WebP's extended form, AVIF,
// video) return false. The columns stay null, the asset still renders, and a gallery
// falls back to a square cell. That is a better trade than a decoder.
func imageDimensions(mime string, b []byte) (int, int, bool) {
	switch NormalizeMIME(mime) {
	case "image/png":
		return pngDimensions(b)
	case "image/jpeg":
		return jpegDimensions(b)
	case "image/gif":
		return gifDimensions(b)
	case "image/webp":
		return webpDimensions(b)
	}
	return 0, 0, false
}

// pngDimensions reads the IHDR chunk, which is always first and always at offset 16.
func pngDimensions(b []byte) (int, int, bool) {
	if len(b) < 24 {
		return 0, 0, false
	}
	if string(b[12:16]) != "IHDR" {
		return 0, 0, false
	}
	w := int(binary.BigEndian.Uint32(b[16:20]))
	h := int(binary.BigEndian.Uint32(b[20:24]))
	return sane(w, h)
}

// jpegDimensions walks JPEG segments to the first Start-Of-Frame marker.
//
// JPEG has no fixed header offset: the dimensions live in an SOFn segment that may sit after
// any number of application and comment segments. The walk is bounded by the prefix length, so
// an image whose SOF is beyond the bytes we read returns false.
func jpegDimensions(b []byte) (int, int, bool) {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 0, 0, false
	}
	i := 2
	for i+9 < len(b) {
		if b[i] != 0xFF {
			// Not at a marker boundary. Rather than resynchronising, which is where a
			// hand-written parser goes wrong, give up.
			return 0, 0, false
		}
		marker := b[i+1]
		// Standalone markers carry no length.
		if marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			i += 2
			continue
		}
		segLen := int(binary.BigEndian.Uint16(b[i+2 : i+4]))
		if segLen < 2 {
			return 0, 0, false
		}
		// SOF0-SOF3, SOF5-SOF7, SOF9-SOF11, SOF13-SOF15. The excluded values are DHT, JPGx
		// and DAC, which are not frame headers.
		isSOF := marker >= 0xC0 && marker <= 0xCF &&
			marker != 0xC4 && marker != 0xC8 && marker != 0xCC
		if isSOF {
			// Height precedes width, after a one-byte precision field.
			h := int(binary.BigEndian.Uint16(b[i+5 : i+7]))
			w := int(binary.BigEndian.Uint16(b[i+7 : i+9]))
			return sane(w, h)
		}
		i += 2 + segLen
	}
	return 0, 0, false
}

// gifDimensions reads the logical screen descriptor, little-endian, at offset 6.
func gifDimensions(b []byte) (int, int, bool) {
	if len(b) < 10 {
		return 0, 0, false
	}
	w := int(binary.LittleEndian.Uint16(b[6:8]))
	h := int(binary.LittleEndian.Uint16(b[8:10]))
	return sane(w, h)
}

// webpDimensions handles the simple lossy form (VP8 ) and lossless (VP8L).
//
// The extended form (VP8X) carries canvas dimensions in a different layout and is skipped
// rather than guessed at: a wrong aspect ratio is worse than an unknown one, because the
// renderer would size a cell confidently and incorrectly.
func webpDimensions(b []byte) (int, int, bool) {
	if len(b) < 30 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return 0, 0, false
	}
	switch string(b[12:16]) {
	case "VP8 ":
		// Frame header: 3-byte tag, 3-byte start code, then 14-bit width and height.
		if len(b) < 30 {
			return 0, 0, false
		}
		w := int(binary.LittleEndian.Uint16(b[26:28]) & 0x3FFF)
		h := int(binary.LittleEndian.Uint16(b[28:30]) & 0x3FFF)
		return sane(w, h)
	case "VP8L":
		// 14 bits each, minus one, packed across the four bytes after the signature byte.
		if len(b) < 25 {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(b[21:25])
		w := int(bits&0x3FFF) + 1
		h := int((bits>>14)&0x3FFF) + 1
		return sane(w, h)
	}
	return 0, 0, false
}

// sane rejects implausible dimensions.
//
// A header can claim anything. Zero means the parse landed in the wrong place, and an absurd
// value would be stored and then used to compute a layout, so both are treated as "unknown"
// rather than written down.
func sane(w, h int) (int, int, bool) {
	const maxDimension = 65535
	if w <= 0 || h <= 0 || w > maxDimension || h > maxDimension {
		return 0, 0, false
	}
	return w, h, true
}

// aspectRatioLabel reduces dimensions to one of the ratios a layout uses.
//
// Snapped to a known ratio rather than stored exactly, because the value drives a CSS
// aspect-ratio and a 1.7783 is indistinguishable from 16/9 on screen while being useless as a
// grouping key. Anything unrecognised is stored as the exact reduced fraction.
func aspectRatioLabel(w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	ratio := float64(w) / float64(h)
	known := []struct {
		label string
		value float64
	}{
		{"1/1", 1},
		{"4/5", 0.8},
		{"3/4", 0.75},
		{"2/3", 0.6667},
		{"4/3", 1.3333},
		{"3/2", 1.5},
		{"16/9", 1.7778},
		{"9/16", 0.5625},
		{"21/9", 2.3333},
	}
	for _, k := range known {
		// Two percent tolerance: enough to absorb a 1080x1349 Instagram portrait into 4/5,
		// tight enough that 3/2 and 16/9 stay distinct.
		if ratio > k.value*0.98 && ratio < k.value*1.02 {
			return k.label
		}
	}
	g := gcd(w, h)
	return fmt.Sprintf("%d/%d", w/g, h/g)
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	if a == 0 {
		return 1
	}
	return a
}
