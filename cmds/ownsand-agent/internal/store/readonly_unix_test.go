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

// A snapshot disk that was copied from a read-only directory keeps the
// read-only mode, and deleting the snapshot must still work.
func TestDeleteSnapshotRemovesReadOnlyContent(t *testing.T) {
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
