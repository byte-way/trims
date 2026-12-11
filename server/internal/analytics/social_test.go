package analytics

import (
	"strings"
	"testing"
)

func TestReferrerHost(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.Facebook.com/path?x=1": "facebook.com",
		"http://t.co:443/abc":               "t.co",
		"m.youtube.com/watch":               "m.youtube.com",
		"":                                  "",
		"https://user@x.com/":               "x.com",
	} {
		if got := ReferrerHost(in); got != want {
			t.Errorf("ReferrerHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsSocialReferrerExactHostSuffix(t *testing.T) {
	for _, s := range []string{"https://t.co/x", "https://mobile.twitter.com", "https://l.facebook.com/l.php", "https://lnkd.in/a", "https://youtu.be/v", "https://www.threads.net/"} {
		if !IsSocialReferrer(s) {
			t.Errorf("%q should be social", s)
		}
	}
	for _, s := range []string{"https://microsoft.com", "https://fedex.com", "https://notreddit.com", "https://example.com/t.co", "https://t.co.evil.com/"} {
		if IsSocialReferrer(s) {
			t.Errorf("%q must not be social", s)
		}
	}
}

func TestSocialReferrerSQLUsesSharedList(t *testing.T) {
	sql := SocialReferrerSQL("ae.referer")
	for _, h := range SocialReferrerHosts {
		if !strings.Contains(sql, "'"+h+"'") {
			t.Errorf("SQL predicate missing host %q", h)
		}
	}
	if strings.Contains(sql, "ILIKE") {
		t.Error("substring ILIKE matching must not come back")
	}
}
