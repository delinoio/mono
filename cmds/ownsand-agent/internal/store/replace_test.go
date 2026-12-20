// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestReadFileMissing(t *testing.T) {
	_, err := os.ReadFile(filepath.Join(t.TempDir(), "missing.json"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
}

// writeFileAtomicObserved runs the product options and reports the rename
// attempts, so the Windows fixtures can wait for a real failed rename. Where no
// rename error is transient, the first attempt is the only one.
func TestWriteFileAtomicObservedReportsTheRenameAttempt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	var attempts []int
	var errs []error
	if err := writeFileAtomicObserved(path, []byte("observed"), 0o600, func(attempt int, err error) {
		attempts = append(attempts, attempt)
		errs = append(errs, err)
	}); err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 1 || attempts[0] != 1 || errs[0] != nil {
		t.Fatalf("attempts = %v, errors = %v; want one successful attempt 1", attempts, errs)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "observed" {
		t.Fatalf("read %q, %v", got, err)
	}
}

func TestWriteFileAtomicReplacesContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	for _, content := range []string{"first", "second, longer than the first"} {
		if err := WriteFileAtomic(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != content {
			t.Fatalf("read %q, %v; want %q", got, err, content)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}

func TestPublishSnapshotCanceledContextKeepsRecordStaged(t *testing.T) {
	requireTrustedProcess(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "0190a000-0000-7000-8000-000000000001"
	if err := s.StageSnapshot(id, map[string]string{"k": "v"}); err != nil {
		t.Fatal(err)
	}
	dir, err := s.SnapshotDir(id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.PublishSnapshot(ctx, id); !errors.Is(err, context.Canceled) {
		t.Fatalf("publish on a canceled context = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(filepath.Join(dir, snapshotRecord)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the canceled publish promoted the record: %v", err)
	}
	if err := s.PublishSnapshot(t.Context(), id); err != nil {
		t.Fatalf("publish on a live context: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, snapshotRecord)); err != nil {
		t.Fatalf("the record is not promoted: %v", err)
	}
}
