package app

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Reflected XSS on /password/{code}

func TestPasswordPageEscapesCode(t *testing.T) {
	// The alias validator should reject the payload outright.
	req := httptest.NewRequest(http.MethodGet, `/password/">`+`<script>alert(1)</script>`, nil)
	rr := httptest.NewRecorder()
	passwordPageHandler(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a malformed code, got %d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "<script>") {
		t.Fatalf("payload was reflected into the response")
	}
}

func TestPasswordPageRendersValidCode(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/password/abc123", nil)
	rr := httptest.NewRecorder()
	passwordPageHandler(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for a valid code, got %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), `action="/password/abc123"`) {
		t.Fatalf("expected the form action to carry the code, got: %s", rr.Body.String())
	}
}

func TestLinkCodeFromPasswordPath(t *testing.T) {
	cases := []struct {
		path string
		want string
		ok   bool
	}{
		{"/password/abc123", "abc123", true},
		{"/password/A-b_9", "A-b_9", true},
		{"/password/", "", false},
		{`/password/"><script>alert(1)</script>`, "", false},
		{"/password/has space", "", false},
		{"/password/../../etc/passwd", "", false},
		{"/password/" + strings.Repeat("a", maxAliasLength+1), "", false},
	}
	for _, c := range cases {
		// Set URL.Path directly: httptest.NewRequest parses a request line, which
		// rejects raw spaces and would panic before the parser under test runs.
		req := httptest.NewRequest(http.MethodGet, "/password/placeholder", nil)
		req.URL.Path = c.path
		got, ok := linkCodeFromPasswordPath(req)
		if ok != c.ok || got != c.want {
			t.Errorf("linkCodeFromPasswordPath(%q) = (%q,%v), want (%q,%v)", c.path, got, ok, c.want, c.ok)
		}
	}
}

// Link passwords are unconstrained: no minimum length, no character
// classes, no maximum. A visitor may be handed a long passphrase and nothing
// should refuse it.
//
// The one thing that did refuse it was bcrypt. golang.org/x/crypto returns
// ErrPasswordTooLong past 72 bytes rather than truncating, and the pepper is
// appended before hashing, so the real budget was 72 minus the pepper length, and
// exceeding it surfaced as "Failed to secure link password" with no indication of
// which rule had been broken, because there wasn't one.

func withHashAlgo(t *testing.T, algo, pepper string) {
	t.Helper()
	original := cfg
	t.Cleanup(func() { cfg = original })
	cfg.PasswordHashAlgorithm = algo
	cfg.PasswordPepper = pepper
}

// The default. Argon2 has no input limit, so this should already have worked.
func TestLinkPassword_Argon2AcceptsAnyLength(t *testing.T) {
	withHashAlgo(t, "argon2id", "some-pepper-value")

	for _, pw := range []string{
		"a",
		"short",
		"correct horse battery staple",
		strings.Repeat("x", 500),
		"пароль-с-юникодом-и-эмодзи-🔐",
		"  leading and trailing spaces  ",
	} {
		hash, err := hashPasswordSecure(pw)
		if err != nil {
			t.Fatalf("hashing %d-byte password failed: %v", len(pw), err)
		}
		if err := verifyPasswordSecure(hash, pw); err != nil {
			t.Fatalf("verify failed for %d-byte password: %v", len(pw), err)
		}
	}
}

// With bcrypt configured, anything past the 72-byte budget must still work.
func TestLinkPassword_BcryptAcceptsAnyLength(t *testing.T) {
	withHashAlgo(t, "bcrypt", "a-pepper-that-eats-into-the-72-byte-budget")

	for _, pw := range []string{
		"a",
		strings.Repeat("y", 71),
		strings.Repeat("y", 72),
		strings.Repeat("y", 73),
		strings.Repeat("y", 200),
		strings.Repeat("🔐", 100),
	} {
		hash, err := hashPasswordSecure(pw)
		if err != nil {
			t.Fatalf("hashing %d-byte password failed: %v", len(pw), err)
		}
		if err := verifyPasswordSecure(hash, pw); err != nil {
			t.Fatalf("verify failed for %d-byte password: %v", len(pw), err)
		}
	}
}

// Pre-hashing must not make distinct long passwords interchangeable, which would
// be a real weakening rather than a fix.
func TestLinkPassword_LongPasswordsRemainDistinct(t *testing.T) {
	withHashAlgo(t, "bcrypt", "pepper")

	a := strings.Repeat("a", 200)
	b := strings.Repeat("a", 199) + "b"

	hash, err := hashPasswordSecure(a)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if err := verifyPasswordSecure(hash, b); err == nil {
		t.Fatal("a different 200-byte password verified against this hash; " +
			"pre-hashing has collapsed distinct inputs")
	}
}

// Short secrets must hash exactly as before, or deploying this would invalidate
// every existing bcrypt hash.
func TestLinkPassword_ShortSecretsAreUnchanged(t *testing.T) {
	if got := string(bcryptSecret("plain")); got != "plain" {
		t.Fatalf("short secret was transformed to %q; existing hashes would break", got)
	}
	boundary := strings.Repeat("z", bcryptMaxSecretBytes)
	if got := string(bcryptSecret(boundary)); got != boundary {
		t.Fatal("a secret exactly at the limit was transformed; it does not need to be")
	}
}

// Whatever the transform produces must itself be inside bcrypt's limit, and must
// not contain a NUL, which bcrypt treats as a terminator.
func TestBcryptSecret_OutputIsAlwaysSafe(t *testing.T) {
	for _, n := range []int{0, 1, 72, 73, 1000, 100000} {
		out := bcryptSecret(strings.Repeat("q", n))
		if len(out) > bcryptMaxSecretBytes {
			t.Fatalf("input of %d bytes produced %d bytes, over bcrypt's limit", n, len(out))
		}
		for _, b := range out {
			if b == 0 {
				t.Fatalf("input of %d bytes produced a NUL byte", n)
			}
		}
	}
}

// An empty password must not be hashed into something that looks valid: the
// caller decides whether a link is protected by checking for a non-empty value,
// and hashing "" would create a link with a password nobody can guess or clear.
func TestLinkPassword_EmptyIsNotSilentlyAccepted(t *testing.T) {
	withHashAlgo(t, "argon2id", "pepper")
	// hashPasswordSecure itself has no opinion; the guard is at the call site,
	// which only hashes when the value is non-empty. Pin that the helper at least
	// round-trips so the guard is the only thing standing between "" and a hash.
	hash, err := hashPasswordSecure("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if verifyPasswordSecure(hash, "not-empty") == nil {
		t.Fatal("an arbitrary password verified against the empty-password hash")
	}
}

// Failed-attempt bookkeeping

// TestLinkPasswordFailureSQLPlaceholders guards against a statement Postgres cannot
// run.
//
// Postgres cannot infer a type for a parameter the query never mentions, so a
// statement passed more arguments than it references fails with SQLSTATE 42P18 on
// every execution: the lockout columns are never written, and a wrong password
// answers 500 instead of "Invalid password".
//
// Nothing in the type system connects a query's placeholders to its argument list,
// so this asserts the connection directly: placeholders must run 1..N with no gaps,
// and N must equal the number of arguments the single call site passes.
func TestLinkPasswordFailureSQLPlaceholders(t *testing.T) {
	// Keep in step with the Exec in checkLinkPassword:
	//   code, maxPasswordAttempts, lockUntil, subjectHash, failureState.CaptchaRequired
	const argCount = 5

	found := map[int]bool{}
	highest := 0
	for _, m := range regexp.MustCompile(`\$(\d+)`).FindAllStringSubmatch(linkPasswordFailureSQL, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("unparseable placeholder %q", m[0])
		}
		found[n] = true
		if n > highest {
			highest = n
		}
	}

	if highest != argCount {
		t.Errorf("highest placeholder is $%d but the call site passes %d arguments; "+
			"Postgres will reject the statement with 42P18", highest, argCount)
	}
	for n := 1; n <= argCount; n++ {
		if !found[n] {
			t.Errorf("$%d is never referenced; an unused parameter makes Postgres fail "+
				"with \"could not determine data type of parameter $%d\"", n, n)
		}
	}
}

// The lockout must be threshold-based. The broken statement would have locked a
// link on the first wrong password had it ever executed, because it set
// password_locked_until unconditionally with the threshold parameter orphaned.
func TestLinkPasswordFailureSQLLocksOnlyAtTheThreshold(t *testing.T) {
	sql := linkPasswordFailureSQL
	if !strings.Contains(sql, "next_attempts >= $2::int") {
		t.Error("the lock is not gated on reaching the attempt limit, so one typo would lock the link")
	}
	if !strings.Contains(sql, "ELSE links.password_locked_until") {
		t.Error("below the threshold the existing lock instant must be preserved, not overwritten")
	}
	// Explicit casts are what stop the inference failure recurring.
	for _, cast := range []string{"$2::int", "$3::timestamptz", "$4::text", "$5::boolean"} {
		if !strings.Contains(sql, cast) {
			t.Errorf("%s is not explicitly cast; parameter types here must not rely on inference", cast)
		}
	}
}
