// SPDX-License-Identifier: FSL-1.1-ALv2

// Package migratelock bounds the release of the Goose session advisory lock
// that the servers hold during startup migrations.
//
// Goose releases the lock with a context that may already be canceled when
// startup shuts down, and a stalled database connection can make the unlock
// statement wait without end. Wrap releases the lock under a fresh context
// that keeps the values of the caller's context but not its cancellation, and
// limits it to UnlockTimeout. When the unlock fails or times out, the wrapper
// discards the dedicated connection, so the database closes the session and
// frees the lock, and the session is never reused with a held lock.
package migratelock

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	"github.com/pressly/goose/v3/lock"
)

// UnlockTimeout bounds one release of the session advisory lock.
const UnlockTimeout = 10 * time.Second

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
	return errors.Join(err, discard(conn))
}

// discard marks the dedicated connection as bad, so database/sql closes it
// when the connection is returned instead of putting it back in the pool. The
// server then ends the session and releases its advisory locks.
func discard(conn *sql.Conn) error {
	if conn == nil {
		return nil
	}
	if err := conn.Raw(func(any) error { return driver.ErrBadConn }); err != nil && !errors.Is(err, driver.ErrBadConn) {
		return fmt.Errorf("discard migration lock connection: %w", err)
	}
	return nil
}
