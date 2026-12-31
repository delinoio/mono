// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/internal/fsutil"
)

// TestRestoreReachesGuestUnderOwnerMaskingUmask restores a sandbox from a
// snapshot while the agent umask removes owner write access, with the real
// guest helper inheriting that umask, and checks that the helper becomes
// ready. On macOS the helper socket is a file, and connect needs write access
// to it. It also checks the private socket directory and its removal.
func TestRestoreReachesGuestUnderOwnerMaskingUmask(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: the umask is process-wide.
	for _, mask := range []int{0o022, 0o277} {
		t.Run(fmt.Sprintf("umask%04o", mask), func(t *testing.T) {
			testRestoreReachesGuest(t, mask)
		})
	}
}

func testRestoreReachesGuest(t *testing.T, mask int) {
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })

	srcDir := filepath.Join(t.TempDir(), "source")
	restoredDir := filepath.Join(t.TempDir(), "restored")
	snapDir := filepath.Join(t.TempDir(), "snapshot")
	t.Cleanup(func() {
		for _, dir := range []string{srcDir, restoredDir, snapDir} {
			fsutil.RemoveAll(dir)
		}
	})
	rt := newRuntime(t)

	newID := func() string {
		t.Helper()
		id, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	// The bound keeps an unreachable helper from stalling the whole package.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	sourceID := newID()
	source, err := rt.Create(ctx, vmruntime.Spec{SandboxID: sourceID, Dir: srcDir, GuestOS: hostGuestOS, BaseImage: hostBaseImage})
	if err != nil {
		t.Fatalf("create the source sandbox: %v", err)
	}
	if _, err := rt.Snapshot(ctx, source, snapDir); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	syscall.Umask(mask)
	restoredID := newID()
	if _, err := rt.Create(ctx, vmruntime.Spec{
		SandboxID: restoredID, Dir: restoredDir, GuestOS: hostGuestOS, BaseImage: hostBaseImage,
		Snapshot: &vmruntime.SnapshotSource{SnapshotID: "snap", Dir: snapDir},
	}); err != nil {
		t.Fatalf("restore: %v", err)
	}

	// Linux uses an abstract socket, which has no directory and no file.
	var socketDir string
	recorded, err := os.ReadFile(filepath.Join(restoredDir, socketDirFile))
	switch {
	case err == nil:
		socketDir = strings.TrimSpace(string(recorded))
		info, err := os.Lstat(socketDir)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o700 {
			t.Errorf("socket directory has mode %o, want 700", got)
		}
		socket, err := os.Lstat(filepath.Join(socketDir, "g.sock"))
		if err != nil {
			t.Fatal(err)
		}
		if got := socket.Mode().Perm(); got&0o600 != 0o600 {
			t.Errorf("socket has mode %o, want owner read and write access", got)
		}
		t.Logf("socket directory mode %o, socket mode %o", info.Mode().Perm(), socket.Mode().Perm())
	case !os.IsNotExist(err):
		t.Fatal(err)
	}

	for _, id := range []string{restoredID, sourceID} {
		if err := rt.Delete(ctx, id); err != nil {
			t.Fatalf("Delete %s: %v", id, err)
		}
	}
	if socketDir != "" {
		if _, err := os.Lstat(socketDir); !os.IsNotExist(err) {
			t.Errorf("socket directory remains after Delete: %v", err)
		}
	}
}
