package cryptobox

import "testing"

func testKey(b byte) []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = b
	}
	return k
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	Init("primary", map[string][]byte{"primary": testKey(1)})
	if !Enabled() {
		t.Fatal("expected Enabled() true after Init")
	}
	plain := "xoxb-super-secret-token"
	enc, err := Encrypt(plain)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if enc == plain {
		t.Fatal("ciphertext equals plaintext")
	}
	got, err := Decrypt(enc)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if got != plain {
		t.Fatalf("round trip mismatch: got %q want %q", got, plain)
	}
}

func TestMaybeDecryptLegacyPlaintext(t *testing.T) {
	Init("primary", map[string][]byte{"primary": testKey(2)})
	// A legacy plaintext value must pass through unchanged.
	legacy := "plaintext-token-123"
	if got := MaybeDecrypt(legacy); got != legacy {
		t.Fatalf("MaybeDecrypt mangled legacy value: got %q", got)
	}
	if IsEncrypted(legacy) {
		t.Fatal("plaintext should not report as encrypted")
	}
}

func TestDecryptWithRotatedKey(t *testing.T) {
	// Encrypt under an old key, then decrypt with a ring that still holds it.
	Init("old", map[string][]byte{"old": testKey(3)})
	enc, err := Encrypt("rotate-me")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	Init("new", map[string][]byte{"new": testKey(4), "old": testKey(3)})
	got, err := Decrypt(enc)
	if err != nil || got != "rotate-me" {
		t.Fatalf("rotation decrypt failed: got %q err %v", got, err)
	}
}

func TestDisabledWhenNoKey(t *testing.T) {
	Init("primary", map[string][]byte{})
	if Enabled() {
		t.Fatal("expected disabled without a 32-byte key")
	}
	if _, err := Encrypt("x"); err == nil {
		t.Fatal("expected error encrypting while disabled")
	}
}
