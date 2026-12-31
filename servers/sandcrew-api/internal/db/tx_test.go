// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
)

// cancelAtCommit cancels the caller at the moment the commit starts.
type cancelAtCommit struct{ cancel context.CancelFunc }

func (c cancelAtCommit) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.EqualFold(q.SQL, "commit") {
		c.cancel()
	}
	return ctx
}
func (cancelAtCommit) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestInTxCancellation(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	config := d.Pool.Config()
	config.ConnConfig.Tracer = cancelAtCommit{cancel}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	traced := &db.DB{Pool: pool}
	if _, err := d.Pool.Exec(t.Context(), "CREATE TABLE written(n int)"); err != nil {
		t.Fatal(err)
	}
	insert := func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO written VALUES (1)")
		return err
	}
	rows := func() (n int) {
		t.Helper()
		if err := d.Pool.QueryRow(t.Context(), "SELECT count(*) FROM written").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// A commit that started reports its outcome.
	if err := traced.InTx(ctx, insert); err != nil || ctx.Err() == nil || rows() != 1 {
		t.Fatal(err, ctx.Err(), rows())
	}
	// A cancellation before the commit still rolls back.
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	err = d.InTx(ctx, func(tx pgx.Tx) error {
		err := insert(tx)
		cancel()
		return err
	})
	if !errors.Is(err, context.Canceled) || rows() != 1 {
		t.Fatal(err, rows())
	}
}
