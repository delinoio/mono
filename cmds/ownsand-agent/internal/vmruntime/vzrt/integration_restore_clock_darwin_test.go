// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/vzrt"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func (e *env) checkRestoreClock(t *testing.T, snapshotID string, guestOS ownsandv1.GuestOs) {
	t.Helper()
	snapshotDir, snapshot, ok := e.m.SnapshotContent(snapshotID)
	if !ok {
		t.Fatal("snapshot content missing")
	}
	if !snapshot.GetHasMemoryState() {
		t.Fatal("snapshot record is missing the expected memory state")
	}

	clockFailure := errors.New("injected clock RPC failure")
	stopFailure := errors.New("injected unconfirmed stop")
	for _, tc := range []struct {
		name        string
		cancel      bool
		cancelReady bool
		wait        bool
		clockErr    error
		stopErr     error
		wantWarning bool
	}{
		{name: "parent-canceled", cancel: true, wait: true},
		{name: "parent-canceled-as-clock-succeeds", cancel: true},
		{name: "unconfirmed-stop-retry", cancel: true, wait: true, stopErr: stopFailure},
		{name: "cancel-during-restored-readiness", cancelReady: true},
		{name: "clock-error-only", clockErr: clockFailure, wantWarning: true},
		{name: "clock-deadline-only", wait: true, wantWarning: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fallback, clockWarning atomic.Bool
			logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{
				ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
					if attr.Key == slog.MessageKey {
						msg := attr.Value.String()
						if strings.Contains(msg, "booting the snapshot disk cold") {
							fallback.Store(true)
						}
						if msg == "set guest clock after memory restore failed" {
							clockWarning.Store(true)
						}
					}
					return attr
				},
			}))
			fixture := newRestoreClockFixture(t, func(err error) { t.Error(err) })
			rt, err := vzrt.New(vzrt.Options{Kernel: os.Getenv(envKernel), VMsDir: fixture.dir, Logger: logger})
			if err != nil {
				t.Fatal(err)
			}
			fixture.closeRuntime = rt.Close
			id, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			resources := snapshot.GetResources()
			spec := vmruntime.Spec{
				SandboxID: id, Dir: filepath.Join(fixture.dir, id), Resources: resources, GuestOS: guestOS,
				NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE, MemoryRestoreAllowed: true,
				Snapshot: &vmruntime.SnapshotSource{SnapshotID: snapshotID, Dir: snapshotDir, HasMemoryState: true, Resources: resources},
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var ready atomic.Bool
			calls := 0
			got, err := rt.(*vzrt.Runtime).CreateWithRestoreClockForTest(ctx, spec, func(clockCtx context.Context, _ time.Time) error {
				calls++
				if !ready.Load() {
					t.Error("clock callback started before restored guest readiness succeeded")
				}
				if tc.cancel {
					cancel()
				}
				if tc.wait {
					<-clockCtx.Done()
					return clockCtx.Err()
				}
				return tc.clockErr
			}, func() {
				if tc.cancelReady {
					cancel()
				}
			}, func() { ready.Store(true) }, tc.stopErr)
			if tc.cancelReady {
				if calls != 0 || got != nil || !errors.Is(err, context.Canceled) {
					t.Fatalf("readiness cancellation = %v, %v, clock calls = %d; want canceled, nil VM and zero clock calls", got, err, calls)
				}
				if fallback.Load() {
					t.Fatal("readiness cancellation booted the snapshot disk cold")
				}
				if ids, err := rt.Running(t.Context()); err != nil || len(ids) != 0 {
					t.Fatalf("VM IDs after confirmed stop = %v, error = %v", ids, err)
				}
				if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("stat after confirmed stop = %v, want no files", err)
				}
				return
			}
			if calls != 1 || fallback.Load() {
				t.Fatalf("clock calls = %d, disk fallback = %t, create error = %v", calls, fallback.Load(), err)
			}
			if warned := clockWarning.Load(); warned != tc.wantWarning {
				t.Fatalf("clock warning = %t, want %t", warned, tc.wantWarning)
			}

			if !tc.cancel {
				if err != nil || got == nil || got.RestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE {
					t.Fatalf("create = %v, %v, want MEMORY_STATE", got, err)
				}
				return
			}
			if got != nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("create = %v, %v, want nil VM and parent cancellation", got, err)
			}
			if tc.stopErr != nil {
				if !errors.Is(err, tc.stopErr) || !errors.Is(err, vzrt.ErrVMMayRun) {
					t.Fatalf("create error = %v, want unconfirmed stop", err)
				}
				if ids, err := rt.Running(t.Context()); err != nil || !slices.Equal(ids, []string{id}) {
					t.Fatalf("retained VM IDs = %v, error = %v", ids, err)
				}
				backingFiles := []string{"disk.img"}
				if guestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
					backingFiles = append(backingFiles, "aux.img")
				}
				for _, name := range backingFiles {
					info, err := os.Lstat(filepath.Join(spec.Dir, name))
					if err != nil {
						t.Errorf("stat retained backing file %s: %v", name, err)
					} else if !info.Mode().IsRegular() {
						t.Errorf("retained backing file %s has mode %s, want a regular file", name, info.Mode())
					}
				}
				if err := rt.Delete(t.Context(), id); err != nil {
					t.Fatalf("retry cleanup: %v", err)
				}
			}
			if ids, err := rt.Running(t.Context()); err != nil || len(ids) != 0 {
				t.Fatalf("VM IDs after confirmed stop = %v, error = %v", ids, err)
			}
			if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("stat after confirmed stop = %v, want no files", err)
			}
		})
	}
}

type restoreClockFixture struct {
	dir          string
	closeRuntime func() error
}

func newRestoreClockFixture(t *testing.T, reportCleanupError func(error)) *restoreClockFixture {
	t.Helper()
	// Keep this outside t.TempDir so its cleanup cannot remove files
	// that a VM may still be using after an unconfirmed shutdown.
	dir, err := os.MkdirTemp("", "ownsand-restore-clock-")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &restoreClockFixture{dir: dir}
	t.Cleanup(func() {
		if fixture.closeRuntime != nil {
			if err := fixture.closeRuntime(); err != nil {
				reportCleanupError(fmt.Errorf("restore-clock fixture retained %q after runtime close failed: %w", dir, err))
				return
			}
		}
		if err := os.RemoveAll(dir); err != nil {
			reportCleanupError(err)
		}
	})
	return fixture
}

func TestRestoreClockFixtureCleanup(t *testing.T) {
	t.Parallel()
	stopErr := errors.New("injected unconfirmed stop")
	for _, tc := range []struct {
		name      string
		noRuntime bool
		closeErr  error
	}{
		{name: "construction-failed", noRuntime: true},
		{name: "confirmed-shutdown"},
		{name: "unconfirmed-shutdown", closeErr: stopErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dir, disk string
			var cleanupErr error
			const contents = "disposable backing file"
			t.Run("fixture", func(fixtureTest *testing.T) {
				fixture := newRestoreClockFixture(fixtureTest, func(err error) { cleanupErr = err })
				dir = fixture.dir
				disk = filepath.Join(dir, "disk.img")
				t.Cleanup(func() {
					// This test uses a dummy disk, so it can remove even retained files.
					if err := os.RemoveAll(dir); err != nil {
						t.Error(err)
					}
				})
				if err := os.WriteFile(disk, []byte(contents), 0o600); err != nil {
					fixtureTest.Fatal(err)
				}
				if tc.noRuntime {
					return
				}
				fixture.closeRuntime = func() error {
					if _, err := os.Stat(disk); err != nil {
						fixtureTest.Errorf("stat backing file during close: %v", err)
					}
					return tc.closeErr
				}
			})
			if !errors.Is(cleanupErr, tc.closeErr) {
				t.Fatalf("cleanup error = %v, want %v", cleanupErr, tc.closeErr)
			}
			if tc.closeErr == nil {
				if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("stat fixture after cleanup = %v, want no directory", err)
				}
				t.Logf("removed %s", dir)
				return
			}
			if !strings.Contains(cleanupErr.Error(), dir) {
				t.Fatalf("cleanup error = %v, want retained path %q", cleanupErr, dir)
			}
			got, err := os.ReadFile(disk)
			if err != nil || string(got) != contents {
				t.Fatalf("retained backing file = %q, %v, want %q", got, err, contents)
			}
			t.Logf("retained %s with original contents", disk)
		})
	}
}
