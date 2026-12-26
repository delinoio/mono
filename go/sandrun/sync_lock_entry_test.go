// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestSyncTreatsDanglingSymlinkAsLock(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	ctx := context.Background()
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	params := SyncParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
		LocalDir: newRepo(t, map[string]string{"a.txt": "a"}, nil, ""),
	}

	lock := ds.GetWorkspacePath() + lockSuffix
	target := filepath.Join(t.TempDir(), "missing")
	if err := os.Symlink(target, lock); err != nil {
		t.Fatal(err)
	}
	_, err := c.Sync(ctx, params)
	if !errors.Is(err, ErrSyncLocked) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("sync with a dangling lock link = %v, want ErrSyncLocked", err)
	}
	if got, err := os.Readlink(lock); err != nil || got != target {
		t.Fatalf("lock link = %q, %v, want %q", got, err, target)
	}
	if got := srv.Calls(writeProc); got != 0 {
		t.Fatalf("locked sync made %d write calls", got)
	}

	// Force removes the link itself and takes the lock.
	params.Force = true
	if _, err := c.Sync(ctx, params); err != nil {
		t.Fatalf("forced sync = %v", err)
	}
	if _, err := os.Lstat(lock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock after a forced sync: %v", err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("forced sync created the link target: %v", err)
	}
}

func TestSyncLockCreationFailureWithoutEntryIsInternal(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	params := SyncParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
		LocalDir: newRepo(t, map[string]string{"a.txt": "a"}, nil, ""),
	}

	// The lock is a sibling of the workspace, so a read-only parent makes
	// mkdir fail while nothing occupies the lock path.
	parent := filepath.Dir(ds.GetWorkspacePath())
	if err := os.Chmod(parent, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
	if probe, err := os.CreateTemp(parent, "probe"); err == nil {
		probe.Close()
		t.Skip("this user can write to a read-only directory")
	}

	_, err := c.Sync(context.Background(), params)
	if errors.Is(err, ErrSyncLocked) || connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("sync without a creatable lock = %v, want an internal error", err)
	}
}
