// Package cryptobox provides AES-256-GCM encryption for secrets at rest, in a
// format compatible with the app's existing encryptSecret/decryptSecret
// ("keyID:base64(nonce||ciphertext)"). It lives in internal/ so packages that
// cannot import internal/app (e.g. internal/integrations) can encrypt/decrypt
// stored credentials consistently.
//
// Initialize once at startup via Init(...). All functions are safe for
// concurrent use after Init returns.
package cryptobox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"sync"
)

var (
	mu        sync.RWMutex
	primaryID string
	ring      = map[string][]byte{} // keyID -> 32-byte key
)

// Init configures the key ring. primaryKeyID is the id written into new
// ciphertexts; keyring maps every known key id (including the primary) to its
// 32-byte key, so rotation can still decrypt older values.
func Init(primaryKeyID string, keyring map[string][]byte) {
	mu.Lock()
	defer mu.Unlock()
	primaryID = primaryKeyID
	ring = map[string][]byte{}
	for id, k := range keyring {
		if len(k) == 32 {
			ring[id] = k
		}
	}
}

// Enabled reports whether a usable primary key is configured.
func Enabled() bool {
	mu.RLock()
	defer mu.RUnlock()
	return len(ring[primaryID]) == 32
}

// Encrypt returns "primaryID:base64(nonce||ciphertext)".
func Encrypt(plaintext string) (string, error) {
	mu.RLock()
	id, key := primaryID, ring[primaryID]
	mu.RUnlock()
	if len(key) != 32 {
		return "", errors.New("cryptobox: primary key not configured")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return id + ":" + base64.StdEncoding.EncodeToString(ct), nil
}

// Decrypt reverses Encrypt. It tries the key named in the "id:" prefix first,
// then every key in the ring (supports rotation and legacy unprefixed values).
func Decrypt(encoded string) (string, error) {
	if encoded == "" {
		return "", errors.New("cryptobox: empty value")
	}
	mu.RLock()
	defer mu.RUnlock()
	if parts := strings.SplitN(encoded, ":", 2); len(parts) == 2 {
		if key := ring[parts[0]]; len(key) == 32 {
			if pt, err := decryptWith(parts[1], key); err == nil {
				return pt, nil
			}
		}
	}
	for _, key := range ring {
		if pt, err := decryptWith(encoded, key); err == nil {
			return pt, nil
		}
	}
	return "", errors.New("cryptobox: no key could decrypt value")
}

// MaybeDecrypt returns the decrypted value when the input is a cryptobox
// ciphertext, otherwise returns the input unchanged. This lets read paths
// transparently handle rows written before encryption was enabled.
func MaybeDecrypt(s string) string {
	if pt, err := Decrypt(s); err == nil {
		return pt
	}
	return s
}

// EncryptOrSelf encrypts s for storage. It returns the input unchanged when
// cryptobox is disabled, s is empty, or s is already a ciphertext (idempotent).
// Symmetric to MaybeDecrypt for write paths that must tolerate a missing key.
func EncryptOrSelf(s string) string {
	if s == "" || !Enabled() || IsEncrypted(s) {
		return s
	}
	if enc, err := Encrypt(s); err == nil {
		return enc
	}
	return s
}

// IsEncrypted reports whether s is a value cryptobox can decrypt.
func IsEncrypted(s string) bool {
	_, err := Decrypt(s)
	return err == nil
}

func decryptWith(encoded string, key []byte) (string, error) {
	ct, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(ct) < gcm.NonceSize() {
		return "", errors.New("cryptobox: ciphertext too short")
	}
	nonce, body := ct[:gcm.NonceSize()], ct[gcm.NonceSize():]
	pt, err := gcm.Open(nil, nonce, body, nil)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}
