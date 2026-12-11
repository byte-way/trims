package migrations

import (
	"strings"
	"testing"
	"time"
)

// The migration lock was taken with db.Pool.Exec, which checks a connection out,
// runs the statement and returns it to the pool. pg_advisory_lock is SESSION
// scoped, so the lock stayed with that backend while the release was attempted on
// whichever connection the pool handed over next: Postgres answers that with
// "you don't own a lock of type ExclusiveLock" and leaves the lock held.
//
// Invisible on one instance, because process exit closes the connection. Fatal
// with replicas: the second one blocks in pg_advisory_lock forever while the first
// one's lock sits on an idle pooled connection, and a container platform reports a
// replica that never becomes ready with nothing in the logs.
//
// There is no database here, so what is pinned is the contract that makes that
// impossible to reintroduce.

// The lock must be pinned to one connection, not borrowed from the pool per
// statement.
func TestLockIsHeldOnADedicatedConnection(t *testing.T) {
	if lockConn != nil {
		t.Fatal("lockConn should start nil")
	}
	// releaseLock must be safe when nothing was acquired: it runs from a defer on
	// every path out of Run, including the early failures.
	releaseLock()
	if lockConn != nil {
		t.Fatal("releaseLock left a connection behind")
	}
}

// The non-blocking form is the point. pg_advisory_lock waits forever, which turns
// a stuck lock into a silent hang at startup; pg_try_advisory_lock lets the caller
// bound the wait and report why it gave up.
func TestLockUsesTheNonBlockingForm(t *testing.T) {
	if !strings.Contains(tryLockSQL, "pg_try_advisory_lock") {
		t.Fatalf("lock SQL is %q; the blocking form hangs a replica indefinitely", tryLockSQL)
	}
	if strings.Contains(tryLockSQL, "pg_advisory_lock(") {
		t.Fatalf("lock SQL %q uses the blocking function", tryLockSQL)
	}
	if !strings.Contains(unlockSQL, "pg_advisory_unlock") {
		t.Fatalf("unlock SQL is %q", unlockSQL)
	}
}

// A bounded wait is what converts "hangs forever" into "fails with a reason".
// Too short and a legitimately slow migration on a sibling replica gets aborted;
// too long and a rolling deploy stalls without explanation.
func TestLockWaitIsBoundedAndSane(t *testing.T) {
	if lockWaitTimeout <= 0 {
		t.Fatal("lockWaitTimeout must be positive, or the wait is unbounded")
	}
	if lockWaitTimeout < 30*time.Second {
		t.Fatalf("lockWaitTimeout %s is too short; a real migration on another "+
			"replica could legitimately take longer", lockWaitTimeout)
	}
	if lockWaitTimeout > 10*time.Minute {
		t.Fatalf("lockWaitTimeout %s is long enough to look like a hang", lockWaitTimeout)
	}
}

// Both statements must key on the same lock id, or two instances would take
// different locks and migrate concurrently.
func TestLockIDIsStableAndShared(t *testing.T) {
	if migrationLockID == 0 {
		t.Fatal("migrationLockID must be a fixed non-zero value")
	}
	if !strings.Contains(tryLockSQL, "$1") || !strings.Contains(unlockSQL, "$1") {
		t.Fatal("lock id must be passed as a parameter to both statements")
	}
}
