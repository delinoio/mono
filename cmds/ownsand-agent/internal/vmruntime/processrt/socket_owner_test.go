// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const ownerTestID = "0192f4b6-7c3a-7def-8abc-000000000001"

// writeRawSocketRecord writes the socket-dir record of a sandbox directly, as
// a damaged or inconsistent record would look: recordSocketDir would also
// mark the directory.
func writeRawSocketRecord(t *testing.T, dir, socketDir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, socketDirFile), []byte(socketDir), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newOsbDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(t.TempDir(), socketDirPrefix)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestRecordSocketDirMarksOwner checks that the record of a socket directory
// also marks the directory with the sandbox that allocated it.
func TestRecordSocketDirMarksOwner(t *testing.T) {
	vmsDir := t.TempDir()
	dir := writeSandboxFiles(t, vmsDir, ownerTestID)
	socketDir := newOsbDir(t)
	if err := recordSocketDir(dir, socketDir); err != nil {
		t.Fatal(err)
	}
	marker, err := os.ReadFile(filepath.Join(socketDir, socketOwnerFile))
	if err != nil || string(marker) != ownerTestID {
		t.Fatalf("owner marker = %q, %v; want %q", marker, err, ownerTestID)
	}
}

// TestDeleteUntrackedRemovesOwnedSocketDirectoryRecursively checks that a
// socket directory that the sandbox allocated goes with all its content.
func TestDeleteUntrackedRemovesOwnedSocketDirectoryRecursively(t *testing.T) {
	vmsDir := t.TempDir()
	dir := writeSandboxFiles(t, vmsDir, ownerTestID)
	socketDir := newOsbDir(t)
	if err := recordSocketDir(dir, socketDir); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(socketDir, guestSocketName), "")
	if err := os.MkdirAll(filepath.Join(socketDir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(socketDir, "nested", "leftover"), "x")
	rt := newRuntimeWithVMsDir(t, vmsDir)
	if err := rt.Delete(context.Background(), ownerTestID); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, socketDir)
	mustNotExist(t, dir)
	if err := rt.Delete(context.Background(), ownerTestID); err != nil {
		t.Fatalf("idempotent Delete: %v", err)
	}
}

// TestDeleteUntrackedKeepsSocketDirectoryTheSandboxDoesNotOwn checks that a
// record that names an osb- directory of someone else never makes Delete
// remove that directory, while the sandbox directory is still removed.
func TestDeleteUntrackedKeepsSocketDirectoryTheSandboxDoesNotOwn(t *testing.T) {
	const otherID = "0192f4b6-7c3a-7def-8abc-000000000002"
	cases := []struct {
		name  string
		setup func(t *testing.T, socketDir string)
	}{
		{"no marker with other data", func(t *testing.T, socketDir string) {
			writeFile(t, filepath.Join(socketDir, "precious"), "data")
		}},
		{"no marker with socket and other data", func(t *testing.T, socketDir string) {
			writeFile(t, filepath.Join(socketDir, guestSocketName), "")
			writeFile(t, filepath.Join(socketDir, "precious"), "data")
		}},
		{"marker of another sandbox", func(t *testing.T, socketDir string) {
			writeFile(t, filepath.Join(socketDir, socketOwnerFile), otherID)
			writeFile(t, filepath.Join(socketDir, guestSocketName), "")
			writeFile(t, filepath.Join(socketDir, "precious"), "data")
		}},
		{"marker that extends the sandbox ID", func(t *testing.T, socketDir string) {
			writeFile(t, filepath.Join(socketDir, socketOwnerFile), ownerTestID+"0")
			writeFile(t, filepath.Join(socketDir, "precious"), "data")
		}},
		{"marker that is a directory", func(t *testing.T, socketDir string) {
			if err := os.Mkdir(filepath.Join(socketDir, socketOwnerFile), 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(socketDir, "precious"), "data")
		}},
		{"marker that is a symbolic link to the sandbox ID", func(t *testing.T, socketDir string) {
			target := filepath.Join(t.TempDir(), "id")
			writeFile(t, target, ownerTestID)
			if err := os.Symlink(target, filepath.Join(socketDir, socketOwnerFile)); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(socketDir, "precious"), "data")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vmsDir := t.TempDir()
			dir := writeSandboxFiles(t, vmsDir, ownerTestID)
			socketDir := newOsbDir(t)
			tc.setup(t, socketDir)
			writeRawSocketRecord(t, dir, socketDir)
			rt := newRuntimeWithVMsDir(t, vmsDir)
			if err := rt.Delete(context.Background(), ownerTestID); err != nil {
				t.Fatal(err)
			}
			mustExist(t, filepath.Join(socketDir, "precious"))
			mustNotExist(t, dir)
		})
	}
}

// TestDeleteUntrackedKeepsSymbolicLinkAsSocketDirectory checks that a record
// that names a symbolic link is neither followed nor removed.
func TestDeleteUntrackedKeepsSymbolicLinkAsSocketDirectory(t *testing.T) {
	vmsDir := t.TempDir()
	dir := writeSandboxFiles(t, vmsDir, ownerTestID)
	target := t.TempDir()
	// The target holds the sandbox's own marker, so only the link check
	// can keep it.
	writeFile(t, filepath.Join(target, socketOwnerFile), ownerTestID)
	writeFile(t, filepath.Join(target, "precious"), "data")
	link := filepath.Join(t.TempDir(), socketDirPrefix+"link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	writeRawSocketRecord(t, dir, link)
	rt := newRuntimeWithVMsDir(t, vmsDir)
	if err := rt.Delete(context.Background(), ownerTestID); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(target, "precious"))
	mustExist(t, filepath.Join(target, socketOwnerFile))
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("symbolic link after Delete: %v; want it kept", err)
	}
	mustNotExist(t, dir)
}

// TestDeleteUntrackedRemovesLegacySocketDirectory checks the directories of
// an earlier agent version, which have no owner marker: the helper socket and
// the then empty directory go, and nothing else.
func TestDeleteUntrackedRemovesLegacySocketDirectory(t *testing.T) {
	t.Run("only the helper socket", func(t *testing.T) {
		vmsDir := t.TempDir()
		dir := writeSandboxFiles(t, vmsDir, ownerTestID)
		socketDir := newOsbDir(t)
		writeFile(t, filepath.Join(socketDir, guestSocketName), "")
		writeRawSocketRecord(t, dir, socketDir)
		rt := newRuntimeWithVMsDir(t, vmsDir)
		if err := rt.Delete(context.Background(), ownerTestID); err != nil {
			t.Fatal(err)
		}
		mustNotExist(t, socketDir)
		mustNotExist(t, dir)
	})
	t.Run("empty", func(t *testing.T) {
		vmsDir := t.TempDir()
		dir := writeSandboxFiles(t, vmsDir, ownerTestID)
		socketDir := newOsbDir(t)
		writeRawSocketRecord(t, dir, socketDir)
		rt := newRuntimeWithVMsDir(t, vmsDir)
		if err := rt.Delete(context.Background(), ownerTestID); err != nil {
			t.Fatal(err)
		}
		mustNotExist(t, socketDir)
		mustNotExist(t, dir)
	})
	t.Run("removal failure keeps the record", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("socket directory removal must run without root privileges")
		}
		vmsDir := t.TempDir()
		dir := writeSandboxFiles(t, vmsDir, ownerTestID)
		socketDir := newOsbDir(t)
		writeFile(t, filepath.Join(socketDir, guestSocketName), "")
		writeRawSocketRecord(t, dir, socketDir)
		if err := os.Chmod(socketDir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(socketDir, 0o700) })
		rt := newRuntimeWithVMsDir(t, vmsDir)
		if err := rt.Delete(context.Background(), ownerTestID); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("Delete = %v; want a permission error", err)
		}
		mustExist(t, filepath.Join(dir, socketDirFile))
		if err := os.Chmod(socketDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := rt.Delete(context.Background(), ownerTestID); err != nil {
			t.Fatalf("Delete after restoring access: %v", err)
		}
		mustNotExist(t, socketDir)
		mustNotExist(t, dir)
	})
}

// TestDeleteUntrackedRetainsRecordWhenOwnerMarkerIsUnreadable checks that a
// marker that cannot be read, so ownership cannot be told, is an error that
// keeps the sandbox directory and the socket directory for a retry.
func TestDeleteUntrackedRetainsRecordWhenOwnerMarkerIsUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("marker read must run without root privileges")
	}
	vmsDir := t.TempDir()
	dir := writeSandboxFiles(t, vmsDir, ownerTestID)
	socketDir := newOsbDir(t)
	if err := recordSocketDir(dir, socketDir); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(socketDir, socketOwnerFile)
	if err := os.Chmod(marker, 0); err != nil {
		t.Fatal(err)
	}
	rt := newRuntimeWithVMsDir(t, vmsDir)
	if err := rt.Delete(context.Background(), ownerTestID); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Delete = %v; want a permission error", err)
	}
	mustExist(t, filepath.Join(dir, socketDirFile))
	mustExist(t, marker)
	if err := os.Chmod(marker, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rt.Delete(context.Background(), ownerTestID); err != nil {
		t.Fatalf("Delete after restoring access: %v", err)
	}
	mustNotExist(t, socketDir)
	mustNotExist(t, dir)
}

// TestDeleteUntrackedKeepsOwnerMarkerWhenRemovalFailsPartway checks that a
// failed recursive removal keeps the owner marker, so a retry still sees an
// owned directory and removes all of it instead of treating the leftover as a
// legacy directory that holds foreign entries.
func TestDeleteUntrackedKeepsOwnerMarkerWhenRemovalFailsPartway(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("removal must fail without root privileges")
	}
	vmsDir := t.TempDir()
	dir := writeSandboxFiles(t, vmsDir, ownerTestID)
	socketDir := newOsbDir(t)
	if err := recordSocketDir(dir, socketDir); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(socketDir, guestSocketName), "")
	nested := filepath.Join(socketDir, "nested")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(nested, "leftover"), "x")
	// A directory without write permission cannot lose its entries.
	if err := os.Chmod(nested, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(nested, 0o700) })
	rt := newRuntimeWithVMsDir(t, vmsDir)
	if err := rt.Delete(context.Background(), ownerTestID); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Delete = %v; want a permission error", err)
	}
	mustExist(t, filepath.Join(socketDir, socketOwnerFile))
	mustExist(t, filepath.Join(nested, "leftover"))
	mustExist(t, filepath.Join(dir, socketDirFile))
	if err := os.Chmod(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := rt.Delete(context.Background(), ownerTestID); err != nil {
		t.Fatalf("Delete after restoring access: %v", err)
	}
	mustNotExist(t, socketDir)
	mustNotExist(t, dir)
}
