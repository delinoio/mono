// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadFileMissing(t *testing.T) {
	_, err := os.ReadFile(filepath.Join(t.TempDir(), "missing.json"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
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

var errTestSharing = errors.New("test sharing violation")

func TestReplaceWithRetryRecoversWithLiveContext(t *testing.T) {
	failures := 3
	attempts := 0
	rename := func(string, string) error {
		attempts++
		if attempts <= failures {
			return errTestSharing
		}
		return nil
	}
	retriable := func(err error) bool { return errors.Is(err, errTestSharing) }
	if err := replaceWithRetry(t.Context(), "a", "b", rename, retriable, time.Millisecond, 10); err != nil {
		t.Fatalf("replace with a live context: %v", err)
	}
	if attempts != failures+1 {
		t.Fatalf("attempts = %d, want %d", attempts, failures+1)
	}
}

func TestReplaceWithRetryStopsWhenContextEndsDuringWait(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	attempts := 0
	rename := func(string, string) error {
		attempts++
		// The first failure starts a long wait; the cancellation ends it.
		go cancel()
		return errTestSharing
	}
	retriable := func(err error) bool { return errors.Is(err, errTestSharing) }
	start := time.Now()
	err := replaceWithRetry(ctx, "a", "b", rename, retriable, time.Hour, 10)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("replace error = %v, want context.Canceled", err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1: no rename may follow the cancellation", attempts)
	}
	if time.Since(start) > 30*time.Second {
		t.Fatal("the cancellation did not end the retry wait")
	}
}

func TestReplaceWithRetryChecksContextBeforeEveryAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rename := func(string, string) error {
		t.Fatal("rename ran on a canceled context")
		return nil
	}
	err := replaceWithRetry(ctx, "a", "b", rename, func(error) bool { return true }, time.Millisecond, 10)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("replace error = %v, want context.Canceled", err)
	}
}

func TestReplaceWithRetryReturnsNonRetriableAtOnceAndExhaustion(t *testing.T) {
	other := errors.New("other")
	attempts := 0
	err := replaceWithRetry(t.Context(), "a", "b", func(string, string) error { attempts++; return other }, func(error) bool { return false }, time.Millisecond, 10)
	if !errors.Is(err, other) || attempts != 1 {
		t.Fatalf("non-retriable: err=%v attempts=%d", err, attempts)
	}
	attempts = 0
	err = replaceWithRetry(t.Context(), "a", "b", func(string, string) error { attempts++; return errTestSharing }, func(error) bool { return true }, time.Millisecond, 3)
	if !errors.Is(err, errTestSharing) || attempts != 4 {
		t.Fatalf("exhausted: err=%v attempts=%d", err, attempts)
	}
}

func TestPublishSnapshotCanceledContextKeepsRecordStaged(t *testing.T) {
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
