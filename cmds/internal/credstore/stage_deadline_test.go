// SPDX-License-Identifier: Apache-2.0

package credstore

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/atomicfile"
)

// A staged credential write must not outlast the caller deadline, and a stage
// that finishes after the deadline must not replace the credential file.
func TestUpdateEndsAStalledStage(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the atomicfile sync hook.
	s := Store{Dir: t.TempDir()}
	if err := s.Save([]byte("old")); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadDir(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	var releaseOnce bool
	releaseSync := func() {
		if !releaseOnce {
			releaseOnce = true
			close(release)
		}
	}
	t.Cleanup(releaseSync)
	restore := atomicfile.SetSyncFileForTest(func(f *os.File) error {
		close(started)
		<-release
		err := f.Sync()
		close(finished)
		return err
	})
	t.Cleanup(restore)

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		done <- s.Update(ctx, time.Now().Add(5*time.Second), func([]byte, bool) ([]byte, bool, error) {
			return []byte("new"), true, nil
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
		releaseSync()
		t.Fatal("Update kept waiting for a stalled credential sync")
	}
	unlock, err := s.lock()
	if err != nil {
		t.Fatalf("store lock stayed held after a stalled stage: %v", err)
	}
	unlock()
	got, err := os.ReadFile(s.Path())
	if err != nil || string(got) != "old" {
		t.Fatalf("stored credential = %q, error %v, want unchanged old", got, err)
	}
	releaseSync()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("released credential sync did not finish")
	}
	restore()
	waitStageCleanup(t, s.Dir, len(before))
	got, err = os.ReadFile(s.Path())
	if err != nil || string(got) != "old" {
		t.Fatalf("abandoned stage changed credential = %q, error %v, want old", got, err)
	}
	if err := s.Update(t.Context(), time.Now().Add(5*time.Second), func([]byte, bool) ([]byte, bool, error) {
		return []byte("new"), true, nil
	}); err != nil {
		t.Fatalf("later Update = %v", err)
	}
	got, err = os.ReadFile(s.Path())
	if err != nil || string(got) != "new" {
		t.Fatalf("stored credential after later Update = %q, error %v, want new", got, err)
	}
}

func waitStageCleanup(t *testing.T, dir string, want int) {
	t.Helper()
	stop := time.Now().Add(2 * time.Second)
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == want {
			return
		}
		if time.Now().After(stop) {
			t.Fatalf("%d directory entries remain after abandoned stage cleanup, want %d", len(entries), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
