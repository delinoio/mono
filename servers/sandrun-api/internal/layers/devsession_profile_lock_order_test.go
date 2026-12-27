// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// The caller's membership lock of CreateDevSession. The recheck of a profile
// write reads the same row under FOR SHARE (membershipRecheckQuery).
const devSessionMembershipQuery = "SELECT 1 FROM memberships WHERE organization_id = $1 AND user_id = $2 AND membership_id=$3 FOR UPDATE"

// devSessionProfileWrites are the profile writes that lock the profile row
// exclusively.
func devSessionProfileWrites() []profileWrite {
	var writes []profileWrite
	for _, w := range profileWrites() {
		if w.name != "create" {
			writes = append(writes, w)
		}
	}
	return writes
}

func createDevSession(ctx context.Context, w *world, user, profileID string) error {
	_, err := w.env.User(user).DevSession.CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profileID}))
	return err
}

// requireDevSessionRequests compares the states and end reasons of the dev
// session requests of the organization.
func requireDevSessionRequests(t *testing.T, w *world, want ...*sandrunv1.DevSession) {
	t.Helper()
	list, err := w.env.User(w.org.Admin).DevSession.ListDevSessions(t.Context(), connect.NewRequest(&sandrunv1.ListDevSessionsRequest{
		OrganizationId: w.org.ID, IncludeEnded: true}))
	if err != nil {
		t.Fatal(err)
	}
	got := list.Msg.GetDevSessions()
	if len(got) != len(want) {
		t.Fatalf("dev sessions = %v, want %d", got, len(want))
	}
	for i, s := range got {
		if s.GetState() != want[i].GetState() || s.GetEndReason() != want[i].GetEndReason() {
			t.Fatalf("dev session state %s with end reason %s, want %s with %s", s.GetState(), s.GetEndReason(), want[i].GetState(), want[i].GetEndReason())
		}
	}
}

// A dev session creation and a profile write of the same caller both lock the
// caller's membership and the profile. Both must take the membership first, so
// that neither commit order deadlocks.
func TestDevSessionCreationAndProfileWriteByTheSameCallerDoNotDeadlock(t *testing.T) {
	t.Parallel()
	for _, write := range devSessionProfileWrites() {
		deleted := write.name == "delete"
		// The creation is stopped at its membership lock, and the profile
		// write runs to completion before the creation continues. A creation
		// that already holds the profile lock here would block the write and
		// deadlock with it.
		t.Run(write.name+"/write commits first", func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			workers := newProfileWorkers(t)
			id := createBaselineProfile(t, w)

			// FOR KEY SHARE blocks the FOR UPDATE lock of the creation and
			// not the FOR SHARE recheck of the write.
			holder := holdTxOutsidePool(t, w.env, "SELECT 1 FROM memberships WHERE organization_id = $1 AND user_id = $2 FOR KEY SHARE", w.org.ID, w.org.Admin)
			created := workers.start(func(ctx context.Context) error { return createDevSession(ctx, w, w.org.Admin, id) })
			waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: devSessionMembershipQuery})
			written := workers.start(func(ctx context.Context) error { return write.call(ctx, w.env.User(w.org.Admin), w.org.ID, id) })
			if err := workers.result("profile "+write.name+" while the creation waits for the membership", written); err != nil {
				t.Fatalf("profile %s: %v", write.name, err)
			}
			holder.commit()
			err := workers.result("creation after the profile "+write.name, created)
			if deleted {
				wantCode(t, "creation after the profile deletion", err, connect.CodeNotFound)
				requireDevSessionRequests(t, w)
				return
			}
			if err != nil {
				t.Fatalf("creation after the profile update: %v", err)
			}
			requireDevSessionRequests(t, w, &sandrunv1.DevSession{State: sandrunv1.RequestState_REQUEST_STATE_QUEUED})
		})

		// The creation holds both locks and is stopped at its audit event, and
		// the profile write waits for it.
		t.Run(write.name+"/creation commits first", func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			workers := newProfileWorkers(t)
			id := createBaselineProfile(t, w)

			holder := holdTxOutsidePool(t, w.env, "LOCK TABLE audit_events IN SHARE MODE")
			created := workers.start(func(ctx context.Context) error { return createDevSession(ctx, w, w.org.Admin, id) })
			creator := waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: "INSERT INTO audit_events"})
			written := workers.start(func(ctx context.Context) error { return write.call(ctx, w.env.User(w.org.Admin), w.org.ID, id) })
			waitForLockWaiter(t, w.env, lockWait{blockerPID: creator, query: membershipRecheckQuery})
			holder.commit()
			if err := workers.result("creation before the profile "+write.name, created); err != nil {
				t.Fatalf("creation: %v", err)
			}
			if err := workers.result("profile "+write.name+" after the creation", written); err != nil {
				t.Fatalf("profile %s: %v", write.name, err)
			}
			want := &sandrunv1.DevSession{State: sandrunv1.RequestState_REQUEST_STATE_QUEUED}
			if deleted {
				want = &sandrunv1.DevSession{State: sandrunv1.RequestState_REQUEST_STATE_CANCELED, EndReason: sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED}
			}
			requireDevSessionRequests(t, w, want)
		})
	}
}

// The membership lock keeps the role recheck and the per-user limit of the
// creations that wait for it.
func TestDevSessionCreationRechecksMembershipAndLimitUnderTheLock(t *testing.T) {
	t.Parallel()
	t.Run("removed caller", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		workers := newProfileWorkers(t)
		id := createBaselineProfile(t, w)

		holder := holdTxOutsidePool(t, w.env, "DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2", w.org.ID, w.org.Member)
		created := workers.start(func(ctx context.Context) error { return createDevSession(ctx, w, w.org.Member, id) })
		waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: devSessionMembershipQuery})
		holder.commit()
		wantCode(t, "creation after the membership removal", workers.result("creation after the membership removal", created), connect.CodeNotFound)
		requireDevSessionRequests(t, w)
	})

	t.Run("per-user limit", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		workers := newProfileWorkers(t)
		id := createBaselineProfile(t, w)
		if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE organizations SET max_dev_sessions_per_user = 1 WHERE organization_id = $1", w.org.ID); err != nil {
			t.Fatal(err)
		}

		holder := holdTxOutsidePool(t, w.env, "LOCK TABLE audit_events IN SHARE MODE")
		first := workers.start(func(ctx context.Context) error { return createDevSession(ctx, w, w.org.Admin, id) })
		creator := waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: "INSERT INTO audit_events"})
		second := workers.start(func(ctx context.Context) error { return createDevSession(ctx, w, w.org.Admin, id) })
		waitForLockWaiter(t, w.env, lockWait{blockerPID: creator, query: devSessionMembershipQuery})
		holder.commit()
		if err := workers.result("first creation", first); err != nil {
			t.Fatalf("first creation: %v", err)
		}
		wantCode(t, "second creation", workers.result("second creation", second), connect.CodeResourceExhausted)
		requireDevSessionRequests(t, w, &sandrunv1.DevSession{State: sandrunv1.RequestState_REQUEST_STATE_QUEUED})
	})
}
