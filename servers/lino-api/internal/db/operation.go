// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// OperationError preserves the origin of a database failure even when the
// driver returns a generic transport error.
type OperationError struct{ error }

func (e OperationError) Unwrap() error { return e.error }

// WrapError marks an error returned directly by a database operation.
func WrapError(err error) error {
	if err == nil {
		return nil
	}
	return OperationError{err}
}

// RunTx marks begin and commit failures. The callback returns its own errors,
// which can originate in application logic as well as individual statements.
func RunTx(ctx context.Context, begin func(context.Context) (pgx.Tx, error), fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, beginTx(begin), fn)
}

type beginTx func(context.Context) (pgx.Tx, error)

func (begin beginTx) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := begin(ctx)
	if err != nil {
		return nil, WrapError(err)
	}
	return commitTx{tx}, nil
}

type commitTx struct{ pgx.Tx }

func (tx commitTx) Commit(ctx context.Context) error {
	return WrapError(tx.Tx.Commit(ctx))
}
