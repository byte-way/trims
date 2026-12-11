package app

// accept.go implements the one piece of HTTP content negotiation this service needs:
// deciding whether a caller asked for text/markdown in preference to HTML.
//
// Why not strings.Contains(accept, "text/markdown")
// Because that is wrong in both directions, and the wrong answers are the common ones:
//
//	"text/html,application/xhtml+xml,*/*;q=0.8"     a browser: contains no markdown,
//	                                                but a naive */* check matches
//	"text/markdown;q=0.1, text/html"                markdown is mentioned and not wanted
//
// Serving markdown to a browser breaks the page for a human; serving HTML to an agent
// that asked for markdown is the failure this negotiation exists to fix. So the header
// is parsed properly: q-values are read, and markdown wins only when it is at least as
// preferred as HTML.
//
// A bare "*/*" (what curl and most HTTP clients send by default) does
// not select markdown. Those clients did not express a preference, and HTML is the
// representation a person is most likely to be looking at.
//
// This mirrors acceptsMarkdown in src/lib/agent-content.ts. Two implementations is one
// more than ideal, but the negotiation happens on both sides of the edge and neither
// runtime can call the other.

import (
	"strconv"
	"strings"
)

// prefersMarkdown reports whether the Accept header asks for text/markdown in
// preference to HTML.
func prefersMarkdown(accept string) bool {
	if strings.TrimSpace(accept) == "" {
		return false
	}

	var markdownQ, htmlQ float64
	for _, part := range strings.Split(accept, ",") {
		mediaType, q := parseAcceptPart(part)
		if q <= 0 {
			// q=0 is an explicit refusal of that type, not a weak preference.
			continue
		}
		switch mediaType {
		case "text/markdown":
			if q > markdownQ {
				markdownQ = q
			}
		case "text/html", "application/xhtml+xml":
			if q > htmlQ {
				htmlQ = q
			}
		}
	}

	return markdownQ > 0 && markdownQ >= htmlQ
}

// parseAcceptPart splits one Accept entry into its lowercased media type and its
// quality value, defaulting to q=1 when absent or unparseable.
func parseAcceptPart(part string) (string, float64) {
	segments := strings.Split(part, ";")
	mediaType := strings.ToLower(strings.TrimSpace(segments[0]))
	q := 1.0
	for _, param := range segments[1:] {
		param = strings.TrimSpace(param)
		if !strings.HasPrefix(strings.ToLower(param), "q=") {
			continue
		}
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(param[2:]), 64); err == nil {
			q = parsed
		}
	}
	return mediaType, q
}
