package app

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/security"
)

// OGMeta holds scraped Open Graph metadata.
type OGMeta struct{ Title, Image, Description string }

// scrapeOGMetadata fetches a URL and extracts OG tags + fallback title.
// ssrfSafeClient is used for all server-side fetches of user-supplied URLs
// (OG scraping). It refuses to connect to private/reserved IPs at dial time,
// so redirect-to-metadata and DNS-rebinding SSRF attempts are blocked even
// though the URL passed create-time validation.
var ssrfSafeClient = security.NewSafeHTTPClient(8 * time.Second)

// linkHealthClient is the SSRF-guarded client used by the background link
// health checker.
var linkHealthClient = security.NewSafeHTTPClient(10 * time.Second)

func scrapeOGMetadata(ctx context.Context, rawURL string) OGMeta {
	req, err := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if err != nil {
		return OGMeta{}
	}
	req.Header.Set("User-Agent", "TRIMSBot/1.0 (+https://trims.app/bot)")

	resp, err := ssrfSafeClient.Do(req)
	if err != nil {
		return OGMeta{}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	html := string(body)

	extract := func(patterns []string) string {
		for _, p := range patterns {
			re := regexp.MustCompile(p)
			if m := re.FindStringSubmatch(html); len(m) > 1 {
				return m[1]
			}
		}
		return ""
	}

	title := extract([]string{
		`(?i)<meta[^>]+property=["']og:title["'][^>]+content=["']([^"']+)["']`,
		`(?i)<meta[^>]+content=["']([^"']+)["'][^>]+property=["']og:title["']`,
		`(?i)<title>([^<]+)</title>`,
	})
	image := extract([]string{
		`(?i)<meta[^>]+property=["']og:image["'][^>]+content=["']([^"']+)["']`,
		`(?i)<meta[^>]+content=["']([^"']+)["'][^>]+property=["']og:image["']`,
	})
	desc := extract([]string{
		`(?i)<meta[^>]+property=["']og:description["'][^>]+content=["']([^"']+)["']`,
		`(?i)<meta[^>]+content=["']([^"']+)["'][^>]+property=["']og:description["']`,
	})

	return OGMeta{
		Title:       strings.TrimSpace(title),
		Image:       image,
		Description: strings.TrimSpace(desc),
	}
}
