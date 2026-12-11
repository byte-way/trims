package app

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

func hashValues(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte("|"))
	}
	_, _ = h.Write([]byte(cfg.IPSalt))
	return hex.EncodeToString(h.Sum(nil))
}

func randomOpaqueToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func tokenHashValue(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func encryptSecret(plaintext string) (string, error) {
	if len(cfg.EncryptionKey) == 0 {
		return "", fmt.Errorf("encryption key is not configured")
	}

	block, err := aes.NewCipher(cfg.EncryptionKey)
	if err != nil {
		return "", fmt.Errorf("failed to create cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("failed to create GCM: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("failed to generate nonce: %w", err)
	}

	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return cfg.EncryptionKeyID + ":" + base64.StdEncoding.EncodeToString(ciphertext), nil
}

func decryptSecret(encrypted string) (string, error) {
	if encrypted == "" {
		return "", fmt.Errorf("encrypted value is empty")
	}
	parts := strings.SplitN(encrypted, ":", 2)
	if len(parts) == 2 {
		if key := cfg.EncryptionKeyRing[parts[0]]; len(key) == 32 {
			return decryptSecretWithKey(parts[1], key)
		}
	}
	// Backward compatibility for legacy values stored without key-id prefix.
	if len(cfg.EncryptionKey) == 32 {
		if plaintext, err := decryptSecretWithKey(encrypted, cfg.EncryptionKey); err == nil {
			return plaintext, nil
		}
	}
	for _, key := range cfg.EncryptionKeyRing {
		if plaintext, err := decryptSecretWithKey(encrypted, key); err == nil {
			return plaintext, nil
		}
	}
	return "", fmt.Errorf("failed to decrypt with configured keys")
}

func decryptSecretWithKey(encoded string, key []byte) (string, error) {
	if len(key) != 32 {
		return "", fmt.Errorf("invalid encryption key length")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("failed to decode base64: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("failed to create cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("failed to create GCM: %w", err)
	}
	if len(ciphertext) < gcm.NonceSize() {
		return "", errors.New("ciphertext too short")
	}
	nonce, ciphertext := ciphertext[:gcm.NonceSize()], ciphertext[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("failed to decrypt: %w", err)
	}
	return string(plaintext), nil
}

func hashIdentifier(value string) string {
	if value == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(cfg.IPSalt + ":" + value))
	return hex.EncodeToString(sum[:])
}
