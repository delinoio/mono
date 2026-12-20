// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"io"
	"net"

	"github.com/jackc/pgx/v5/pgconn"
)

// isConnectTimeout reports whether err is a database connection attempt that
// ended at its own connect timeout: a *pgconn.ConnectError whose cause is
// context.DeadlineExceeded. That deadline belongs to the connection attempt,
// not to the context of the caller, so it says nothing about the request
// deadline.
func isConnectTimeout(err error) bool {
	var connectErr *pgconn.ConnectError
	return errors.As(err, &connectErr) && errors.Is(connectErr, context.DeadlineExceeded)
}

// isTransientDBError reports whether a repeat of the same database
// transaction can succeed after err: a lost or refused connection, a
// serialization failure or deadlock, a lock that was not available, a
// server that shuts down, restarts or fails over to a read-only replica, or
// resource exhaustion. Constraint violations, data and syntax errors and
// every other server error are permanent: the same statements fail the same
// way. A cancelled or expired context is not transient here; the caller owns
// that deadline. The exception is a connection attempt that timed out: pgx
// reports it as a *pgconn.ConnectError whose cause is
// context.DeadlineExceeded (a per-attempt connect timeout), which is
// transient. The retry loops check their own context separately, so a retry
// still stops when the caller's context ends.
func isTransientDBError(err error) bool {
	if isConnectTimeout(err) {
		return true
	}
	// context.DeadlineExceeded implements net.Error, so exclude the context
	// errors before the network check.
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		code := pgErr.Code
		if len(code) < 2 {
			return false
		}
		switch code[:2] {
		case "08", // connection exception
			"40", // transaction rollback: serialization failure, deadlock
			"53": // insufficient resources
			return true
		}
		switch code {
		case "55P03", // lock_not_available
			"25006", // read_only_sql_transaction (failover to a replica)
			"57P01", // admin_shutdown (also a terminated backend)
			"57P02", // crash_shutdown
			"57P03": // cannot_connect_now
			return true
		}
		return false
	}
	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) {
		return true
	}
	// pgx 5.13 no longer marks a "conn closed" error that it meets while it
	// receives a response as safe to retry, because the request may already
	// have reached the server. The error still matches pgconn.ErrConnClosed.
	// A retry of a guarded transaction is safe after it, so the check does
	// not depend on SafeToRetry. Remove SafeToRetry above when no supported
	// pgx version needs it.
	if pgconn.SafeToRetry(err) || errors.Is(err, pgconn.ErrConnClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}
