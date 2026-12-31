// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package signin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/internal/credstore"
)

// holdPendingCredentialRead replaces the credential file of st with a named
// pipe so a credential read stays pending. waitPending returns after a reader
// is waiting on the pipe, and release lets the pending read finish and removes
// the pipe so a later command can read the credential file again.
func holdPendingCredentialRead(t *testing.T, st credstore.Store) (waitPending func(), release func()) {
	t.Helper()
	if err := syscall.Mkfifo(st.Path(), 0o600); err != nil {
		t.Fatal(err)
	}
	var writer *os.File
	var once sync.Once
	waitPending = func() {
		t.Helper()
		for stop := time.Now().Add(10 * time.Second); writer == nil; time.Sleep(time.Millisecond) {
			f, err := os.OpenFile(st.Path(), os.O_WRONLY|syscall.O_NONBLOCK, 0)
			if err == nil {
				writer = f
			} else if !errors.Is(err, syscall.ENXIO) || time.Now().After(stop) {
				t.Fatalf("no pending credential read: %v", err)
			}
		}
	}
	release = func() {
		once.Do(func() {
			if writer != nil {
				_, _ = writer.WriteString("{}")
				_ = writer.Close()
			}
			_ = os.Remove(st.Path())
		})
	}
	t.Cleanup(release)
	return waitPending, release
}

func TestPendingPublicationRecoveryEndsAPendingRead(t *testing.T) { //nolint:paralleltest // Uses a named pipe and timing.
	st := pendingTestStore(t)
	writePendingTestPublication(t, st, pendingPublication{
		Version:   pendingVersion,
		SessionID: "session-1",
		Record:    pendingTestRecord("session-1", ""),
	})
	waitPending, release := holdPendingCredentialRead(t, st)
	c := pendingTestClient(st)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.applyPendingLocked(ctx, st) }()
	waitPending()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("apply pending publications error = %v, want canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pending publication recovery still waits for the credential read")
	}
	requirePendingTestPublicationCount(t, st, 1)

	release()
	retry, retryCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer retryCancel()
	if err := c.applyPendingLocked(retry, st); err != nil {
		t.Fatalf("later pending publication recovery: %v", err)
	}
	requireNoPendingTestPublications(t, st)
}

// A pending scan that fails without a credential file still reports the
// incomplete logout and keeps the pending entry for a later retry.
func TestLogoutWithoutCredentialFileReportsPendingScanError(t *testing.T) { //nolint:paralleltest // Uses a named pipe and the process-wide keyring.
	st := pendingTestStore(t)
	blocked := filepath.Join(st.Dir, "pending-00000000000000000000-blocked.json")
	if err := syscall.Mkfifo(blocked, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(blocked) })
	c := pendingTestClient(st)

	revoked, err := c.Logout(t.Context())

	var incomplete *IncompleteLogoutError
	if revoked || !errors.As(err, &incomplete) || !strings.Contains(err.Error(), "pending credential publication") {
		t.Fatalf("logout: revoked %v, error %v, want an incomplete cleanup error", revoked, err)
	}
	if _, err := os.Stat(blocked); err != nil {
		t.Fatalf("pending entry was removed after a failed scan: %v", err)
	}
}

func TestLogoutPendingPublicationRecoveryEndsAPendingRead(t *testing.T) { //nolint:paralleltest // Uses a named pipe, keyring and timing.
	st := pendingTestStore(t)
	writePendingTestPublication(t, st, pendingPublication{
		Version:   pendingVersion,
		SessionID: "session-1",
		Record:    pendingTestRecord("session-1", ""),
	})
	waitPending, release := holdPendingCredentialRead(t, st)
	c := pendingTestClient(st)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	type logoutResult struct {
		revoked bool
		err     error
	}
	done := make(chan logoutResult, 1)
	go func() {
		revoked, err := c.Logout(ctx)
		done <- logoutResult{revoked: revoked, err: err}
	}()
	waitPending()
	select {
	case r := <-done:
		var incomplete *IncompleteLogoutError
		if r.revoked || !errors.As(r.err, &incomplete) || !errors.Is(r.err, context.DeadlineExceeded) {
			t.Fatalf("logout: revoked %v, error %v, want an incomplete deadline error", r.revoked, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("logout still waits for the pending credential read")
	}
	requirePendingTestPublicationCount(t, st, 1)
	unlock, err := st.LockRefresh(t.Context(), time.Now().Add(time.Second))
	if err != nil {
		t.Fatalf("refresh lock stayed held after logout returned: %v", err)
	}
	unlock()

	release()
	retry, retryCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer retryCancel()
	revoked, err := c.Logout(retry)
	if err != nil || !revoked {
		t.Fatalf("later logout: revoked %v, error %v", revoked, err)
	}
	requireNoPendingTestPublications(t, st)
}
