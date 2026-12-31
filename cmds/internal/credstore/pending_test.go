// SPDX-License-Identifier: Apache-2.0

package credstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpdateHonorsPassedDeadlineBeforeWrite(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	if err := s.Save([]byte("old")); err != nil {
		t.Fatal(err)
	}
	called := false
	err := s.Update(deadlineOnlyContext{Context: context.Background(), deadline: time.Now().Add(-time.Second)}, time.Now().Add(time.Hour), func([]byte, bool) ([]byte, bool, error) {
		called = true
		return []byte("new"), true, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || called {
		t.Fatalf("Update called %t, error %v, want the caller deadline before the callback", called, err)
	}
	got, err := s.Load(context.Background(), time.Time{})
	if err != nil || string(got) != "old" {
		t.Fatalf("stored content = %q, error %v, want old", got, err)
	}
}

func TestPendingPublicationsRejectsPendingNamedDirectory(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	name := pendingPrefix + "00000000000000000002-directory" + pendingSuffix
	if err := os.Mkdir(filepath.Join(s.Dir, name), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := s.PendingPublicationsUntil(t.Context(), time.Now().Add(time.Second))
	if err == nil || !strings.Contains(err.Error(), "not a regular file") || !strings.Contains(err.Error(), name) {
		t.Fatalf("pending scan error = %v, want a non-regular file error for %q", err, name)
	}
}

// A deferred staging file that another handle keeps open must not block
// ordinary writes, but RecoverStages must report it so logout cannot report
// complete cleanup.
func TestDeferredStageCleanupReportsIncompleteLogoutAndDoesNotBlockUpdate(t *testing.T) { //nolint:paralleltest // Replaces the abandoned-stage removal seam.
	s := Store{Dir: t.TempDir()}
	if err := s.Save([]byte("old")); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(s.Dir, credentialStagePrefix+"deferred")
	if err := os.WriteFile(stage, []byte("staged"), 0o600); err != nil {
		t.Fatal(err)
	}
	previous := removeAbandonedStageFn
	removeAbandonedStageFn = func(path string) (bool, error) {
		if path == stage {
			return false, nil
		}
		return previous(path)
	}
	restored := false
	restore := func() {
		if !restored {
			restored = true
			removeAbandonedStageFn = previous
		}
	}
	t.Cleanup(restore)

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := s.Update(ctx, time.Now().Add(2*time.Second), func([]byte, bool) ([]byte, bool, error) {
		return []byte("new"), true, nil
	}); err != nil {
		t.Fatalf("ordinary Update with deferred stage: %v", err)
	}
	if _, err := os.Stat(stage); err != nil {
		t.Fatalf("deferred stage disappeared before its handle closed: %v", err)
	}
	if err := s.RecoverStages(ctx, time.Now().Add(2*time.Second)); !errors.Is(err, errStageDeferred) {
		t.Fatalf("RecoverStages error = %v, want errStageDeferred", err)
	}
	restore()
	if err := s.RecoverStages(t.Context(), time.Now().Add(5*time.Second)); err != nil {
		t.Fatalf("RecoverStages after deferred handle closed: %v", err)
	}
	if _, err := os.Stat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deferred stage still present after recovery: %v", err)
	}
}

func TestPendingPublicationsUntilStopsAtDeadline(t *testing.T) { //nolint:paralleltest // Replaces the pending file read seam.
	s := Store{Dir: t.TempDir()}
	name := filepath.Join(s.Dir, pendingPrefix+"00000000000000000001-blocked"+pendingSuffix)
	if err := os.WriteFile(name, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	previous := readPendingFileFn
	readPendingFileFn = func(path string) ([]byte, error) {
		close(started)
		<-release
		return os.ReadFile(path)
	}
	t.Cleanup(func() {
		readPendingFileFn = previous
		close(release)
	})
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := s.PendingPublicationsUntil(deadlineOnlyContext{
			Context:  context.Background(),
			deadline: time.Now().Add(100 * time.Millisecond),
		}, time.Time{})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("pending file read did not start")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("pending scan error = %v, want the caller deadline", err)
		}
	case <-time.After(time.Second):
		t.Fatal("pending scan did not stop at its deadline")
	}
	if elapsed := time.Since(start); elapsed > 700*time.Millisecond {
		t.Fatalf("pending scan took %s, want it bounded by the 100ms deadline", elapsed)
	}
}
