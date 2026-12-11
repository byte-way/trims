package bio

import (
	"errors"
	"net/url"
	"strings"
)

// Embed sources.
//
// An embed url is not a link.
// Every other URL in this schema is somewhere a visitor might GO: it lands in an href, the
// browser navigates, and the worst a bad one does is take them somewhere unpleasant. An
// embed URL lands in an iframe src, which loads a document INTO the page. A hostile embed
// can cover the whole viewport, imitate a login form on the creator's own domain, or run
// for as long as the tab stays open.
//
// So embeds are not validated, they are derived. The functions below take what a creator
// pasted, refuse anything that is not the provider's own hostname, extract the resource
// type and id, and build the embed URL from scratch. Nothing the user typed reaches the
// iframe: not a query string, not a fragment, not a path segment beyond the id.
//
// A validate-and-pass-through design fails the moment a provider adds an open redirect,
// or a path that renders arbitrary HTML on their domain. Building the URL means a bug in
// this file produces a broken embed rather than a hosted attack.
//
// The same derivation runs in both languages.
// Go validates on save so nothing invalid is ever stored; the renderer derives again at
// render time, because a row written before today's rules must not be trusted. A test
// keeps the two allowlists identical.

// spotifyKinds are the resource types Spotify has an embed player for.
//
// A fixed list, because the kind goes into the path we construct. Accepting whatever
// appeared in the pasted URL would let "https://open.spotify.com/../../anything" through as
// a kind.
var spotifyKinds = map[string]bool{
	"track": true, "album": true, "playlist": true,
	"artist": true, "show": true, "episode": true,
}

// Host allowlists, as package vars so a test can compare them with the TypeScript copies
// in src/lib/bio/embeds.ts. A host accepted on one side and not the other means either a
// block that saves and then renders nothing, or one that renders something Go refused.
var (
	// play.spotify.com is a legacy redirector. Accepted as input because old links are
	// still in circulation, but the output is always built against open.spotify.com.
	spotifyHosts = map[string]bool{
		"open.spotify.com": true,
		"play.spotify.com": true,
	}
	soundcloudHosts = map[string]bool{
		"soundcloud.com":     true,
		"www.soundcloud.com": true,
		"m.soundcloud.com":   true,
	}
)

// ErrNotAnEmbedURL reports a URL that is not a recognised provider address.
var ErrNotAnEmbedURL = errors.New("not a recognised embed address")

// SpotifyEmbedURL converts a Spotify link into its embed player URL.
//
// Accepts what a creator would paste (the web address from the Share menu, with
// or without the ?si= tracking parameter) and returns the embed form. The si parameter is
// dropped rather than forwarded: it identifies the person who copied the link, and passing
// it on would attach the creator's identity to every visitor's playback.
func SpotifyEmbedURL(raw string) (string, error) {
	u, err := parseEmbedURL(raw, spotifyHosts)
	if err != nil {
		return "", err
	}

	// Path is /<kind>/<id>, optionally prefixed with a locale segment such as /intl-de.
	parts := splitPath(u.Path)
	if len(parts) > 0 && strings.HasPrefix(parts[0], "intl-") {
		parts = parts[1:]
	}
	// An already-embed URL is idempotent, so re-saving a page does not double the prefix.
	if len(parts) > 0 && parts[0] == "embed" {
		parts = parts[1:]
	}
	if len(parts) < 2 {
		return "", errors.New("paste a Spotify track, album, playlist or show address")
	}
	kind, id := strings.ToLower(parts[0]), parts[1]
	if !spotifyKinds[kind] {
		return "", errors.New("that Spotify address is not a track, album, playlist, artist, show or episode")
	}
	if !isEmbedID(id) {
		return "", errors.New("that Spotify address does not contain a valid id")
	}
	return "https://open.spotify.com/embed/" + kind + "/" + id, nil
}

// SoundCloudEmbedURL converts a SoundCloud link into its embed player URL.
//
// SoundCloud's player takes the original url as a parameter rather than an id, so this is
// the one case where a user-supplied URL is forwarded. It is re-encoded through
// url.Values, and only after the host has been confirmed as soundcloud.com, so the value
// forwarded is a soundcloud.com address and nothing else.
func SoundCloudEmbedURL(raw string) (string, error) {
	u, err := parseEmbedURL(raw, soundcloudHosts)
	if err != nil {
		return "", err
	}
	if len(splitPath(u.Path)) < 1 {
		return "", errors.New("paste a SoundCloud track or playlist address")
	}

	// Rebuilt from the confirmed host and path only. Any query or fragment the creator
	// pasted is discarded.
	clean := "https://soundcloud.com" + u.EscapedPath()

	q := url.Values{}
	q.Set("url", clean)
	// visual=false keeps the compact player, which suits a narrow bio page. The rest are
	// the player's own defaults, set explicitly so an upstream change cannot alter how a
	// published page looks.
	q.Set("auto_play", "false")
	q.Set("hide_related", "true")
	q.Set("show_comments", "false")
	q.Set("show_user", "true")
	q.Set("visual", "false")
	return "https://w.soundcloud.com/player/?" + q.Encode(), nil
}

// parseEmbedURL parses a URL and confirms its scheme and host.
//
// Host comparison is exact against the allowlist, never a suffix match. A suffix check for
// "soundcloud.com" would accept "soundcloud.com.attacker.test", which is a real and
// frequently-used trick.
func parseEmbedURL(raw string, allowedHosts map[string]bool) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ErrNotAnEmbedURL
	}
	if len(s) > 2048 {
		return nil, ErrNotAnEmbedURL
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, ErrNotAnEmbedURL
	}
	// https only. An http embed would be blocked as mixed content on a page served over
	// TLS, so accepting it would store something that can never render.
	if !strings.EqualFold(u.Scheme, "https") {
		return nil, errors.New("the address must start with https://")
	}
	if u.User != nil {
		// user:pass@host is a classic way to make a hostname look like something else in
		// a UI that shows the start of a URL.
		return nil, ErrNotAnEmbedURL
	}
	host := strings.ToLower(u.Hostname())
	if !allowedHosts[host] {
		return nil, ErrNotAnEmbedURL
	}
	return u, nil
}

func splitPath(p string) []string {
	out := []string{}
	for _, seg := range strings.Split(p, "/") {
		if seg != "" && seg != "." && seg != ".." {
			out = append(out, seg)
		}
	}
	return out
}

// isEmbedID accepts the alphanumeric ids these providers use.
//
// Narrow: this value is concatenated into a path we construct, so anything
// outside this set has no legitimate purpose there.
func isEmbedID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') &&
			c != '-' && c != '_' {
			return false
		}
	}
	return true
}
