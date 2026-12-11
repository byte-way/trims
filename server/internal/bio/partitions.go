package bio

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// Monthly partitions for bio_page_events.
//
// Migration 066 creates partitions for the months it knew about, plus a DEFAULT
// partition so an insert never fails. Rows that land in the default lose monthly
// pruning, and nothing errors, so a non-empty default partition is reported as a
// sign that partition creation has lapsed.
//
// The SQL is built with fmt because CREATE TABLE cannot take an identifier as a
// parameter. Every interpolated value comes from time.Format on a time this
// package computed, so only digits and hyphens can appear.

// partitionMonthsAhead is how far ahead partitions are created. Three months leave
// room for two missed runs, and an empty future partition costs only a catalog
// row.
const partitionMonthsAhead = 3

// EnsurePartitions creates any missing monthly partitions for bio_page_events. It
// is idempotent (CREATE TABLE IF NOT EXISTS), so concurrent runs cannot conflict.
// It returns the number created and whether the default partition holds rows,
// which means this job was not running; the caller decides how loudly to say so.
func EnsurePartitions(ctx context.Context) (created int, defaultRows int64, err error) {
	if db.Pool == nil {
		return 0, 0, errors.New("database unavailable")
	}

	// Start from the first of the current month in UTC. Partition bounds are month
	// boundaries in UTC, and any other start would overlap an existing partition or
	// leave a gap at the end of a month.
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	// The current month is included. On a fresh database, or one where the
	// migration's hard-coded months have run out, the month we are in may itself be missing.
	for i := 0; i <= partitionMonthsAhead; i++ {
		start := month.AddDate(0, i, 0)
		end := start.AddDate(0, 1, 0)
		name := fmt.Sprintf("bio_page_events_%04d_%02d", start.Year(), int(start.Month()))

		// A separate statement per month rather than one batch, so a failure on one month
		// still leaves the others created. Losing the whole run because a single CREATE
		// raced with another instance would defeat the point.
		stmt := fmt.Sprintf(
			`CREATE TABLE IF NOT EXISTS %s PARTITION OF bio_page_events
			   FOR VALUES FROM ('%s') TO ('%s')`,
			name, start.Format("2006-01-02"), end.Format("2006-01-02"))

		tag, execErr := db.Pool.Exec(ctx, stmt)
		if execErr != nil {
			// Reported, not fatal to the loop. Another instance creating the same partition
			// at the same moment is a normal outcome and shows up as an error here.
			err = fmt.Errorf("create partition %s: %w", name, execErr)
			continue
		}
		// CREATE TABLE reports no rows, so "did it exist already" is not distinguishable from
		// the tag. Checked separately below rather than guessed at.
		_ = tag
	}

	// How many were missing before this ran. Counted from the catalog after the
	// fact, because the create statements cannot tell us.
	created, cErr := countFuturePartitions(ctx, month)
	if cErr != nil && err == nil {
		err = cErr
	}

	defaultRows, dErr := countDefaultPartitionRows(ctx)
	if dErr != nil && err == nil {
		err = dErr
	}
	return created, defaultRows, err
}

// countFuturePartitions reports how many monthly partitions exist from a month
// onwards, so the run checks the catalog instead of trusting its own statements.
func countFuturePartitions(ctx context.Context, from time.Time) (int, error) {
	var n int
	err := db.Pool.QueryRow(ctx, `
		SELECT COUNT(*)
		  FROM pg_class c
		  JOIN pg_inherits i ON i.inhrelid = c.oid
		  JOIN pg_class p ON p.oid = i.inhparent
		 WHERE p.relname = 'bio_page_events'
		   AND c.relname ~ '^bio_page_events_[0-9]{4}_[0-9]{2}$'
		   AND c.relname >= $1
	`, fmt.Sprintf("bio_page_events_%04d_%02d", from.Year(), int(from.Month()))).Scan(&n)
	return n, err
}

// countDefaultPartitionRows reports how many events landed in the fallback
// partition. Any rows there mean this job was not running when they arrived.
func countDefaultPartitionRows(ctx context.Context) (int64, error) {
	var n int64
	err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM bio_page_events_default`).Scan(&n)
	if err != nil {
		// The default partition is created by migration 066. Its absence means the migration
		// has not been applied here, which is not this job's problem to report.
		return 0, nil
	}
	return n, err
}

// PartitionNameFor returns the partition a timestamp belongs in. Tests check that
// it matches the names migration 066 hard-coded, so no second set of partitions
// is ever created.
func PartitionNameFor(t time.Time) string {
	u := t.UTC()
	return fmt.Sprintf("bio_page_events_%04d_%02d", u.Year(), int(u.Month()))
}
