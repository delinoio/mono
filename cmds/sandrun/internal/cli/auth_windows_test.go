// SPDX-License-Identifier: Apache-2.0

//go:build windows

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/go/sandrun"
)

// holdStoreLock takes the cross-process store lock the way another CLI
// process does and returns a function that releases it. The release unlocks
// and closes the lock file exactly once, however many callers (the test body,
// a timer callback or the cleanup) call it and whether they run at the same
// time or not. Closing the file twice could close a handle that the system
// reused for another file.
func holdStoreLock(t *testing.T, dir string) (release func()) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, credstore.LockFileName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped))
	if err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, new(windows.Overlapped))
			_ = f.Close()
		})
	}
	t.Cleanup(release)
	return release
}

// refreshRun is a token source call that runs in its own goroutine, so the
// test can act while the call waits on the store lock.
type refreshRun struct {
	// finished closes after token and err are set.
	finished chan struct{}
	token    string
	err      error
}

// startRefresh calls source in a goroutine. The cleanup cancels ctx and joins
// the goroutine, so the call never outlives the test or its store directory.
// Call startRefresh after holdStoreLock: cleanups run last-in first-out, so
// the join comes before the release.
func startRefresh(t *testing.T, ctx context.Context, cancel context.CancelFunc, source sandrun.TokenSource) *refreshRun {
	t.Helper()
	r := &refreshRun{finished: make(chan struct{})}
	t.Cleanup(func() {
		cancel()
		<-r.finished
	})
	go func() {
		defer close(r.finished)
		r.token, r.err = source(ctx)
	}()
	return r
}

func (r *refreshRun) isFinished() bool {
	select {
	case <-r.finished:
		return true
	default:
		return false
	}
}

// awaitContention waits until the refresh made a failed attempt on the held
// store lock. It returns an error when the refresh finishes without such an
// attempt, which is what a refresh that ran after the release does, or when
// ctx ends first.
func awaitContention(ctx context.Context, contended <-chan struct{}, r *refreshRun) error {
	select {
	case <-contended:
		return nil
	case <-r.finished:
		return errors.New("the refresh finished without a failed attempt on the held store lock")
	case <-ctx.Done():
		return fmt.Errorf("no failed attempt on the held store lock: %w", ctx.Err())
	}
}

func TestHoldStoreLockReleaseRunsOnce(t *testing.T) {
	dir := t.TempDir()
	release := holdStoreLock(t, dir)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release()
		}()
	}
	wg.Wait()
	release()

	if err := (credstore.Store{Dir: dir}).WithLock(func() error { return nil }); err != nil {
		t.Fatalf("the store lock is still held after the release: %v", err)
	}
}

func TestTokenSourceReturnsCallerDeadlineWhileStoreLockHeld(t *testing.T) {
	f := newRotationFixture(t, func(*rotationFixture, string, int) string { return tokenResponse("jwt", "rt-1", 3600) })
	source := f.source(io.Discard)
	holdStoreLock(t, f.store.Dir)

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := source(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want the caller deadline", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("returned after %v, want about the caller deadline", elapsed)
	}
	f.assertCalls()
}

func TestTokenSourceRefreshesWhenStoreLockReleasesInTime(t *testing.T) {
	f := newRotationFixture(t, func(*rotationFixture, string, int) string { return tokenResponse("jwt", "rt-1", 3600) })
	source := f.source(io.Discard)
	contended, stop := credstore.ObserveLockContention(f.store.Dir)
	t.Cleanup(stop)
	release := holdStoreLock(t, f.store.Dir)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r := startRefresh(t, ctx, cancel, source)
	if err := awaitContention(ctx, contended, r); err != nil {
		t.Fatal(err)
	}
	if r.isFinished() {
		t.Fatal("the refresh finished while the holder owned the store lock")
	}
	f.assertCalls()
	release()

	<-r.finished
	if r.err != nil || r.token != "jwt" {
		t.Fatalf("access token = %q, error = %v, want jwt", r.token, r.err)
	}
	f.assertCalls("rt-0")
	f.assertStored("rt-1", "jwt")
}

// TestTokenSourceRefreshAfterStoreLockReleaseIsNotContended is the control of
// TestTokenSourceRefreshesWhenStoreLockReleasesInTime: a holder that releases
// the lock before the refresh starts must not satisfy the contention
// assertion, although the refresh still succeeds.
func TestTokenSourceRefreshAfterStoreLockReleaseIsNotContended(t *testing.T) {
	f := newRotationFixture(t, func(*rotationFixture, string, int) string { return tokenResponse("jwt", "rt-1", 3600) })
	source := f.source(io.Discard)
	contended, stop := credstore.ObserveLockContention(f.store.Dir)
	t.Cleanup(stop)
	release := holdStoreLock(t, f.store.Dir)
	release()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r := startRefresh(t, ctx, cancel, source)
	if err := awaitContention(ctx, contended, r); err == nil {
		t.Fatal("a refresh after the release satisfied the contention assertion")
	}
	<-r.finished
	if r.err != nil || r.token != "jwt" {
		t.Fatalf("access token = %q, error = %v, want jwt", r.token, r.err)
	}
	f.assertCalls("rt-0")
	f.assertStored("rt-1", "jwt")
}
