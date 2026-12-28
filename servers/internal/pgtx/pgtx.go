// SPDX-License-Identifier: FSL-1.1-ALv2

// Package pgtx runs PostgreSQL transactions whose commit, once it started, no
// longer follows the cancellation of its caller.
package pgtx

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// commitTimeout bounds a commit that no longer follows its caller.
const commitTimeout = 5 * time.Second

// Beginner starts a transaction. *pgxpool.Pool implements it.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Run runs fn in one transaction. A canceled ctx rolls the transaction back
// until the commit starts, but does not interrupt the commit. PostgreSQL can
// apply a commit whose reply the client stopped reading, and the caller would
// then skip the work that follows a committed change, such as its log record,
// metrics and notifications.
func Run(ctx context.Context, db Beginner, fn func(pgx.Tx) error) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	// After a commit this returns pgx.ErrTxClosed and changes nothing.
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitTimeout)
	defer cancel()
	return tx.Commit(commit)
}
