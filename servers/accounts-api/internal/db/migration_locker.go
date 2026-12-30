// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pressly/goose/v3/lock"

	"github.com/delinoio/mono/servers/internal/migratelock"
)

// repeatableReadLocker makes every migration transaction of the locked session
// run at Repeatable Read, so all statements of one migration read one snapshot.
//
// This is a workaround for migration 00018_pending_credit_reversals.sql, which
// copies the pending reversals and then deletes them with a second statement
// and cannot be edited after it reached `main`. At Read Committed, a reversal
// that the previous release commits between the two statements is deleted
// without being copied. At Repeatable Read it is invisible to both statements
// and stays in pending_credit_adjustments. Production starts with no such
// pre-release writer. A concurrent change to a row that a migration writes fails the
// migration with a serialization error, so the next start runs it again.
//
// Its scope is every migration of the run, which all use the same session.
// Remove it when no database at a version below 18 can be upgraded anymore.
type repeatableReadLocker struct {
	lock.SessionLocker
}

// newMigrationLocker returns the session locker of a migration run.
func newMigrationLocker(inner lock.SessionLocker) lock.SessionLocker {
	// Bound the unlock so a stalled connection cannot block startup shutdown.
	// The bound covers the isolation reset too, and a failed reset discards
	// the connection, so no other user of the pool inherits the isolation.
	return migratelock.Wrap(repeatableReadLocker{SessionLocker: inner})
}

// SessionLock takes the migration lock and then sets the isolation of the
// later transactions of the session. Goose runs the SQL migrations on the
// same dedicated connection.
func (l repeatableReadLocker) SessionLock(ctx context.Context, conn *sql.Conn) error {
	if err := l.SessionLocker.SessionLock(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "SET SESSION CHARACTERISTICS AS TRANSACTION ISOLATION LEVEL REPEATABLE READ"); err != nil {
		// Goose does not unlock after a failed SessionLock.
		return errors.Join(
			fmt.Errorf("set migration isolation: %w", err),
			migratelock.Wrap(l.SessionLocker).SessionUnlock(ctx, conn))
	}
	return nil
}

// SessionUnlock restores the isolation default of the connection, which can
// return to the request pool, and then releases the migration lock.
func (l repeatableReadLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, "RESET default_transaction_isolation"); err != nil {
		return fmt.Errorf("reset migration isolation: %w", err)
	}
	return l.SessionLocker.SessionUnlock(ctx, conn)
}
