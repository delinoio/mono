// SPDX-License-Identifier: Apache-2.0

//go:build windows

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/internal/credstore"
	ownsand "github.com/delinoio/mono/go/ownsand"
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
func startRefresh(t *testing.T, ctx context.Context, cancel context.CancelFunc, source func(context.Context) (string, error)) *refreshRun {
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
	f := newRotationFixture(t)
	source := f.source()
	holdStoreLock(t, f.st.Dir)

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
	if calls := f.l.refreshCalls(); len(calls) != 0 {
		t.Fatalf("refresh requests %v, want none", calls)
	}
}

func TestTokenSourceReturnsCancellationWhileStoreLockHeld(t *testing.T) {
	f := newRotationFixture(t)
	source := f.source()
	contended, stop := credstore.ObserveLockContention(f.st.Dir)
	t.Cleanup(stop)
	holdStoreLock(t, f.st.Dir)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := startRefresh(t, ctx, cancel, source)
	if err := awaitContention(ctx, contended, r); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-r.finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh did not return after the cancellation while the store lock was held")
	}
	if !errors.Is(r.err, context.Canceled) {
		t.Fatalf("got %v, want the cancellation", r.err)
	}
	if calls := f.l.refreshCalls(); len(calls) != 0 {
		t.Fatalf("refresh requests %v, want none after the cancellation", calls)
	}
}

func TestTokenSourceRefreshesWhenStoreLockReleasesInTime(t *testing.T) {
	f := newRotationFixture(t)
	source := f.source()
	contended, stop := credstore.ObserveLockContention(f.st.Dir)
	t.Cleanup(stop)
	release := holdStoreLock(t, f.st.Dir)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r := startRefresh(t, ctx, cancel, source)
	if err := awaitContention(ctx, contended, r); err != nil {
		t.Fatal(err)
	}
	if r.isFinished() {
		t.Fatal("the refresh finished while the holder owned the store lock")
	}
	if calls := f.l.refreshCalls(); len(calls) != 0 {
		t.Fatalf("refresh requests %v while the lock was held, want none", calls)
	}
	release()

	<-r.finished
	if r.err != nil || r.token != "jwt-1" {
		t.Fatalf("access token = %q, error = %v, want jwt-1", r.token, r.err)
	}
	if calls := f.l.refreshCalls(); !slices.Equal(calls, []string{"rt-0"}) {
		t.Fatalf("refresh requests %v, want one with rt-0", calls)
	}
	if got := f.stored(); got.RefreshToken != "rt-1" || got.AccessToken != "jwt-1" {
		t.Fatalf("stored tokens = %q, %q, want rt-1 and jwt-1", got.RefreshToken, got.AccessToken)
	}
}

func TestSDKSetupReturnsCancellationWhileStoreLockHeld(t *testing.T) {
	f := newRotationFixture(t)
	a := f.app(time.Second, time.Millisecond, io.Discard)
	tr := &countingTransport{}
	a.env.HTTPClient = &http.Client{Transport: tr}
	holdStoreLock(t, f.st.Dir)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	time.AfterFunc(200*time.Millisecond, cancel)
	a.ctx = ctx
	start := time.Now()
	c, err := a.sdk()
	if !errors.Is(err, context.Canceled) || c != nil {
		t.Fatalf("sdk() = %v, %v, want a nil client and the cancellation", c, err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("returned after %v, want about the cancellation", elapsed)
	}
	tr.assertNoRequests(t)
}

func TestSDKSetupReturnsDeadlineWhileStoreLockHeld(t *testing.T) {
	f := newRotationFixture(t)
	a := f.app(time.Second, time.Millisecond, io.Discard)
	tr := &countingTransport{}
	a.env.HTTPClient = &http.Client{Transport: tr}
	holdStoreLock(t, f.st.Dir)

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	a.ctx = ctx
	start := time.Now()
	c, err := a.sdk()
	if !errors.Is(err, context.DeadlineExceeded) || c != nil {
		t.Fatalf("sdk() = %v, %v, want a nil client and the caller deadline", c, err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("returned after %v, want about the caller deadline", elapsed)
	}
	tr.assertNoRequests(t)
}

func TestSDKSetupAlreadyCanceledDoesNotWaitForStoreLock(t *testing.T) {
	f := newRotationFixture(t)
	a := f.app(time.Second, time.Millisecond, io.Discard)
	holdStoreLock(t, f.st.Dir)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a.ctx = ctx
	start := time.Now()
	if _, err := a.sdk(); !errors.Is(err, context.Canceled) {
		t.Fatalf("sdk() error = %v, want the cancellation", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("returned after %v, want no wait for the lock", elapsed)
	}
}

func TestSDKSetupLoadsCredentialsWhenStoreLockReleasesInTime(t *testing.T) {
	f := newRotationFixture(t)
	a := f.app(time.Second, time.Millisecond, io.Discard)
	release := holdStoreLock(t, f.st.Dir)
	time.AfterFunc(200*time.Millisecond, release)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a.ctx = ctx
	if c, err := a.sdk(); err != nil || c == nil {
		t.Fatalf("sdk() = %v, %v, want a client after the lock releases", c, err)
	}
}

func TestSDKSetupWithAPIKeyIgnoresHeldStoreLock(t *testing.T) {
	f := newRotationFixture(t)
	f.env[ownsand.EnvAPIKey] = "sk-test"
	a := f.app(time.Second, time.Millisecond, io.Discard)
	holdStoreLock(t, f.st.Dir)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a.ctx = ctx
	start := time.Now()
	if c, err := a.sdk(); err != nil || c == nil {
		t.Fatalf("sdk() = %v, %v, want a client without a credential read", c, err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("returned after %v, want no wait for the lock", elapsed)
	}
}
