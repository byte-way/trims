package auth

import (
	"strings"
	"testing"
)

func TestValidatePasswordPolicy(t *testing.T) {
	ok := []string{"Abcdef1!", "Str0ng pass", "Ünïcødé1A"}
	for _, pw := range ok {
		if msg := ValidatePassword(pw); msg != "" {
			t.Errorf("ValidatePassword(%q) = %q, want ok", pw, msg)
		}
	}
	bad := []string{"", "Ab1!", "abcdefg1!", "ABCDEFG1!", "Abcdefgh!", "Abcdefgh1", strings.Repeat("Aa1!", 33)}
	for _, pw := range bad {
		if ValidatePassword(pw) == "" {
			t.Errorf("ValidatePassword(%q) accepted a password that breaks the sign-up rule", pw)
		}
	}
}
