// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

func TestAfterCommitSavepoints(t *testing.T) {
	d := dbtest.New(t)
	ctx := t.Context()
	conn, err := d.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()

	rollback := errors.New("roll back")
	for _, commit := range []bool{false, true} {
		var calls []string
		record := func(tx pgx.Tx, name string) {
			db.AfterCommit(tx, func() { calls = append(calls, name) })
		}
		err := db.InTxWithContexts(ctx, ctx, conn.Conn().Begin, func(tx pgx.Tx) error {
			record(tx, "first")
			if err := pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
				record(savepoint, "rolled back savepoint")
				return rollback
			}); !errors.Is(err, rollback) {
				t.Fatalf("savepoint rollback = %v", err)
			}
			if err := pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
				record(savepoint, "released savepoint")
				return nil
			}); err != nil {
				return err
			}
			record(tx, "last")
			if len(calls) != 0 {
				t.Fatalf("callbacks ran before outer commit: %v", calls)
			}
			if !commit {
				return rollback
			}
			return nil
		})
		if commit {
			if err != nil || !slices.Equal(calls, []string{"first", "released savepoint", "last"}) {
				t.Fatalf("outer commit = %v, callbacks = %v", err, calls)
			}
		} else if !errors.Is(err, rollback) || len(calls) != 0 {
			t.Fatalf("outer rollback = %v, callbacks = %v", err, calls)
		}
	}
}

// TestAfterCommitUncertainCommit loses or prevents the COMMIT of a transaction
// and checks that InTx settles the outcome from the server: the callbacks run
// exactly once when the transaction committed and never when it aborted or was
// rejected.
func TestAfterCommitUncertainCommit(t *testing.T) {
	ctx := t.Context()
	url := dbtest.NewURL(t)
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	const marker = "commit-fault-marker"
	fault := dbtest.NewCommitFault(marker)
	fault.Install(cfg)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	d := &db.DB{Pool: pool}
	if _, err := pool.Exec(ctx, `CREATE TABLE settle_rows (id int PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	rows := func() []int {
		t.Helper()
		r, err := pool.Query(ctx, "SELECT id FROM settle_rows ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		ids, err := pgx.CollectRows(r, pgx.RowTo[int])
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}

	for _, tc := range []struct {
		name         string
		mode         dbtest.CommitFaultMode
		wantErr      bool
		wantRows     []int
		wantCallback int
	}{
		{name: "clean commit", wantRows: []int{1}, wantCallback: 1},
		{name: "reply lost after commit", mode: dbtest.CommitFaultLoseReply, wantErr: true, wantRows: []int{2}, wantCallback: 1},
		{name: "connection lost before commit", mode: dbtest.CommitFaultDropBeforeCommit, wantErr: true, wantRows: []int{}, wantCallback: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := pool.Exec(ctx, "DELETE FROM settle_rows"); err != nil {
				t.Fatal(err)
			}
			id := 1
			if tc.mode == dbtest.CommitFaultLoseReply {
				id = 2
			}
			fault.Arm(tc.mode)
			calls := 0
			err := d.InTx(ctx, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "INSERT INTO settle_rows (id) VALUES ($1)", id); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, "DO $$ BEGIN RAISE NOTICE '"+marker+"'; END $$"); err != nil {
					return err
				}
				db.AfterCommit(tx, func() { calls++ })
				return nil
			})
			if (err != nil) != tc.wantErr {
				t.Fatalf("InTx error = %v, want error %v", err, tc.wantErr)
			}
			if tc.mode != dbtest.CommitFaultOff && fault.Fired() == 0 {
				t.Fatal("the fixture did not disrupt the COMMIT")
			}
			if got := rows(); !slices.Equal(got, tc.wantRows) && (len(got) != 0 || len(tc.wantRows) != 0) {
				t.Fatalf("rows = %v, want %v", got, tc.wantRows)
			}
			if calls != tc.wantCallback {
				t.Fatalf("callbacks ran %d times, want %d", calls, tc.wantCallback)
			}
		})
	}

	t.Run("rejected commit", func(t *testing.T) {
		if _, err := pool.Exec(ctx, "CREATE TABLE settle_unique (id int UNIQUE DEFERRABLE INITIALLY DEFERRED)"); err != nil {
			t.Fatal(err)
		}
		calls := 0
		err := d.InTx(ctx, func(tx pgx.Tx) error {
			// PostgreSQL checks the deferred constraint at COMMIT and rejects it.
			if _, err := tx.Exec(ctx, "INSERT INTO settle_unique (id) VALUES (3), (3)"); err != nil {
				return err
			}
			db.AfterCommit(tx, func() { calls++ })
			return nil
		})
		if !db.CommitRejected(err) || calls != 0 {
			t.Fatalf("error = %v, callbacks = %d, want a rejected commit and none", err, calls)
		}
	})

	t.Run("no settlement connection", func(t *testing.T) {
		// InTxWithContexts has no pool to ask, so the outcome stays unknown and
		// the callbacks are dropped even though the transaction committed.
		if _, err := pool.Exec(ctx, "DELETE FROM settle_rows"); err != nil {
			t.Fatal(err)
		}
		fault.Arm(dbtest.CommitFaultLoseReply)
		calls := 0
		err := db.InTxWithContexts(ctx, ctx, func(ctx context.Context) (pgx.Tx, error) { return pool.Begin(ctx) }, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "INSERT INTO settle_rows (id) VALUES (4)"); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "DO $$ BEGIN RAISE NOTICE '"+marker+"'; END $$"); err != nil {
				return err
			}
			db.AfterCommit(tx, func() { calls++ })
			return nil
		})
		if err == nil || calls != 0 || !slices.Equal(rows(), []int{4}) {
			t.Fatalf("error = %v, callbacks = %d, rows = %v", err, calls, rows())
		}
	})
}
