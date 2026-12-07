// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"

	"github.com/Code-Hex/vz/v3"
)

// pauseNativeCalls counts the fake Virtualization.framework calls of a test.
type pauseNativeCalls struct {
	pause, resume atomic.Int32
}

// newPauseTestRuntime returns a runtime with one VM whose native pause, resume
// and state calls are recorded and reach the target state at once, so the test
// needs no native VM.
func newPauseTestRuntime(t *testing.T, paused bool, flush func(context.Context, *vm) error) (*Runtime, *vm, *pauseNativeCalls) {
	t.Helper()
	calls := &pauseNativeCalls{}
	var state atomic.Int64
	state.Store(int64(vz.VirtualMachineStateRunning))
	if paused {
		state.Store(int64(vz.VirtualMachineStatePaused))
	}
	v := &vm{
		id:      "sb",
		machine: &vz.VirtualMachine{},
		watcher: &machineWatcher[vz.VirtualMachineState]{exited: make(chan struct{})},
		paused:  paused,
		ops: &machineOps{
			pause: func() error {
				calls.pause.Add(1)
				state.Store(int64(vz.VirtualMachineStatePaused))
				return nil
			},
			resume: func() error {
				calls.resume.Add(1)
				state.Store(int64(vz.VirtualMachineStateRunning))
				return nil
			},
			state: func() vz.VirtualMachineState { return vz.VirtualMachineState(state.Load()) },
		},
	}
	r := &Runtime{
		logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		vms:          map[string]*vm{"sb": v},
		flushGuestFn: flush,
	}
	return r, v, calls
}

func pausedFlag(v *vm) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.paused
}

func TestPauseResumeEndedContextStartsNoNativeCall(t *testing.T) {
	t.Run("pause", func(t *testing.T) {
		var flushes atomic.Int32
		r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { flushes.Add(1); return nil })
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := r.Pause(ctx, v); !errors.Is(err, context.Canceled) {
			t.Fatalf("Pause = %v, want context.Canceled", err)
		}
		if n := calls.pause.Load(); n != 0 || flushes.Load() != 0 {
			t.Fatalf("Pause made %d native calls and %d flushes, want 0 and 0", n, flushes.Load())
		}
		if pausedFlag(v) {
			t.Fatal("Pause set the paused flag")
		}
	})
	t.Run("resume", func(t *testing.T) {
		r, v, calls := newPauseTestRuntime(t, true, nil)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := r.Resume(ctx, v); !errors.Is(err, context.Canceled) {
			t.Fatalf("Resume = %v, want context.Canceled", err)
		}
		if n := calls.resume.Load(); n != 0 {
			t.Fatalf("Resume made %d native calls, want 0", n)
		}
		if !pausedFlag(v) {
			t.Fatal("Resume cleared the paused flag")
		}
	})
}

func TestPauseFlushCanceledByCommandContextLeavesVMRunning(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	// The flush ends with an error because the command was canceled while it
	// ran, as a real guest sync does.
	r, v, calls := newPauseTestRuntime(t, false, func(ctx context.Context, _ *vm) error {
		cancel()
		return ctx.Err()
	})
	if err := r.Pause(ctx, v); !errors.Is(err, context.Canceled) {
		t.Fatalf("Pause = %v, want context.Canceled", err)
	}
	if n := calls.pause.Load(); n != 0 {
		t.Fatalf("Pause made %d native calls after the cancellation, want 0", n)
	}
	if pausedFlag(v) {
		t.Fatal("Pause set the paused flag")
	}
}

func TestPauseFlushErrorWithLiveContextStillPauses(t *testing.T) {
	r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return errors.New("flush failed") })
	if err := r.Pause(t.Context(), v); err != nil {
		t.Fatalf("Pause = %v", err)
	}
	if n := calls.pause.Load(); n != 1 {
		t.Fatalf("Pause made %d native calls, want 1", n)
	}
	if !pausedFlag(v) {
		t.Fatal("Pause did not set the paused flag")
	}
}

func TestResumeWithLiveContextResumes(t *testing.T) {
	r, v, calls := newPauseTestRuntime(t, true, nil)
	if err := r.Resume(t.Context(), v); err != nil {
		t.Fatalf("Resume = %v", err)
	}
	if n := calls.resume.Load(); n != 1 || pausedFlag(v) {
		t.Fatalf("Resume made %d native calls, paused = %v; want 1 and false", n, pausedFlag(v))
	}
}
