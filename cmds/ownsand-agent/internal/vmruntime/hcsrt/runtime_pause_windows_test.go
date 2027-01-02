// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// nativeCalls counts the fake HCS pause and resume calls of one test.
type nativeCalls struct {
	pause, resume atomic.Int32
}

// newPauseTestRuntime returns a runtime with one VM whose HCS pause and
// resume calls only count, so the test needs no Hyper-V VM.
func newPauseTestRuntime(t *testing.T, paused bool, flush func(context.Context, *vm) error) (*Runtime, *vm, *nativeCalls) {
	t.Helper()
	calls := &nativeCalls{}
	sys := newSystem("fake", 0)
	sys.pauseFn = func(time.Time) error { calls.pause.Add(1); return nil }
	sys.resumeFn = func(time.Time) error { calls.resume.Add(1); return nil }
	v := &vm{id: "sb", sys: sys, paused: paused, exited: make(chan struct{}), stopping: make(chan struct{})}
	r := &Runtime{
		logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		vms:           map[string]*vm{"sb": v},
		flushGuestFn:  flush,
		diskControlFn: func(context.Context, *vm, diskCommand) error { return nil },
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

// waitUntilBlockedInSystem returns once a goroutine waits inside vm.system,
// which Resume reaches after its check of ctx on entry. It lets a test end
// the context at that exact point without a fixed sleep.
func waitUntilBlockedInSystem(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	buf := make([]byte, 1<<20)
	for time.Now().Before(deadline) {
		stacks := string(buf[:runtime.Stack(buf, true)])
		if strings.Contains(stacks, "hcsrt.(*vm).system(") {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("Resume never blocked on the VM lock")
}

// TestResumeContextEndedWhileWaitingForVMLockStartsNoNativeCall ends ctx after
// the check on entry, while Resume waits for the VM lock, and expects no native
// resume call and an unchanged paused flag.
func TestResumeContextEndedWhileWaitingForVMLockStartsNoNativeCall(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
	r, v, calls := newPauseTestRuntime(t, true, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	v.mu.Lock()
	locked := true
	defer func() {
		if locked {
			v.mu.Unlock()
		}
	}()
	done := make(chan error, 1)
	go func() { done <- r.Resume(ctx, v) }()
	waitUntilBlockedInSystem(t)
	cancel()
	v.mu.Unlock()
	locked = false

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Resume = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Resume did not return after the VM lock was released")
	}
	if n := calls.resume.Load(); n != 0 {
		t.Fatalf("Resume made %d native calls, want 0", n)
	}
	if !pausedFlag(v) {
		t.Fatal("Resume cleared the paused flag")
	}
}

func TestPauseFlushCanceledByCommandContextLeavesVMRunning(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	// The flush ends with an error because the command was canceled while it
	// ran, as a real guest sync does.
	// flushCtxErr records what the context that reached the flush reports
	// after the cancellation. Checking it here proves that Pause hands the
	// command context to the flush; the final ctx.Err() check of Pause alone
	// would also pass if the flush ran on a context detached from the command.
	var flushCtxErr error
	r, v, calls := newPauseTestRuntime(t, false, func(flushCtx context.Context, _ *vm) error {
		cancel()
		flushCtxErr = flushCtx.Err()
		return flushCtxErr
	})
	if err := r.Pause(ctx, v); !errors.Is(err, context.Canceled) {
		t.Fatalf("Pause = %v, want context.Canceled", err)
	}
	if !errors.Is(flushCtxErr, context.Canceled) {
		t.Fatalf("flush context error after cancel() = %v, want context.Canceled", flushCtxErr)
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

// TestPauseResumePassContextDeadlineToNativeWait checks that the native HCS
// wait is bounded by the context: the seam receives the context deadline, or
// the zero time (the default HCS timeout) when the context has none.
func TestPauseResumePassContextDeadlineToNativeWait(t *testing.T) {
	t.Parallel()
	deadline := time.Now().Add(time.Hour)
	for _, tc := range []struct {
		name string
		ctx  func(*testing.T) (context.Context, context.CancelFunc)
		want time.Time
	}{
		{"deadline", func(t *testing.T) (context.Context, context.CancelFunc) {
			return context.WithDeadline(t.Context(), deadline)
		}, deadline},
		{"no deadline", func(t *testing.T) (context.Context, context.CancelFunc) {
			return t.Context(), func() {}
		}, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, transition := range []string{"pause", "resume"} {
				r, v, _ := newPauseTestRuntime(t, transition == "resume", func(context.Context, *vm) error { return nil })
				var got time.Time
				record := func(d time.Time) error { got = d; return nil }
				v.sys.pauseFn, v.sys.resumeFn = record, record
				ctx, cancel := tc.ctx(t)
				var err error
				if transition == "pause" {
					err = r.Pause(ctx, v)
				} else {
					err = r.Resume(ctx, v)
				}
				cancel()
				if err != nil {
					t.Fatalf("%s = %v", transition, err)
				}
				if !got.Equal(tc.want) {
					t.Errorf("%s passed deadline %v to the native wait, want %v", transition, got, tc.want)
				}
			}
		})
	}
}

// TestPauseResumeNativeWaitTimeoutKeepsPausedFlag checks that a native wait
// that ends at the context deadline returns its error and leaves the paused
// flag as it was: the VM state is unknown, so the runtime does not claim the
// move. The fake wait ends at the deadline it receives, as hcsRunWithin does.
func TestPauseResumeNativeWaitTimeoutKeepsPausedFlag(t *testing.T) {
	t.Parallel()
	for _, transition := range []string{"pause", "resume"} {
		t.Run(transition, func(t *testing.T) {
			r, v, _ := newPauseTestRuntime(t, transition == "resume", func(context.Context, *vm) error { return nil })
			var started time.Time
			wait := func(deadline time.Time) error {
				started = time.Now()
				if deadline.IsZero() {
					t.Error("native wait has no deadline")
					return nil
				}
				time.Sleep(time.Until(deadline))
				return context.DeadlineExceeded
			}
			v.sys.pauseFn, v.sys.resumeFn = wait, wait
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			var err error
			if transition == "pause" {
				err = r.Pause(ctx, v)
			} else {
				err = r.Resume(ctx, v)
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("%s = %v, want context.DeadlineExceeded", transition, err)
			}
			if time.Since(started) > 5*time.Second {
				t.Fatalf("%s waited %v", transition, time.Since(started))
			}
			if pausedFlag(v) != (transition == "resume") {
				t.Fatalf("%s changed the paused flag to %v", transition, pausedFlag(v))
			}
		})
	}
}

// TestPauseFlushConsumingBudgetStartsNoNativeCall checks the deadline form of
// the check after the flush: the flush returns without error after the
// context deadline passed, and the pause must not reach the native call.
func TestPauseFlushConsumingBudgetStartsNoNativeCall(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	r, v, calls := newPauseTestRuntime(t, false, func(ctx context.Context, _ *vm) error {
		<-ctx.Done()
		return nil
	})
	if err := r.Pause(ctx, v); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Pause = %v, want context.DeadlineExceeded", err)
	}
	if n := calls.pause.Load(); n != 0 {
		t.Fatalf("Pause made %d native calls after the deadline, want 0", n)
	}
	if pausedFlag(v) {
		t.Fatal("Pause set the paused flag")
	}
}

// uncertainTimeout is the error of an HCS pause or resume whose wait timed
// out; system.pause and system.resume classify it as uncertain.
var uncertainTimeout = &hcsError{op: "HcsPauseComputeSystem", hr: hrOperationTimeout, waited: true}

func uncertainFlag(v *vm) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.stateUncertain
}

// liveState makes the fake HCS property query report state and count its
// calls.
func liveState(v *vm, state string, err error) *atomic.Int32 {
	var n atomic.Int32
	v.sys.propertiesFn = func(time.Time) (systemProperties, error) {
		n.Add(1)
		return systemProperties{State: state}, err
	}
	return &n
}

func TestPauseWaitTimeoutIsUncertain(t *testing.T) {
	t.Parallel()
	r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return nil })
	v.sys.pauseFn = func(time.Time) error { calls.pause.Add(1); return uncertainTimeout }
	if err := r.Pause(t.Context(), v); !errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("Pause = %v, want ErrStateUncertain", err)
	}
	if pausedFlag(v) || !uncertainFlag(v) {
		t.Fatalf("paused = %v, uncertain = %v; want the record kept and marked uncertain", pausedFlag(v), uncertainFlag(v))
	}
}

func TestPauseDefiniteRejectionIsNotUncertain(t *testing.T) {
	t.Parallel()
	r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return nil })
	rejected := &hcsError{op: "HcsPauseComputeSystem", hr: 0x80370105, waited: true}
	v.sys.pauseFn = func(time.Time) error { calls.pause.Add(1); return rejected }
	if err := r.Pause(t.Context(), v); err != error(rejected) {
		t.Fatalf("Pause = %v, want the rejection unchanged", err)
	}
	if uncertainFlag(v) {
		t.Fatal("a definite rejection marked the VM uncertain")
	}
}

func TestResumeWaitTimeoutIsUncertain(t *testing.T) {
	t.Parallel()
	r, v, calls := newPauseTestRuntime(t, true, nil)
	v.sys.resumeFn = func(time.Time) error { calls.resume.Add(1); return uncertainTimeout }
	if err := r.Resume(t.Context(), v); !errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("Resume = %v, want ErrStateUncertain", err)
	}
	if !pausedFlag(v) || !uncertainFlag(v) {
		t.Fatalf("paused = %v, uncertain = %v; want the record kept and marked uncertain", pausedFlag(v), uncertainFlag(v))
	}
}

// TestPauseReconcilesLiveStateAfterUncertainTransition checks that a Pause
// after an unconfirmed transition reads the live state first, and that a
// pause which took effect already is not sent again.
func TestPauseReconcilesLiveStateAfterUncertainTransition(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		live           string
		wantPauseCalls int32
	}{
		{"pause had applied", hcsStatePaused, 0},
		{"pause had not applied", hcsStateRunning, 1},
		{"other state", "Created", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var flushes atomic.Int32
			r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { flushes.Add(1); return nil })
			v.stateUncertain = true
			queries := liveState(v, tc.live, nil)
			if err := r.Pause(t.Context(), v); err != nil {
				t.Fatalf("Pause = %v", err)
			}
			if got := calls.pause.Load(); got != tc.wantPauseCalls {
				t.Fatalf("native pause calls = %d, want %d", got, tc.wantPauseCalls)
			}
			if tc.wantPauseCalls == 0 && flushes.Load() != 0 {
				t.Fatalf("flushed a guest that is paused already")
			}
			if queries.Load() != 1 {
				t.Fatalf("live state queries = %d, want 1", queries.Load())
			}
			if !pausedFlag(v) || uncertainFlag(v) {
				t.Fatalf("paused = %v, uncertain = %v; want paused and confirmed", pausedFlag(v), uncertainFlag(v))
			}
		})
	}
}

func TestResumeReconcilesLiveStateAfterUncertainTransition(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		live            string
		wantResumeCalls int32
	}{
		{"resume had applied", hcsStateRunning, 0},
		{"resume had not applied", hcsStatePaused, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, v, calls := newPauseTestRuntime(t, true, nil)
			v.stateUncertain = true
			liveState(v, tc.live, nil)
			if err := r.Resume(t.Context(), v); err != nil {
				t.Fatalf("Resume = %v", err)
			}
			if got := calls.resume.Load(); got != tc.wantResumeCalls {
				t.Fatalf("native resume calls = %d, want %d", got, tc.wantResumeCalls)
			}
			if pausedFlag(v) || uncertainFlag(v) {
				t.Fatalf("paused = %v, uncertain = %v; want running and confirmed", pausedFlag(v), uncertainFlag(v))
			}
		})
	}
}

func TestPauseResumeWithoutUncertaintyDoNotQueryTheLiveState(t *testing.T) {
	t.Parallel()
	r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return nil })
	queries := liveState(v, hcsStatePaused, nil)
	if err := r.Pause(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	if err := r.Resume(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	if queries.Load() != 0 || calls.pause.Load() != 1 || calls.resume.Load() != 1 {
		t.Fatalf("queries = %d, pauses = %d, resumes = %d; want 0, 1, 1", queries.Load(), calls.pause.Load(), calls.resume.Load())
	}
}

func TestReconcileReadbackFailure(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"pause", "resume"} {
		t.Run("unreadable "+name, func(t *testing.T) {
			r, v, calls := newPauseTestRuntime(t, name == "resume", func(context.Context, *vm) error { return nil })
			v.stateUncertain = true
			liveState(v, "", errors.New("hcs: query failed"))
			move := r.Pause
			if name == "resume" {
				move = r.Resume
			}
			err := move(t.Context(), v)
			if !errors.Is(err, vmruntime.ErrStateUncertain) {
				t.Fatalf("%s = %v, want ErrStateUncertain so the manager sends it again", name, err)
			}
			if calls.pause.Load() != 0 || calls.resume.Load() != 0 || !uncertainFlag(v) {
				t.Fatalf("native calls = %d/%d, uncertain = %v; want no native call and still uncertain", calls.pause.Load(), calls.resume.Load(), uncertainFlag(v))
			}
		})
	}
	t.Run("system gone", func(t *testing.T) {
		r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return nil })
		v.stateUncertain = true
		gone := &hcsError{op: "HcsGetComputeSystemProperties", hr: hrSystemNotFound, waited: true}
		liveState(v, "", gone)
		err := r.Pause(t.Context(), v)
		if err != error(gone) || errors.Is(err, vmruntime.ErrStateUncertain) || calls.pause.Load() != 0 {
			t.Fatalf("Pause = %v with %d native calls, want the not-found error and no native call", err, calls.pause.Load())
		}
	})
}

// TestPauseResumeDeadlineBoundWaitIsUncertain checks that the context deadline
// that bounds the native wait composes with the uncertain-state handling: a
// wait that ended at the deadline marks the VM uncertain, so the next pause
// or resume reads the live state first. The fakes return the errors that
// hcsRunWithin returns when it ends the wait at the deadline.
func TestPauseResumeDeadlineBoundWaitIsUncertain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"wait ended at the deadline", &hcsError{op: "HcsPauseComputeSystem", hr: hrOperationTimeout, waited: true}},
		{"deadline ended after the call started", &deadlineAfterStartError{op: "HcsPauseComputeSystem"}},
	} {
		for _, transition := range []string{"pause", "resume"} {
			t.Run(tc.name+"/"+transition, func(t *testing.T) {
				r, v, _ := newPauseTestRuntime(t, transition == "resume", func(context.Context, *vm) error { return nil })
				ended := func(deadline time.Time) error {
					if deadline.IsZero() {
						t.Error("native wait has no deadline")
					}
					return tc.err
				}
				v.sys.pauseFn, v.sys.resumeFn = ended, ended
				ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
				defer cancel()
				var err error
				if transition == "pause" {
					err = r.Pause(ctx, v)
				} else {
					err = r.Resume(ctx, v)
				}
				if !errors.Is(err, vmruntime.ErrStateUncertain) {
					t.Fatalf("%s = %v, want ErrStateUncertain", transition, err)
				}
				if pausedFlag(v) != (transition == "resume") || !uncertainFlag(v) {
					t.Fatalf("paused = %v, uncertain = %v; want the record kept and marked uncertain", pausedFlag(v), uncertainFlag(v))
				}
			})
		}
	}
}

// TestReconcileReadbackIsBoundedByTheContextDeadline checks that the property
// query of a recovery readback receives the command deadline, so the HCS wait
// does not fall back to the default hcsOperationTimeout.
func TestReconcileReadbackIsBoundedByTheContextDeadline(t *testing.T) {
	t.Parallel()
	deadline := time.Now().Add(time.Hour)
	for _, tc := range []struct {
		name string
		ctx  func(*testing.T) (context.Context, context.CancelFunc)
		want time.Time
	}{
		{"deadline", func(t *testing.T) (context.Context, context.CancelFunc) {
			return context.WithDeadline(t.Context(), deadline)
		}, deadline},
		{"no deadline", func(t *testing.T) (context.Context, context.CancelFunc) {
			return t.Context(), func() {}
		}, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, transition := range []string{"pause", "resume"} {
				r, v, _ := newPauseTestRuntime(t, transition == "resume", func(context.Context, *vm) error { return nil })
				v.stateUncertain = true
				var got time.Time
				v.sys.propertiesFn = func(d time.Time) (systemProperties, error) {
					got = d
					return systemProperties{State: hcsStateRunning}, nil
				}
				ctx, cancel := tc.ctx(t)
				var err error
				if transition == "pause" {
					err = r.Pause(ctx, v)
				} else {
					err = r.Resume(ctx, v)
				}
				cancel()
				if err != nil {
					t.Fatalf("%s = %v", transition, err)
				}
				if !got.Equal(tc.want) {
					t.Fatalf("%s: readback deadline = %v, want %v", transition, got, tc.want)
				}
			}
		})
	}
}

// TestReconcileReadbackTimeoutKeepsUncertaintyAndRetries covers a readback
// that ends at the command deadline: the error keeps the context cause and
// ErrStateUncertain, no native call follows, and a later command with a live
// context reads the live state and confirms it without sending the
// transition again.
func TestReconcileReadbackTimeoutKeepsUncertaintyAndRetries(t *testing.T) {
	t.Parallel()
	for _, transition := range []string{"pause", "resume"} {
		t.Run(transition, func(t *testing.T) {
			pause := transition == "pause"
			r, v, calls := newPauseTestRuntime(t, !pause, func(context.Context, *vm) error { return nil })
			v.stateUncertain = true
			// The readback waits until the deadline and fails the way
			// hcsRunWithin does when its wait ends at the deadline.
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			var queries atomic.Int32
			live := hcsStatePaused
			if !pause {
				live = hcsStateRunning
			}
			v.sys.propertiesFn = func(d time.Time) (systemProperties, error) {
				// The first readback runs under the command deadline. The
				// retry has a context without a deadline and keeps the
				// default bounded wait, which is the zero deadline.
				if n := queries.Add(1); n == 1 && d.IsZero() {
					t.Error("readback under a command deadline has no deadline")
				} else if n > 1 && !d.IsZero() {
					t.Errorf("readback without a command deadline got deadline %v, want the zero default", d)
				}
				if ctx.Err() == nil {
					<-ctx.Done()
					return systemProperties{}, &hcsError{op: "HcsGetComputeSystemProperties", hr: hrOperationTimeout, waited: true}
				}
				return systemProperties{State: live}, nil
			}
			move := r.Resume
			if pause {
				move = r.Pause
			}
			err := move(ctx, v)
			if !errors.Is(err, vmruntime.ErrStateUncertain) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("%s = %v, want ErrStateUncertain and context.DeadlineExceeded", transition, err)
			}
			if calls.pause.Load() != 0 || calls.resume.Load() != 0 || !uncertainFlag(v) || pausedFlag(v) == pause {
				t.Fatalf("native calls = %d/%d, uncertain = %v, paused = %v; want no native call, still uncertain and the record kept",
					calls.pause.Load(), calls.resume.Load(), uncertainFlag(v), pausedFlag(v))
			}
			// A later command with a live context confirms the live state.
			if err := move(t.Context(), v); err != nil {
				t.Fatalf("retry %s = %v", transition, err)
			}
			if queries.Load() != 2 || calls.pause.Load() != 0 || calls.resume.Load() != 0 {
				t.Fatalf("queries = %d, native calls = %d/%d; want 2 queries and no repeated transition", queries.Load(), calls.pause.Load(), calls.resume.Load())
			}
			if uncertainFlag(v) || pausedFlag(v) != pause {
				t.Fatalf("paused = %v, uncertain = %v; want the confirmed live state", pausedFlag(v), uncertainFlag(v))
			}
		})
	}
}

// TestReconcileLateMatchingReadbackDoesNotSucceed covers a readback that
// reports a matching state only after the command context ended: the command
// fails and the record keeps its uncertainty, so the next command can confirm
// the state itself.
func TestReconcileLateMatchingReadbackDoesNotSucceed(t *testing.T) {
	t.Parallel()
	for _, transition := range []string{"pause", "resume"} {
		t.Run(transition, func(t *testing.T) {
			pause := transition == "pause"
			r, v, calls := newPauseTestRuntime(t, !pause, func(context.Context, *vm) error { return nil })
			v.stateUncertain = true
			live := hcsStateRunning
			if pause {
				live = hcsStatePaused
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			v.sys.propertiesFn = func(time.Time) (systemProperties, error) {
				cancel() // The command ends while the query runs.
				return systemProperties{State: live}, nil
			}
			move := r.Resume
			if pause {
				move = r.Pause
			}
			err := move(ctx, v)
			if !errors.Is(err, context.Canceled) || !errors.Is(err, vmruntime.ErrStateUncertain) {
				t.Fatalf("%s = %v, want context.Canceled and ErrStateUncertain", transition, err)
			}
			if !uncertainFlag(v) || pausedFlag(v) == pause || calls.pause.Load() != 0 || calls.resume.Load() != 0 {
				t.Fatalf("paused = %v, uncertain = %v, native calls = %d/%d; want the late result unused",
					pausedFlag(v), uncertainFlag(v), calls.pause.Load(), calls.resume.Load())
			}
		})
	}
}
