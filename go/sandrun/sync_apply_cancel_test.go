// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// isApplyRequest reports whether req is the sync apply command. Only apply
// receives both the workspace and the archive path.
func isApplyRequest(req *sandrunv1.ExecDevSessionRequest) bool {
	env := req.GetEnv()
	return env[guestEnvWorkspace] != "" && env[guestEnvArchive] != ""
}

// A caller that cancels in the Applying progress callback stops sync before
// the apply exec is dispatched. Sync must release the lock and the inputs
// instead of attaching to an exec that never started.
func TestSyncCancelInApplyingCallbackStopsBeforeApply(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	params := SyncParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
		LocalDir: newRepo(t, map[string]string{"a.txt": "payload"}, nil, ""),
	}
	var applies atomic.Int32
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		if isApplyRequest(req) {
			applies.Add(1)
		}
	}
	attachProc := sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	canceled := params
	var phases []TransferPhase
	canceled.Progress = func(p TransferProgress) {
		phases = append(phases, p.Phase)
		if p.Phase == TransferApplying {
			cancel()
		}
	}
	res, err := c.Sync(ctx, canceled)
	if res != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("sync = %+v, %v, want context.Canceled", res, err)
	}
	var streamErr *ExecStreamError
	if errors.As(err, &streamErr) {
		t.Errorf("sync returned the stream error of an exec that never started: %v", err)
	}
	if n := applies.Load(); n != 0 {
		t.Errorf("apply was dispatched %d times after the cancellation", n)
	}
	if n := srv.Calls(attachProc); n != 0 {
		t.Errorf("sync attached to an exec %d times, want none", n)
	}
	if slices.Contains(phases, TransferDone) {
		t.Errorf("sync reported completion: %v", phases)
	}

	// The deferred cleanup ran: no lock, manifest, pending list or temporary
	// input stays in the guest, and the workspace is unchanged. The created
	// record is the exception. A failed sync keeps it on purpose, as evidence
	// for the next sync.
	workspace := ds.GetWorkspacePath()
	parent, base := filepath.Dir(workspace), filepath.Base(workspace)
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != base+createdFilesSuffix && strings.HasPrefix(entry.Name(), base+".sandrun-sync") {
			t.Errorf("guest still holds %s after the canceled sync", entry.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(workspace, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a.txt stat = %v, want not exist", err)
	}

	// A later ordinary sync takes the lock again and publishes the files.
	next, err := c.Sync(t.Context(), params)
	if err != nil {
		t.Fatalf("sync after the canceled one: %v", err)
	}
	if next.Uploaded != 1 || readGuest(t, ds, "a.txt") != "payload" {
		t.Errorf("sync after the canceled one = %+v, guest a.txt = %q", next, readGuest(t, ds, "a.txt"))
	}
	if n := applies.Load(); n != 1 {
		t.Errorf("apply count after the later sync = %d, want 1", n)
	}
}

// A cancellation after the apply request reached the guest keeps the recovery
// behavior: when the SDK cannot learn the outcome of the exec, it keeps the
// lock, because the guest can still change the workspace.
func TestSyncCancelAfterApplyDispatchKeepsLock(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, tc := range []struct {
		name string
		// holdAdmission keeps the fake from admitting the apply until Sync
		// has returned.
		holdAdmission bool
	}{
		{name: "admission races the return"},
		{name: "admission after the return", holdAdmission: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			params := SyncParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
				LocalDir: newRepo(t, map[string]string{"a.txt": "payload"}, nil, ""),
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			callCtx, cancelCall := context.WithCancel(ctx)
			defer cancelCall()
			returned := make(chan struct{})
			var applyID atomic.Value
			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				if !isApplyRequest(req) {
					return
				}
				applyID.Store(req.GetExecId())
				cancelCall()
				if tc.holdAdmission {
					select {
					case <-returned:
					case <-ctx.Done():
					}
				}
			}
			// The SDK cannot learn the outcome of the exec.
			srv.Fail(sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure,
				connect.NewError(connect.CodeNotFound, errors.New("exec unknown")))

			res, err := c.Sync(callCtx, params)
			close(returned)
			var streamErr *ExecStreamError
			id, _ := applyID.Load().(string)
			if res != nil || id == "" || !errors.As(err, &streamErr) || !errors.Is(err, context.Canceled) || streamErr.ExecID != id {
				t.Fatalf("sync = %+v, %v, want the original cancellation for apply %q", res, err, id)
			}
			// Sync can return before the fake admits the apply, and an attach
			// to an exec that is not admitted fails. The apply command then
			// runs in the guest. Wait for it, so that the test directory is
			// not removed under it.
			waitAdmittedExec(ctx, t, srv, id)
			if result, err := c.AttachExec(ctx, AttachParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(), ExecID: id,
			}); err != nil || result.Kind != ExecResultExited {
				t.Fatalf("observe the apply = %+v, %v", result, err)
			}
			if _, err := os.Stat(ds.GetWorkspacePath() + lockSuffix); err != nil {
				t.Errorf("lock stat = %v, want the lock kept after the unknown outcome", err)
			}
			if _, err := c.Sync(ctx, params); !errors.Is(err, ErrSyncLocked) {
				t.Errorf("sync after the unknown outcome = %v, want ErrSyncLocked", err)
			}
		})
	}
}

// waitAdmittedExec blocks until the fake admitted the exec with id, or fails
// the test when ctx ends first.
func waitAdmittedExec(ctx context.Context, t *testing.T, srv *sandruntest.Server, id string) {
	t.Helper()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for !slices.ContainsFunc(srv.ExecRequests(), func(req *sandrunv1.ExecDevSessionRequest) bool {
		return req.GetExecId() == id
	}) {
		select {
		case <-ctx.Done():
			t.Fatalf("the fake did not admit exec %q: %v", id, ctx.Err())
		case <-ticker.C:
		}
	}
}
