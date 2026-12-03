// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

func TestReleaseUnconfirmedOrganizationDeletion(t *testing.T) {
	database := dbtest.New(t)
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
				tx, err := database.Pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(ctx)
				if err := LockOrganization(ctx, tx, d.OrganizationID); err != nil {
					t.Fatal(err)
				}
				if _, err := tx.Exec(ctx, "UPDATE organizations SET deletion_attempt_id = $2 WHERE organization_id = $1",
					d.OrganizationID, d.AttemptID); err != nil {
					t.Fatal(err)
				}
				done := make(chan struct{})
				go func() {
					defer close(done)
					s.releaseOrganizationDeletion(callerCtx, d, deletionIntentCommitUnconfirmed, nil)
				}()
				defer func() { <-done }()
				waitCtx, cancelWait := context.WithTimeout(ctx, 3*time.Second)
				defer cancelWait()
				for {
					var waiting bool
					err := database.Pool.QueryRow(waitCtx, `SELECT EXISTS (
						SELECT FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'
					)`).Scan(&waiting)
					if err != nil {
						t.Fatalf("wait for recovery to lock the organization: %v", err)
					}
					if waiting {
						break
					}
					select {
					case <-done:
						t.Fatal("recovery finished before the initial transaction released the row")
					case <-time.After(10 * time.Millisecond):
					}
				}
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
