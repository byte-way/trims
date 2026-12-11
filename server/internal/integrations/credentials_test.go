package integrations

import (
	"encoding/json"
	"testing"

	"github.com/byte-way/trims/server/internal/cryptobox"
)

func TestEncryptCredentialSecrets(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = 7
	}
	cryptobox.Init("primary", map[string][]byte{"primary": key})

	raw := json.RawMessage(`{"access_token":"secret-abc","scope":"read write","hub_id":12345,"team":{"id":"T1"}}`)
	enc := EncryptCredentialSecrets(raw)

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(enc, &obj); err != nil {
		t.Fatalf("result not JSON: %v", err)
	}

	// Non-secret fields must be untouched (so SQL JSON queries still work).
	if string(obj["scope"]) != `"read write"` {
		t.Errorf("scope changed: %s", obj["scope"])
	}
	if string(obj["hub_id"]) != `12345` {
		t.Errorf("hub_id changed: %s", obj["hub_id"])
	}
	if string(obj["team"]) != `{"id":"T1"}` {
		t.Errorf("team changed: %s", obj["team"])
	}

	// access_token must now be encrypted and decrypt back to the original.
	var encTok string
	_ = json.Unmarshal(obj["access_token"], &encTok)
	if encTok == "secret-abc" {
		t.Fatal("access_token was not encrypted")
	}
	if got := cryptobox.MaybeDecrypt(encTok); got != "secret-abc" {
		t.Fatalf("decrypt mismatch: got %q", got)
	}

	// Idempotent: re-running must not double-encrypt.
	enc2 := EncryptCredentialSecrets(enc)
	var obj2 map[string]json.RawMessage
	_ = json.Unmarshal(enc2, &obj2)
	var encTok2 string
	_ = json.Unmarshal(obj2["access_token"], &encTok2)
	if encTok2 != encTok {
		t.Fatal("re-encryption changed an already-encrypted field")
	}
}
