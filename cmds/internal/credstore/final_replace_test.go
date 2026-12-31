// SPDX-License-Identifier: Apache-2.0

package credstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/atomicfile"
)

// A stalled final replacement must end Store.Update at the caller deadline,
// release the store lock, and let a newer generation publish without the old
// replacement overwriting it after release.
func TestUpdateEndsAStalledReplacementAndPreventsStaleOverwrite(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the atomicfile replacement hook.
	s := Store{Dir: t.TempDir()}
	if err := s.Save([]byte("old")); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseFn)
	staleDone := make(chan error, 1)
	var calls atomic.Int32
	restore := atomicfile.SetReplaceContextForTest(func(ctx context.Context, src, dst string, timeout time.Duration) error {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			err := os.Rename(src, dst)
			staleDone <- err
			return err
		}
		return os.Rename(src, dst)
	})
	t.Cleanup(restore)

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		done <- s.Update(ctx, time.Now().Add(2*time.Second), func([]byte, bool) ([]byte, bool, error) {
			return []byte("stale"), true, nil
		})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("stalled credential replacement did not start")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Update error = %v, want context deadline exceeded", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("Update took %s, want it to end near the deadline", elapsed)
		}
	case <-time.After(time.Second):
		releaseFn()
		t.Fatal("Update kept waiting for the stalled credential replacement")
	}
	unlock, err := s.lockUntil(t.Context(), time.Now().Add(time.Second))
	if err != nil {
		t.Fatalf("store lock stayed held after a stalled replacement: %v", err)
	}
	unlock()
	got, err := os.ReadFile(s.Path())
	if err != nil || string(got) != "old" {
		t.Fatalf("stored credential = %q, error %v, want unchanged old", got, err)
	}

	newer := make(chan error, 1)
	go func() {
		newer <- s.Update(t.Context(), time.Now().Add(5*time.Second), func([]byte, bool) ([]byte, bool, error) {
			return []byte("new"), true, nil
		})
	}()
	select {
	case err := <-newer:
		if err != nil {
			t.Fatalf("newer generation: %v", err)
		}
	case <-time.After(2 * time.Second):
		releaseFn()
		t.Fatal("newer generation waited for the stalled credential replacement")
	}
	got, err = os.ReadFile(s.Path())
	if err != nil || string(got) != "new" {
		t.Fatalf("stored credential after newer generation = %q, error %v, want new", got, err)
	}

	releaseFn()
	select {
	case err := <-staleDone:
		if err == nil {
			t.Fatal("stalled replacement committed stale content after its deadline")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stalled replacement did not finish after release")
	}
	got, err = os.ReadFile(s.Path())
	if err != nil || string(got) != "new" {
		t.Fatalf("stored credential after stale replacement = %q, error %v, want new", got, err)
	}
}

// An abandoned credential stage is removed under the store lock, while a
// stage belonging to an active lock holder is left untouched.
func TestUpdateRecoversAbandonedCredentialStageWithoutRemovingActiveStage(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	if err := s.Save([]byte("old")); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(s.Dir, credentialStagePrefix+"orphan")
	live := filepath.Join(s.Dir, credentialStagePrefix+"live")
	for _, item := range []struct {
		path    string
		content string
	}{{orphan, "secret-orphan"}, {live, "secret-live"}} {
		if err := os.WriteFile(item.path, []byte(item.content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	unlock, err := s.lock()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	err = s.Update(ctx, time.Time{}, func([]byte, bool) ([]byte, bool, error) {
		return []byte("new"), true, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, ErrLockTimeout) {
		unlock()
		t.Fatalf("Update while another process holds the store lock = %v, want a deadline error", err)
	}
	for _, path := range []string{orphan, live} {
		if _, statErr := os.Stat(path); statErr != nil {
			unlock()
			t.Fatalf("active stage %q was removed while the store lock was held: %v", filepath.Base(path), statErr)
		}
	}
	unlock()

	if err := s.Update(t.Context(), time.Now().Add(5*time.Second), func([]byte, bool) ([]byte, bool, error) {
		return []byte("new"), true, nil
	}); err != nil {
		t.Fatalf("Update after lock release: %v", err)
	}
	for _, path := range []string{orphan, live} {
		if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("abandoned stage %q remained after recovery: %v", filepath.Base(path), statErr)
		}
	}
	got, err := os.ReadFile(s.Path())
	if err != nil || string(got) != "new" {
		t.Fatalf("stored credential = %q, error %v, want new", got, err)
	}
}
