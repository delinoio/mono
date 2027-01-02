// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestsync"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// InjectBufferedWrite runs an ordinary guest write after the real flush.
// The integration tests call it with a new value for each pause.
func InjectBufferedWrite(t *testing.T, rt vmruntime.Runtime, command []string) func() {
	t.Helper()
	r := rt.(*Runtime)
	called := false
	r.flushGuestFn = func(ctx context.Context, v *vm) error {
		called = true
		if err := r.flushGuest(ctx, v); err != nil {
			t.Errorf("flush before buffered write: %v", err)
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		code, err := guestsync.Run(ctx, v.id, v.Dial, command)
		if err != nil || code != 0 {
			t.Errorf("post-flush write: code %d, error %v", code, err)
		}
		return err
	}
	return func() {
		r.flushGuestFn = nil
		if !called {
			t.Error("missing pre-pause flush")
		}
	}
}

func TestBufferedWriteBeforePause(t *testing.T) {
	t.Parallel()
	for _, guest := range []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.GuestOs_GUEST_OS_WINDOWS} {
		for _, explicit := range []bool{false, true} {
			t.Run(guest.String()+map[bool]string{false: "/temporary", true: "/explicit"}[explicit], func(t *testing.T) {
				var buffered string
				frozen := false
				r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { buffered = "after flush"; return nil })
				v.dir = t.TempDir()
				v.guestOS = guest
				disk, snap := diskFile, snapDisk
				if guest == ownsandv1.GuestOs_GUEST_OS_WINDOWS {
					disk, snap = windowsDiskFile, snapWindowsDisk
					writeTestFile(t, filepath.Join(v.dir, "image.json"), "{}")
				}
				src := filepath.Join(v.dir, disk)
				writeTestFile(t, src, "before flush")
				r.diskControlFn = func(_ context.Context, _ *vm, op diskCommand) error {
					if op == freezeDisk {
						if buffered == "" || frozen {
							t.Fatal("freeze out of order")
						}
						frozen = true
						writeTestFile(t, src, buffered)
					} else {
						if !frozen || calls.resume.Load() != 1 {
							t.Fatal("thaw before resume")
						}
						frozen = false
					}
					return nil
				}
				v.sys.pauseFn = func(time.Time) error {
					if !frozen {
						t.Fatal("HCS pause before freeze")
					}
					calls.pause.Add(1)
					return nil
				}
				if explicit {
					if err := r.Pause(t.Context(), v); err != nil {
						t.Fatal(err)
					}
				}
				dst := t.TempDir()
				if _, err := r.Snapshot(t.Context(), v, dst); err != nil {
					t.Fatal(err)
				}
				if b, err := os.ReadFile(filepath.Join(dst, snap)); err != nil || string(b) != "after flush" {
					t.Fatalf("cold disk = %q, %v", b, err)
				}
				if calls.pause.Load() != 1 || pausedFlag(v) != explicit || frozen != explicit {
					t.Fatalf("pauses=%d paused=%v frozen=%v", calls.pause.Load(), pausedFlag(v), frozen)
				}
				if explicit {
					if err := r.Resume(t.Context(), v); err != nil {
						t.Fatal(err)
					}
				}
				if frozen || calls.resume.Load() != 1 {
					t.Fatal("source did not thaw after resume")
				}
			})
		}
	}
}

func TestDiskFreezeRecovery(t *testing.T) {
	t.Parallel()
	t.Run("expired Windows hold", func(t *testing.T) {
		deadline := time.Now()
		f := diskFreeze{Generation: 1, Pending: true}
		f.confirmPause(deadline, deadline)
		if f.Held || !f.Pending {
			t.Fatalf("expired hold=%+v", f)
		}
	})
	t.Run("unconfirmed resume", func(t *testing.T) {
		r, v, _ := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return nil })
		if err := r.Pause(t.Context(), v); err != nil {
			t.Fatal(err)
		}
		v.sys.resumeFn = func(time.Time) error { return uncertainTimeout }
		if err := r.Resume(t.Context(), v); !errors.Is(err, vmruntime.ErrStateUncertain) {
			t.Fatal(err)
		}
		liveState(v, hcsStatePaused, nil)
		if _, err := r.Snapshot(t.Context(), v, t.TempDir()); !errors.Is(err, vmruntime.ErrSnapshotBoundary) || !v.freeze.Pending {
			t.Fatalf("stale receipt=%+v, %v", v.freeze, err)
		}
	})
	t.Run("lost freeze reply", func(t *testing.T) {
		r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return nil })
		var thawed bool
		r.diskControlFn = func(_ context.Context, _ *vm, op diskCommand) error {
			if op == freezeDisk {
				return errors.New("lost freeze reply")
			}
			thawed = true
			return nil
		}
		if _, err := r.Snapshot(t.Context(), v, t.TempDir()); !errors.Is(err, vmruntime.ErrSnapshotBoundary) || !thawed || calls.resume.Load() != 1 {
			t.Fatalf("snapshot = %v, thawed=%v, resumes=%d", err, thawed, calls.resume.Load())
		}
	})
	t.Run("lost thaw reply", func(t *testing.T) {
		r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return nil })
		v.dir = t.TempDir()
		writeTestFile(t, filepath.Join(v.dir, diskFile), "disk")
		attempts := 0
		r.diskControlFn = func(_ context.Context, _ *vm, op diskCommand) error {
			if op == thawDisk {
				attempts++
				if attempts == 1 {
					return errors.New("lost thaw reply")
				}
			}
			return nil
		}
		info, err := r.Snapshot(t.Context(), v, t.TempDir())
		if !errors.Is(err, vmruntime.ErrStateUncertain) || !info.SourceStateUncertain || v.freeze.Held || !v.freeze.Pending {
			t.Fatalf("snapshot=%+v, %v, freeze=%+v", info, err, v.freeze)
		}
		liveState(v, hcsStateRunning, nil)
		if err := r.Resume(t.Context(), v); err != nil || attempts != 2 || calls.resume.Load() != 1 || v.freeze.Pending {
			t.Fatalf("resume=%v attempts=%d, freeze=%+v", err, attempts, v.freeze)
		}
	})
	t.Run("cancellation after freeze", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return nil })
		var thawed bool
		r.diskControlFn = func(ctx context.Context, _ *vm, op diskCommand) error {
			if op == freezeDisk {
				cancel()
			} else {
				thawed = ctx.Err() == nil
			}
			return nil
		}
		if err := r.Pause(ctx, v); !errors.Is(err, context.Canceled) || !thawed || calls.pause.Load() != 0 {
			t.Fatalf("pause=%v thawed=%v", err, thawed)
		}
	})
}

func TestSnapshotRequiresConfirmedDiskBoundary(t *testing.T) {
	t.Parallel()
	for _, guest := range []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.GuestOs_GUEST_OS_WINDOWS} {
		t.Run(guest.String(), func(t *testing.T) {
			r, v, calls := newPauseTestRuntime(t, true, nil)
			v.dir = t.TempDir()
			v.guestOS = guest
			for _, name := range []string{diskFile, windowsDiskFile, "image.json"} {
				if err := os.WriteFile(filepath.Join(v.dir, name), []byte("stale"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			dst := t.TempDir()
			if _, err := r.Snapshot(t.Context(), v, dst); !errors.Is(err, vmruntime.ErrSnapshotBoundary) {
				t.Fatalf("unprotected snapshot = %v, want ErrSnapshotBoundary", err)
			}
			if entries, err := os.ReadDir(dst); err != nil || len(entries) != 0 || !pausedFlag(v) || calls.resume.Load() != 0 || calls.pause.Load() != 0 {
				t.Fatalf("unprotected capture changed source or destination: %v, %v", entries, err)
			}
		})
	}
}
