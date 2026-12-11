package security

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// These tests assert the shape of passwordAttemptUpsertSQL rather than its runtime
// behaviour, because there is no database in CI. That is the same approach
// linkPasswordFailureSQL is guarded with, and it catches the two ways this statement
// has gone wrong.

// TestPasswordAttemptUpsertPlaceholders guards against a statement Postgres cannot
// run.
//
// Postgres cannot infer a type for a parameter the query never mentions, so a
// statement passed more arguments than it references fails with SQLSTATE 42P18 on
// every execution, and the attempt counters and lockout never take effect.
//
// Placeholders must therefore run 1..N with no gaps, and N must equal the number of
// arguments the single call site passes.
func TestPasswordAttemptUpsertPlaceholders(t *testing.T) {
	// Keep in step with the QueryRow in RecordPasswordFailure:
	//   shortCode, subjectHash, maxPasswordBackoffShift, passwordLockThreshold
	const argCount = 4

	found := map[int]bool{}
	highest := 0
	for _, m := range regexp.MustCompile(`\$(\d+)`).FindAllStringSubmatch(passwordAttemptUpsertSQL, -1) {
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
		t.Errorf("highest placeholder is $%d but the call site passes %d arguments", highest, argCount)
	}
	for i := 1; i <= highest; i++ {
		if !found[i] {
			t.Errorf("$%d is never referenced; Postgres cannot infer its type and will reject the statement", i)
		}
	}
}

// TestPasswordAttemptUpsertDoesNotLockOnFirstTypo: a visitor's first wrong
// character must not lock them out, because during the lock even the correct
// password is rejected with 423. The lock and the captcha flag are gated on the
// same threshold parameter, and the statement must be able to record an attempt
// without setting a deadline at all.
func TestPasswordAttemptUpsertDoesNotLockOnFirstTypo(t *testing.T) {
	sql := passwordAttemptUpsertSQL

	if strings.Contains(sql, "1, false, NOW() + INTERVAL '1 minute'") {
		t.Error("the insert branch locks unconditionally, so a single typo locks the visitor out")
	}
	if !strings.Contains(sql, "ELSE NULL") {
		t.Error("locked_until is never NULL, so an attempt below the threshold still locks")
	}
	// Both the lock and the captcha flag must derive from the same parameter, or the
	// two thresholds can drift apart.
	if !strings.Contains(sql, "captcha_required = (link_password_attempts.attempt_count + 1) >= $4::int") {
		t.Error("captcha_required is not gated on the shared threshold parameter")
	}
	if !strings.Contains(sql, "WHEN (link_password_attempts.attempt_count + 1) >= $4::int") {
		t.Error("locked_until is not gated on the shared threshold parameter")
	}
}

// TestPasswordLockThresholdMatchesCaptcha keeps the constant in step: a visitor is
// warned (captcha) at the same point they are first throttled, rather than being
// locked out long before anything looks suspicious.
func TestPasswordLockThresholdMatchesCaptcha(t *testing.T) {
	if passwordLockThreshold < 2 {
		t.Errorf("passwordLockThreshold = %d: a first typo would still lock the visitor out", passwordLockThreshold)
	}
	if maxPasswordBackoffShift < 1 {
		t.Errorf("maxPasswordBackoffShift = %d leaves no exponential backoff at all", maxPasswordBackoffShift)
	}
}
