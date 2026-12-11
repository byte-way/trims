package app

import (
	"testing"
)

// Notifications

func TestNotificationHrefLegacyRoutes(t *testing.T) {
	for in, want := range map[string]string{
		"/settings/team": "/team", "/settings/billing?x=1": "/billing?x=1", "/settings/webhooks": "/webhooks",
		"/settings/domains": "/settings/domains", "/links": "/links", "": "",
	} {
		if got := notificationHref(in); got != want {
			t.Errorf("notificationHref(%q) = %q, want %q", in, got, want)
		}
	}
}
