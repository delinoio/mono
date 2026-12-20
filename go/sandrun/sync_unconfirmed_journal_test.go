// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
)

// journalTarget names one guest file whose final write the tests hold or reject.
type journalTarget struct {
	name string
	// suffix is the guest file next to the workspace path.
	suffix string
	// prepare changes the fixture so that the sync writes the file.
	prepare func(t *testing.T, f *manifestWriteFixture)
	// lateWrite checks the guest after the held write settled.
	lateWrite func(t *testing.T, f *manifestWriteFixture)
	// recover forces a sync after the held write settled and checks the result.
	recover func(t *testing.T, f *manifestWriteFixture)
}

func journalTargets() []journalTarget {
	return []journalTarget{
		{
			name:    "manifest",
			suffix:  manifestSuffix,
			prepare: func(*testing.T, *manifestWriteFixture) {},
			lateWrite: func(t *testing.T, f *manifestWriteFixture) {
				t.Helper()
				if got, err := os.ReadFile(f.ds.GetWorkspacePath() + manifestSuffix); err != nil || string(got) == string(f.previous) {
					t.Fatalf("late write did not replace the manifest: %q, %v", got, err)
				}
			},
			recover: func(t *testing.T, f *manifestWriteFixture) { t.Helper(); f.requireForcedRecovery(t) },
		},
		{
			name:    "pending updates",
			suffix:  pendingUpdatesSuffix,
			prepare: func(*testing.T, *manifestWriteFixture) {},
			lateWrite: func(t *testing.T, f *manifestWriteFixture) {
				t.Helper()
				f.requirePending(t, true)
			},
			recover: func(t *testing.T, f *manifestWriteFixture) { t.Helper(); f.requireForcedRecovery(t) },
		},
		{
			name:   "created-file record",
			suffix: createdFilesSuffix,
			// Restore a.txt, so that the only change is an untracked new file,
			// which apply creates outside the manifest.
			prepare: func(t *testing.T, f *manifestWriteFixture) {
				t.Helper()
				f.setLocal(t, "previous")
				if err := os.WriteFile(filepath.Join(f.params.LocalDir, "b.txt"), []byte("created"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			lateWrite: func(t *testing.T, f *manifestWriteFixture) {
				t.Helper()
				if _, err := os.Stat(f.ds.GetWorkspacePath() + createdFilesSuffix); err != nil {
					t.Fatalf("late write did not create the record: %v", err)
				}
			},
			recover: func(t *testing.T, f *manifestWriteFixture) {
				t.Helper()
				forced := f.params
				forced.Force = true
				res, err := f.direct.Sync(t.Context(), forced)
				if err != nil || res.Uploaded != 1 {
					t.Fatalf("forced sync = %+v, %v, want one upload", res, err)
				}
				if got := readGuest(t, f.ds, "b.txt"); got != "created" {
					t.Fatalf("guest b.txt = %q, want created", got)
				}
				f.requireLock(t, false)
				if _, err := os.Stat(f.ds.GetWorkspacePath() + createdFilesSuffix); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("created-file record after forced sync: %v", err)
				}
				if _, ok := guestManifest(t, f.ds).Files["b.txt"]; !ok {
					t.Fatal("manifest after forced sync lacks b.txt")
				}
			},
		},
	}
}

func waitProxy(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// TestSyncKeepsLockAfterLaterRetryRejection checks that a definitive rejection
// of a retry cannot make the sync forget an earlier attempt of the same final
// write that the guest admitted and may still publish.
func TestSyncKeepsLockAfterLaterRetryRejection(t *testing.T) {
	for _, target := range journalTargets() {
		t.Run(target.name, func(t *testing.T) {
			t.Run("earlier attempt admitted then retry rejected", func(t *testing.T) {
				f := newManifestWriteFixture(t)
				target.prepare(t, f)
				proxy, baseURL := newManifestWriteProxy(t, f.srv, f.ds.GetWorkspacePath()+target.suffix, manifestWriteLostThenReject)
				c := f.through(t, baseURL)

				res, err := c.Sync(t.Context(), f.params)
				// The caller sees the error of the last attempt.
				if res != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
					t.Fatalf("sync = %+v, %v, want permission_denied", res, err)
				}
				waitProxy(t, proxy.admitted, "the admitted write")
				f.requireLock(t, true)
				requireRetainedSyncLock(t, f.direct, f.srv, f.params)

				// The admitted write settles after the sync returned and after
				// the later sync found the lock.
				proxy.releaseHeld()
				waitProxy(t, proxy.applied, "the late write")
				target.lateWrite(t, f)
				f.requireLock(t, true)
				requireRetainedSyncLock(t, f.direct, f.srv, f.params)
				target.recover(t, f)
			})

			t.Run("single rejection releases the lock", func(t *testing.T) {
				f := newManifestWriteFixture(t)
				target.prepare(t, f)
				_, baseURL := newManifestWriteProxy(t, f.srv, f.ds.GetWorkspacePath()+target.suffix, manifestWriteReject)
				c := f.through(t, baseURL)

				res, err := c.Sync(t.Context(), f.params)
				if res != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
					t.Fatalf("sync = %+v, %v, want permission_denied", res, err)
				}
				f.requireLock(t, false)
				f.requireManifest(t, f.previous)
				// An ordinary sync works without force.
				if res, err := f.direct.Sync(t.Context(), f.params); err != nil || res.Uploaded == 0 {
					t.Fatalf("retry = %+v, %v, want an upload", res, err)
				}
			})

			t.Run("observed retry releases the lock", func(t *testing.T) {
				f := newManifestWriteFixture(t)
				target.prepare(t, f)
				proxy, baseURL := newManifestWriteProxy(t, f.srv, f.ds.GetWorkspacePath()+target.suffix, manifestWriteLostThenForward)
				c := f.through(t, baseURL)

				res, err := c.Sync(t.Context(), f.params)
				if err != nil || res.Uploaded == 0 {
					t.Fatalf("sync = %+v, %v, want an upload", res, err)
				}
				waitProxy(t, proxy.applied, "the applied write")
				f.requireLock(t, false)
				f.requirePending(t, false)
			})
		})
	}
}

// TestSyncKeepsLockAfterCanceledJournalWrite holds the final write of each
// recovery journal after admission and ends the caller.
func TestSyncKeepsLockAfterCanceledJournalWrite(t *testing.T) {
	for _, target := range journalTargets()[1:] {
		t.Run(target.name, func(t *testing.T) {
			f := newManifestWriteFixture(t)
			target.prepare(t, f)
			proxy, baseURL := newManifestWriteProxy(t, f.srv, f.ds.GetWorkspacePath()+target.suffix, manifestWriteHold)
			c := f.through(t, baseURL)

			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			errc := make(chan error, 1)
			go func() {
				res, err := c.Sync(ctx, f.params)
				if res != nil && err == nil {
					err = errors.New("sync returned a result")
				}
				errc <- err
			}()
			waitProxy(t, proxy.admitted, "the held journal write")
			cancel()
			select {
			case err := <-errc:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled sync = %v, want the original cancellation", err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("canceled sync did not return")
			}
			f.requireLock(t, true)
			requireRetainedSyncLock(t, f.direct, f.srv, f.params)

			proxy.releaseHeld()
			waitProxy(t, proxy.applied, "the late write")
			target.lateWrite(t, f)
			requireRetainedSyncLock(t, f.direct, f.srv, f.params)
			target.recover(t, f)
		})
	}
}
