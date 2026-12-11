package app

import (
	"testing"
)

// Referrer classifier (shared Social list)

func TestClassifyReferrerSocialHostsExact(t *testing.T) {
	social := []string{
		"https://t.co/abc", "https://x.com/user", "https://twitter.com/x", "https://m.facebook.com/",
		"fb.com", "https://l.instagram.com/?u=1", "https://www.linkedin.com/feed", "https://lnkd.in/x",
		"https://old.reddit.com/r/go", "https://pinterest.com/pin/1", "https://www.tiktok.com/@a",
		"https://youtube.com/watch", "https://youtu.be/x", "https://www.threads.net/@a",
	}
	for _, r := range social {
		if got := classifyReferrer(r); got != "Social" {
			t.Errorf("classifyReferrer(%q) = %q, want Social", r, got)
		}
	}
	notSocial := []string{
		"https://microsoft.com/", "https://www.fedex.com/track", "https://box.com/", "https://notx.com/",
		"https://example.com/?ref=twitter.com",
	}
	for _, r := range notSocial {
		if got := classifyReferrer(r); got == "Social" {
			t.Errorf("classifyReferrer(%q) = Social; substring matches must not count", r)
		}
	}
	if classifyReferrer("https://www.google.com/") != "Search" || classifyReferrer("") != "Direct" {
		t.Error("search/direct classification regressed")
	}
}
