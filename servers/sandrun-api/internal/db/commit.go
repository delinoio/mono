// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// CommitRejected reports whether PostgreSQL confirmed that COMMIT failed.
func CommitRejected(err error) bool {
	if errors.Is(err, pgx.ErrTxCommitRollback) {
		return true
	}
	// A PostgreSQL ERROR rejects COMMIT. Connection errors and an explicit
	// statement_completion_unknown can leave the outcome uncertain.
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.SeverityUnlocalized == "ERROR" &&
		!strings.HasPrefix(pgErr.Code, "08") && pgErr.Code != "40003"
}

// commitSettleTimeout bounds how long a commit with an unknown outcome waits
// for PostgreSQL to report the final status of its transaction.
const commitSettleTimeout = 5 * time.Second

// commitSettlePoll is the interval between status checks while the server
// still reports the transaction as in progress.
const commitSettlePoll = 50 * time.Millisecond

// xidStatus is the transaction status that pg_xact_status/txid_status returns.
type xidStatus string

const (
	xidCommitted xidStatus = "committed"
	xidAborted   xidStatus = "aborted"
)

// xidStatusFunc reports the status of a transaction ID over a connection that
// is independent of the transaction. It returns "" when the server no longer
// knows the transaction.
type xidStatusFunc func(ctx context.Context, xid int64) (xidStatus, error)

// AfterCommit queues fn to run after the outer transaction commits. Callbacks
// run in registration order, exactly once, and are discarded on rollback or a
// rejected commit.
//
// When COMMIT fails with an uncertain outcome (for example, the connection
// broke before the reply arrived), InTx asks PostgreSQL for the status of the
// transaction on a fresh connection. It runs the callbacks if the transaction
// committed and discards them if it aborted. When the status stays unknown, it
// discards them and logs "commit_outcome_unknown". The caller still receives
// the commit error in every uncertain case. Transactions that InTxWithContexts
// starts have no settlement connection, so an uncertain outcome there is
// always unknown.
//
// tx must come from InTx, InTxWithContexts, or one of their savepoints.
func AfterCommit(tx pgx.Tx, fn func()) {
	t := tx.(*commitTx)
	t.afterCommit = append(t.afterCommit, fn)
}

// CommitOutcome is the settled result of an outer transaction whose COMMIT
// failed with an uncertain outcome.
type CommitOutcome uint8

const (
	// CommitOutcomeUnknown means that the server did not report the final
	// status of the transaction: no settlement connection or transaction ID
	// was available, or the status stayed unavailable until the settlement
	// timeout. The transaction may still commit later. It is the zero value, so
	// a variable that OnCommitSettled never reaches reads as unknown.
	CommitOutcomeUnknown CommitOutcome = iota
	// CommitOutcomeCommitted means that PostgreSQL reported the transaction as
	// committed even though COMMIT returned an error.
	CommitOutcomeCommitted
	// CommitOutcomeAborted means that PostgreSQL reported the transaction as
	// aborted, so none of its changes will ever become visible.
	CommitOutcomeAborted
)

// OnCommitSettled queues fn to run when the outer transaction's COMMIT fails
// with an uncertain outcome (not a rejected commit), after InTx asks
// PostgreSQL for the final status of the transaction on a fresh connection.
// fn receives that status; see CommitOutcome. It runs at most once, after the
// AfterCommit callbacks, and never when COMMIT succeeds, is rejected, or the
// transaction rolls back. Registering it makes InTx settle an uncertain COMMIT
// even when the transaction has no AfterCommit callback. The caller still
// receives the commit error.
//
// tx must come from InTx, InTxWithContexts, or one of their savepoints.
func OnCommitSettled(tx pgx.Tx, fn func(CommitOutcome)) {
	t := tx.(*commitTx)
	t.onSettled = append(t.onSettled, fn)
}

type commitTx struct {
	pgx.Tx
	parent      *commitTx
	afterCommit []func()
	onSettled   []func(CommitOutcome)
	// status settles an uncertain COMMIT of the outer transaction; it is nil
	// when no independent connection is available.
	status xidStatusFunc
}

func (t *commitTx) Begin(ctx context.Context) (pgx.Tx, error) {
	savepoint, err := t.Tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &commitTx{Tx: savepoint, parent: t}, nil
}

func (t *commitTx) Commit(ctx context.Context) error {
	callbacks := t.afterCommit
	t.afterCommit = nil
	settled := t.onSettled
	t.onSettled = nil
	// Only the outer transaction's COMMIT can leave an unknown outcome that
	// matters: a savepoint release shares the fate of the outer transaction.
	var xid int64
	if t.parent == nil && t.status != nil && (len(callbacks) > 0 || len(settled) > 0) {
		// Taking the ID inside the transaction lets a fresh connection ask for
		// its final status when the COMMIT reply is lost.
		if err := t.Tx.QueryRow(ctx, "SELECT txid_current()").Scan(&xid); err != nil {
			xid = 0
		}
	}
	if err := t.Tx.Commit(ctx); err != nil {
		if (len(callbacks) > 0 || len(settled) > 0) && t.parent == nil && !CommitRejected(err) {
			outcome := CommitOutcomeUnknown
			if xid == 0 {
				slog.LogAttrs(context.WithoutCancel(ctx), slog.LevelWarn, "commit_outcome_unknown",
					slog.String("reason", "no settlement connection or transaction ID"), slog.String("error", err.Error()))
			} else {
				switch t.settle(ctx, xid) {
				case xidCommitted:
					outcome = CommitOutcomeCommitted
					for _, fn := range callbacks {
						fn()
					}
				case xidAborted:
					outcome = CommitOutcomeAborted
				}
			}
			for _, fn := range settled {
				fn(outcome)
			}
		}
		return err
	}
	if t.parent != nil {
		t.parent.afterCommit = append(t.parent.afterCommit, callbacks...)
		t.parent.onSettled = append(t.parent.onSettled, settled...)
		return nil
	}
	for _, fn := range callbacks {
		fn()
	}
	return nil
}

// settle returns the final status of transaction xid after an uncertain
// COMMIT, or "" when it stays unknown within commitSettleTimeout. The wait
// ignores cancellation of ctx because a canceled context is a common cause of
// the uncertainty.
func (t *commitTx) settle(ctx context.Context, xid int64) xidStatus {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitSettleTimeout)
	defer cancel()
	var lastErr error
	for {
		status, err := t.status(ctx, xid)
		switch {
		case err == nil && (status == xidCommitted || status == xidAborted):
			slog.LogAttrs(ctx, slog.LevelInfo, "commit_outcome_settled", slog.Int64("xid", xid), slog.String("status", string(status)))
			return status
		case err != nil:
			lastErr = err
		default:
			// "in progress" (the backend may still be finishing the COMMIT) or
			// an XID that the server no longer tracks.
			lastErr = nil
			if status == "" {
				slog.LogAttrs(ctx, slog.LevelWarn, "commit_outcome_unknown", slog.Int64("xid", xid), slog.String("reason", "transaction status unavailable"))
				return ""
			}
		}
		select {
		case <-ctx.Done():
			attrs := []slog.Attr{slog.Int64("xid", xid), slog.String("reason", "timed out waiting for the transaction status")}
			if lastErr != nil {
				attrs = append(attrs, slog.String("error", lastErr.Error()))
			}
			slog.LogAttrs(context.WithoutCancel(ctx), slog.LevelWarn, "commit_outcome_unknown", attrs...)
			return ""
		case <-time.After(commitSettlePoll):
		}
	}
}

func (t *commitTx) Rollback(ctx context.Context) error {
	t.afterCommit = nil
	t.onSettled = nil
	return t.Tx.Rollback(ctx)
}

// poolXIDStatus returns an xidStatusFunc that asks pool, which is
// independent of the failed transaction's connection.
func poolXIDStatus(pool interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}) xidStatusFunc {
	return func(ctx context.Context, xid int64) (xidStatus, error) {
		var status *string
		if err := pool.QueryRow(ctx, "SELECT txid_status($1)", xid).Scan(&status); err != nil {
			return "", err
		}
		if status == nil {
			return "", nil
		}
		return xidStatus(*status), nil
	}
}
