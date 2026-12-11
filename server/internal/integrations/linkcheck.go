package integrations

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/byte-way/trims/server/internal/links"
	"github.com/byte-way/trims/server/internal/platformflags"
	"github.com/byte-way/trims/server/internal/security"
)

// Integrations that create links (the Slack slash command, the Bitly importer)
// insert rows directly instead of going through POST /api/shorten. These helpers
// apply the same gates that handler and the CSV import apply first, so a link
// made from Slack or Bitly cannot skip them.

// pauseSetting reads the operator's switch; a variable so tests can set it
// without a database.
var pauseSetting = func(ctx context.Context) platformflags.Setting {
	return platformflags.Get(ctx, platformflags.KeyLinkCreationPaused)
}

// CreationPaused reports whether the operator has paused link creation
// (platformflags.KeyLinkCreationPaused), with the message to show.
func CreationPaused(ctx context.Context) (string, bool) {
	s := pauseSetting(ctx)
	if !s.Enabled {
		return "", false
	}
	if msg := strings.TrimSpace(s.Reason); msg != "" {
		return msg, true
	}
	return "Link creation is temporarily paused. Existing links are unaffected.", true
}

// ErrDangerousDestination is returned for a URL on a malicious-destination list.
var ErrDangerousDestination = errors.New("this URL has been flagged as potentially dangerous and cannot be shortened")

// CheckDestination applies the destination rules of link creation: http or
// https, a host, no private or reserved address, and not on a
// malicious-destination list (unless SAFE_BROWSING_ENABLED is off, as for
// POST /api/shorten).
//
// resolveDNS also resolves the host and rejects private answers
// (links.ValidateURL), as POST /api/shorten does for one link. Bulk imports
// pass false, like the literal-address check the redirect path makes, so an
// old link whose domain no longer resolves is still imported.
func CheckDestination(ctx context.Context, rawURL string, resolveDNS bool) error {
	rawURL = strings.TrimSpace(rawURL)
	if resolveDNS {
		if err := links.ValidateURL(rawURL); err != nil {
			return err
		}
	} else {
		u, err := url.Parse(rawURL)
		if err != nil {
			return errors.New("invalid URL format")
		}
		if s := strings.ToLower(u.Scheme); s != "http" && s != "https" {
			return errors.New("only http:// and https:// URLs are allowed")
		}
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		if host == "" {
			return errors.New("URL must include a hostname")
		}
		if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
			strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
			return errors.New("local or internal hosts are not allowed")
		}
		ip := net.ParseIP(host)
		if ip != nil && security.IsUnsafeDialIP(ip) {
			return errors.New("private or reserved addresses are not allowed")
		}
		// Browsers read 127.1, 2130706433 or 0x7f000001 as IPv4 addresses, which
		// net.ParseIP does not; no public domain ends in a numeric label
		// (same rule as main.hostEndsInNumber).
		if ip == nil && lastLabelNumeric(host) {
			return errors.New("non-standard IP address forms are not allowed")
		}
	}
	if destinationScanEnabled() {
		if res, _ := security.CheckURLSafety(ctx, rawURL); res.IsMalicious {
			return ErrDangerousDestination
		}
	}
	return nil
}

// lastLabelNumeric reports whether the host's last label is a decimal or 0x
// hex number.
func lastLabelNumeric(host string) bool {
	label := host[strings.LastIndex(host, ".")+1:]
	if strings.HasPrefix(label, "0x") {
		label = label[2:]
		if label == "" {
			return true
		}
		return strings.Trim(label, "0123456789abcdef") == ""
	}
	return label != "" && strings.Trim(label, "0123456789") == ""
}

// destinationScanEnabled mirrors main's getEnvBool("SAFE_BROWSING_ENABLED", true).
func destinationScanEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SAFE_BROWSING_ENABLED"))) {
	case "0", "false", "f", "no", "n", "off":
		return false
	}
	return true
}
