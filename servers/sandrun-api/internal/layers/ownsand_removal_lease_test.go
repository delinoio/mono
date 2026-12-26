// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/link"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestOwnSandRemovalLeaseRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		call teardownRPC
	}{
		{"unlink", unlinkOwnSand},
		{"delete_organization", deleteSandRunOrg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The lease must outlast any setup or scheduling delay, so that the
			// competing call always observes a live claim. The test expires
			// it explicitly afterwards.
			w := newRemovalLeaseWorld(t, time.Minute, false)
			var replicaLayers layers.Layers
			replica := w.replica(t, &replicaLayers, false)
			ctx := t.Context()
			claim, err := w.l.Links.ClaimRemoval(ctx, w.org.ID, nil)
			if err != nil || !claim.HasLink() {
				t.Fatalf("claim the link without starting cleanup: %v", err)
			}
			token, _ := w.lease(t)
			wantCode(t, "competing teardown before expiry", tc.call(ctx, replica, w.org), connect.CodeFailedPrecondition)
			w.checkFence(t, &replicaLayers)
			if w.fake.Calls("DeleteSandbox") != 0 {
				t.Fatal("competing RPC started sandbox cleanup")
			}
			w.expireLease(t, token)
			w.checkFence(t, &replicaLayers)
			w.fake.SetDeleteHook(func(ctx context.Context) error {
				if err := w.checkCleanupCredential(ctx, token); err != nil {
					return err
				}
				err := w.env.DB.InTx(ctx, func(tx pgx.Tx) error {
					if err := api.LockOrganization(ctx, tx, w.org.ID); err != nil {
						return err
					}
					return w.l.Links.CheckRemoval(ctx, tx, claim)
				})
				if connect.CodeOf(err) != connect.CodeFailedPrecondition {
					return errors.New("the abandoned claim could still finalize")
				}
				w.l.Links.ReleaseRemoval(ctx, claim)
				return w.checkCleanupCredential(ctx, token)
			})
			if err := tc.call(ctx, replica, w.org); err != nil {
				t.Fatalf("retry after expiry: %v", err)
			}
			w.checkRemoved(t)
			t.Log("The replica rejected a live claim, recovered it after database expiry, and deleted the sandbox while the key was present. The abandoned claim could neither finalize nor release the new mark.")
		})
	}
}

func TestOwnSandRemovalClaimLostReply(t *testing.T) {
	t.Parallel()
	for _, rpc := range removalFinalizationRPCs {
		t.Run(rpc.name, func(t *testing.T) {
			for _, outcome := range []string{"released", "superseded", "release_failed"} {
				t.Run(outcome, func(t *testing.T) {
					w := newRemovalLeaseWorld(t, time.Minute, false)
					pool := w.env.DB.Pool
					if outcome == "release_failed" {
						failLinkRelease(t, w)
					}
					type claimResult struct {
						token string
						err   error
					}
					reply := make(chan claimResult, 1)
					newToken := api.NewID()
					proxy := newAdmissionProxy(t, admissionDropAck)
					const claimQuery = "UPDATE ownsand_links AS link SET removing = true"
					if rpc.name == "unlink" {
						// The unlink claim commits in a transaction with the
						// membership recheck, so drop the reply to its COMMIT.
						proxy.commitAfterQuery = claimQuery
					} else {
						proxy.dropReplyToQuery = claimQuery
					}
					proxy.onQueryReady = func() {
						ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
						defer cancel()
						// Observe the committed claim on a different connection
						// before the proxy closes the client connection.
						var result claimResult
						result.err = pool.QueryRow(ctx, `SELECT removal_token::text FROM ownsand_links
							WHERE organization_id = $1 AND removing`, w.org.ID).Scan(&result.token)
						if result.err == nil && outcome == "superseded" {
							_, result.err = pool.Exec(ctx, `UPDATE ownsand_links
								SET removal_token = $2, removal_expires_at = clock_timestamp() + interval '1 minute'
								WHERE organization_id = $1`, w.org.ID, newToken)
						}
						reply <- result
					}
					replica := w.env.NewReplica(t, w.layerOptions(&layers.Layers{}, false), proxy.databaseOption(t))
					ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
					defer cancel()
					wantCode(t, "ambiguous claim result", rpc.call(ctx, replica, w.org), connect.CodeInternal)
					select {
					case result := <-reply:
						if result.err != nil || result.token == "" {
							t.Fatalf("observe committed claim before dropping reply: token %q, error %v", result.token, result.err)
						}
						if outcome == "release_failed" {
							if token, _ := w.lease(t); token != result.token {
								t.Fatal("failed release changed the original claim")
							}
						}
					default:
						t.Fatal("the wire proxy did not drop a completed claim reply")
					}
					if w.fake.Calls("DeleteSandbox") != 0 || w.fake.Active(w.osOrg) != 1 {
						t.Fatal("teardown reached the provider after the claim failed")
					}
					if count := countAudit(t, w.env, w.org.ID, rpc.audit); count != 0 {
						t.Fatalf("removal audit events after the claim failed = %d", count)
					}
					switch outcome {
					case "released":
						if id, removing := teardownLink(t, w.workWorld); id == "" || removing {
							t.Fatalf("link after release = %q, removing %v", id, removing)
						}
						w.l.Engine.Pass(ctx, w.org.ID)
						if w.fake.Calls("CreateSandbox") != 2 {
							t.Fatal("dispatch did not create a sandbox after release")
						}
						t.Log("The claim committed, the RPC returned an error, and dispatch resumed after release.")
					case "superseded":
						if got, _ := w.lease(t); got != newToken {
							t.Fatal("release changed the superseding claim")
						}
						w.checkFence(t, w.l)
						t.Log("The superseding token remained in place and continued to block dispatch.")
					case "release_failed":
						if !strings.Contains(replica.Logs.String(), "ownsand_link_removal_unmark_failed") {
							t.Fatal("the simulated database release failure was not logged")
						}
						w.checkFence(t, w.l)
						t.Log("The database rejected release. The original token still blocked dispatch.")
					}
				})
			}
		})
	}
}

func TestOwnSandRemovalLeaseFailedRelease(t *testing.T) {
	t.Parallel()
	w := newRemovalLeaseWorld(t, 2*time.Second, false)
	ctx := t.Context()
	pool := w.env.DB.Pool
	failLinkRelease(t, w)
	w.fake.SetDeleteHook(func(context.Context) error {
		return connect.NewWireError(connect.CodeUnavailable, errors.New("OwnSand unavailable"))
	})
	if err := unlinkOwnSand(ctx, w.env, w.org); err == nil {
		t.Fatal("unlink succeeded with failed cleanup")
	}
	token, expiry := w.lease(t)
	if _, err := pool.Exec(ctx, "DROP TRIGGER fail_link_release ON ownsand_links"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.env.Logs.String(), "ownsand_link_removal_unmark_failed") {
		t.Fatal("the simulated database release failure was not logged")
	}
	var replicaLayers layers.Layers
	replica := w.replica(t, &replicaLayers, false)
	w.waitUntilExpired(t, expiry)
	w.fake.SetDeleteHook(func(ctx context.Context) error { return w.checkCleanupCredential(ctx, token) })
	if err := deleteSandRunOrg(ctx, replica, w.org); err != nil {
		t.Fatalf("retry after cleanup and database recovery: %v", err)
	}
	w.checkRemoved(t)
	t.Log("The failed database release left the original key and mark. After the database deadline, the other RPC retried cleanup and removed the sandbox and key.")
}

func failLinkRelease(t *testing.T, w *removalLeaseWorld) {
	t.Helper()
	if _, err := w.env.DB.Pool.Exec(t.Context(), `
		CREATE FUNCTION fail_link_release() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF OLD.removing AND NOT NEW.removing THEN RAISE EXCEPTION 'release unavailable'; END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fail_link_release BEFORE UPDATE ON ownsand_links
			FOR EACH ROW EXECUTE FUNCTION fail_link_release();
	`); err != nil {
		t.Fatal(err)
	}
}

func TestOwnSandRemovalLeaseLegacyGate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		call teardownRPC
	}{
		{"unlink", unlinkOwnSand},
		{"delete_organization", deleteSandRunOrg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newRemovalLeaseWorld(t, 2*time.Second, false)
			ctx := t.Context()
			if _, err := w.env.DB.Pool.Exec(ctx, `UPDATE ownsand_links SET removing = true,
				organization_deletion_attempt_id = $2 WHERE organization_id = $1`, w.org.ID, api.NewID()); err != nil {
				t.Fatal(err)
			}
			wantCode(t, "legacy mark during rollout", tc.call(ctx, w.env, w.org), connect.CodeFailedPrecondition)
			w.checkFence(t, w.l)
			if w.fake.Calls("DeleteSandbox") != 0 {
				t.Fatal("teardown started before legacy recovery was enabled")
			}
			replica := w.replica(t, &layers.Layers{}, true)
			w.fake.SetDeleteHook(func(ctx context.Context) error { return w.checkCleanupCredential(ctx, "") })
			if err := tc.call(ctx, replica, w.org); err != nil {
				t.Fatalf("legacy recovery after enabling the drain gate: %v", err)
			}
			w.checkRemoved(t)
			t.Log("A pre-lease removal mark stayed fenced until legacy recovery was enabled.")
		})
	}
}

func TestOwnSandRemovalLeaseRenewsAndCancelsAfterLoss(t *testing.T) {
	t.Parallel()
	// The claim renewal runs every duration/3 and each renewal step times
	// out after the same duration/3. A renewal that a loaded runner delays
	// past that step timeout counts as a lost claim: the first RPC then
	// releases its mark, and the fence assertions below see an unmarked
	// link. The test has to wait past the original expiry to observe a
	// renewal, so it cannot avoid real time, but 3 seconds left a 1 second
	// step timeout that starved CI jobs exceeded. Use a duration whose
	// step timeout survives such delays, and bound the test accordingly.
	w := newRemovalLeaseWorld(t, 9*time.Second, false)
	var replicaLayers layers.Layers
	replica := w.replica(t, &replicaLayers, false)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	var calls atomic.Int32
	firstEntered, firstCanceled, retryEntered := make(chan struct{}), make(chan struct{}), make(chan struct{})
	allowRetry := make(chan struct{})
	w.fake.SetDeleteHook(func(ctx context.Context) error {
		switch calls.Add(1) {
		case 1:
			close(firstEntered)
			<-ctx.Done()
			close(firstCanceled)
			return ctx.Err()
		case 2:
			close(retryEntered)
			select {
			case <-allowRetry:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		default:
			return errors.New("unexpected cleanup call")
		}
	})
	wait := func(ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", what, ctx.Err())
		}
	}
	first := make(chan error, 1)
	go func() { first <- unlinkOwnSand(ctx, w.env, w.org) }()
	wait(firstEntered, "the first sandbox deletion")
	firstToken, firstExpiry := w.lease(t)
	w.waitUntilExpired(t, firstExpiry)
	if token, expiry := w.lease(t); token != firstToken || !expiry.After(firstExpiry) {
		t.Fatal("renewal did not extend the original claim")
	}
	wantCode(t, "competing RPC after the initial deadline", deleteSandRunOrg(ctx, replica, w.org), connect.CodeFailedPrecondition)
	w.checkFence(t, &replicaLayers)

	// Simulate loss of a lease while the provider call is still in flight.
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE ownsand_links SET removal_expires_at = clock_timestamp() WHERE organization_id = $1", w.org.ID); err != nil {
		t.Fatal(err)
	}
	retry := make(chan error, 1)
	go func() { retry <- deleteSandRunOrg(ctx, replica, w.org) }()
	wait(retryEntered, "the new owner's sandbox deletion")
	wait(firstCanceled, "the old owner's preparation context cancellation")
	if err := <-first; err == nil {
		t.Fatal("the old RPC finalized after losing its claim")
	}
	if err := w.checkCleanupCredential(ctx, firstToken); err != nil {
		t.Fatal(err)
	}
	w.checkFence(t, &replicaLayers)
	close(allowRetry)
	if err := <-retry; err != nil {
		t.Fatalf("finalize with the new claim: %v", err)
	}
	w.checkRemoved(t)
	t.Log("Renewal blocked a second RPC beyond the initial expiry. Losing the lease canceled the first provider call. The new owner kept dispatch and key replacement blocked until it completed cleanup.")
}

// TestOwnSandRemovalTeardownCheckSurvivesDetachedContext covers cleanup that
// runs on context.WithoutCancel of the guarded context. Such a context keeps
// the teardown check but no cancellation cause. A failed renewal must still
// stop new provider requests while the stored lease is valid.
func TestOwnSandRemovalTeardownCheckSurvivesDetachedContext(t *testing.T) {
	t.Parallel()
	w := newRemovalLeaseWorld(t, 6*time.Second, false)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	claim, err := w.l.Links.ClaimRemoval(ctx, w.org.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	guarded, stop := w.l.Links.WatchRemoval(ctx, claim)
	defer func() { _ = stop() }()
	detached := context.WithoutCancel(guarded)
	if err := api.CheckTeardown(detached); err != nil {
		t.Fatalf("teardown check before the renewal failure: %v", err)
	}
	token, _ := w.lease(t)

	// Hold the link row so the next renewal blocks until its step timeout.
	// The claim in the database stays valid, and plain reads still see it.
	// The holder and the reader run outside the application pool, so the
	// renewal keeps a connection even when the pool has only one.
	reader, closeReader := openLockFixtureConn(t, ctx, w.env, "reader")
	defer closeReader()
	holder := holdTxOutsidePool(t, w.env, "SELECT 1 FROM ownsand_links WHERE organization_id = $1 FOR UPDATE", w.org.ID)
	waitForLockWaiter(t, w.env, lockWait{
		blockerPID: holder.pid,
		query:      "SELECT removal_expires_at FROM ownsand_links WHERE ownsand_link_id = $1 AND removal_token = $2 FOR UPDATE",
	})
	select {
	case <-guarded.Done():
	case <-ctx.Done():
		t.Fatalf("renewal did not cancel the guarded context: %v", ctx.Err())
	}
	if gotToken, expiry := w.leaseFrom(t, ctx, reader); gotToken != token || !expiry.After(time.Now()) {
		t.Fatalf("test setup: the stored claim must stay valid, token %q (want %q), expiry %v", gotToken, token, expiry)
	}
	if err := api.CheckTeardown(detached); err == nil {
		t.Fatal("the detached cleanup context admitted a step after the renewal failure")
	} else if want := context.Cause(guarded); !errors.Is(err, want) {
		t.Fatalf("teardown check = %v, want the cancellation cause %v", err, want)
	}
}

func TestOwnSandRemovalLeaseFinalization(t *testing.T) {
	t.Parallel()
	for _, rpc := range removalFinalizationRPCs {
		t.Run(rpc.name, func(t *testing.T) {
			for _, outcome := range []struct {
				name string
				code connect.Code
			}{
				{name: "commit"},
				{name: "cancel", code: connect.CodeCanceled},
				{name: "audit_error", code: connect.CodeInternal},
			} {
				t.Run(outcome.name, func(t *testing.T) {
					w := newRemovalLeaseWorld(t, 3*time.Second, false)
					ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
					defer cancel()
					pool := w.env.DB.Pool
					if outcome.code == connect.CodeInternal {
						if _, err := pool.Exec(ctx, fmt.Sprintf(`
							CREATE FUNCTION fail_removal_audit() RETURNS trigger LANGUAGE plpgsql AS $$
							BEGIN
								RAISE EXCEPTION 'removal audit unavailable';
							END $$;
							CREATE TRIGGER fail_removal_audit BEFORE INSERT ON audit_events
								FOR EACH ROW WHEN (NEW.action = %d) EXECUTE FUNCTION fail_removal_audit();
						`, rpc.audit)); err != nil {
							t.Fatal(err)
						}
					}

					afterCommit := make(chan error, 1)
					recordCommit := func(ctx context.Context) {
						ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
						defer cancel()
						var linkExists, auditExists bool
						err := pool.QueryRow(ctx, `SELECT
							EXISTS (SELECT 1 FROM ownsand_links WHERE organization_id = $1),
							EXISTS (SELECT 1 FROM audit_events WHERE organization_id = $1 AND action = $2)`,
							w.org.ID, int16(rpc.audit)).Scan(&linkExists, &auditExists)
						if err == nil && (linkExists || !auditExists) {
							err = errors.New("after-commit callback ran before the link removal and audit were visible")
						}
						afterCommit <- err
					}

					var replicaLayers layers.Layers
					// Unlink runs the claim renewal and the finalization transaction on
					// separate application connections, so this replica keeps two even
					// when the test database URL caps the pool at one.
					replica := w.env.NewReplica(t, w.layerOptions(&replicaLayers, false), testenv.WithPoolCapacityAtLeast(t, 2), testenv.WithExtension(func(r *app.Registry) error {
						replicaLayers.Links.OnRemoval(link.RemovalHook{
							Name: "observe_commit",
							InTx: func(context.Context, pgx.Tx, string) (func(context.Context), error) {
								return recordCommit, nil
							},
						})
						r.OnOrganizationDeletion(api.OrganizationDeletionHook{
							Name: "observe_commit",
							Prepare: func(context.Context, api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
								return api.OrganizationDeletionSteps{AfterCommit: recordCommit}, nil
							},
						})
						return nil
					}))

					result := make(chan error, 1)
					// The holders run outside the application pool so that the RPC can
					// still reach the SQL waits this case observes.
					release := holdTxOutsidePool(t, w.env, "SELECT 1 FROM requests WHERE request_id = $1 FOR UPDATE", w.queuedID)
					if outcome.code == 0 {
						wait, resume, _ := pauseTeardown(t, w.workWorld)
						go func() { result <- rpc.call(ctx, replica, w.org) }()
						wait(ctx)
						releaseLink := holdTxOutsidePool(t, w.env, "SELECT 1 FROM ownsand_links WHERE organization_id = $1 FOR UPDATE", w.org.ID)
						resume()
						finalizer := waitForLockWaiter(t, w.env, lockWait{
							blockerPID: releaseLink.pid,
							query:      "SELECT ownsand_link_id::text FROM ownsand_links",
						})
						waitForLockWaiter(t, w.env, lockWait{
							blockerPID:       releaseLink.pid,
							earlierWaiterPID: finalizer,
							query:            "SELECT removal_expires_at FROM ownsand_links WHERE ownsand_link_id = $1 AND removal_token = $2 FOR UPDATE",
						})
						releaseLink.commit()
						t.Log("Finalization and renewal both waited on the link row. Finalization queued first.")
					} else {
						go func() { result <- rpc.call(ctx, replica, w.org) }()
					}
					waitForLockWaiter(t, w.env, lockWait{
						blockerPID: release.pid,
						query:      "FROM requests WHERE organization_id = $1 AND ($2",
					})
					t.Log("Finalization is waiting on the queued request row after checking the link claim.")

					if outcome.code == 0 {
						// The previous watcher timed out within two renewal intervals.
						timer := time.NewTimer(2*w.duration/3 + 250*time.Millisecond)
						defer timer.Stop()
						select {
						case err := <-result:
							t.Fatalf("RPC completed while the request row was locked: %v", err)
						case <-timer.C:
						case <-ctx.Done():
							t.Fatal(ctx.Err())
						}
						select {
						case err := <-afterCommit:
							t.Fatalf("callback ran while finalization was blocked: %v", err)
						default:
						}
					}
					if outcome.code == connect.CodeCanceled {
						cancel()
						wantCode(t, "caller cancellation", <-result, connect.CodeCanceled)
						// The HTTP caller can return before the server rolls back.
						eventually(t, "canceled finalization to release its link claim", func() bool {
							id, removing := teardownLink(t, w.workWorld)
							return id != "" && !removing
						})
					}
					release.commit()
					switch outcome.code {
					case 0:
						if err := <-result; err != nil {
							t.Fatalf("finalize after the former renewal timeout: %v", err)
						}
						select {
						case err := <-afterCommit:
							if err != nil {
								t.Fatal(err)
							}
						case <-ctx.Done():
							t.Fatalf("waiting for the post-commit callback: %v", ctx.Err())
						}
						w.checkRemoved(t)
						if rpc.audit == sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_DELETED {
							wantCode(t, "deleted organization", deleteSandRunOrg(ctx, replica, w.org), connect.CodeNotFound)
						} else if got := w.session(t, w.queuedID); got.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
							got.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED {
							t.Fatalf("queued session after unlink = %v", got)
						}
						t.Log("The RPC committed after the former renewal timeout. The callback observed the committed audit and removal.")
					case connect.CodeInternal:
						wantCode(t, "forced audit error", <-result, connect.CodeInternal)
					}
					if outcome.code != 0 {
						w.checkFinalizationRollback(t, rpc.audit)
						if id, removing := teardownLink(t, w.workWorld); id == "" || removing {
							t.Fatalf("link after rollback = %q, removing = %t", id, removing)
						}
						select {
						case err := <-afterCommit:
							t.Fatalf("callback ran after rollback: %v", err)
						default:
						}
						t.Log("Finalization rolled back without canceling the queued request, writing an audit, or running the callback.")
					}
				})
			}
		})
	}
}

func TestOwnSandRemovalLeaseRejectsBeforeFinalization(t *testing.T) {
	t.Parallel()
	for _, rpc := range removalFinalizationRPCs {
		t.Run(rpc.name, func(t *testing.T) {
			for _, tc := range []struct {
				name     string
				update   string
				duration time.Duration
				code     connect.Code
			}{
				{"changed_token", "UPDATE ownsand_links SET removal_token = $2 WHERE organization_id = $1", time.Minute, connect.CodeFailedPrecondition},
				{"expired_claim", "UPDATE ownsand_links SET removal_expires_at = clock_timestamp() WHERE organization_id = $1", time.Minute, connect.CodeFailedPrecondition},
				// The renewal times out on the held row lock about 2/3 of the
				// duration after the last renewal, and the RPC can release the
				// claim only until its stored expiry. That leaves duration/3
				// for the test to observe the failure and for the RPC to
				// release. With 3 seconds that was 1 second, which a loaded CI
				// runner can exceed: the claim then expired unreleased and the
				// test saw it marked, or the lease was no longer live when the
				// test checked it.
				{"renewal_timeout", "SELECT 1 FROM ownsand_links WHERE organization_id = $1 FOR UPDATE", 9 * time.Second, connect.CodeCanceled},
			} {
				t.Run(tc.name, func(t *testing.T) {
					// Finalization waits for the link row while the renewal runs, so the
					// world keeps two application connections even when the test
					// database URL caps the pool at one.
					w := newRemovalLeaseWorld(t, tc.duration, false, testenv.WithPoolCapacityAtLeast(t, 2))
					ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
					defer cancel()
					wait, resume, _ := pauseTeardown(t, w.workWorld)
					result := make(chan error, 1)
					go func() { result <- rpc.call(ctx, w.env, w.org) }()
					wait(ctx)
					token, expiry := w.lease(t)
					args := []any{w.org.ID}
					if tc.name == "changed_token" {
						token = api.NewID()
						args = append(args, token)
					}

					// Preparation sees the original claim until the other
					// transaction commits. Finalization and renewal can
					// each use an application connection while the row stays locked.
					release := holdTxOutsidePool(t, w.env, tc.update, args...)
					resume()
					finalizer := waitForLockWaiter(t, w.env, lockWait{
						blockerPID: release.pid,
						query:      "SELECT ownsand_link_id::text FROM ownsand_links",
					})
					if tc.code == connect.CodeCanceled {
						// Accept the timeout only after the renewal itself waits on the
						// locked link row behind the finalization, so the failure comes
						// from that SQL wait and not from another delay.
						waitForLockWaiter(t, w.env, lockWait{
							blockerPID:       release.pid,
							earlierWaiterPID: finalizer,
							query:            "SELECT removal_expires_at FROM ownsand_links WHERE ownsand_link_id = $1 AND removal_token = $2 FOR UPDATE",
						})
						eventually(t, "renewal failure while finalization waits for the link lock", func() bool {
							return strings.Contains(w.env.Logs.String(), "ownsand_link_removal_claim_lost")
						})
						// The original lease must still be live at this failure.
						var live bool
						if err := w.env.DB.Pool.QueryRow(ctx, "SELECT clock_timestamp() < $1", expiry).Scan(&live); err != nil || !live {
							t.Fatalf("original lease was not live after the renewal failure: %v", err)
						}
					}
					release.commit()
					wantCode(t, "claim rejected before finalization", <-result, tc.code)
					w.checkFinalizationRollback(t, rpc.audit)
					if tc.code == connect.CodeFailedPrecondition {
						if got, _ := w.lease(t); got != token {
							t.Fatalf("claim after rejection = %q, want %q", got, token)
						}
					} else if id, removing := teardownLink(t, w.workWorld); id == "" || removing {
						t.Fatalf("link after renewal failure = %q, removing = %t", id, removing)
					}
					t.Log("The RPC rejected the attempt before finalization and preserved the organization, link, and queued request.")
				})
			}
		})
	}
}

var removalFinalizationRPCs = []struct {
	name  string
	call  teardownRPC
	audit sandrunv1.AuditAction
}{
	{"unlink", unlinkOwnSand, sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_REMOVED},
	{"delete_organization", deleteSandRunOrg, sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_DELETED},
}

func (w *removalLeaseWorld) checkFinalizationRollback(t *testing.T, action sandrunv1.AuditAction) {
	t.Helper()
	if got := w.session(t, w.queuedID); got.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("queued session did not survive rollback: %v", got)
	}
	if count := countAudit(t, w.env, w.org.ID, action); count != 0 {
		t.Fatalf("removal audit events after rollback = %d", count)
	}
}

type removalLeaseWorld struct {
	*workWorld
	duration time.Duration
	queuedID string
}

// newRemovalLeaseWorld builds the world on a replica of the seed instance.
// opts apply to that replica, so a case can scope an application pool larger
// than the test database URL allows to its own world.
func newRemovalLeaseWorld(t *testing.T, duration time.Duration, reclaimLegacy bool, opts ...testenv.Option) *removalLeaseWorld {
	t.Helper()
	ctx := t.Context()
	// Keep background dispatch and reconciliation out of the fixture. The
	// test invokes a dispatcher pass while each fence is active.
	seed := testenv.New(t)
	eventually(t, "core instance holds the lease", seed.App.Lease.Held)
	w := &removalLeaseWorld{
		workWorld: &workWorld{world: &world{l: &layers.Layers{}, fake: ownsandfake.New(), org: seed.NewOrg("alice")}, osOrg: api.NewID()},
		duration:  duration,
	}
	w.env = seed.NewReplica(t, append([]testenv.Option{w.layerOptions(w.l, reclaimLegacy)}, opts...)...)
	w.fake.AddOrg(w.osOrg, ownsandKey('a'))
	if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	profile := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	w.queuedID = w.createSession(t, w.env.User(w.org.Member), profile).GetDevSessionId()
	client, _, err := w.l.Links.Client(ctx, w.org.ID)
	if err != nil {
		t.Fatal(err)
	}
	runnerID := api.NewID()
	sb, err := client.CreateSandbox(ctx, &ownsandv1.CreateSandboxRequest{IdempotencyKey: runnerID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.env.DB.Pool.Exec(ctx, `INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
		idempotency_key, create_request, ownsand_sandbox_id, create_time, update_time)
		VALUES ($1, $2, $3, $4, $5, $6, $1, '', $7, now(), now())`,
		runnerID, w.org.ID, profile, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION), int16(sandrunv1.GuestOs_GUEST_OS_LINUX),
		int16(sandrunv1.RunnerState_RUNNER_STATE_BUSY), sb.GetSandboxId()); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *removalLeaseWorld) layerOptions(out *layers.Layers, reclaimLegacy bool) testenv.Option {
	return testenv.WithLayerOptions(layers.Options{OwnSand: w.fake, OwnSandRemoval: link.RemovalOptions{
		LeaseDuration: w.duration, ReclaimLegacy: reclaimLegacy,
	}}, out)
}

func (w *removalLeaseWorld) replica(t *testing.T, out *layers.Layers, reclaimLegacy bool) *testenv.Env {
	t.Helper()
	return w.env.NewReplica(t, w.layerOptions(out, reclaimLegacy))
}

func (w *removalLeaseWorld) lease(t *testing.T) (string, time.Time) {
	t.Helper()
	return w.leaseFrom(t, t.Context(), w.env.DB.Pool)
}

// leaseFrom reads the stored removal claim through db.
func (w *removalLeaseWorld) leaseFrom(t *testing.T, ctx context.Context, db lockWaitQuerier) (string, time.Time) {
	t.Helper()
	var token string
	var expiry time.Time
	if err := db.QueryRow(ctx, `SELECT removal_token::text, removal_expires_at
		FROM ownsand_links WHERE organization_id = $1 AND removing`, w.org.ID).Scan(&token, &expiry); err != nil {
		t.Fatal(err)
	}
	return token, expiry
}

func (w *removalLeaseWorld) waitUntilExpired(t *testing.T, expiry time.Time) {
	t.Helper()
	eventually(t, "database time to pass the original expiry", func() bool {
		var elapsed bool
		if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT clock_timestamp() >= $1", expiry).Scan(&elapsed); err != nil {
			t.Fatal(err)
		}
		return elapsed
	})
}

// expireLease moves the stored expiry of the claim that token owns into the
// database's past, so that expiry does not depend on elapsed test time.
func (w *removalLeaseWorld) expireLease(t *testing.T, token string) {
	t.Helper()
	tag, err := w.env.DB.Pool.Exec(t.Context(), `UPDATE ownsand_links
		SET removal_expires_at = clock_timestamp() - interval '1 second'
		WHERE organization_id = $1 AND removing AND removal_token = $2`, w.org.ID, token)
	if err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("expired %d removal leases, want 1", tag.RowsAffected())
	}
}

func (w *removalLeaseWorld) checkFence(t *testing.T, replica *layers.Layers) {
	t.Helper()
	if id, removing := teardownLink(t, w.workWorld); id == "" || !removing {
		t.Fatalf("link during teardown = %q, removing %v", id, removing)
	}
	_, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a'))
	wantCode(t, "key replacement while fenced", err, connect.CodeFailedPrecondition)
	creates := w.fake.Calls("CreateSandbox")
	replica.Engine.Pass(t.Context(), w.org.ID)
	if w.fake.Calls("CreateSandbox") != creates {
		t.Fatal("dispatcher created a sandbox during teardown")
	}
}

func (w *removalLeaseWorld) checkCleanupCredential(ctx context.Context, oldToken string) error {
	var claimed bool
	err := w.env.DB.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ownsand_links
		WHERE organization_id = $1 AND removing AND removal_token::text <> $2 AND length(api_key_ciphertext) > 0)`,
		w.org.ID, oldToken).Scan(&claimed)
	if err != nil {
		return err
	}
	if !claimed || w.fake.Active(w.osOrg) != 1 {
		return errors.New("cleanup did not have the new claim, key and original sandbox")
	}
	return nil
}

func (w *removalLeaseWorld) checkRemoved(t *testing.T) {
	t.Helper()
	if id, _ := teardownLink(t, w.workWorld); id != "" || w.fake.Active(w.osOrg) != 0 {
		t.Fatalf("teardown left a link or sandbox: link %q, sandboxes %d", id, w.fake.Active(w.osOrg))
	}
}

// TestOwnSandRemovalCheckLogsLostLink covers the finalization check when the
// link a claim covered is gone or replaced. Only a claim that covered a link
// has lost it; a claim made without a link keeps its earlier silence.
func TestOwnSandRemovalCheckLogsLostLink(t *testing.T) {
	t.Parallel()
	w := newRemovalLeaseWorld(t, time.Minute, false)
	ctx := t.Context()
	lostLogs := func() int {
		n := 0
		for line := range strings.Lines(w.env.Logs.String()) {
			if strings.Contains(line, "ownsand_link_removal_claim_lost") && strings.Contains(line, w.org.ID) {
				n++
			}
		}
		return n
	}
	check := func(claim link.RemovalClaim) error {
		return w.env.DB.InTx(ctx, func(tx pgx.Tx) error {
			if err := api.LockOrganization(ctx, tx, w.org.ID); err != nil {
				return err
			}
			return w.l.Links.CheckRemoval(ctx, tx, claim)
		})
	}
	deleteLink := func() {
		t.Helper()
		if _, err := w.env.DB.Pool.Exec(ctx, "DELETE FROM ownsand_links WHERE organization_id = $1", w.org.ID); err != nil {
			t.Fatal(err)
		}
	}

	claim, err := w.l.Links.ClaimRemoval(ctx, w.org.ID, nil)
	if err != nil || !claim.HasLink() {
		t.Fatalf("claim the link: %v", err)
	}
	deleteLink()
	wantCode(t, "missing link", check(claim), connect.CodeFailedPrecondition)
	if got := lostLogs(); got != 1 {
		t.Fatalf("claim-lost logs after a missing link = %d, want 1", got)
	}

	if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "replaced link", check(claim), connect.CodeFailedPrecondition)
	if got := lostLogs(); got != 2 {
		t.Fatalf("claim-lost logs after a replaced link = %d, want 2", got)
	}

	deleteLink()
	noLink, err := w.l.Links.ClaimRemoval(ctx, w.org.ID, nil)
	if err != nil || noLink.HasLink() {
		t.Fatalf("claim without a link: %v", err)
	}
	if err := check(noLink); err != nil {
		t.Fatalf("check with no link at claim time and none now: %v", err)
	}
	if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "link created after a claim without a link", check(noLink), connect.CodeFailedPrecondition)
	if got := lostLogs(); got != 2 {
		t.Fatalf("claim-lost logs for a claim without a link = %d, want 2", got)
	}
	t.Log("A claim that covered a link logged the loss for a missing and a replaced link. A claim made without a link stayed silent.")
}
