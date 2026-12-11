package bio

import (
	"bytes"
	"strings"
)

// Content type: allowlisted, then verified against the bytes.
//
// The declared type is checked at presign, because it is bound into the
// signature and the CDN echoes it back. The actual type is checked after upload,
// because the declared one is only a browser's claim; an object whose bytes do
// not match is deleted. The list is an allowlist because a blocklist misses the
// types nobody thought of, such as SVG, which can carry <script> and is left out
// on purpose.

// assetKind groups a type for the asset_type column and for its size limit.
type assetKind struct {
	// kind is the asset_type value: image, video, audio or file.
	kind string
	// ext is the extension appended to the storage key. From the TYPE, never the filename.
	ext string
	// magic is the byte prefix that identifies the format, or nil when the format is
	// identified by a check function instead.
	magic []byte
	// magicOffset is where the prefix appears. Non-zero for container formats like MP4,
	// whose signature sits after a length field.
	magicOffset int
	// verify is an alternative to magic for formats needing more than a prefix compare.
	verify func(b []byte) bool
}

// allowedMIME is the closed set of types that may be uploaded: only formats a
// block renders. Left out on purpose: image/svg+xml (can carry <script>),
// application/pdf and text/* (inline scripting, and no block needs them), and
// image/x-icon (favicons come from the theme).
var allowedMIME = map[string]assetKind{
	"image/jpeg": {kind: "image", ext: ".jpg", magic: []byte{0xFF, 0xD8, 0xFF}},
	"image/png":  {kind: "image", ext: ".png", magic: []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}},
	"image/gif":  {kind: "image", ext: ".gif", magic: []byte("GIF8")},
	"image/webp": {kind: "image", ext: ".webp", verify: isRIFF("WEBP")},
	"image/avif": {kind: "image", ext: ".avif", verify: isISOBMFF("avif", "avis", "mif1")},

	"video/mp4":       {kind: "video", ext: ".mp4", verify: isISOBMFF("mp4", "isom", "iso2", "avc1", "mmp4", "M4V ")},
	"video/quicktime": {kind: "video", ext: ".mov", verify: isISOBMFF("qt  ")},
	"video/webm":      {kind: "video", ext: ".webm", magic: []byte{0x1A, 0x45, 0xDF, 0xA3}},

	"audio/mpeg": {kind: "audio", ext: ".mp3", verify: isMP3},
	"audio/mp4":  {kind: "audio", ext: ".m4a", verify: isISOBMFF("M4A ", "mp4", "isom")},
	"audio/wav":  {kind: "audio", ext: ".wav", verify: isRIFF("WAVE")},
}

// Size ceilings, per §20. They are also bound into the presigned content-length
// range, so the storage provider refuses an oversized upload.
const (
	MaxImageBytes = 50 * 1024 * 1024
	MaxVideoBytes = 500 * 1024 * 1024
	MaxAudioBytes = 100 * 1024 * 1024
)

// SniffPrefixBytes is how much of an object to read to identify it: enough for
// the longest signature (an ISOBMFF ftyp box and its brands fit in 64 bytes), and
// small enough for a ranged request.
const SniffPrefixBytes = 512

// NormalizeMIME lowercases a type and strips parameters, since browsers send
// values like `image/jpeg; charset=utf-8`.
func NormalizeMIME(v string) string {
	s := strings.ToLower(strings.TrimSpace(v))
	if i := strings.IndexByte(s, ';'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	return s
}

// AllowedMIME reports whether a declared type may be uploaded, and what it implies.
func AllowedMIME(mimeType string) (kind string, maxBytes int64, ok bool) {
	spec, found := allowedMIME[NormalizeMIME(mimeType)]
	if !found {
		return "", 0, false
	}
	switch spec.kind {
	case "video":
		return spec.kind, MaxVideoBytes, true
	case "audio":
		return spec.kind, MaxAudioBytes, true
	default:
		return spec.kind, MaxImageBytes, true
	}
}

func extensionForMIME(mimeType string) (string, bool) {
	spec, ok := allowedMIME[NormalizeMIME(mimeType)]
	if !ok {
		return "", false
	}
	return spec.ext, true
}

// VerifyContent checks that an object's bytes match its declared type. It
// returns false for a type outside the allowlist, a missing signature, or a
// prefix too short to identify; the caller deletes the object and marks the
// asset failed.
func VerifyContent(declaredMIME string, prefix []byte) bool {
	spec, ok := allowedMIME[NormalizeMIME(declaredMIME)]
	if !ok {
		return false
	}
	if spec.verify != nil {
		return spec.verify(prefix)
	}
	end := spec.magicOffset + len(spec.magic)
	if len(prefix) < end {
		return false
	}
	return bytes.Equal(prefix[spec.magicOffset:end], spec.magic)
}

// Format checks

// isRIFF matches a RIFF container with a specific form type: "RIFF" then 4 size bytes then
// the form. WebP and WAV are both RIFF, so the form is what distinguishes them: matching on
// "RIFF" alone would accept a WAV declared as a WebP image.
func isRIFF(form string) func([]byte) bool {
	return func(b []byte) bool {
		if len(b) < 12 {
			return false
		}
		return bytes.Equal(b[0:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte(form))
	}
}

// isISOBMFF matches an ISO base media file: a 4-byte size, then "ftyp", then a
// brand. MP4, MOV, M4A and AVIF differ only in the brand, and the brand must
// match the declared kind, because the size ceiling is chosen from that kind.
// Brands are compared as prefixes because their space padding varies.
func isISOBMFF(brands ...string) func([]byte) bool {
	return func(b []byte) bool {
		if len(b) < 12 {
			return false
		}
		if !bytes.Equal(b[4:8], []byte("ftyp")) {
			return false
		}
		major := strings.TrimSpace(string(b[8:12]))
		for _, want := range brands {
			if strings.HasPrefix(major, strings.TrimSpace(want)) {
				return true
			}
		}
		// The brand may also appear in the compatible-brands list that follows.
		if len(b) > 16 {
			compat := string(b[16:min(len(b), 64)])
			for _, want := range brands {
				if strings.Contains(compat, strings.TrimSpace(want)) {
					return true
				}
			}
		}
		return false
	}
}

// isMP3 accepts an ID3 tag or a raw frame header, since both are common.
func isMP3(b []byte) bool {
	if len(b) < 3 {
		return false
	}
	if bytes.Equal(b[0:3], []byte("ID3")) {
		return true
	}
	// Frame sync: eleven set bits. 0xFF then the top three bits of the next byte.
	return b[0] == 0xFF && b[1]&0xE0 == 0xE0
}
