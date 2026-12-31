// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/internal/dbtesturl"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

func TestReleaseUnconfirmedOrganizationDeletion(t *testing.T) {
	t.Parallel()
	adminURL := dbtest.NewURL(t)
	// The holder and the lock observer use dedicated sessions, so the
	// scenarios must also pass when the application pool is as small as the
	// recovery transaction needs.
	for _, poolSize := range []int{0, 1, 2} {
		name := "default pool"
		databaseURL := adminURL
		if poolSize > 0 {
			name = fmt.Sprintf("pool_max_conns=%d", poolSize)
			databaseURL = dbtesturl.AppendParams(adminURL, fmt.Sprintf("pool_max_conns=%d", poolSize))
		}
		t.Run(name, func(t *testing.T) {
			database, err := dbtest.OpenWithin(t.Context(), databaseURL, dbtest.OpenTimeout)
			if err != nil {
				t.Fatalf("open test database (%s): %v", name, err)
			}
			t.Cleanup(database.Close)
			testReleaseUnconfirmedOrganizationDeletion(t, database)
		})
	}
}

func testReleaseUnconfirmedOrganizationDeletion(t *testing.T, database *db.DB) {
	for _, scenario := range []struct {
		name        string
		finish      func(pgx.Tx, context.Context) error
		missing     bool
		wantCleared bool
	}{
		{name: "waits for commit", finish: pgx.Tx.Commit, wantCleared: true},
		{name: "preserves prior intent after rollback", finish: pgx.Tx.Rollback},
		{name: "preserves replacement intent"},
		{name: "ignores missing organization", missing: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var logs bytes.Buffer
			s := &Service{DB: database, Logger: slog.New(slog.NewTextHandler(&logs, nil))}
			d := OrganizationDeletion{OrganizationID: NewID(), AttemptID: NewID()}
			prior := NewID()
			if !scenario.missing {
				if _, err := database.Pool.Exec(ctx, `INSERT INTO organizations
					(organization_id, name, create_time, deletion_attempt_id) VALUES ($1, 'test', now(), $2)`,
					d.OrganizationID, prior); err != nil {
					t.Fatal(err)
				}
			}

			callerCtx, cancelCaller := context.WithCancel(ctx)
			cancelCaller()
			if scenario.finish != nil {
				// The holder uses a dedicated connection, so it does not take a
				// pooled connection that the recovery transaction needs.
				holder, err := database.ConnectSession(ctx)
				if err != nil {
					t.Fatal(err)
				}
				tx, err := holder.Begin(ctx)
				if err != nil {
					_ = holder.Close(context.Background())
					t.Fatal(err)
				}
				done := make(chan struct{})
				recoveryStarted := false
				// Release the holder before joining the recovery goroutine, so an
				// early failure does not make recovery wait for its own timeout.
				defer func() {
					cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancelCleanup()
					_ = tx.Rollback(cleanupCtx)
					_ = holder.Close(cleanupCtx)
					if recoveryStarted {
						<-done
					}
				}()
				if err := LockOrganization(ctx, tx, d.OrganizationID); err != nil {
					t.Fatal(err)
				}
				if _, err := tx.Exec(ctx, "UPDATE organizations SET deletion_attempt_id = $2 WHERE organization_id = $1",
					d.OrganizationID, d.AttemptID); err != nil {
					t.Fatal(err)
				}
				recoveryStarted = true
				go func() {
					defer close(done)
					s.releaseOrganizationDeletion(callerCtx, d, deletionIntentCommitUnconfirmed, nil)
				}()
				waitForRecoveryLock(t, ctx, database, holder.PgConn().PID(), d.OrganizationID, done)
				if err := scenario.finish(tx, ctx); err != nil {
					t.Fatal(err)
				}
				<-done
			} else {
				s.releaseOrganizationDeletion(callerCtx, d, deletionIntentCommitUnconfirmed, nil)
			}
			if logs.Len() != 0 {
				t.Fatalf("unexpected release warning: %s", logs.String())
			}
			var actual *string
			err := database.Pool.QueryRow(ctx, "SELECT deletion_attempt_id FROM organizations WHERE organization_id = $1",
				d.OrganizationID).Scan(&actual)
			switch {
			case scenario.missing:
				if !errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("read missing organization: %v, want no rows", err)
				}
			case err != nil:
				t.Fatal(err)
			case scenario.wantCleared:
				if actual != nil {
					t.Fatalf("intent after commit = %s, want NULL", *actual)
				}
			default:
				if actual == nil || *actual != prior {
					t.Fatalf("prior intent changed, got %v, want %s", actual, prior)
				}
			}
		})
	}
}

// waitForRecoveryLock returns when a session waits for a lock held by
// blockerPID on the organization row. It observes through its own session, so
// a small application pool cannot starve it, and it stops when the context ends
// or the recovery goroutine finishes. helpers_test.go belongs to package
// api_test, so this package cannot reuse its observer.
//
// The recovery statement reaches pg_stat_activity as written when pgx uses the
// extended protocol, with the $1 placeholder. Under
// default_query_exec_mode=simple_protocol pgx substitutes the quoted literal
// before sending and pads it with spaces, so the observer collapses runs of
// whitespace, accepts either exact text and still ties the waiter to this
// organization.
func waitForRecoveryLock(t *testing.T, ctx context.Context, database *db.DB, blockerPID uint32, organizationID string, done <-chan struct{}) {
	t.Helper()
	const recoveryStatementFormat = "SELECT 1 FROM organizations WHERE organization_id = %s FOR UPDATE"
	extendedText := fmt.Sprintf(recoveryStatementFormat, "$1")
	simpleText := fmt.Sprintf(recoveryStatementFormat, "'"+strings.ReplaceAll(organizationID, "'", "''")+"'")
	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	observer, err := database.ConnectSession(waitCtx)
	if err != nil {
		t.Fatalf("connect lock observer: %v", err)
	}
	defer func() {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), time.Second)
		defer cancelClose()
		_ = observer.Close(closeCtx)
	}()
	for {
		var waiting bool
		// Each query runs outside a transaction, so it sees fresh activity.
		err := observer.QueryRow(waitCtx, `SELECT EXISTS (
			SELECT FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			  AND $1 = ANY(pg_blocking_pids(pid))
			  AND regexp_replace(query, '\s+', ' ', 'g') IN ($2, $3)
		)`, int32(blockerPID), extendedText, simpleText).Scan(&waiting)
		if err != nil {
			t.Fatalf("wait for recovery to lock the organization: %v", err)
		}
		if waiting {
			return
		}
		select {
		case <-done:
			t.Fatal("recovery finished before the initial transaction released the row")
		case <-time.After(10 * time.Millisecond):
		}
	}
}
