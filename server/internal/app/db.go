package app

import (
	"errors"
	"net/http"

	"github.com/byte-way/trims/server/internal/db"
	"github.com/jackc/pgx/v5/pgconn"
)

// isUniqueViolation reports whether err is a Postgres unique-constraint
// violation (SQLSTATE 23505), e.g. a duplicate (domain_id, alias).
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func requireDB(w http.ResponseWriter) bool {
	if db.Pool == nil {
		logger.Error("database pool not initialized")
		errorResponse(w, "Service temporarily unavailable", http.StatusServiceUnavailable)
		return false
	}
	return true
}
