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

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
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
	t.Parallel()
	t.Run("pause", func(t *testing.T) {
		var flushes atomic.Int32
		r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { flushes.Add(1); return nil })
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := r.Pause(ctx, v); !errors.Is(err, context.Canceled) || errors.Is(err, vmruntime.ErrStateUncertain) {
			t.Fatalf("Pause = %v, want context.Canceled without ErrStateUncertain", err)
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
		if err := r.Resume(ctx, v); !errors.Is(err, context.Canceled) || errors.Is(err, vmruntime.ErrStateUncertain) {
			t.Fatalf("Resume = %v, want context.Canceled without ErrStateUncertain", err)
		}
		if n := calls.resume.Load(); n != 0 {
			t.Fatalf("Resume made %d native calls, want 0", n)
		}
		if !pausedFlag(v) {
			t.Fatal("Resume cleared the paused flag")
		}
	})
}

// TestResumeEndedContextDuringReconciliationStartsNoNativeCall covers a
// context that ends while the state reconciliation reads native state. A VM
// that still needs a native resume returns the context result without
// starting the transition.
func TestResumeEndedContextDuringReconciliationStartsNoNativeCall(t *testing.T) {
	t.Parallel()
	t.Run("during state reconciliation", func(t *testing.T) {
		r, v, calls := newPauseTestRuntime(t, true, nil)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		v.mu.Lock()
		v.stateUncertain = true
		v.mu.Unlock()
		v.ops.state = func() vz.VirtualMachineState {
			cancel()
			return vz.VirtualMachineStatePaused
		}
		err := r.Resume(ctx, v)
		if !errors.Is(err, context.Canceled) || errors.Is(err, vmruntime.ErrStateUncertain) {
			t.Fatalf("Resume = %v, want context.Canceled without ErrStateUncertain", err)
		}
		if n := calls.resume.Load(); n != 0 {
			t.Fatalf("Resume made %d native calls, want 0", n)
		}
		if !pausedFlag(v) {
			t.Fatal("Resume cleared the paused flag")
		}
	})
	t.Run("confirmed running state wins over ended context", func(t *testing.T) {
		r, v, calls := newPauseTestRuntime(t, false, nil)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		v.mu.Lock()
		v.stateUncertain = true
		v.mu.Unlock()
		v.ops.state = func() vz.VirtualMachineState {
			cancel()
			return vz.VirtualMachineStateRunning
		}
		if err := r.Resume(ctx, v); err != nil {
			t.Fatalf("Resume = %v, want nil for a confirmed Running state", err)
		}
		if n := calls.resume.Load(); n != 0 {
			t.Fatalf("Resume made %d native calls, want 0", n)
		}
	})
}

func TestResumeCanceledDuringNativeCallStaysUncertain(t *testing.T) {
	t.Parallel()
	r, v, calls := newPauseTestRuntime(t, true, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	v.ops.resume = func() error {
		calls.resume.Add(1)
		cancel()
		return nil
	}
	v.ops.state = func() vz.VirtualMachineState { return vz.VirtualMachineStatePaused }
	err := r.Resume(ctx, v)
	if !errors.Is(err, vmruntime.ErrStateUncertain) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Resume = %v, want ErrStateUncertain and context.Canceled", err)
	}
	if n := calls.resume.Load(); n != 1 {
		t.Fatalf("Resume made %d native calls, want 1", n)
	}
}

func TestPauseFlushCanceledByCommandContextLeavesVMRunning(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	// The flush ends with an error because the command was canceled while it
	// ran, as a real guest sync does.
	r, v, calls := newPauseTestRuntime(t, false, func(flushCtx context.Context, _ *vm) error {
		cancel()
		err := flushCtx.Err()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("flush context error = %v, want context.Canceled", err)
		}
		return err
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
	t.Parallel()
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
	t.Parallel()
	r, v, calls := newPauseTestRuntime(t, true, nil)
	if err := r.Resume(t.Context(), v); err != nil {
		t.Fatalf("Resume = %v", err)
	}
	if n := calls.resume.Load(); n != 1 || pausedFlag(v) {
		t.Fatalf("Resume made %d native calls, paused = %v; want 1 and false", n, pausedFlag(v))
	}
}

// noFlush replaces the guest flush that a pause runs before its native call.
func noFlush(context.Context, *vm) error { return nil }

// TestPauseResumeUnconfirmedTransitionIsUncertain covers a native pause or
// resume that succeeds while the state observer stays transitional until the
// command context ends.
func TestPauseResumeUnconfirmedTransitionIsUncertain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		transition vz.VirtualMachineState
	}{
		{name: "pause", transition: vz.VirtualMachineStatePausing},
		{name: "resume", transition: vz.VirtualMachineStateResuming},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pause := tc.name == "pause"
			r, v, calls := newPauseTestRuntime(t, !pause, noFlush)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// The native call succeeds and ends the command context, but the
			// observer stays transitional.
			if pause {
				v.ops.pause = func() error { calls.pause.Add(1); cancel(); return nil }
			} else {
				v.ops.resume = func() error { calls.resume.Add(1); cancel(); return nil }
			}
			v.ops.state = func() vz.VirtualMachineState { return tc.transition }

			var err error
			if pause {
				err = r.Pause(ctx, v)
			} else {
				err = r.Resume(ctx, v)
			}
			if !errors.Is(err, context.Canceled) || !errors.Is(err, vmruntime.ErrStateUncertain) {
				t.Fatalf("%s = %v, want the context cause and ErrStateUncertain", tc.name, err)
			}
			if n := calls.pause.Load() + calls.resume.Load(); n != 1 {
				t.Fatalf("%s made %d native calls, want 1", tc.name, n)
			}
			if pausedFlag(v) == pause {
				t.Fatalf("%s changed the paused flag to %v without a confirmed state", tc.name, pausedFlag(v))
			}
		})
	}
}

// TestPauseResumeConfirmedOrTerminalStateIsNotUncertain keeps the outcomes
// that the runtime observed on their own paths after the context ended.
func TestPauseResumeConfirmedOrTerminalStateIsNotUncertain(t *testing.T) {
	t.Parallel()
	t.Run("confirmed state wins over an ended context", func(t *testing.T) {
		r, v, _ := newPauseTestRuntime(t, false, noFlush)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		realPause := v.ops.pause
		v.ops.pause = func() error {
			err := realPause()
			cancel()
			return err
		}
		if err := r.Pause(ctx, v); err != nil {
			t.Fatalf("Pause = %v, want nil for a confirmed state", err)
		}
		if !pausedFlag(v) {
			t.Fatal("Pause did not set the paused flag")
		}
	})
	for _, tc := range []struct {
		name  string
		state vz.VirtualMachineState
	}{
		{name: "stopped", state: vz.VirtualMachineStateStopped},
		{name: "error", state: vz.VirtualMachineStateError},
	} {
		t.Run("terminal "+tc.name, func(t *testing.T) {
			r, v, _ := newPauseTestRuntime(t, false, noFlush)
			v.ops.state = func() vz.VirtualMachineState { return tc.state }
			err := r.Pause(t.Context(), v)
			if !errors.Is(err, errVMTerminalState) || errors.Is(err, vmruntime.ErrStateUncertain) {
				t.Fatalf("Pause = %v, want errVMTerminalState without ErrStateUncertain", err)
			}
			rv, rvm, _ := newPauseTestRuntime(t, true, noFlush)
			rvm.ops.state = func() vz.VirtualMachineState { return tc.state }
			err = rv.Resume(t.Context(), rvm)
			if !errors.Is(err, errVMTerminalState) || errors.Is(err, vmruntime.ErrStateUncertain) {
				t.Fatalf("Resume = %v, want errVMTerminalState without ErrStateUncertain", err)
			}
		})
	}
}
