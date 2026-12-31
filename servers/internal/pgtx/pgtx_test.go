// SPDX-License-Identifier: FSL-1.1-ALv2

package pgtx

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// fakeTx records how a transaction ended.
type fakeTx struct {
	pgx.Tx
	commit    func(context.Context) error
	committed bool
	rollbacks int
}

func (f *fakeTx) Begin(context.Context) (pgx.Tx, error) { return f, nil }

func (f *fakeTx) Commit(ctx context.Context) error {
	f.committed = true
	return f.commit(ctx)
}

func (f *fakeTx) Rollback(context.Context) error {
	f.rollbacks++
	return nil
}

func TestRunKeepsAStartedCommitAfterCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tx := &fakeTx{commit: func(commit context.Context) error {
		cancel()
		if err := commit.Err(); err != nil {
			t.Fatalf("commit context after the caller canceled: %v", err)
		}
		if deadline, ok := commit.Deadline(); !ok || time.Until(deadline) > commitTimeout {
			t.Fatalf("commit deadline = %v, %v, want at most %v from now", deadline, ok, commitTimeout)
		}
		return nil
	}}
	if err := Run(ctx, tx, func(pgx.Tx) error { return nil }); err != nil || !tx.committed {
		t.Fatalf("Run = %v, committed %v", err, tx.committed)
	}
}

func TestRunRollsBackWithoutACommit(t *testing.T) {
	t.Parallel()
	failed := errors.New("statement failed")
	for name, test := range map[string]struct {
		cancel bool
		result error
		want   error
	}{
		"canceled before the commit": {cancel: true, want: context.Canceled},
		"callback error":             {result: failed, want: failed},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			tx := &fakeTx{}
			err := Run(ctx, tx, func(pgx.Tx) error {
				if test.cancel {
					cancel()
				}
				return test.result
			})
			if !errors.Is(err, test.want) || tx.committed || tx.rollbacks != 1 {
				t.Fatalf("Run = %v, committed %v, rollbacks %d", err, tx.committed, tx.rollbacks)
			}
		})
	}
}
