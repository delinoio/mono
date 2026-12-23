// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/internal/dbtesturl"
)

// Migration 00018 copies the pending reversals and deletes them with a second
// statement. A 00017 release that still serves can commit a reversal between
// the two, and that reversal must stay pending. The test holds the DELETE with
// a table lock that the copy does not need and commits the reversal there.
func TestReversalCommittedDuringMigrationMoveStaysPending(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		direct bool
	}{
		{"request pool", false},
		{"direct URL", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()

			url := dbtest.NewURLAtVersion(t, 17)
			directURL := ""
			if tc.direct {
				directURL = url
			}
			d, err := db.OpenWithDirect(ctx, url, directURL)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(d.Close)
			// The predecessor writer and the observer need two connections.
			otherURL, err := dbtest.WithMinPoolConns(url, 2)
			if err != nil {
				t.Fatal(err)
			}
			other, err := db.Open(ctx, otherURL)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(other.Close)

			const insert = `INSERT INTO pending_credit_adjustments (paddle_adjustment_id, paddle_transaction_id,
				action, amount_usd_micros, create_time) VALUES ($1, 'txn_a', 'chargeback_reverse', 1000000, now())`
			if _, err := other.Pool.Exec(ctx, insert, "adj_before"); err != nil {
				t.Fatal(err)
			}
			writer, err := other.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			// Runs before other.Close, which waits for this connection.
			t.Cleanup(func() { _ = writer.Rollback(context.Background()) })
			if _, err := writer.Exec(ctx, `LOCK TABLE pending_credit_adjustments IN SHARE MODE`); err != nil {
				t.Fatal(err)
			}

			migrated := make(chan error, 1)
			go func() { migrated <- d.Migrate(ctx, discard()) }()
			for waiting := false; !waiting; {
				if err := other.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
					WHERE datname = current_database() AND wait_event_type = 'Lock'
					AND query LIKE '%DELETE FROM pending_credit_adjustments%')`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-migrated:
					t.Fatalf("migration returned before its DELETE waited: %v", err)
				case <-time.After(10 * time.Millisecond):
				}
			}
			if _, err := writer.Exec(ctx, insert, "adj_during"); err != nil {
				t.Fatal(err)
			}
			if err := writer.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-migrated; err != nil {
				t.Fatalf("migrate: %v", err)
			}

			assertReversals := func(table string, want string) {
				t.Helper()
				rows, err := other.Pool.Query(ctx, `SELECT paddle_adjustment_id FROM `+table+` ORDER BY 1`)
				if err != nil {
					t.Fatal(err)
				}
				got, err := pgx.CollectRows(rows, pgx.RowTo[string])
				if err != nil {
					t.Fatal(err)
				}
				if len(got) != 1 || got[0] != want {
					t.Fatalf("%s holds %v, want only %s", table, got, want)
				}
			}
			assertReversals("pending_credit_reversals", "adj_before")
			assertReversals("pending_credit_adjustments", "adj_during")
		})
	}
}

// The migration isolation must not stay on a connection that returns to the
// request pool.
func TestMigrateRestoresPoolIsolation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// One connection makes the queries and the migration use the same session.
	d, err := db.Open(ctx, dbtesturl.AppendParams(dbtest.NewURLAtVersion(t, 17), "pool_max_conns=1"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)

	session := func() (pid int32, isolation string) {
		t.Helper()
		if err := d.Pool.QueryRow(ctx, `SELECT pg_backend_pid(), current_setting('default_transaction_isolation')`).
			Scan(&pid, &isolation); err != nil {
			t.Fatal(err)
		}
		return pid, isolation
	}
	wantPID, want := session()
	if err := d.Migrate(ctx, discard()); err != nil {
		t.Fatal(err)
	}
	if pid, got := session(); pid != wantPID || got != want {
		t.Fatalf("session after migrate = (%d, %q), want (%d, %q)", pid, got, wantPID, want)
	}
}
