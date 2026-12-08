// SPDX-License-Identifier: Apache-2.0

//go:build windows

package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/internal/credstore"
)

// holdStoreLock takes the cross-process store lock the way another CLI
// process does and returns a function that releases it.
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
	released := false
	release = func() {
		if released {
			return
		}
		released = true
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, new(windows.Overlapped))
		_ = f.Close()
	}
	t.Cleanup(release)
	return release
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
	release := holdStoreLock(t, f.store.Dir)
	time.AfterFunc(200*time.Millisecond, release)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if got, err := source(ctx); err != nil || got != "jwt" {
		t.Fatalf("access token = %q, error = %v, want jwt", got, err)
	}
	f.assertCalls("rt-0")
	f.assertStored("rt-1", "jwt")
}

func TestSDKSetupReturnsCancellationWhileStoreLockHeld(t *testing.T) {
	f := newRotationFixture(t, func(*rotationFixture, string, int) string { return tokenResponse("jwt", "rt-1", 3600) })
	a := f.app(io.Discard)
	tr := &countingTransport{}
	a.env.HTTPClient = &http.Client{Transport: tr}
	holdStoreLock(t, f.store.Dir)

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
	f.assertCalls()
}

func TestSDKSetupReturnsDeadlineWhileStoreLockHeld(t *testing.T) {
	f := newRotationFixture(t, func(*rotationFixture, string, int) string { return tokenResponse("jwt", "rt-1", 3600) })
	a := f.app(io.Discard)
	tr := &countingTransport{}
	a.env.HTTPClient = &http.Client{Transport: tr}
	holdStoreLock(t, f.store.Dir)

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
	f.assertCalls()
}

func TestSDKSetupAlreadyCanceledDoesNotWaitForStoreLock(t *testing.T) {
	f := newRotationFixture(t, func(*rotationFixture, string, int) string { return tokenResponse("jwt", "rt-1", 3600) })
	a := f.app(io.Discard)
	holdStoreLock(t, f.store.Dir)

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
	f.assertCalls()
}

func TestSDKSetupLoadsCredentialsWhenStoreLockReleasesInTime(t *testing.T) {
	f := newRotationFixture(t, func(*rotationFixture, string, int) string { return tokenResponse("jwt", "rt-1", 3600) })
	a := f.app(io.Discard)
	release := holdStoreLock(t, f.store.Dir)
	time.AfterFunc(200*time.Millisecond, release)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a.ctx = ctx
	if c, err := a.sdk(); err != nil || c == nil {
		t.Fatalf("sdk() = %v, %v, want a client after the lock releases", c, err)
	}
	if a.tokens == nil {
		t.Fatal("the client has no Logto token source")
	}
}

func TestSDKSetupWithAPIKeyIgnoresHeldStoreLock(t *testing.T) {
	f := newRotationFixture(t, func(*rotationFixture, string, int) string { return tokenResponse("jwt", "rt-1", 3600) })
	a := f.app(io.Discard)
	lookup := a.env.LookupEnv
	a.env.LookupEnv = func(k string) (string, bool) {
		if k == EnvAPIKey {
			return "sk-test", true
		}
		return lookup(k)
	}
	holdStoreLock(t, f.store.Dir)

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
