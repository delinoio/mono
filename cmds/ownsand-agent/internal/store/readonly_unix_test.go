// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// requirePlainRemovalBlockedByReadOnlyDir skips the test unless the execution
// identity cannot delete entries of a mode 0555 directory. A privileged
// identity (root, CAP_DAC_OVERRIDE) or a filesystem that ignores modes can
// delete them, so the fixture would not need permission repair and the test
// could pass without exercising it. The probe is a separate, equivalent
// directory, so the fixture itself stays untouched.
func requirePlainRemovalBlockedByReadOnlyDir(t *testing.T) {
	t.Helper()
	probe := filepath.Join(t.TempDir(), "probe")
	if err := os.MkdirAll(probe, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(probe, "f"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(probe, 0o555); err != nil {
		t.Fatal(err)
	}
	// Restore the mode so the temporary directory cleanup can remove it.
	t.Cleanup(func() { os.Chmod(probe, 0o755) })
	err := os.RemoveAll(probe)
	if err == nil {
		t.Skip("execution identity can remove entries of a mode 0555 directory")
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("probe os.RemoveAll failed with a non-permission error: %v", err)
	}
}

// A snapshot disk that was copied from a read-only directory keeps the
// read-only mode, and deleting the snapshot must still work.
func TestDeleteSnapshotRemovesReadOnlyContent(t *testing.T) {
	requirePlainRemovalBlockedByReadOnlyDir(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSnapshot("snap", map[string]string{"id": "snap"}); err != nil {
		t.Fatal(err)
	}
	dir, err := s.SnapshotDir("snap")
	if err != nil {
		t.Fatal(err)
	}
	ro := filepath.Join(dir, "content", "disk", "ro")
	if err := os.MkdirAll(ro, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ro, "f"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(ro, 0o755) })
	if err := s.DeleteSnapshot("snap"); err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("snapshot directory still exists: %v", err)
	}
}
