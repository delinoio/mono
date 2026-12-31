// SPDX-License-Identifier: Apache-2.0

//go:build windows

package credstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/atomicfile"
)

// A canceled credential write that leaves its staging file open under a
// stalled sync must be recoverable by a later Update.
func TestUpdateRecoversCanceledCredentialStage(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the atomicfile sync hook.
	s := Store{Dir: t.TempDir()}
	if err := s.Save([]byte("old")); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseFn)
	var calls atomic.Int32
	restore := atomicfile.SetSyncFileForTest(func(f *os.File) error {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			err := f.Sync()
			close(finished)
			return err
		}
		return f.Sync()
	})
	t.Cleanup(restore)

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		done <- s.Update(ctx, time.Now().Add(2*time.Second), func([]byte, bool) ([]byte, bool, error) {
			return []byte("abandoned"), true, nil
		})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("credential sync did not start")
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
		t.Fatal("Update kept waiting for the stalled credential sync")
	}
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	staged := false
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), credentialStagePrefix) {
			staged = true
			break
		}
	}
	if !staged {
		t.Fatal("canceled Update left no credential stage to recover")
	}

	if err := s.Update(t.Context(), time.Now().Add(5*time.Second), func([]byte, bool) ([]byte, bool, error) {
		return []byte("new"), true, nil
	}); err != nil {
		releaseFn()
		t.Fatalf("later Update while abandoned stage remained: %v", err)
	}
	got, err := os.ReadFile(s.Path())
	if err != nil || string(got) != "new" {
		releaseFn()
		t.Fatalf("stored credential = %q, error %v, want new", got, err)
	}
	releaseFn()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("released credential sync did not finish")
	}
	entries, err = os.ReadDir(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), credentialStagePrefix) {
			t.Fatalf("abandoned credential stage %q remained after recovery", entry.Name())
		}
	}
}

// A stage held open without FILE_SHARE_DELETE must not block an unrelated
// Update; it stays for a later recovery once the handle closes.
func TestUpdateDefersOpenCredentialStageUntilItCloses(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	if err := s.Save([]byte("old")); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(s.Dir, credentialStagePrefix+"legacy")
	open, err := os.OpenFile(legacy, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = open.Close()
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	start := time.Now()
	if err := s.Update(ctx, time.Now().Add(2*time.Second), func([]byte, bool) ([]byte, bool, error) {
		return []byte("new"), true, nil
	}); err != nil {
		t.Fatalf("Update while open stage remained: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Update took %s while an open stage could not be removed", elapsed)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("open stage disappeared before its handle closed: %v", err)
	}
	if err := open.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	if err := s.Update(t.Context(), time.Now().Add(5*time.Second), func([]byte, bool) ([]byte, bool, error) {
		return []byte("newer"), true, nil
	}); err != nil {
		t.Fatalf("later Update after stage handle closed: %v", err)
	}
	if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("closed legacy stage still present: %v", err)
	}
}

// A stage still held open without FILE_SHARE_DELETE is deferred for ordinary
// writes, but RecoverStages must report it so logout does not claim complete
// cleanup.
func TestRecoverStagesReportsDeferredOpenStage(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	if err := s.Save([]byte("old")); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(s.Dir, credentialStagePrefix+"legacy")
	open, err := os.OpenFile(legacy, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = open.Close()
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := s.RecoverStages(ctx, time.Now().Add(2*time.Second)); !errors.Is(err, errStageDeferred) {
		t.Fatalf("RecoverStages error = %v, want errStageDeferred", err)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("deferred stage disappeared before its handle closed: %v", err)
	}
	if err := open.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	if err := s.RecoverStages(t.Context(), time.Now().Add(5*time.Second)); err != nil {
		t.Fatalf("RecoverStages after stage handle closed: %v", err)
	}
	if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("closed legacy stage still present: %v", err)
	}
}
