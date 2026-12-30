// SPDX-License-Identifier: FSL-1.1-ALv2

// Package migratelock bounds the release of the Goose session advisory lock
// that the servers hold during startup migrations. Up runs the migrations of a
// server that needs no other Goose setting under that lock.
//
// Goose releases the lock with a context that may already be canceled when
// startup shuts down, and a stalled database connection can make the unlock
// statement wait without end. Wrap releases the lock under a fresh context
// that keeps the values of the caller's context but not its cancellation, and
// limits it to UnlockTimeout. When the unlock fails or times out, the wrapper
// closes the underlying PostgreSQL session and discards the dedicated
// connection, so the database frees the lock and the session is never reused
// with a held lock. The close matters when the Goose handle runs over a pgx
// pool (stdlib.OpenDBFromPool): there, discarding the database/sql connection
// alone returns a live, idle session to the pool with the lock still held.
package migratelock

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3/lock"
)

// UnlockTimeout bounds one release of the session advisory lock.
const UnlockTimeout = 10 * time.Second

// CloseTimeout bounds closing the underlying PostgreSQL session after a failed
// unlock. It matches the limit that pgx uses when database/sql closes a
// connection.
const CloseTimeout = 5 * time.Second

// Wrap returns a locker whose SessionUnlock is bounded by UnlockTimeout and
// discards the connection when the unlock fails.
func Wrap(inner lock.SessionLocker) lock.SessionLocker {
	return boundedLocker{SessionLocker: inner, timeout: UnlockTimeout}
}

type boundedLocker struct {
	lock.SessionLocker
	timeout time.Duration
}

// SessionUnlock releases the lock under a context that the caller's
// cancellation does not end, so a canceled migration still frees the lock. If
// the unlock fails, the error is returned together with the result of
// discarding the connection.
func (l boundedLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l.timeout)
	defer cancel()
	err := l.SessionLocker.SessionUnlock(unlockCtx, conn)
	if err == nil {
		return nil
	}
	return errors.Join(err, discard(context.WithoutCancel(ctx), conn))
}

// discard closes the PostgreSQL session of the dedicated connection and marks
// the database/sql connection as bad, so database/sql does not put it back in
// the pool. The server then ends the session and releases its advisory locks.
//
// Marking the connection bad is not enough when the connection comes from a
// pgx pool: closing the database/sql wrapper then only releases the pgx
// connection to the pool, and a live idle session keeps its session advisory
// lock. Closing the pgx connection first makes the pool destroy it on release.
// The close ignores the cancellation of ctx and ends after CloseTimeout.
func discard(ctx context.Context, conn *sql.Conn) error {
	if conn == nil {
		return nil
	}
	var closeErr error
	err := conn.Raw(func(driverConn any) error {
		if c, ok := driverConn.(*stdlib.Conn); ok {
			closeCtx, cancel := context.WithTimeout(ctx, CloseTimeout)
			defer cancel()
			if pgxConn := c.Conn(); pgxConn != nil {
				closeErr = pgxConn.Close(closeCtx)
			}
		}
		// Return the bad-connection error even when the close fails, so the
		// connection never goes back to the database/sql pool.
		return driver.ErrBadConn
	})
	if err != nil && !errors.Is(err, driver.ErrBadConn) {
		err = fmt.Errorf("discard migration lock connection: %w", err)
	} else {
		err = nil
	}
	if closeErr != nil {
		closeErr = fmt.Errorf("close migration lock session: %w", closeErr)
	}
	return errors.Join(closeErr, err)
}
