// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// migrationStoppedByShutdown reports whether err only reports that the startup
// shutdown signal stopped the migration. It is true only when ctx was canceled
// and every leaf of the error tree is context.Canceled, a value that matches it
// through its own Is method, the cancellation cause of ctx, or a teardown
// leaf that the cancellation itself causes (see teardownLeaf). At least one
// leaf must be a cancellation: teardown leaves alone do not prove that the
// signal stopped the migration. A leaf that has another origin, such as a
// failed lock release, a deadline or an SQL error, makes it false so that run
// keeps returning the error. errors.Is on the whole tree would not do: it
// matches when any one branch matches, so a cleanup failure that goose appends
// to the cancellation would be swallowed.
func migrationStoppedByShutdown(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != context.Canceled {
		return false
	}
	shutdown, ok := onlyShutdownLeaves(err, context.Cause(ctx))
	return ok && shutdown
}

// gooseLockBusyMessage is the text of the error that goose's Postgres session
// locker returns while another process holds the migration lock. Workaround:
// goose 3.30.2 appends the last such error to the cancellation of a lock wait
// ("<cause>: last error: failed to acquire lock"), and goose exports no value
// to match it, so the leaf is matched by its text. The tolerance applies only
// next to a shutdown leaf. Remove it when goose stops appending the last error
// or exports a sentinel for it.
const gooseLockBusyMessage = "failed to acquire lock"

// teardownLeaf reports whether err is a sentinel that database/sql and pgx
// return on the migration transaction and connection after the cancellation of
// the startup context tore them down. Workaround: when the context of a
// running migration statement ends, database/sql rolls the transaction back
// and discards the connection, because the pgx stdlib connection does not
// implement driver.Validator. Goose then reports the finished transaction
// (sql.ErrTxDone), the isolation reset and the unlock fail on the discarded
// connection (driver.ErrBadConn, sql.ErrConnDone) and the close of the
// session finds it closed (pgconn.ErrConnClosed). None of them has a cause
// other than the cancellation. They are accepted only next to a shutdown leaf,
// in a run whose context was canceled. Remove it when goose and database/sql
// stop reporting the teardown of a canceled transaction as separate errors.
func teardownLeaf(err error) bool {
	return errors.Is(err, sql.ErrTxDone) ||
		errors.Is(err, sql.ErrConnDone) ||
		errors.Is(err, driver.ErrBadConn) ||
		errors.Is(err, pgconn.ErrConnClosed)
}

// onlyShutdownLeaves reports ok when every leaf of err is a shutdown leaf, a
// teardown leaf or the goose lock-busy error, and shutdown when at least one
// leaf is a shutdown leaf.
func onlyShutdownLeaves(err, cause error) (shutdown, ok bool) {
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		children := e.Unwrap()
		if len(children) == 0 {
			return false, false
		}
		for _, child := range children {
			if child == nil {
				return false, false
			}
			childShutdown, childOK := onlyShutdownLeaves(child, cause)
			if !childOK {
				return false, false
			}
			shutdown = shutdown || childShutdown
		}
		return shutdown, true
	case interface{ Unwrap() error }:
		if next := e.Unwrap(); next != nil {
			return onlyShutdownLeaves(next, cause)
		}
	}
	if err.Error() == gooseLockBusyMessage || teardownLeaf(err) {
		return false, true
	}
	// A dial that the cancellation interrupts returns net's own canceled error,
	// whose text is "operation was canceled". It is a different value from
	// context.Canceled and matches it only through its Is method, so == misses
	// it. The leaf has no Unwrap, so errors.Is calls only that Is method and
	// cannot match another branch of the tree.
	isShutdown := err == context.Canceled || (cause != nil && err == cause) || errors.Is(err, context.Canceled)
	return isShutdown, isShutdown
}
