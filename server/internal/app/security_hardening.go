package app

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

const (
	argon2MemoryKB    = 64 * 1024
	argon2Iterations  = 3
	argon2Parallelism = 2
	argon2SaltLength  = 16
	argon2KeyLength   = 32

	// argon2SlotWait bounds how long a caller queues for a free argon2 slot.
	argon2SlotWait = 5 * time.Second
)

// errPasswordHasherBusy is returned when every argon2 slot stayed taken for
// argon2SlotWait. Callers should answer 503 rather than treat it as a mismatch.
var errPasswordHasherBusy = errors.New("password hasher busy")

// argon2Slots caps how many argon2id computations run at once.
//
// Each one allocates argon2MemoryKB (64 MiB), and link-password checks are
// reachable without signing in. With no cap, a burst of concurrent guesses
// allocated 64 MiB apiece at the same moment: a hundred of them is over 6 GiB,
// enough to get the process killed. The cap keeps the worst case at
// cap x 64 MiB; extra callers wait their turn instead.
var argon2Slots = make(chan struct{}, argon2MaxConcurrent())

func argon2MaxConcurrent() int {
	n := runtime.NumCPU()
	if n < 2 {
		n = 2
	}
	if n > 8 {
		n = 8
	}
	return n
}

// acquireArgon2Slot waits up to argon2SlotWait for a slot. Every true result
// must be paired with releaseArgon2Slot.
func acquireArgon2Slot() bool {
	select {
	case argon2Slots <- struct{}{}:
		return true
	default:
	}
	t := time.NewTimer(argon2SlotWait)
	defer t.Stop()
	select {
	case argon2Slots <- struct{}{}:
		return true
	case <-t.C:
		return false
	}
}

func releaseArgon2Slot() { <-argon2Slots }

func isIPInCIDRs(ipStr string, ranges []net.IPNet) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	for _, n := range ranges {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func isValidCORSOrigin(origin string) bool {
	parsed, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.Path != "" {
		return false
	}
	if parsed.Scheme != "https" {
		return cfg.Env == "development" && parsed.Scheme == "http" &&
			(parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1")
	}
	return true
}

func methodAllowed(method string) bool {
	for _, m := range cfg.CORSAllowedMethods {
		if strings.EqualFold(method, strings.TrimSpace(m)) {
			return true
		}
	}
	return false
}

func headerAllowed(header string) bool {
	for _, h := range cfg.CORSAllowedHeaders {
		if strings.EqualFold(header, strings.TrimSpace(h)) {
			return true
		}
	}
	return false
}

func parseCommaList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		l := strings.ToLower(p)
		if _, ok := seen[l]; ok {
			continue
		}
		seen[l] = struct{}{}
		out = append(out, p)
	}
	return out
}

func parseEncryptionKeyRing(raw string) map[string][]byte {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	out := map[string][]byte{}
	for _, pair := range strings.Split(raw, ",") {
		parts := strings.SplitN(strings.TrimSpace(pair), ":", 2)
		if len(parts) != 2 {
			continue
		}
		keyID := strings.TrimSpace(parts[0])
		keyHex := strings.TrimSpace(parts[1])
		if keyID == "" || keyHex == "" {
			continue
		}
		key, err := hex.DecodeString(keyHex)
		if err != nil || len(key) != 32 {
			continue
		}
		out[keyID] = key
	}
	return out
}

// maxLinkPasswordBytes is an abuse ceiling, not a policy.
//
// No length is cryptographically awkward: bcryptSecret pre-hashes anything past
// bcrypt's 72-byte limit, and argon2id (the default) has no limit at all. This
// only stops a caller pushing megabytes through the hasher on every create, and
// no human-chosen password comes within three orders of magnitude of it.
const maxLinkPasswordBytes = 4096

// validateLinkPassword accepts any secret a user wants to put on a link.
//
// A link password is not an account credential:
//
//   - it is a shared secret handed to intended recipients, often something short
//     and memorable like a campaign name;
//   - it identifies nobody and unlocks exactly one destination URL;
//   - guessing is already answered by checkLinkPassword, which applies per-device
//     attempt counters, a lockout window, CAPTCHA escalation, and a fixed delay
//     on every failure. Composition rules add nothing on top of that.
//
// Account passwords need only 8 characters with no composition rules (see
// internal/auth/handlers.go), so a link password is not held to a higher standard
// than the credential controlling the whole workspace.
//
// So the only rules are "not empty" (an empty password means no password, which
// callers express by omitting the field) and the abuse ceiling above. Length,
// script, case, whitespace and punctuation are the user's choice, including
// leading and trailing spaces, which are preserved verbatim.
func validateLinkPassword(password string) error {
	if password == "" {
		return fmt.Errorf("password must not be empty")
	}
	if len(password) > maxLinkPasswordBytes {
		return fmt.Errorf("password must be %d bytes or less", maxLinkPasswordBytes)
	}
	return nil
}

// bcryptMaxSecretBytes is bcrypt's hard input limit. golang.org/x/crypto returns
// ErrPasswordTooLong past it rather than truncating, so a long input is a failed
// request, not a weakened hash.
const bcryptMaxSecretBytes = 72

// bcryptSecret makes any input safe to hand to bcrypt.
//
// Link passwords are unconstrained: a visitor may be given a long
// passphrase, and nothing should reject it. But the pepper is appended before
// hashing, so the usable budget is 72 bytes minus the pepper length, and past that
// bcrypt errors out. The user saw "Failed to secure link password" with no
// explanation of which rule they had broken, because there wasn't one.
//
// Over the limit, hash the SHA-256 digest instead. This is the standard
// pre-hashing approach and it is safe here: the branch depends only on the byte
// length of password+pepper, which is identical when hashing and when verifying,
// so the two always agree without needing a fallback comparison. Shorter secrets
// keep hashing exactly as before, so no existing hash is invalidated.
//
// argon2id, the default, has no such limit and is untouched.
func bcryptSecret(secret string) []byte {
	if len(secret) <= bcryptMaxSecretBytes {
		return []byte(secret)
	}
	sum := sha256.Sum256([]byte(secret))
	// Hex rather than raw bytes: 64 printable bytes, comfortably under the cap and
	// free of the NUL byte that bcrypt treats as a string terminator.
	return []byte(hex.EncodeToString(sum[:]))
}

func hashPasswordSecure(password string) (string, error) {
	secret := password + cfg.PasswordPepper
	switch strings.ToLower(strings.TrimSpace(cfg.PasswordHashAlgorithm)) {
	case "", "bcrypt":
		hash, err := bcrypt.GenerateFromPassword(bcryptSecret(secret), bcrypt.DefaultCost)
		if err != nil {
			return "", err
		}
		return string(hash), nil
	case "argon2", "argon2id":
		salt := make([]byte, argon2SaltLength)
		if _, err := rand.Read(salt); err != nil {
			return "", err
		}
		if !acquireArgon2Slot() {
			return "", errPasswordHasherBusy
		}
		hash := argon2.IDKey([]byte(secret), salt, argon2Iterations, argon2MemoryKB, argon2Parallelism, argon2KeyLength)
		releaseArgon2Slot()
		return fmt.Sprintf("argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
			argon2MemoryKB,
			argon2Iterations,
			argon2Parallelism,
			base64.RawStdEncoding.EncodeToString(salt),
			base64.RawStdEncoding.EncodeToString(hash),
		), nil
	default:
		return "", fmt.Errorf("unsupported password hash algorithm")
	}
}

func verifyPasswordSecure(storedHash, password string) error {
	secret := password + cfg.PasswordPepper
	if strings.HasPrefix(storedHash, "argon2id$") {
		return verifyArgon2id(storedHash, secret)
	}
	return bcrypt.CompareHashAndPassword([]byte(storedHash), bcryptSecret(secret))
}

func verifyArgon2id(encoded, password string) error {
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 {
		return fmt.Errorf("invalid argon2 hash format")
	}
	var memory uint32
	var iterations uint32
	var parallelism uint8
	if _, err := fmt.Sscanf(parts[2], "m=%d,t=%d,p=%d", &memory, &iterations, &parallelism); err != nil {
		return fmt.Errorf("invalid argon2 parameters")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil {
		return fmt.Errorf("invalid argon2 salt")
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return fmt.Errorf("invalid argon2 hash")
	}
	if !acquireArgon2Slot() {
		return errPasswordHasherBusy
	}
	actual := argon2.IDKey([]byte(password), salt, iterations, memory, parallelism, uint32(len(expected)))
	releaseArgon2Slot()
	if subtle.ConstantTimeCompare(actual, expected) != 1 {
		return bcrypt.ErrMismatchedHashAndPassword
	}
	return nil
}

// listenAddr is the main listener's address. BIND_ADDR (optional, for example
// 127.0.0.1) keeps it off public interfaces when a local proxy fronts the app,
// instead of relying on the firewall alone. Unset, it listens on every
// interface.
func listenAddr(port string) string {
	return net.JoinHostPort(strings.TrimSpace(os.Getenv("BIND_ADDR")), port)
}

// placeholderSecret reports whether v is a template placeholder or a published
// dev value rather than a real secret.
func placeholderSecret(v string) bool {
	l := strings.ToLower(strings.TrimSpace(v))
	if l == "" {
		return false // emptiness is checked where each secret is required
	}
	for _, s := range []string{"change_me", "change-me", "changeme", "trims_dev_password"} {
		if strings.Contains(l, s) {
			return true
		}
	}
	if strings.HasPrefix(l, "replace-with-") {
		return true
	}
	// One character repeated, such as the template's all-zero ENCRYPTION_KEY.
	return strings.Count(l, l[:1]) == len(l)
}

// productionSecretPlaceholders names the secrets that still hold a placeholder.
// DATABASE_URL is on the list for the development database password that
// docker-compose.yml falls back to. Values are never returned, so the caller
// can log the result.
func productionSecretPlaceholders(getenv func(string) string) []string {
	var bad []string
	for _, name := range []string{
		"JWT_SECRET", "ENCRYPTION_KEY", "IP_SALT", "ANALYTICS_IP_SALT", "PASSWORD_PEPPER",
		"EDGE_FORWARD_SECRET", "METRICS_TOKEN", "DEV_BOOTSTRAP_SECRET",
		"QR_SERVICE_TOKEN", "DATABASE_URL",
	} {
		if placeholderSecret(getenv(name)) {
			bad = append(bad, name)
		}
	}
	return bad
}

func isPasswordMismatch(err error) bool {
	return errors.Is(err, bcrypt.ErrMismatchedHashAndPassword)
}
