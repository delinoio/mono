// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
)

func TestOwnSandRemovalRollbackFence(t *testing.T) {
	t.Parallel()
	w := newRemovalLeaseWorld(t, time.Minute, false)
	var replicaLayers layers.Layers
	replica := w.replica(t, &replicaLayers, false)
	d := w.env.DB
	ctx := t.Context()
	deployment := api.NewID()

	config := d.Pool.Config()
	config.ConnConfig.RuntimeParams["default_transaction_isolation"] = "repeatable read"
	guardPool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer guardPool.Close()
	guard := &db.DB{Pool: guardPool}

	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Bypass the API admission check as a lease-aware binary from before
	// the guard would. The claim transaction holds the shared lock.
	if _, err := tx.Exec(ctx, `UPDATE ownsand_links SET removing = true, removal_token = $2,
		removal_expires_at = now() + interval '1 minute' WHERE organization_id = $1`, w.org.ID, api.NewID()); err != nil {
		t.Fatal(err)
	}
	drained := make(chan error, 1)
	go func() { drained <- guard.FenceOwnSandTeardown(ctx, deployment) }()
	waitForLockWaiter(t, w.env, lockWait{
		blockerPID: int32(tx.Conn().PgConn().PID()),
		query:      "SELECT deployment_id IS NOT NULL FROM ownsand_removal_rollback WHERE singleton FOR UPDATE",
	})
	select {
	case err := <-drained:
		t.Fatalf("fence finished before the claim committed: %v", err)
	default:
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-drained; !errors.Is(err, db.ErrOwnSandRemovalTokens) {
		t.Fatalf("fence after the claim committed: %v", err)
	}

	// Expiry permits takeover, but must still block rollback.
	if _, err := d.Pool.Exec(ctx, "UPDATE ownsand_links SET removal_expires_at = now() - interval '1 second' WHERE organization_id = $1", w.org.ID); err != nil {
		t.Fatal(err)
	}
	if err := guard.FenceOwnSandTeardown(ctx, deployment); !errors.Is(err, db.ErrOwnSandRemovalTokens) {
		t.Fatalf("fence with an expired claim: %v", err)
	}
	token, _ := w.lease(t)
	w.fake.SetDeleteHook(func(ctx context.Context) error { return w.checkCleanupCredential(ctx, token) })
	if err := unlinkOwnSand(ctx, replica, w.org); err != nil {
		t.Fatalf("retry after the failed fence: %v", err)
	}
	w.checkRemoved(t)
	if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	// A tokenless legacy mark is compatible with the pre-lease claim format.
	if _, err := d.Pool.Exec(ctx, "UPDATE ownsand_links SET removing = true WHERE organization_id = $1", w.org.ID); err != nil {
		t.Fatal(err)
	}
	if err := guard.FenceOwnSandTeardown(ctx, deployment); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "unlink on the first replica while fenced", unlinkOwnSand(ctx, w.env, w.org), connect.CodeUnavailable)
	wantCode(t, "delete on a second replica while fenced", deleteSandRunOrg(ctx, replica, w.org), connect.CodeUnavailable)
	_, err = d.Pool.Exec(ctx, "UPDATE ownsand_links SET removal_token = $2, removal_expires_at = now() WHERE organization_id = $1", w.org.ID, api.NewID())
	if !db.IsOwnSandTeardownPaused(err) {
		t.Fatalf("unguarded claim write while fenced: %v", err)
	}
	if err := guard.CancelOwnSandRollback(ctx, api.NewID()); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "unlink after canceling an unrelated deployment", unlinkOwnSand(ctx, w.env, w.org), connect.CodeUnavailable)
	if err := guard.CancelOwnSandRollback(ctx, deployment); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "unlink after admission resumed with the legacy mark intact", unlinkOwnSand(ctx, w.env, w.org), connect.CodeFailedPrecondition)
}

// TestDeletedRunnerRetiresProgramStartMarks: a runner that is being deleted
// still blocks a rollback to an image without start reservations. The
// confirmed sandbox deletion retires its reservation or legacy start mark.
func TestDeletedRunnerRetiresProgramStartMarks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// mark changes the stored mark of the DELETING runner.
		mark string
	}{
		{name: "pending exec reservation"},
		{
			name: "legacy start backfilled by a migration",
			mark: "UPDATE runners SET pending_program_exec_id = NULL, legacy_cursor_start = true WHERE runner_id = $1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newReservedCodexWorld(t)
			ctx := t.Context()
			// The guest never confirms the start, so the reservation stays.
			w.guest.mu.Lock()
			w.guest.admitOnly = func(string) bool { return true }
			w.guest.attachStart = func(string, string) attachStartEvent { return attachAdmitted }
			w.guest.mu.Unlock()
			var deleted atomic.Bool
			w.fake.SetDeleteHook(func(context.Context) error {
				if !deleted.Load() {
					return connect.NewError(connect.CodeUnavailable, errors.New("sandbox deletion is pending"))
				}
				return nil
			})

			runnerID := w.runnerOf(t, w.submit(t))
			eventually(t, "a pending program start", func() bool {
				pending, _ := w.execIDs(t, runnerID)
				return pending != "" && len(w.guest.programStarts()) > 0
			})
			if _, err := w.env.User(w.org.Admin).Work.DeleteRunner(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
				OrganizationId: w.org.ID, RunnerId: runnerID,
			})); err != nil {
				t.Fatal(err)
			}
			if tc.mark != "" {
				if _, err := w.env.DB.Pool.Exec(ctx, tc.mark, runnerID); err != nil {
					t.Fatal(err)
				}
			}
			if got := w.runner(t, runnerID).GetState(); got != sandrunv1.RunnerState_RUNNER_STATE_DELETING {
				t.Fatalf("runner state = %v, want DELETING", got)
			}
			if pending, err := w.env.DB.PendingCursorStarts(ctx); err != nil || !pending {
				t.Fatalf("pending starts of a deleting runner = %t, %v, want true", pending, err)
			}
			deleted.Store(true)
			w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_DELETED)
			var marked bool
			if err := w.env.DB.Pool.QueryRow(ctx,
				"SELECT pending_program_exec_id IS NOT NULL OR legacy_cursor_start FROM runners WHERE runner_id = $1", runnerID).Scan(&marked); err != nil {
				t.Fatal(err)
			}
			if marked {
				t.Fatal("the deleted runner keeps a program start mark")
			}
			if pending, err := w.env.DB.PendingCursorStarts(ctx); err != nil || pending {
				t.Fatalf("pending starts after deletion = %t, %v, want false", pending, err)
			}
		})
	}
}
