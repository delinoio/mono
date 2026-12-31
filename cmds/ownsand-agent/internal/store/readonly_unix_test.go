// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
	t.Parallel()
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

// A record entry that exists but cannot be followed, such as a dangling
// symbolic link, is not an absent record. LoadSnapshots must fail and must not
// hand the directory to handleIncomplete, which deletes the snapshot content.
func TestLoadSnapshotsPreservesDirectoryWithDanglingRecordLink(t *testing.T) {
	t.Parallel()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := s.Path(SnapshotsDir, "snap")
	content := filepath.Join(dir, "content", "disk")
	if err := os.MkdirAll(filepath.Dir(content), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(content, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, snapshotRecord)
	if err := os.Symlink(filepath.Join(dir, "missing-target.json"), record); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	var incomplete []string
	err = s.LoadSnapshots(func([]byte) error {
		t.Error("decode called for an unreadable record")
		return nil
	}, func(path string) { incomplete = append(incomplete, path) }, func(string, error) {})
	if err == nil {
		t.Fatal("LoadSnapshots accepted a record entry that cannot be read")
	}
	if !strings.Contains(err.Error(), "snap") {
		t.Fatalf("error %q does not name the snapshot", err)
	}
	if len(incomplete) != 0 {
		t.Fatalf("handleIncomplete called for %v", incomplete)
	}
	if got, err := os.ReadFile(content); err != nil || string(got) != "payload" {
		t.Fatalf("snapshot content = %q, %v; want it intact", got, err)
	}
	if _, err := os.Lstat(record); err != nil {
		t.Fatalf("record entry: %v; want it kept", err)
	}
}

// A snapshot directory with no record entry at all stays incomplete.
func TestLoadSnapshotsHandsAbsentRecordToCleanup(t *testing.T) {
	t.Parallel()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := s.Path(SnapshotsDir, "snap")
	if err := os.MkdirAll(filepath.Join(dir, "content"), 0o700); err != nil {
		t.Fatal(err)
	}
	var incomplete []string
	err = s.LoadSnapshots(func([]byte) error {
		t.Error("decode called without a record")
		return nil
	}, func(path string) { incomplete = append(incomplete, path) }, func(string, error) {})
	if err != nil {
		t.Fatalf("LoadSnapshots: %v", err)
	}
	if len(incomplete) != 1 || incomplete[0] != dir {
		t.Fatalf("handleIncomplete calls = %v, want [%s]", incomplete, dir)
	}
}
