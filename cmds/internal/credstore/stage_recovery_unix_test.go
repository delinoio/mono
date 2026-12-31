// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package credstore

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/atomicfile"
)

// A canceled credential write that leaves its staging file behind must be
// recovered by a later Update, even while the old sync call is still pending.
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
		t.Fatalf("stored credential = %q, error %v, want new", got, err)
	}
	entries, err = os.ReadDir(s.Dir)
	if err != nil {
		releaseFn()
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), credentialStagePrefix) {
			releaseFn()
			t.Fatalf("abandoned credential stage %q remained after recovery", entry.Name())
		}
	}
	releaseFn()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("released credential sync did not finish")
	}
}
