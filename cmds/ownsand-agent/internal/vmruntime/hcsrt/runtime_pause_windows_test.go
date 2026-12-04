// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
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

// TestPauseResumePassContextDeadlineToNativeWait checks that the native HCS
// wait is bounded by the context: the seam receives the context deadline, or
// the zero time (the default HCS timeout) when the context has none.
func TestPauseResumePassContextDeadlineToNativeWait(t *testing.T) {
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
