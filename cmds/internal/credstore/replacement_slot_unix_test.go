// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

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

// A transient unlink failure during abandoned-stage cleanup must not strand
// the replacement turn of the destination. A later Update or Save recovers
// the stage, releases the turn, and publishes without waiting for the old hook.
func TestRecoveryReleasesReplacementTurnAfterTransientUnlinkFailure(t *testing.T) { //nolint:paralleltest // Replaces atomicfile process-wide hooks and directory permissions.
	scenarios := []struct {
		name   string
		second func(*testing.T, Store) error
	}{
		{
			name: "update",
			second: func(t *testing.T, s Store) error {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				return s.Update(ctx, time.Now().Add(2*time.Second), func([]byte, bool) ([]byte, bool, error) {
					return []byte("new"), true, nil
				})
			},
		},
		{
			name: "save",
			second: func(t *testing.T, s Store) error {
				done := make(chan error, 1)
				go func() { done <- s.Save([]byte("new")) }()
				select {
				case err := <-done:
					return err
				case <-time.After(2 * time.Second):
					return errors.New("Store.Save waited for the stranded replacement turn")
				}
			},
		},
	}
	for _, tc := range scenarios {
		for _, removedElsewhere := range []bool{false, true} {
			name := tc.name
			if removedElsewhere {
				name += "/removed elsewhere"
			}
			t.Run(name, func(t *testing.T) {
				s := Store{Dir: t.TempDir()}
				if err := s.Save([]byte("old")); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(s.Dir, 0o700) })

				started := make(chan struct{})
				release := make(chan struct{})
				var releaseOnce sync.Once
				releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
				t.Cleanup(releaseFn)
				staleDone := make(chan error, 1)
				var calls atomic.Int32
				restoreReplace := atomicfile.SetReplaceContextForTest(func(_ context.Context, src, dst string, _ time.Duration) error {
					if calls.Add(1) == 1 {
						if err := os.Chmod(s.Dir, 0o500); err != nil {
							return err
						}
						close(started)
						<-release
						err := os.Rename(src, dst)
						staleDone <- err
						return err
					}
					return os.Rename(src, dst)
				})
				t.Cleanup(restoreReplace)
				abandoned := make(chan struct{})
				var abandonedOnce sync.Once
				restoreAbandon := atomicfile.SetAfterAbandonAttemptForTest(func(string) {
					abandonedOnce.Do(func() { close(abandoned) })
				})
				t.Cleanup(restoreAbandon)

				ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
				defer cancel()
				firstDone := make(chan error, 1)
				go func() {
					firstDone <- s.Update(ctx, time.Now().Add(2*time.Second), func([]byte, bool) ([]byte, bool, error) {
						return []byte("stale"), true, nil
					})
				}()
				select {
				case <-started:
				case err := <-firstDone:
					t.Fatalf("first Update ended before the replacement started: %v", err)
				case <-time.After(2 * time.Second):
					t.Fatal("stalled replacement did not start")
				}
				select {
				case err := <-firstDone:
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("first Update error = %v, want context deadline exceeded", err)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("first Update did not end at its deadline")
				}
				select {
				case <-abandoned:
				case <-time.After(2 * time.Second):
					t.Fatal("abandoned stage cleanup did not attempt removal")
				}
				if err := os.Chmod(s.Dir, 0o700); err != nil {
					t.Fatal(err)
				}
				entries, err := os.ReadDir(s.Dir)
				if err != nil {
					t.Fatal(err)
				}
				stagePath := ""
				for _, entry := range entries {
					if strings.HasPrefix(entry.Name(), credentialStagePrefix) {
						stagePath = filepath.Join(s.Dir, entry.Name())
						break
					}
				}
				if stagePath == "" {
					t.Fatal("failed abandon removed the stage, want it present for recovery")
				}
				if removedElsewhere {
					if err := os.Remove(stagePath); err != nil {
						t.Fatal(err)
					}
				}

				if err := tc.second(t, s); err != nil {
					releaseFn()
					t.Fatalf("%s after transient unlink failure: %v", tc.name, err)
				}
				got, err := os.ReadFile(s.Path())
				if err != nil || string(got) != "new" {
					releaseFn()
					t.Fatalf("stored credential = %q, error %v, want new", got, err)
				}
				releaseFn()
				select {
				case err := <-staleDone:
					if err == nil {
						t.Fatal("stalled replacement renamed the removed stage")
					}
				case <-time.After(2 * time.Second):
					t.Fatal("stalled replacement did not finish after release")
				}
				got, err = os.ReadFile(s.Path())
				if err != nil || string(got) != "new" {
					t.Fatalf("stored credential after stale release = %q, error %v, want new", got, err)
				}
			})
		}
	}
}
