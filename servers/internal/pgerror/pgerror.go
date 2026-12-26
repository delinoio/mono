// SPDX-License-Identifier: FSL-1.1-ALv2

// Package pgerror classifies the errors that PostgreSQL and pgx report to the
// servers. It makes no connection.
package pgerror

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// IsCommitOutcomeUnknown reports whether a COMMIT error can hide a successful
// commit. Call it only when the transaction callback already succeeded, so the
// error comes from COMMIT and not from a statement of the callback.
func IsCommitOutcomeUnknown(err error) bool {
	if err == nil || errors.Is(err, pgx.ErrTxCommitRollback) {
		return false
	}
	// pgx can turn an EOF while reading the COMMIT reply into a "conn
	// closed" error that SafeToRetry classifies as before-send. A context
	// error with that classification still means the context ended before
	// pgx sent COMMIT.
	if pgconn.SafeToRetry(err) && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return false
	}
	// A server statement error rejects COMMIT. Connection errors and
	// statement_completion_unknown can hide its outcome.
	var pgErr *pgconn.PgError
	return !errors.As(err, &pgErr) || pgErr.SeverityUnlocalized != "ERROR" ||
		strings.HasPrefix(pgErr.Code, "08") || pgErr.Code == "40003"
}

// CommitRejected reports whether PostgreSQL confirmed that COMMIT failed.
// A connection error can hide a successful commit. In particular, pgx can
// report a closed connection after COMMIT was sent, even when it marks the
// error safe to retry. SQLSTATE 40003 also leaves the outcome unknown.
func CommitRejected(err error) bool {
	if errors.Is(err, pgx.ErrTxCommitRollback) {
		return true
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.SeverityUnlocalized == "ERROR" &&
		!strings.HasPrefix(pgErr.Code, "08") && pgErr.Code != "40003"
}

// IsUniqueViolation reports whether err is a unique constraint violation.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
