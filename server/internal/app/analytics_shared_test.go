package app

import (
	"testing"
)

// /api/stats/{code} must not reveal where a password-protected link goes.
func TestPublicStatsHidesDestinationOfPasswordLinks(t *testing.T) {
	if got := publicStatsDestination("https://secret.example/doc", true); got != "" {
		t.Errorf("password-protected link exposed its destination: %q", got)
	}
	if got := publicStatsDestination("https://example.com/", false); got != "https://example.com/" {
		t.Errorf("unprotected link lost its destination: %q", got)
	}
}
