// Package links holds the link rules that the HTTP handlers and the
// integrations share: destination URL checks with SSRF protection, and the
// cool-down that keeps a deleted link's alias reserved for its owner.
package links
