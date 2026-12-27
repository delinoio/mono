// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// newSnapshotClockEnv is newClockEnv whose fake runtime pauses and resumes a
// running VM around a capture, as the real runtimes do.
func newSnapshotClockEnv(t *testing.T) (*env, *fakeClockGuest, *lockedBuffer, string) {
	t.Helper()
	e, guest, logs := newClockEnv(t)
	e.rt.snapshotViaHelper = true
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	return e, guest, logs, id
}

func takeSnapshot(ctx context.Context, t *testing.T, e *env, sandboxID string) (*ownsandv1.SnapshotStateEntry, error) {
	t.Helper()
	snapshotID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return e.m.CreateSnapshot(ctx, &ownsandv1.CreateSnapshotCommand{SnapshotId: snapshotID, SandboxId: sandboxID})
}

func TestSnapshotOfRunningSandboxSetsTheGuestClock(t *testing.T) {
	t.Parallel()
	for _, clockFails := range []bool{false, true} {
		name := "clock succeeds"
		if clockFails {
			name = "clock fails"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, guest, logs, id := newSnapshotClockEnv(t)
			if clockFails {
				guest.setErr(connect.NewError(connect.CodeUnavailable, errors.New("clock denied")))
			}
			snap, err := takeSnapshot(t.Context(), t, e, id)
			if err != nil || snap.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
				t.Fatalf("snapshot = %v, %v; want a ready snapshot", snap, err)
			}
			calls := guest.received()
			if len(calls) != 1 {
				t.Fatalf("snapshot made %d clock calls; want 1", len(calls))
			}
			// The fake runtime advanced the clock at the resume, so this time
			// was sampled after it.
			assertRecoveryClockCall(t, calls[0], e.clk.Now())
			if paused, pauses, resumes := e.rt.vmState(id); paused || pauses != 1 || resumes != 1 {
				t.Fatalf("VM paused=%v after %d pauses and %d resumes; want one of each", paused, pauses, resumes)
			}
			assertClockWarning(t, logs, clockFails)
		})
	}
}

func TestSnapshotCaptureFailureAfterResumeSetsTheGuestClock(t *testing.T) {
	t.Parallel()
	e, guest, _, id := newSnapshotClockEnv(t)
	e.rt.snapshotErr = errors.New("disk copy failed")
	_, err := takeSnapshot(t.Context(), t, e, id)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL)
	calls := guest.received()
	if len(calls) != 1 {
		t.Fatalf("failed capture made %d clock calls; want 1", len(calls))
	}
	assertRecoveryClockCall(t, calls[0], e.clk.Now())
}

func TestSnapshotCanceledAfterResumeSetsTheGuestClock(t *testing.T) {
	t.Parallel()
	e, guest, _, id := newSnapshotClockEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	moves := 0
	advance := e.rt.beforePauseResume
	e.rt.beforePauseResume = func() {
		advance()
		if moves++; moves == 2 {
			cancel()
		}
	}
	if _, err := takeSnapshot(ctx, t, e, id); err == nil {
		t.Fatal("canceled snapshot succeeded")
	}
	calls := guest.received()
	if len(calls) != 1 {
		t.Fatalf("canceled capture made %d clock calls; want 1", len(calls))
	}
	assertRecoveryClockCall(t, calls[0], e.clk.Now())
}

// TestSnapshotWithoutResumeDoesNotSetTheGuestClock checks that a source that
// no capture resumed, or that does not run after the capture, gets no clock
// call.
func TestSnapshotWithoutResumeDoesNotSetTheGuestClock(t *testing.T) {
	t.Parallel()
	for name, inject := range map[string]func(e *env, id string){
		"failed resume": func(e *env, _ string) {
			e.rt.resumeErr = errors.New("injected resume failure")
		},
		"uncertain resume": func(e *env, _ string) {
			e.rt.resumeErr = fmt.Errorf("%w after a wait timeout", vmruntime.ErrStateUncertain)
		},
		"source exited": func(e *env, id string) {
			e.rt.mu.Lock()
			vm := e.rt.vms[id]
			e.rt.mu.Unlock()
			moves := 0
			e.rt.beforePauseResume = func() {
				if moves++; moves == 2 {
					vm.stop()
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, guest, _, id := newSnapshotClockEnv(t)
			inject(e, id)
			// Only the clock calls matter here: the result of a capture with
			// an injected source failure has its own tests.
			_, _ = takeSnapshot(t.Context(), t, e, id)
			if calls := guest.received(); len(calls) != 0 {
				t.Fatalf("snapshot made %d clock calls; want none", len(calls))
			}
		})
	}
}

func TestSnapshotOfPausedSandboxDoesNotSetTheGuestClock(t *testing.T) {
	t.Parallel()
	t.Run("paused in memory", func(t *testing.T) {
		t.Parallel()
		e, guest, _, id := newSnapshotClockEnv(t)
		e.mustPause(id)
		if _, err := takeSnapshot(t.Context(), t, e, id); err != nil {
			t.Fatal(err)
		}
		if calls := guest.received(); len(calls) != 0 {
			t.Fatalf("snapshot made %d clock calls; want none", len(calls))
		}
	})
	t.Run("saved to disk", func(t *testing.T) {
		t.Parallel()
		e, rt := newSavingEnv(t)
		guest := newFakeClockGuest(t)
		guest.m = e.m
		e.rt.guestDial = guest.dial
		id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
		e.mustPause(id)
		if _, err := takeSnapshot(t.Context(), t, e, id); err != nil {
			t.Fatal(err)
		}
		if n := rt.savedSnapshots.Load(); n != 1 {
			t.Fatalf("saved-state snapshots = %d, want 1", n)
		}
		if calls := guest.received(); len(calls) != 0 {
			t.Fatalf("snapshot made %d clock calls; want none", len(calls))
		}
	})
}
