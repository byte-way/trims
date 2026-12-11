package migrations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
)

const migrationLockID int64 = 614772136031600551

// Migration file conventions.
//
// Up migrations:   NNN_description.sql
// Down migrations: NNN_description.down.sql  (optional)
//
// A down file must be present for Rollback to work on that version.
// If no down file exists, Rollback stops at that version and returns an error.
//
// Checksums are computed over the up file only. The down file is not
// checksummed because it is never applied during normal forward migration.

// Run reads all up .sql files from migrationsDir and applies them in order.
// Already-applied migrations are skipped. Checksum mismatches are fatal.
func Run(ctx context.Context, migrationsDir string) error {
	upFiles, err := listUpFiles(migrationsDir)
	if err != nil {
		return err
	}

	checksums, contents, err := readFiles(migrationsDir, upFiles)
	if err != nil {
		return err
	}

	if err := acquireLock(ctx); err != nil {
		return err
	}
	defer releaseLock()

	if err := ensureMigrationsTable(ctx); err != nil {
		return err
	}

	for _, file := range upFiles {
		applied, err := checkApplied(ctx, file, checksums[file])
		if err != nil {
			return err
		}
		if applied {
			continue
		}

		zap.L().Info("[MIGRATIONS] Applying migration", zap.String("file", file))
		if err := applyMigrationSQL(ctx, contents[file]); err != nil {
			return fmt.Errorf("migration %s failed: %w", file, err)
		}
		if err := recordApplied(ctx, file, checksums[file]); err != nil {
			return fmt.Errorf("failed to record migration %s: %w", file, err)
		}
		zap.L().Info("[MIGRATIONS] Applied migration", zap.String("file", file))
	}
	return nil
}

// lockConn is the connection holding the advisory lock, kept checked out for the
// whole migration run.
//
// It has to be a pinned connection. pg_advisory_lock is session scoped, and
// db.Pool.Exec checks a connection out, runs the statement and returns it to the
// pool, so a lock taken through the pool could be "released" on a different
// backend. Postgres answers that with "you don't own a lock of type
// ExclusiveLock", and the lock stays held by an idle pooled connection.
//
// On a single instance that would go unseen, because the lock dies with the
// process. With more than one replica it stops deploys: one replica keeps the lock
// on an idle connection, and the next waits in pg_advisory_lock forever, never
// becoming ready, with nothing in the logs to explain it.
var lockConn *pgxpool.Conn

// lockWaitTimeout bounds how long we wait for another instance to finish its
// migrations before giving up.
//
// pg_advisory_lock blocks indefinitely, which is the wrong failure mode during a
// rolling deploy: a stuck lock becomes a replica hanging silently at startup.
// pg_try_advisory_lock in a retry loop turns that into a bounded wait and an
// explicit error, which a platform can surface and an operator can act on.
const lockWaitTimeout = 2 * time.Minute

// SQL kept in constants so the tests can assert the non-blocking form is used.
// The difference between pg_advisory_lock and pg_try_advisory_lock is the
// difference between a replica that hangs forever and one that fails a readiness
// check with a message, and that is not something to leave to a code review.
const (
	tryLockSQL = `SELECT pg_try_advisory_lock($1)`
	unlockSQL  = `SELECT pg_advisory_unlock($1)`
)

func acquireLock(ctx context.Context) error {
	conn, err := db.Pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("failed to acquire a connection for the migration lock: %w", err)
	}

	deadline := time.Now().Add(lockWaitTimeout)
	for {
		var got bool
		if err := conn.QueryRow(ctx, tryLockSQL, migrationLockID).Scan(&got); err != nil {
			conn.Release()
			return fmt.Errorf("failed to acquire migration lock: %w", err)
		}
		if got {
			lockConn = conn
			return nil
		}
		if time.Now().After(deadline) {
			conn.Release()
			return fmt.Errorf("another instance has held the migration lock for over %s; "+
				"not starting so a half-migrated schema is never served", lockWaitTimeout)
		}
		zap.L().Info("[MIGRATIONS] Waiting for another instance to finish migrating")
		select {
		case <-ctx.Done():
			conn.Release()
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func releaseLock() {
	if lockConn == nil {
		return
	}
	// The lock must be released on the connection that took it.
	if _, err := lockConn.Exec(context.Background(), unlockSQL, migrationLockID); err != nil {
		zap.L().Warn("[MIGRATIONS] Failed to release migration lock", zap.Error(err))
	}
	lockConn.Release()
	lockConn = nil
}

func ensureMigrationsTable(ctx context.Context) error {
	_, err := db.Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS _migrations (
			version    TEXT PRIMARY KEY,
			checksum   TEXT NOT NULL DEFAULT '',
			applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`)
	if err != nil {
		return fmt.Errorf("failed to create _migrations table: %w", err)
	}
	// Backfill: add checksum column if it was created without it (legacy).
	if _, err := db.Pool.Exec(ctx,
		`ALTER TABLE _migrations ADD COLUMN IF NOT EXISTS checksum TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("failed to ensure checksum column: %w", err)
	}
	return nil
}

// checkApplied returns true if the migration is already recorded.
// Returns an error if the recorded checksum does not match the file checksum
// (indicates the migration file was modified after being applied).
// Set SKIP_MIGRATION_CHECKSUMS=true in dev to bypass checksum validation.
func checkApplied(ctx context.Context, file, fileChecksum string) (bool, error) {
	var storedChecksum string
	err := db.Pool.QueryRow(ctx,
		`SELECT checksum FROM _migrations WHERE version = $1`, file).Scan(&storedChecksum)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to check migration %s: %w", file, err)
	}
	// Already applied: the file must still match its stored checksum.
	if storedChecksum != "" && storedChecksum != fileChecksum {
		if os.Getenv("SKIP_MIGRATION_CHECKSUMS") == "true" {
			zap.L().Warn("[MIGRATIONS] Checksum mismatch (skipped due to SKIP_MIGRATION_CHECKSUMS)",
				zap.String("file", file))
			// Update the stored checksum to match the current file
			if _, err := db.Pool.Exec(ctx,
				`UPDATE _migrations SET checksum = $2 WHERE version = $1`, file, fileChecksum); err != nil {
				zap.L().Warn("[MIGRATIONS] Failed to update checksum", zap.Error(err))
			}
		} else {
			return false, fmt.Errorf("migration %s checksum mismatch: file has changed after being applied", file)
		}
	}
	// Backfill missing checksum (legacy rows created before checksums were added).
	if storedChecksum == "" {
		if _, err := db.Pool.Exec(ctx,
			`UPDATE _migrations SET checksum = $2 WHERE version = $1`, file, fileChecksum); err != nil {
			return false, fmt.Errorf("failed to backfill checksum for %s: %w", file, err)
		}
	}
	return true, nil
}

func recordApplied(ctx context.Context, file, checksum string) error {
	_, err := db.Pool.Exec(ctx,
		`INSERT INTO _migrations (version, checksum) VALUES ($1, $2)`, file, checksum)
	return err
}

func listUpFiles(migrationsDir string) ([]string, error) {
	entries, err := os.ReadDir(migrationsDir)
	if err != nil {
		return nil, fmt.Errorf("failed to read migrations dir: %w", err)
	}
	var files []string
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() && strings.HasSuffix(name, ".sql") && !strings.HasSuffix(name, ".down.sql") {
			files = append(files, name)
		}
	}
	sort.Strings(files)
	return files, nil
}

func readFiles(migrationsDir string, files []string) (checksums, contents map[string]string, err error) {
	checksums = make(map[string]string, len(files))
	contents = make(map[string]string, len(files))
	for _, file := range files {
		content, err := os.ReadFile(filepath.Join(migrationsDir, file))
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read %s: %w", file, err)
		}
		sum := sha256.Sum256(content)
		checksums[file] = hex.EncodeToString(sum[:])
		contents[file] = string(content)
	}
	return checksums, contents, nil
}

// applyMigrationSQL executes a SQL migration file statement by statement.
//
// Each statement is sent as a separate Exec call so that create index
// CONCURRENTLY statements are never inside an implicit multi-statement
// transaction block, which PostgreSQL forbids.
//
// DO $$ ... $$ blocks are preserved as a single statement because
// splitStatements only splits on top-level semicolons.
func applyMigrationSQL(ctx context.Context, sqlText string) error {
	for _, stmt := range splitStatements(sqlText) {
		if _, err := db.Pool.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("statement failed: %w\nSQL: %.300s", err, stmt)
		}
	}
	return nil
}

// splitStatements splits a SQL file into individual statements by scanning
// character by character. It correctly handles:
//   - Multi-line statements (accumulates until a top-level semicolon)
//   - Dollar-quoted blocks: DO $$ ... $$ or $BODY$ ... $BODY$
//   - Single-quoted string literals
//   - Line comments (--)
//   - Block comments (/* ... */)
func splitStatements(sqlText string) []string {
	var stmts []string
	var buf strings.Builder

	runes := []rune(sqlText)
	n := len(runes)
	i := 0

	for i < n {
		ch := runes[i]

		// Line comment: skip to end of line.
		if ch == '-' && i+1 < n && runes[i+1] == '-' {
			for i < n && runes[i] != '\n' {
				i++
			}
			continue
		}

		// Block comment: skip /* ... */
		if ch == '/' && i+1 < n && runes[i+1] == '*' {
			i += 2
			for i < n {
				if runes[i] == '*' && i+1 < n && runes[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			continue
		}

		// Dollar-quoted string: $tag$ ... $tag$
		if ch == '$' {
			// Find the closing $ of the tag.
			j := i + 1
			for j < n && runes[j] != '$' && runes[j] != '\n' {
				j++
			}
			if j < n && runes[j] == '$' {
				tag := string(runes[i : j+1]) // e.g. "$$" or "$BODY$"
				buf.WriteString(tag)
				i = j + 1
				// Scan until we find the closing tag.
				for i < n {
					if runes[i] == '$' {
						k := i + 1
						for k < n && runes[k] != '$' && runes[k] != '\n' {
							k++
						}
						if k < n && runes[k] == '$' {
							closeTag := string(runes[i : k+1])
							buf.WriteString(closeTag)
							i = k + 1
							if closeTag == tag {
								break
							}
							continue
						}
					}
					buf.WriteRune(runes[i])
					i++
				}
				continue
			}
		}

		// Single-quoted string literal.
		if ch == '\'' {
			buf.WriteRune(ch)
			i++
			for i < n {
				c := runes[i]
				buf.WriteRune(c)
				i++
				if c == '\'' {
					// Check for escaped quote ('').
					if i < n && runes[i] == '\'' {
						buf.WriteRune(runes[i])
						i++
					} else {
						break
					}
				}
			}
			continue
		}

		// Semicolon: end of statement.
		if ch == ';' {
			stmt := strings.TrimSpace(buf.String())
			if stmt != "" {
				stmts = append(stmts, stmt)
			}
			buf.Reset()
			i++
			continue
		}

		buf.WriteRune(ch)
		i++
	}

	// Flush any trailing content without a semicolon.
	if stmt := strings.TrimSpace(buf.String()); stmt != "" {
		stmts = append(stmts, stmt)
	}

	return stmts
}
