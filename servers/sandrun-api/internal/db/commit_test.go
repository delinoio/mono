// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

func TestAfterCommitSavepoints(t *testing.T) {
	t.Parallel()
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

// commitFaultMarker is the text of the NOTICE that selects a transaction for
// the commit fault.
const commitFaultMarker = "commit-fault-marker"

// markTransaction makes the server send the commit fault marker as a NOTICE
// inside tx. The fixture URL can start sessions with a client_min_messages
// threshold above NOTICE (for example warning), which would suppress the
// marker and leave the COMMIT undisturbed. SET LOCAL lowers the threshold for
// this transaction only: PostgreSQL restores the session value when the
// transaction ends, so the URL and the other sessions keep their setting.
func markTransaction(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, "SET LOCAL client_min_messages = notice"); err != nil {
		return fmt.Errorf("make the commit fault marker visible: %w", err)
	}
	if _, err := tx.Exec(ctx, "DO $$ BEGIN RAISE NOTICE '"+commitFaultMarker+"'; END $$"); err != nil {
		return fmt.Errorf("raise the commit fault marker: %w", err)
	}
	return nil
}

// TestAfterCommitUncertainCommit loses or prevents the COMMIT of a transaction
// and checks that InTx settles the outcome from the server: the callbacks run
// exactly once when the transaction committed and never when it aborted or was
// rejected.
func TestAfterCommitUncertainCommit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	url := dbtest.NewURL(t)
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	fault := dbfixture.NewCommitFault(commitFaultMarker)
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
		mode         dbfixture.CommitFaultMode
		wantErr      bool
		wantRows     []int
		wantCallback int
		// wantOutcomes lists the settled outcomes that OnCommitSettled reports.
		wantOutcomes []db.CommitOutcome
	}{
		{name: "clean commit", wantRows: []int{1}, wantCallback: 1},
		{name: "reply lost after commit", mode: dbfixture.CommitFaultLoseReply, wantErr: true, wantRows: []int{2}, wantCallback: 1, wantOutcomes: []db.CommitOutcome{db.CommitOutcomeCommitted}},
		{name: "connection lost before commit", mode: dbfixture.CommitFaultDropBeforeCommit, wantErr: true, wantRows: []int{}, wantCallback: 0, wantOutcomes: []db.CommitOutcome{db.CommitOutcomeAborted}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := pool.Exec(ctx, "DELETE FROM settle_rows"); err != nil {
				t.Fatal(err)
			}
			id := 1
			if tc.mode == dbfixture.CommitFaultLoseReply {
				id = 2
			}
			firedBefore := fault.Fired()
			fault.Arm(tc.mode)
			calls := 0
			var outcomes []db.CommitOutcome
			err := d.InTx(ctx, func(tx pgx.Tx) error {
				db.OnCommitSettled(tx, func(o db.CommitOutcome) { outcomes = append(outcomes, o) })
				if _, err := tx.Exec(ctx, "INSERT INTO settle_rows (id) VALUES ($1)", id); err != nil {
					return err
				}
				if err := markTransaction(ctx, tx); err != nil {
					return err
				}
				db.AfterCommit(tx, func() { calls++ })
				return nil
			})
			if (err != nil) != tc.wantErr {
				t.Fatalf("InTx error = %v, want error %v", err, tc.wantErr)
			}
			// Fired accumulates across the cases, so compare it with the count
			// from before this case armed the fault: an armed case must disrupt
			// exactly one COMMIT of its own and the clean case none.
			wantFired := 0
			if tc.mode != dbfixture.CommitFaultOff {
				wantFired = 1
			}
			if gotFired := fault.Fired() - firedBefore; gotFired != wantFired {
				t.Fatalf("the fixture disrupted %d COMMITs in this case, want %d", gotFired, wantFired)
			}
			if got := rows(); !slices.Equal(got, tc.wantRows) && (len(got) != 0 || len(tc.wantRows) != 0) {
				t.Fatalf("rows = %v, want %v", got, tc.wantRows)
			}
			if calls != tc.wantCallback {
				t.Fatalf("callbacks ran %d times, want %d", calls, tc.wantCallback)
			}
			if !slices.Equal(outcomes, tc.wantOutcomes) {
				t.Fatalf("settled outcomes = %v, want %v", outcomes, tc.wantOutcomes)
			}
		})
	}

	t.Run("marker threshold is transaction local", func(t *testing.T) {
		show := func(q interface {
			QueryRow(context.Context, string, ...any) pgx.Row
		}) string {
			t.Helper()
			var v string
			if err := q.QueryRow(ctx, "SHOW client_min_messages").Scan(&v); err != nil {
				t.Fatal(err)
			}
			return v
		}
		// Pin one connection so that the reads before and after the
		// transaction see the same session.
		conn, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Release()
		before := show(conn)
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := markTransaction(ctx, tx); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatal(err)
		}
		inTx := show(tx)
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if inTx != "notice" {
			t.Fatalf("client_min_messages inside the marked transaction = %q, want notice", inTx)
		}
		if after := show(conn); after != before {
			t.Fatalf("client_min_messages after the transaction = %q, want the session value %q", after, before)
		}
	})

	t.Run("rejected commit", func(t *testing.T) {
		if _, err := pool.Exec(ctx, "CREATE TABLE settle_unique (id int UNIQUE DEFERRABLE INITIALLY DEFERRED)"); err != nil {
			t.Fatal(err)
		}
		calls := 0
		settled := 0
		err := d.InTx(ctx, func(tx pgx.Tx) error {
			// PostgreSQL checks the deferred constraint at COMMIT and rejects it.
			if _, err := tx.Exec(ctx, "INSERT INTO settle_unique (id) VALUES (3), (3)"); err != nil {
				return err
			}
			db.AfterCommit(tx, func() { calls++ })
			db.OnCommitSettled(tx, func(db.CommitOutcome) { settled++ })
			return nil
		})
		if !db.CommitRejected(err) || calls != 0 || settled != 0 {
			t.Fatalf("error = %v, callbacks = %d, settled = %d, want a rejected commit and none", err, calls, settled)
		}
	})

	t.Run("armed rejected commit", func(t *testing.T) {
		// A marked COMMIT that PostgreSQL rejects must reach pgx as the original
		// error even while CommitFaultLoseReply is armed: the fixture drops only
		// a reply that confirms the commit.
		if _, err := pool.Exec(ctx, "CREATE TABLE settle_unique_armed (id int UNIQUE DEFERRABLE INITIALLY DEFERRED)"); err != nil {
			t.Fatal(err)
		}
		// Pin one connection so that the follow-up checks use the connection that
		// received the rejection.
		conn, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Release()
		firedBefore := fault.Fired()
		fault.Arm(dbfixture.CommitFaultLoseReply)
		calls := 0
		settled := 0
		err = db.InTxWithContexts(ctx, ctx, conn.Conn().Begin, func(tx pgx.Tx) error {
			if err := markTransaction(ctx, tx); err != nil {
				return err
			}
			// PostgreSQL checks the deferred constraint at COMMIT and rejects it.
			if _, err := tx.Exec(ctx, "INSERT INTO settle_unique_armed (id) VALUES (6), (6)"); err != nil {
				return err
			}
			db.AfterCommit(tx, func() { calls++ })
			db.OnCommitSettled(tx, func(db.CommitOutcome) { settled++ })
			return nil
		})
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
			t.Fatalf("error = %v, want the PostgreSQL unique violation (SQLSTATE 23505)", err)
		}
		if !db.CommitRejected(err) || calls != 0 || settled != 0 {
			t.Fatalf("CommitRejected = %v, callbacks = %d, settled = %d, want a rejected commit and none", db.CommitRejected(err), calls, settled)
		}
		if got := fault.Fired() - firedBefore; got != 0 {
			t.Fatalf("the fixture counted %d disrupted COMMITs for a rejected COMMIT, want 0", got)
		}
		// The fixture passed the reply through, so the connection is still usable.
		var n int
		if err := conn.QueryRow(ctx, "SELECT count(*) FROM settle_unique_armed").Scan(&n); err != nil || n != 0 {
			t.Fatalf("rows after the rejection = %d, error = %v, want 0 rows on the same connection", n, err)
		}
		// The rejected COMMIT consumed the arm: a marked transaction commits
		// normally without another Arm.
		err = db.InTxWithContexts(ctx, ctx, conn.Conn().Begin, func(tx pgx.Tx) error {
			if err := markTransaction(ctx, tx); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO settle_unique_armed (id) VALUES (7)")
			return err
		})
		if err != nil || fault.Fired()-firedBefore != 0 {
			t.Fatalf("marked transaction after the rejection = %v (disrupted %d), want success and 0", err, fault.Fired()-firedBefore)
		}
		if err := conn.QueryRow(ctx, "SELECT count(*) FROM settle_unique_armed").Scan(&n); err != nil || n != 1 {
			t.Fatalf("rows after the follow-up commit = %d, error = %v, want 1", n, err)
		}
	})

	t.Run("no settlement connection", func(t *testing.T) {
		// InTxWithContexts has no pool to ask, so the outcome stays unknown and
		// the callbacks are dropped even though the transaction committed.
		if _, err := pool.Exec(ctx, "DELETE FROM settle_rows"); err != nil {
			t.Fatal(err)
		}
		fault.Arm(dbfixture.CommitFaultLoseReply)
		calls := 0
		var outcomes []db.CommitOutcome
		err := db.InTxWithContexts(ctx, ctx, func(ctx context.Context) (pgx.Tx, error) { return pool.Begin(ctx) }, func(tx pgx.Tx) error {
			db.OnCommitSettled(tx, func(o db.CommitOutcome) { outcomes = append(outcomes, o) })
			if _, err := tx.Exec(ctx, "INSERT INTO settle_rows (id) VALUES (4)"); err != nil {
				return err
			}
			if err := markTransaction(ctx, tx); err != nil {
				return err
			}
			db.AfterCommit(tx, func() { calls++ })
			return nil
		})
		if err == nil || calls != 0 || !slices.Equal(rows(), []int{4}) {
			t.Fatalf("error = %v, callbacks = %d, rows = %v", err, calls, rows())
		}
		if !slices.Equal(outcomes, []db.CommitOutcome{db.CommitOutcomeUnknown}) {
			t.Fatalf("settled outcomes = %v, want unknown", outcomes)
		}
	})

	t.Run("settled callback alone and savepoint propagation", func(t *testing.T) {
		// OnCommitSettled makes InTx settle the COMMIT without an AfterCommit
		// callback, and a callback registered in a released savepoint reaches the
		// outer transaction. A rolled back savepoint discards its callback.
		if _, err := pool.Exec(ctx, "DELETE FROM settle_rows"); err != nil {
			t.Fatal(err)
		}
		fault.Arm(dbfixture.CommitFaultLoseReply)
		var outcomes []string
		rollback := errors.New("roll back")
		err := d.InTx(ctx, func(tx pgx.Tx) error {
			if err := pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
				db.OnCommitSettled(savepoint, func(db.CommitOutcome) { outcomes = append(outcomes, "rolled back savepoint") })
				return rollback
			}); !errors.Is(err, rollback) {
				return err
			}
			if err := pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
				db.OnCommitSettled(savepoint, func(db.CommitOutcome) { outcomes = append(outcomes, "released savepoint") })
				return nil
			}); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "INSERT INTO settle_rows (id) VALUES (5)"); err != nil {
				return err
			}
			return markTransaction(ctx, tx)
		})
		if err == nil || !slices.Equal(outcomes, []string{"released savepoint"}) || !slices.Equal(rows(), []int{5}) {
			t.Fatalf("error = %v, settled = %v, rows = %v", err, outcomes, rows())
		}
	})
}
