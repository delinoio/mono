// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/internal/fsutil"
)

// TestSnapshotAndRestorePreserveModesUnderUmask captures a sandbox root that
// holds a read-only directory and a group-writable file, restores a second
// sandbox from the snapshot under a restrictive umask, and checks that every
// copy keeps the modes of the source. Deleting both sandboxes and the
// snapshot must still succeed for a user that is not root.
func TestSnapshotAndRestorePreserveModesUnderUmask(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	// Linux uses abstract sockets. macOS also creates a temporary socket
	// directory, whose creation is outside the snapshot copy, so the
	// owner-masking umasks cover it too.
	masks := []int{0o077, 0o277, 0o177}
	for _, mask := range masks {
		t.Run(fmt.Sprintf("umask%04o", mask), func(t *testing.T) {
			testSnapshotAndRestoreModes(t, mask)
		})
	}
}

func testSnapshotAndRestoreModes(t *testing.T, mask int) {
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })

	srcDir := longSandboxDir(t)
	restoredDir := longSandboxDir(t)
	snapDir := filepath.Join(t.TempDir(), "snapshot")
	// Registered before the runtime, so that it runs after the runtime
	// closed and killed the helpers: a failed test must not leave a
	// read-only tree that t.TempDir cannot remove.
	t.Cleanup(func() {
		for _, dir := range []string{srcDir, restoredDir, snapDir} {
			fsutil.RemoveAll(dir)
		}
	})
	rt := newRuntime(t)
	if mask != 0o077 {
		// Keep the guest helper's own state creation independent of the
		// umask under which the process runtime copies the disk.
		wrapper := filepath.Join(t.TempDir(), "guest")
		t.Setenv("OWNSAND_TEST_REAL_GUEST", guestBinary)
		if err := os.WriteFile(wrapper, []byte("#!/bin/sh\numask 077\nexec \"$OWNSAND_TEST_REAL_GUEST\" \"$@\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		rt.guestBinary = wrapper
	}

	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	v, err := rt.Create(context.Background(), vmruntime.Spec{SandboxID: id, Dir: srcDir, GuestOS: hostGuestOS, BaseImage: hostBaseImage})
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(srcDir, rootDir)
	if err := os.MkdirAll(filepath.Join(root, "ro", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]fs.FileMode{"ro/nested/f": 0o444, "ro/g": 0o770, "h": 0o664} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"ro/nested", "ro"} {
		if err := os.Chmod(filepath.Join(root, name), 0o555); err != nil {
			t.Fatal(err)
		}
	}
	requireModes := func(what, base string) {
		t.Helper()
		for _, problem := range checkSnapshotTree(base) {
			t.Errorf("%s: %s", what, problem)
		}
	}
	requireModes("source", root)

	syscall.Umask(mask)
	if _, err := rt.Snapshot(context.Background(), v, snapDir); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	requireModes("snapshot", filepath.Join(snapDir, diskDir))

	restoredID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Create(context.Background(), vmruntime.Spec{
		SandboxID: restoredID, Dir: restoredDir, GuestOS: hostGuestOS, BaseImage: hostBaseImage,
		Snapshot: &vmruntime.SnapshotSource{SnapshotID: "snap", Dir: snapDir},
	}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	requireModes("restored sandbox", filepath.Join(restoredDir, rootDir))

	for _, sandboxID := range []string{restoredID, id} {
		if err := rt.Delete(context.Background(), sandboxID); err != nil {
			t.Fatalf("Delete %s: %v", sandboxID, err)
		}
	}
	for _, dir := range []string{srcDir, restoredDir} {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Errorf("sandbox directory %s remains after Delete: %v", dir, err)
		}
	}
	if err := fsutil.RemoveAll(snapDir); err != nil {
		t.Fatalf("remove the snapshot: %v", err)
	}
}

// snapshotEntry is the expected type and permission of one path in the
// fixture tree. Permission bits alone cannot tell a regular file from a
// directory that carries the same bits, so the type is part of the contract.
type snapshotEntry struct {
	mode fs.FileMode
	dir  bool
}

// snapshotTree lists every path of the fixture tree below the sandbox root.
// A regular file holds its own relative path as content.
var snapshotTree = map[string]snapshotEntry{
	".":           {mode: 0o700, dir: true},
	"ro":          {mode: 0o555, dir: true},
	"ro/nested":   {mode: 0o555, dir: true},
	"ro/nested/f": {mode: 0o444},
	"ro/g":        {mode: 0o770},
	"h":           {mode: 0o664},
}

// checkSnapshotTree compares the tree below base with snapshotTree and returns
// one problem per mismatch. It checks the entry type before the permission
// bits and reads the content of a regular file only after both match, so a
// wrong type is reported as such even when its permission bits are right.
func checkSnapshotTree(base string) []string {
	names := make([]string, 0, len(snapshotTree))
	for name := range snapshotTree {
		names = append(names, name)
	}
	sort.Strings(names)
	var problems []string
	for _, name := range names {
		want := snapshotTree[name]
		path := filepath.Join(base, name)
		info, err := os.Lstat(path)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		wantType := "regular file"
		if want.dir {
			wantType = "directory"
		}
		if gotDir, gotRegular := info.IsDir(), info.Mode().IsRegular(); gotDir != want.dir || (!want.dir && !gotRegular) {
			problems = append(problems, fmt.Sprintf("%s is a %s, want a %s", name, describeFileType(info.Mode()), wantType))
			continue
		}
		if got := info.Mode().Perm(); got != want.mode {
			problems = append(problems, fmt.Sprintf("%s has mode %o, want %o", name, got, want.mode))
		}
		if !want.dir {
			content, err := os.ReadFile(path)
			if err != nil || string(content) != name {
				problems = append(problems, fmt.Sprintf("content of %s = %q, %v", name, content, err))
			}
		}
	}
	return problems
}

// describeFileType names the type bits of mode for a failure message.
func describeFileType(mode fs.FileMode) string {
	switch {
	case mode.IsDir():
		return "directory"
	case mode.IsRegular():
		return "regular file"
	case mode&fs.ModeSymlink != 0:
		return "symlink"
	default:
		return "special file (" + mode.Type().String() + ")"
	}
}
