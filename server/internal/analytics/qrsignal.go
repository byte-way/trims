package analytics

import (
	"net/url"
	"strings"
)

// Secondary QR-scan signals, for codes that were not encoded with the /q/ path.
//
// The /q/ prefix remains the authoritative signal: it is set when the code is
// generated, so it cannot be wrong. These two cover QR codes printed before the
// prefix existed, and codes made by other tools pointing at a Trims link.
//
// Not a signal: "empty referrer on a mobile device". Links opened
// from chat apps, email clients, notes and typed addresses all look exactly like
// that, so treating them as scans would move a large share of ordinary clicks into
// the QR column and make both numbers wrong.

// qrScannerUAMarkers are substrings of User-Agents sent by apps that fetch the URL
// themselves (in an in-app browser) instead of handing it to the system browser.
// Lowercase; matched case-insensitively. Only distinctive tokens are listed: a
// generic word such as "scanner" would also match security scanners and bots.
var qrScannerUAMarkers = []string{
	"zxing",
	"qrreader",
	"qr-reader",
	"qr reader",
	"qrcodereader",
	"qr code reader",
	"qr-scanner",
	"qrscanner",
	"qrbot",
	"qr bot",
	"qrafter",
	"i-nigma",
	"scanlife",
	"quickmark",
	"neoreader",
	"kaywa",
	"barcode scanner",
	"bakodo",
	"qrdroid",
	"qr droid",
}

// IsQRScannerUA reports whether a User-Agent belongs to a known QR scanner app.
func IsQRScannerUA(ua string) bool {
	if ua == "" {
		return false
	}
	l := strings.ToLower(ua)
	for _, m := range qrScannerUAMarkers {
		if strings.Contains(l, m) {
			return true
		}
	}
	return false
}

// QRParam is the opt-in query flag (?qr=1) for codes that cannot use the /q/ path,
// for example a third-party generator that only accepts a full URL.
const QRParam = "qr"

// HasQRParam reports whether the query string carries qr=1 (or qr=true).
func HasQRParam(q url.Values) bool {
	switch strings.ToLower(strings.TrimSpace(q.Get(QRParam))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// StripQRParam removes the flag so it is not forwarded to the destination.
// Returns the re-encoded query and whether anything was removed.
func StripQRParam(rawQuery string) (string, bool) {
	if rawQuery == "" || !strings.Contains(rawQuery, QRParam+"=") {
		return rawQuery, false
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return rawQuery, false
	}
	if _, ok := q[QRParam]; !ok {
		return rawQuery, false
	}
	q.Del(QRParam)
	return q.Encode(), true
}
