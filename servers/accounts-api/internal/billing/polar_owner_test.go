// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/db/dbtest"
)

func TestCheckoutPolarOwnerLockUsesDatabaseTimeout(t *testing.T) {
	t.Parallel()
	database := dbtest.NewWithMinPoolConns(t, 2)
	const accountID = "00000000-0000-4000-8000-000000001000"
	holder, err := database.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx()) }()
	if _, err := holder.Exec(t.Context(), `SELECT pg_advisory_xact_lock(`+polarOwnerLockKey+`)`, accountID); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		prior  string
		budget time.Duration
	}{
		{prior: "0", budget: 5 * time.Second},
		{prior: "25ms", budget: 750 * time.Millisecond},
	} {
		t.Run(tc.prior, func(t *testing.T) {
			waitCtx, cancel := context.WithTimeout(t.Context(), tc.budget)
			defer cancel()
			err := database.InTx(waitCtx, func(tx pgx.Tx) error {
				if _, err := tx.Exec(waitCtx, `SELECT set_config('lock_timeout', $1, true)`, tc.prior); err != nil {
					return err
				}
				err := lockCheckoutPolarOwner(waitCtx, tx, accountID)
				// A PostgreSQL statement error aborts the transaction on the
				// server while leaving the connection open for rollback.
				conn := tx.Conn().PgConn()
				if conn.IsClosed() || conn.TxStatus() != 'E' {
					return fmt.Errorf("expected a transaction aborted by PostgreSQL on an open connection, got %v", err)
				}
				return err
			})
			if connect.CodeOf(err) != connect.CodeUnavailable {
				t.Fatalf("lock returned %v, want unavailable", err)
			}
		})
	}
}

func TestCheckoutPolarOwnerLockRestoresLockTimeout(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	const accountID = "00000000-0000-4000-8000-000000001000"
	for _, prior := range []string{"0", "25ms", "2s"} {
		t.Run(prior, func(t *testing.T) {
			err := database.InTx(t.Context(), func(tx pgx.Tx) error {
				if _, err := tx.Exec(t.Context(), `SELECT set_config('lock_timeout', $1, true)`, prior); err != nil {
					return err
				}
				if err := lockCheckoutPolarOwner(t.Context(), tx, accountID); err != nil {
					return err
				}
				var got string
				if err := tx.QueryRow(t.Context(), `SHOW lock_timeout`).Scan(&got); err != nil {
					return err
				}
				if got != prior {
					return fmt.Errorf("lock_timeout after acquisition = %q, want %q", got, prior)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
