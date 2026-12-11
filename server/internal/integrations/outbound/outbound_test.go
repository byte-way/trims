package outbound

import "testing"

func TestHostIsMatchesHostNotSubstring(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://hook.eu1.make.com/abc", true},
		{"https://make.com/x", true},
		{"https://HOOK.US1.MAKE.COM/abc", true},
		{"https://make.com./x", true},
		// Substring tricks that must not pass.
		{"https://collector.attacker.example/?make.com", false},
		{"https://make.com.attacker.example/x", false},
		{"https://attacker.example/make.com", false},
		{"https://make.com@attacker.example/x", false},
		{"https://notmake.com/x", false},
		{"not a url", false},
	} {
		if got := hostIs(tc.url, "make.com"); got != tc.want {
			t.Errorf("hostIs(%q, make.com) = %v, want %v", tc.url, got, tc.want)
		}
	}
	if !hostIs("https://discordapp.com/api/webhooks/1/x", "discord.com", "discordapp.com") {
		t.Error("legacy discordapp.com webhooks must stay accepted")
	}
	if hostIs("https://discord.attacker.example/api/webhooks/1/x", "discord.com", "discordapp.com") {
		t.Error("a host merely containing 'discord' must be rejected")
	}
	if !hostIs("https://hooks.zapier.com/hooks/catch/1/x", "zapier.com") {
		t.Error("Zapier hooks host must be accepted")
	}
}
