// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

const (
	// deliveryIDRepairMigration is the version of
	// 0028_control_events_delivery_id_repair.sql.
	deliveryIDRepairMigration = 28
	// oldInsertControlEvent is the INSERT statement of the release before
	// delivery IDs: it knows only event_id.
	oldInsertControlEvent = "INSERT INTO control_events (kind, device_id) VALUES (4, gen_random_uuid())"
)

type controlEventIDs struct{ EventID, DeliveryID int64 }

// readControlEventIDs returns the (event_id, delivery_id) pairs in event_id
// order. A NULL delivery_id reads as 0.
func readControlEventIDs(t *testing.T, ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) []controlEventIDs {
	t.Helper()
	rows, err := q.Query(ctx, "SELECT event_id, COALESCE(delivery_id, 0) FROM control_events ORDER BY event_id")
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[controlEventIDs])
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// waitForControlEventsLock waits until a backend that blockerPID blocks waits
// for a lock on control_events.
func waitForControlEventsLock(t *testing.T, ctx context.Context, observer *pgx.Conn, blockerPID int32) {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var waiterPID int32
		err := observer.QueryRow(ctx, `SELECT pid FROM pg_locks WHERE NOT granted AND locktype = 'relation'
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND relation = 'control_events'::regclass AND $1 = ANY(pg_blocking_pids(pid))`, blockerPID).Scan(&waiterPID)
		if err == nil {
			return
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("observe the migration waiting for control_events: %v", err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("observe the migration waiting for control_events: %v", ctx.Err())
		case <-tick.C:
		}
	}
}

// TestDeliveryIDMigrationWithConcurrentLegacyWriter upgrades a database at
// the schema of migration 0005 while a writer of the previous release holds
// an open transaction that inserted an event. The migration waits for it,
// the writer commits, and the migration goes on. The event that the writer
// commits during the wait is not in the snapshot of a REPEATABLE READ
// migration transaction, so migration 0006 alone leaves its delivery_id
// NULL; the forward repair must give it one. The test runs with each default
// isolation level, because the default of the session is inherited by the
// migration transaction.
func TestDeliveryIDMigrationWithConcurrentLegacyWriter(t *testing.T) {
	t.Parallel()
	for _, isolation := range []string{"read%20committed", "repeatable%20read"} {
		t.Run(isolation, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, deliveryIDMigration-1)+"&default_transaction_isolation="+isolation)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(d.Close)
			for i := 0; i < 2; i++ {
				if _, err := d.Pool.Exec(ctx, oldInsertControlEvent); err != nil {
					t.Fatal(err)
				}
			}

			// The observer connection is outside the pool, so it stays free
			// while the writer and the migration hold their connections.
			observer, err := pgx.ConnectConfig(ctx, d.Pool.Config().ConnConfig)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = observer.Close(context.Background()) }()

			// A writer of the previous release inserts an event and keeps the
			// transaction open.
			tx, err := d.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()
			if _, err := tx.Exec(ctx, oldInsertControlEvent); err != nil {
				t.Fatal(err)
			}

			migrated := make(chan error, 1)
			go func() { migrated <- d.Migrate(ctx, testenv.Discard()) }()
			waitForControlEventsLock(t, ctx, observer, int32(tx.Conn().PgConn().PID()))
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			waitForMigrationTestWorker(t, ctx, migrated, "migration")

			got := readControlEventIDs(t, ctx, d.Pool)
			if len(got) != 3 {
				t.Fatalf("control events = %+v, want 3 rows", got)
			}
			// The historical mapping is kept; the event of the concurrent
			// writer gets the next sequence value, above the maximum.
			want := []controlEventIDs{{1, 1}, {2, 2}, {3, 3}}
			if !slices.Equal(got, want) {
				t.Fatalf("(event_id, delivery_id) = %+v, want %+v", got, want)
			}
			var nulls int
			if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM control_events WHERE delivery_id IS NULL").Scan(&nulls); err != nil || nulls != 0 {
				t.Fatalf("rows without delivery_id = %d, %v, want 0", nulls, err)
			}

			// A later insert gets a unique value above the maximum.
			if _, err := d.Pool.Exec(ctx, oldInsertControlEvent); err != nil {
				t.Fatal(err)
			}
			got = readControlEventIDs(t, ctx, d.Pool)
			if last := got[len(got)-1]; len(got) != 4 || last.DeliveryID != 4 {
				t.Fatalf("(event_id, delivery_id) = %+v, want a fourth row with delivery_id 4", got)
			}
		})
	}
}

// TestDeliveryIDRepairMigration checks migration 0028 on a database that has
// already applied migration 0006 and holds events without a delivery_id.
func TestDeliveryIDRepairMigration(t *testing.T) {
	t.Parallel()
	// missed inserts an event the way the race of migration 0006 leaves it:
	// committed before the trigger existed, so without a delivery_id.
	missed := func(t *testing.T, ctx context.Context, d *db.DB, n int) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, "ALTER TABLE control_events DISABLE TRIGGER control_events_assign_delivery_id"); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < n; i++ {
			if _, err := d.Pool.Exec(ctx, oldInsertControlEvent); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := d.Pool.Exec(ctx, "ALTER TABLE control_events ENABLE TRIGGER control_events_assign_delivery_id"); err != nil {
			t.Fatal(err)
		}
	}
	open := func(t *testing.T) (context.Context, *db.DB) {
		t.Helper()
		ctx := t.Context()
		d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, deliveryIDRepairMigration-1))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.Close)
		return ctx, d
	}

	t.Run("assigns sequence values above the maximum without changing assigned IDs", func(t *testing.T) {
		t.Parallel()
		ctx, d := open(t)
		// Events 1 and 2 are delivered normally. Events 3 and 4 missed the
		// trigger. Event 5 follows through the trigger.
		for i := 0; i < 2; i++ {
			if _, err := d.Pool.Exec(ctx, oldInsertControlEvent); err != nil {
				t.Fatal(err)
			}
		}
		missed(t, ctx, d, 2)
		if _, err := d.Pool.Exec(ctx, oldInsertControlEvent); err != nil {
			t.Fatal(err)
		}
		before := readControlEventIDs(t, ctx, d.Pool)
		if want := []controlEventIDs{{1, 1}, {2, 2}, {3, 0}, {4, 0}, {5, 3}}; !slices.Equal(before, want) {
			t.Fatalf("fixture (event_id, delivery_id) = %+v, want %+v", before, want)
		}
		cursor, err := events.LatestID(ctx, d.Pool)
		if err != nil || cursor != 3 {
			t.Fatalf("LatestID = %d, %v, want 3", cursor, err)
		}

		if err := d.Migrate(ctx, testenv.Discard()); err != nil {
			t.Fatal(err)
		}
		// Assigned IDs stay, and the repaired rows follow in event_id order.
		want := []controlEventIDs{{1, 1}, {2, 2}, {3, 4}, {4, 5}, {5, 3}}
		if got := readControlEventIDs(t, ctx, d.Pool); !slices.Equal(got, want) {
			t.Fatalf("(event_id, delivery_id) = %+v, want %+v", got, want)
		}
		// A lease holder whose cursor is at the old maximum receives the
		// repaired events, and the janitor condition (delivery_id <= cursor)
		// keeps them: the cursor does not move past them.
		got, err := events.After(ctx, d.Pool, cursor, 500)
		if err != nil || len(got) != 2 || got[0].ID != 4 || got[1].ID != 5 {
			t.Fatalf("After(%d) = %+v, %v, want delivery IDs 4 and 5", cursor, got, err)
		}
		var retained int
		if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM control_events WHERE delivery_id <= $1", cursor).Scan(&retained); err != nil || retained != 3 {
			t.Fatalf("rows at or below the old cursor = %d, %v, want 3", retained, err)
		}
		// The next insert is above the maximum.
		if _, err := d.Pool.Exec(ctx, oldInsertControlEvent); err != nil {
			t.Fatal(err)
		}
		rows := readControlEventIDs(t, ctx, d.Pool)
		if last := rows[len(rows)-1]; last.DeliveryID != 6 {
			t.Fatalf("delivery_id of the next insert = %d, want 6", last.DeliveryID)
		}
	})

	t.Run("raises a sequence that is behind the maximum", func(t *testing.T) {
		t.Parallel()
		ctx, d := open(t)
		for i := 0; i < 3; i++ {
			if _, err := d.Pool.Exec(ctx, oldInsertControlEvent); err != nil {
				t.Fatal(err)
			}
		}
		missed(t, ctx, d, 1)
		if _, err := d.Pool.Exec(ctx, "SELECT setval('control_events_delivery_id_seq', 1, false)"); err != nil {
			t.Fatal(err)
		}
		if err := d.Migrate(ctx, testenv.Discard()); err != nil {
			t.Fatal(err)
		}
		if want, got := []controlEventIDs{{1, 1}, {2, 2}, {3, 3}, {4, 4}}, readControlEventIDs(t, ctx, d.Pool); !slices.Equal(got, want) {
			t.Fatalf("(event_id, delivery_id) = %+v, want %+v", got, want)
		}
		if _, err := d.Pool.Exec(ctx, oldInsertControlEvent); err != nil {
			t.Fatal(err)
		}
		rows := readControlEventIDs(t, ctx, d.Pool)
		if last := rows[len(rows)-1]; last.DeliveryID != 5 {
			t.Fatalf("delivery_id of the next insert = %d, want 5", last.DeliveryID)
		}
	})

	t.Run("keeps a database without missing IDs unchanged", func(t *testing.T) {
		t.Parallel()
		ctx, d := open(t)
		for i := 0; i < 2; i++ {
			if _, err := d.Pool.Exec(ctx, oldInsertControlEvent); err != nil {
				t.Fatal(err)
			}
		}
		// A janitor delete and a rolled-back transaction leave gaps.
		if _, err := d.Pool.Exec(ctx, "DELETE FROM control_events WHERE event_id = 1"); err != nil {
			t.Fatal(err)
		}
		if err := d.Migrate(ctx, testenv.Discard()); err != nil {
			t.Fatal(err)
		}
		if want, got := []controlEventIDs{{2, 2}}, readControlEventIDs(t, ctx, d.Pool); !slices.Equal(got, want) {
			t.Fatalf("(event_id, delivery_id) = %+v, want %+v", got, want)
		}
		if _, err := d.Pool.Exec(ctx, oldInsertControlEvent); err != nil {
			t.Fatal(err)
		}
		rows := readControlEventIDs(t, ctx, d.Pool)
		if last := rows[len(rows)-1]; last.DeliveryID != 3 {
			t.Fatalf("delivery_id of the next insert = %d, want 3", last.DeliveryID)
		}
	})

	t.Run("repairs an empty table", func(t *testing.T) {
		t.Parallel()
		ctx, d := open(t)
		if err := d.Migrate(ctx, testenv.Discard()); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Pool.Exec(ctx, oldInsertControlEvent); err != nil {
			t.Fatal(err)
		}
		if got, want := readControlEventIDs(t, ctx, d.Pool), []controlEventIDs{{1, 1}}; !slices.Equal(got, want) {
			t.Fatalf("(event_id, delivery_id) = %+v, want %+v", got, want)
		}
	})
}
