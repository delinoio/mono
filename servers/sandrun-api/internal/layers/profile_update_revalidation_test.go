// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// profileReadQuery is the plain (unlocked) profile read of Profiles.Get. The
// transaction of an update reads the row with FOR UPDATE, so this text does
// not match it.
const profileReadQuery = "FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2"

type profileReadMarker struct{}

// profileReadHook runs a callback in the request goroutine of one user's RPC
// after each plain profile read of that RPC has returned its row. It is a pgx
// query tracer (see testenv.WithQueryTracer). A callback that commits a change
// of the profile therefore commits it after the RPC read the row and before the
// RPC uses it, which is the stale snapshot of UpdateRunnerProfile.
type profileReadHook struct {
	userID atomic.Pointer[string]
	reads  atomic.Int32
	after  atomic.Pointer[func(read int)]
}

// arm makes the hook call after, with the 1-based number of the read, for the
// profile reads of userID's RPCs. The callback calls RPCs, which use other pool
// connections than the read.
func (h *profileReadHook) arm(userID string, after func(read int)) {
	h.reads.Store(0)
	h.after.Store(&after)
	h.userID.Store(&userID)
}

func (h *profileReadHook) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if !strings.Contains(data.SQL, profileReadQuery) || strings.Contains(data.SQL, "FOR UPDATE") || strings.Contains(data.SQL, "FOR SHARE") {
		return ctx
	}
	target := h.userID.Load()
	if p, ok := auth.PrincipalFrom(ctx); target == nil || !ok || p.UserID != *target {
		return ctx
	}
	return context.WithValue(ctx, profileReadMarker{}, true)
}

func (h *profileReadHook) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if marked, _ := ctx.Value(profileReadMarker{}).(bool); !marked || data.Err != nil {
		return
	}
	if after := h.after.Load(); after != nil {
		(*after)(int(h.reads.Add(1)))
	}
}

func updateProfileCall(ctx context.Context, c *testenv.Clients, orgID, id string, in *sandrunv1.RunnerProfile, paths ...string) (*sandrunv1.RunnerProfile, error) {
	resp, err := c.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
		OrganizationId: orgID, RunnerProfileId: id, Profile: in, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetProfile(), nil
}

func getProfile(t *testing.T, w *world, id string) *sandrunv1.RunnerProfile {
	t.Helper()
	resp, err := w.env.User(w.org.Owner).Profile.GetRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: id}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.GetProfile()
}

// toMacOS is the update that makes the baseline Linux profile a macOS one.
func toMacOS() *sandrunv1.RunnerProfile {
	return &sandrunv1.RunnerProfile{
		GuestOs: sandrunv1.GuestOs_GUEST_OS_MACOS,
		Source:  &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_MACOS},
	}
}

// newRevalidationWorld returns a world whose admin updates run through hook.
// An update and the hook callback each hold an application connection, so the
// pool needs room for both and for the lock fixtures.
func newRevalidationWorld(t *testing.T, hook *profileReadHook) *world {
	t.Helper()
	return newWorld(t, testenv.WithPoolCapacityAtLeast(t, 4), testenv.WithQueryTracer(t, hook))
}

// TestRunnerProfileUpdateRevalidatesStaleSnapshot changes the profile after an
// update read it and before the update validated the mask. The first read is
// the Linux profile, which rejects a guest-only change to macOS. The concurrent
// update commits the macOS guest and its matching source, which makes the same
// mask valid. The server must apply the mask to the current row, keep the
// other update's fields and write the audit event of each update.
func TestRunnerProfileUpdateRevalidatesStaleSnapshot(t *testing.T) {
	t.Parallel()
	hook := &profileReadHook{}
	w := newRevalidationWorld(t, hook)
	id := createBaselineProfile(t, w)
	_, auditsBefore := profileState(t, w)

	owner := w.env.User(w.org.Owner)
	hook.arm(w.org.Admin, func(read int) {
		if read != 1 {
			return
		}
		other := toMacOS()
		other.Name, other.WarmCount = "mac", 2
		if _, err := updateProfileCall(t.Context(), owner, w.org.ID, id, other, "guest_os", "base_image", "name", "warm_count"); err != nil {
			t.Errorf("concurrent update: %v", err)
		}
	})

	got, err := updateProfileCall(t.Context(), w.env.User(w.org.Admin), w.org.ID, id,
		&sandrunv1.RunnerProfile{GuestOs: sandrunv1.GuestOs_GUEST_OS_MACOS}, "guest_os")
	if err != nil {
		t.Fatalf("guest-only update after the concurrent commit: %v", err)
	}
	if got.GetGuestOs() != sandrunv1.GuestOs_GUEST_OS_MACOS || got.GetName() != "mac" || got.GetWarmCount() != 2 {
		t.Fatalf("response: guest %v, name %q, warm_count %d; want MACOS, mac, 2", got.GetGuestOs(), got.GetName(), got.GetWarmCount())
	}
	stored := getProfile(t, w, id)
	if stored.GetGuestOs() != sandrunv1.GuestOs_GUEST_OS_MACOS || stored.GetBaseImage() != sandrunv1.GuestOs_GUEST_OS_MACOS || stored.GetName() != "mac" || stored.GetWarmCount() != 2 {
		t.Fatalf("stored profile: guest %v, base image %v, name %q, warm_count %d; want the concurrent update's fields kept", stored.GetGuestOs(), stored.GetBaseImage(), stored.GetName(), stored.GetWarmCount())
	}
	if _, audits := profileState(t, w); audits != auditsBefore+2 {
		t.Fatalf("audit events %d -> %d, want one per update", auditsBefore, audits)
	}
}

// TestRunnerProfileUpdateStaleSnapshotStillInvalid makes the concurrent change
// unrelated to the rejected mask, so the current row still rejects it. The
// update must return invalid_argument, write no update audit event of its own
// and keep the concurrent change.
func TestRunnerProfileUpdateStaleSnapshotStillInvalid(t *testing.T) {
	t.Parallel()
	hook := &profileReadHook{}
	w := newRevalidationWorld(t, hook)
	id := createBaselineProfile(t, w)
	_, auditsBefore := profileState(t, w)

	owner := w.env.User(w.org.Owner)
	hook.arm(w.org.Admin, func(read int) {
		if read != 1 {
			return
		}
		if _, err := updateProfileCall(t.Context(), owner, w.org.ID, id, &sandrunv1.RunnerProfile{WarmCount: 2}, "warm_count"); err != nil {
			t.Errorf("concurrent update: %v", err)
		}
	})

	_, err := updateProfileCall(t.Context(), w.env.User(w.org.Admin), w.org.ID, id,
		&sandrunv1.RunnerProfile{GuestOs: sandrunv1.GuestOs_GUEST_OS_MACOS}, "guest_os")
	wantCode(t, "guest-only update that the current row still rejects", err, connect.CodeInvalidArgument)
	stored := getProfile(t, w, id)
	if stored.GetGuestOs() != sandrunv1.GuestOs_GUEST_OS_LINUX || stored.GetWarmCount() != 2 {
		t.Fatalf("stored profile: guest %v, warm_count %d; want LINUX and the concurrent warm_count 2", stored.GetGuestOs(), stored.GetWarmCount())
	}
	if _, audits := profileState(t, w); audits != auditsBefore+1 {
		t.Fatalf("audit events %d -> %d, want only the concurrent update's event", auditsBefore, audits)
	}
}

// TestRunnerProfileUpdateWithoutConcurrentChangeRejectsInvalidMask is the
// control: a stable row keeps the validation error and the row and the audit
// history stay as they were.
func TestRunnerProfileUpdateWithoutConcurrentChangeRejectsInvalidMask(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	id := createBaselineProfile(t, w)
	before := getProfile(t, w, id)
	_, auditsBefore := profileState(t, w)

	_, err := updateProfileCall(t.Context(), w.env.User(w.org.Admin), w.org.ID, id,
		&sandrunv1.RunnerProfile{GuestOs: sandrunv1.GuestOs_GUEST_OS_MACOS}, "guest_os")
	wantCode(t, "guest-only update on a stable row", err, connect.CodeInvalidArgument)
	if after := getProfile(t, w, id); after.GetGuestOs() != before.GetGuestOs() || !after.GetUpdateTime().AsTime().Equal(before.GetUpdateTime().AsTime()) {
		t.Fatalf("rejected update changed the profile: %v -> %v", before, after)
	}
	if _, audits := profileState(t, w); audits != auditsBefore {
		t.Fatalf("rejected update wrote %d audit events", audits-auditsBefore)
	}
}

// TestRunnerProfileUpdateStaleSnapshotAttemptLimit changes the profile after
// every attempt read, so each rejected snapshot is stale. The update gives up
// after the three attempts of the contract with failed_precondition, and does
// not write an audit event.
func TestRunnerProfileUpdateStaleSnapshotAttemptLimit(t *testing.T) {
	t.Parallel()
	hook := &profileReadHook{}
	w := newRevalidationWorld(t, hook)
	id := createBaselineProfile(t, w)
	_, auditsBefore := profileState(t, w)

	owner := w.env.User(w.org.Owner)
	var concurrent atomic.Int32
	hook.arm(w.org.Admin, func(read int) {
		// Each failed attempt reads the profile twice: the snapshot, and the
		// check that the snapshot is still current.
		if read%2 == 0 {
			return
		}
		n := concurrent.Add(1)
		if _, err := updateProfileCall(t.Context(), owner, w.org.ID, id, &sandrunv1.RunnerProfile{WarmCount: n}, "warm_count"); err != nil {
			t.Errorf("concurrent update %d: %v", n, err)
		}
	})

	_, err := updateProfileCall(t.Context(), w.env.User(w.org.Admin), w.org.ID, id,
		&sandrunv1.RunnerProfile{GuestOs: sandrunv1.GuestOs_GUEST_OS_MACOS}, "guest_os")
	wantCode(t, "update with a stale snapshot in every attempt", err, connect.CodeFailedPrecondition)
	if got := concurrent.Load(); got != 3 {
		t.Fatalf("concurrent updates %d, want one per attempt (3)", got)
	}
	if _, audits := profileState(t, w); audits != auditsBefore+3 {
		t.Fatalf("audit events %d -> %d, want only the three concurrent updates' events", auditsBefore, audits)
	}
}
