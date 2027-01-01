// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

func TestIsNotFoundOrStopped(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		want bool
	}{
		// HcsOpenComputeSystem of computecore.dll returns 0x8037010e for an
		// unknown compute system ID.
		{&hcsError{op: "HcsOpenComputeSystem", hr: 0x8037010e}, true},
		{&hcsError{op: "HcsTerminateComputeSystem", hr: 0x80370110}, true},
		{&hcsError{op: "HcsOpenComputeSystem", hr: 0xc037010e}, true},
		{&hcsError{op: "HcsTerminateComputeSystem", hr: 0xc0370110}, true},
		{fmt.Errorf("wrapped: %w", &hcsError{op: "HcsOpenComputeSystem", hr: 0x8037010e}), true},
		{&hcsError{op: "HcsOpenComputeSystem", hr: 0x80070005}, false},
		{errors.New("other"), false},
	} {
		if got := isNotFoundOrStopped(tc.err); got != tc.want {
			t.Errorf("isNotFoundOrStopped(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestConfirmedSystemExit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, json string
		want       bool
		wantErr    bool
	}{
		{"absent", `[]`, true, false},
		{"stopped", `[{"Id":"OWNSAND-VM","State":"Stopped"}]`, true, false},
		{"stopped flag", `[{"Id":"ownsand-vm","Stopped":true}]`, true, false},
		{"running", `[{"Id":"ownsand-vm","State":"Running"}]`, false, false},
		{"paused", `[{"Id":"ownsand-vm","State":"Paused"}]`, false, false},
		{"created", `[{"Id":"ownsand-vm","State":"Created","Stopped":true}]`, false, false},
		{"unknown state", `[{"Id":"ownsand-vm"}]`, false, false},
		{"missing result", `null`, false, true},
		{"wrong ID", `[{"Id":"another-vm","State":"Stopped"}]`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var list []systemProperties
			if err := json.Unmarshal([]byte(tc.json), &list); err != nil {
				t.Fatal(err)
			}
			got, err := confirmedSystemExit("ownsand-vm", list)
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("confirmedSystemExit = %v, %v, want confirmed %v and error %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestVMWatcherReleasesHandleDuringStatusQuery(t *testing.T) {
	t.Parallel()
	sys := fakeSystem(neverExits)
	registerFakeCallback(t, sys)
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	sys.verifyExitFn = func(string, time.Time) (bool, error) {
		close(started)
		<-release
		return false, nil
	}
	v := &vm{exited: make(chan struct{})}
	v.attachSystem(sys)
	notifySystem(sys, hcsEventServiceDisconnect)
	waitForSignal(t, started, "status query")
	sys.close()
	waitForSignal(t, v.watchDone, "exit watcher")
	requireOpenSignal(t, v.Exited(), "VM exit")
	notifySystem(sys, hcsEventSystemExited)
	requireOpenSignal(t, sys.exited, "system exit after callback registration removal")
}

func TestWaitExitBoundsDisconnectQuery(t *testing.T) {
	t.Parallel()
	sys := fakeSystem(neverExits)
	registerFakeCallback(t, sys)
	type request struct {
		id       string
		deadline time.Time
	}
	query := make(chan request, 1)
	release := make(chan struct{})
	defer close(release)
	sys.verifyExitFn = func(id string, deadline time.Time) (bool, error) {
		query <- request{id, deadline}
		<-release
		return false, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	wantDeadline, _ := ctx.Deadline()
	notifySystem(sys, hcsEventServiceDisconnect)
	exited := make(chan error, 1)
	go func() { exited <- sys.waitExit(ctx) }()
	select {
	case got := <-query:
		if got.id != sys.id || !got.deadline.Equal(wantDeadline) {
			t.Errorf("query = %+v, want ID %s and deadline %v", got, sys.id, wantDeadline)
		}
	case <-ctx.Done():
		t.Fatal("waitExit did not query HCS after disconnect")
	}
	notifySystem(sys, hcsEventSystemExited)
	// Bound the final wait so a waitExit that blocks on the stalled verifier
	// reports its own failure instead of hanging until the test binary times out.
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("waitExit = %v after exit notification", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waitExit did not return after exit notification while the HCS status query was blocked")
	}
}

func TestVMWatcherRetriesAfterDisconnect(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		first     []systemProperties
		confirmed []systemProperties
	}{
		{
			name:      "running then stopped",
			first:     []systemProperties{{ID: "fake", State: "Running"}},
			confirmed: []systemProperties{{ID: "fake", State: "Stopped"}},
		},
		{name: "query error then absent", confirmed: []systemProperties{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sys := fakeSystem(neverExits)
			registerFakeCallback(t, sys)
			first := make(chan struct{})
			retry := make(chan struct{})
			confirm := make(chan struct{})
			defer close(confirm)
			var queries atomic.Int32
			sys.verifyExitFn = func(id string, _ time.Time) (bool, error) {
				if queries.Add(1) == 1 {
					close(first)
					if tc.first == nil {
						return false, errors.New("HCS temporarily unavailable")
					}
					return confirmedSystemExit(id, tc.first)
				}
				close(retry)
				<-confirm
				return confirmedSystemExit(id, tc.confirmed)
			}
			v := &vm{exited: make(chan struct{})}
			v.attachSystem(sys)
			notifySystem(sys, hcsEventServiceDisconnect)
			waitForSignal(t, first, "first status query")
			waitForSignal(t, retry, "retried status query")
			requireOpenSignal(t, v.Exited(), "VM exit")
			requireOpenSignal(t, v.watchDone, "exit watcher")
			// Release the retry without delivering an exit callback.
			confirm <- struct{}{}
			waitForSignal(t, v.Exited(), "VM exit")
			waitForSignal(t, v.watchDone, "exit watcher")
			if got := queries.Load(); got != 2 {
				t.Fatalf("status queries = %d, want 2", got)
			}
		})
	}
}

func TestTransitionErrorMarksOnlyAWaitTimeoutUncertain(t *testing.T) {
	t.Parallel()
	timeout := &hcsError{op: "HcsPauseComputeSystem", hr: hrOperationTimeout, waited: true}
	for _, tc := range []struct {
		name          string
		err           error
		wantUncertain bool
	}{
		{"wait timeout", timeout, true},
		{"wrapped wait timeout", fmt.Errorf("wrapped: %w", timeout), true},
		// hcsRunWithin ends the wait at the caller deadline, or after the HCS
		// accepted the call and the deadline had passed before the wait.
		{"deadline after the call started", &deadlineAfterStartError{op: "HcsPauseComputeSystem"}, true},
		{"deadline before the call", context.DeadlineExceeded, false},
		// The call itself failed, so the HCS started no operation.
		{"rejected call with the timeout HRESULT", &hcsError{op: "HcsPauseComputeSystem", hr: hrOperationTimeout}, false},
		// HCS_E_INVALID_STATE of an operation that finished: a definite outcome.
		{"definite rejection", &hcsError{op: "HcsPauseComputeSystem", hr: 0x80370105, waited: true}, false},
		{"other error", errors.New("other"), false},
		{"no error", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := transitionError(tc.err)
			if uncertain := errors.Is(got, vmruntime.ErrStateUncertain); uncertain != tc.wantUncertain {
				t.Fatalf("transitionError(%v) = %v, uncertain %v, want %v", tc.err, got, uncertain, tc.wantUncertain)
			}
			if tc.err == nil {
				if got != nil {
					t.Fatalf("transitionError(nil) = %v", got)
				}
				return
			}
			// Only an input that carries an hcsError must still expose it; a
			// plain error has none to lose and is returned as is.
			var inputHCS, gotHCS *hcsError
			if errors.As(tc.err, &inputHCS) {
				if !errors.As(got, &gotHCS) || gotHCS != inputHCS {
					t.Fatalf("transitionError(%v) = %v, lost the HCS error", tc.err, got)
				}
			} else if tc.wantUncertain {
				if !errors.Is(got, tc.err) {
					t.Fatalf("transitionError(%v) = %v, lost the cause", tc.err, got)
				}
				if errors.Is(tc.err, context.DeadlineExceeded) && !errors.Is(got, context.DeadlineExceeded) {
					t.Fatalf("transitionError(%v) = %v, lost context.DeadlineExceeded", tc.err, got)
				}
			} else if got != tc.err {
				t.Fatalf("transitionError(%v) = %v, want the non-HCS error unchanged", tc.err, got)
			}
			if !tc.wantUncertain && got != tc.err {
				t.Fatalf("transitionError(%v) = %v, want the error unchanged", tc.err, got)
			}
		})
	}
}

func TestSystemPauseResumeClassifyTheCallError(t *testing.T) {
	t.Parallel()
	timeout := &hcsError{op: "HcsPauseComputeSystem", hr: hrOperationTimeout, waited: true}
	rejected := &hcsError{op: "HcsPauseComputeSystem", hr: 0x80370105, waited: true}
	s := newSystem("fake", 0)
	for name, call := range map[string]func(fn func() error) error{
		"pause": func(fn func() error) error {
			s.pauseFn = func(time.Time) error { return fn() }
			return s.pause(time.Time{})
		},
		"resume": func(fn func() error) error {
			s.resumeFn = func(time.Time) error { return fn() }
			return s.resume(time.Time{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := call(func() error { return timeout }); !errors.Is(err, vmruntime.ErrStateUncertain) || !errors.Is(err, error(timeout)) {
				t.Fatalf("timeout = %v, want ErrStateUncertain that wraps the HCS error", err)
			}
			if err := call(func() error { return rejected }); err != error(rejected) {
				t.Fatalf("rejection = %v, want it unchanged", err)
			}
			if err := call(func() error { return nil }); err != nil {
				t.Fatalf("success = %v", err)
			}
		})
	}
}

// TestSystemPauseResumeClassifyTheDeadlineBoundWait checks that the errors of
// the deadline-bound wait (hcsRunWithin) compose with the uncertain-state
// classification: a wait that ended at the deadline, or a deadline that ended
// after the HCS accepted the call, is uncertain and still matches
// context.DeadlineExceeded; a deadline that ended before the call is not.
func TestSystemPauseResumeClassifyTheDeadlineBoundWait(t *testing.T) {
	t.Parallel()
	deadline := time.Now().Add(time.Hour)
	s := newSystem("fake", 0)
	for name, call := range map[string]func(err error) error{
		"pause": func(err error) error {
			s.pauseFn = func(got time.Time) error {
				if !got.Equal(deadline) {
					t.Errorf("pause passed deadline %v, want %v", got, deadline)
				}
				return err
			}
			return s.pause(deadline)
		},
		"resume": func(err error) error {
			s.resumeFn = func(got time.Time) error {
				if !got.Equal(deadline) {
					t.Errorf("resume passed deadline %v, want %v", got, deadline)
				}
				return err
			}
			return s.resume(deadline)
		},
	} {
		t.Run(name, func(t *testing.T) {
			started := &deadlineAfterStartError{op: "HcsPauseComputeSystem"}
			if err := call(started); !errors.Is(err, vmruntime.ErrStateUncertain) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("deadline after the call started = %v, want ErrStateUncertain and context.DeadlineExceeded", err)
			}
			waited := &hcsError{op: "HcsPauseComputeSystem", hr: hrOperationTimeout, waited: true}
			if err := call(waited); !errors.Is(err, vmruntime.ErrStateUncertain) {
				t.Fatalf("wait that ended at the deadline = %v, want ErrStateUncertain", err)
			}
			if err := call(context.DeadlineExceeded); err != context.DeadlineExceeded {
				t.Fatalf("deadline before the call = %v, want it unchanged and certain", err)
			}
		})
	}
}

// fakeNativeOps replaces the native operation calls of hcsRunContext. wait
// calls fn for each slice; the fake clock advances by the length of the slice
// unless fn changes it.
type fakeNativeOps struct {
	creates, closes int
	closed          map[uintptr]int
	clock           time.Time
	slices          []time.Duration
}

func installFakeNativeOps(t *testing.T, wait func(f *fakeNativeOps, timeout time.Duration) opWaitResult) *fakeNativeOps {
	t.Helper()
	// The fake clock starts an hour ahead of the real one, so a context
	// deadline that a test derives from it cannot end by the real clock before
	// the loop under test compares it with the fake clock.
	f := &fakeNativeOps{closed: map[uintptr]int{}, clock: time.Now().Add(time.Hour)}
	orig := nativeOperations
	nativeOperations = hcsNative{
		create: func() (uintptr, error) { f.creates++; return 7, nil },
		close:  func(op uintptr) { f.closes++; f.closed[op]++ },
		wait: func(_ uintptr, timeout time.Duration) opWaitResult {
			f.slices = append(f.slices, timeout)
			f.clock = f.clock.Add(timeout)
			return wait(f, timeout)
		},
		now: func() time.Time { return f.clock },
	}
	t.Cleanup(func() { nativeOperations = orig })
	return f
}

func TestHCSRunContextCanceledBeforeTheCallStartsNoOperation(t *testing.T) { //nolint:paralleltest // Not parallel: replaces nativeOperations.
	f := installFakeNativeOps(t, func(*fakeNativeOps, time.Duration) opWaitResult { return opWaitResult{} })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	submitted := false
	_, err := hcsRunContext(ctx, "HcsEnumerateComputeSystems", func(uintptr) uintptr { submitted = true; return 0 })
	if !errors.Is(err, context.Canceled) || submitted || f.creates != 0 {
		t.Fatalf("error = %v, submitted %v, creates %d, want context.Canceled and no native call", err, submitted, f.creates)
	}
}

func TestHCSRunContextCanceledWhileCreatingOperationStartsNoCall(t *testing.T) { //nolint:paralleltest // Not parallel: replaces nativeOperations.
	ctx, cancel := context.WithCancel(t.Context())
	f := installFakeNativeOps(t, func(*fakeNativeOps, time.Duration) opWaitResult { return opWaitResult{} })
	create := nativeOperations.create
	nativeOperations.create = func() (uintptr, error) {
		op, err := create()
		cancel() // the caller gives up while the operation handle is prepared
		return op, err
	}
	submitted := false
	_, err := hcsRunContext(ctx, "HcsEnumerateComputeSystems", func(uintptr) uintptr { submitted = true; return 0 })
	if !errors.Is(err, context.Canceled) || submitted || len(f.slices) != 0 {
		t.Fatalf("error = %v, submitted %v, slices %v; want context.Canceled and no call or wait", err, submitted, f.slices)
	}
	if f.creates != 1 || f.closes != 1 || f.closed[7] != 1 {
		t.Fatalf("creates %d, closes %d, closed[7] %d; want one operation closed once", f.creates, f.closes, f.closed[7])
	}
}

func TestHCSRunContextCancelWhilePendingClosesTheOperationOnce(t *testing.T) { //nolint:paralleltest // Not parallel: replaces nativeOperations.
	ctx, cancel := context.WithCancel(t.Context())
	f := installFakeNativeOps(t, func(f *fakeNativeOps, _ time.Duration) opWaitResult {
		cancel() // the caller gives up during the first slice
		return opWaitResult{hr: hrOperationTimeout}
	})
	_, err := hcsRunContext(ctx, "HcsEnumerateComputeSystems", func(uintptr) uintptr { return 0 })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if f.creates != 1 || f.closes != 1 || f.closed[7] != 1 || len(f.slices) != 1 || f.slices[0] != opWaitInterval {
		t.Fatalf("creates %d, closes %d, slices %v; want one operation, closed once, one %v slice", f.creates, f.closes, f.slices, opWaitInterval)
	}
}

func TestHCSRunContextDeadlineShorterThanTheInterval(t *testing.T) { //nolint:paralleltest // Not parallel: replaces nativeOperations.
	f := installFakeNativeOps(t, func(*fakeNativeOps, time.Duration) opWaitResult { return opWaitResult{hr: hrOperationTimeout} })
	ctx, cancel := context.WithDeadline(t.Context(), f.clock.Add(250*time.Millisecond))
	defer cancel()
	_, err := hcsRunContext(ctx, "HcsEnumerateComputeSystems", func(uintptr) uintptr { return 0 })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded", err)
	}
	if len(f.slices) != 1 || f.slices[0] != 250*time.Millisecond || f.closes != 1 {
		t.Fatalf("slices %v, closes %d; want one 250ms slice and one close", f.slices, f.closes)
	}
}

func TestHCSRunContextFinalTimeoutKeepsTheHCSDiagnostic(t *testing.T) { //nolint:paralleltest // Not parallel: replaces nativeOperations.
	f := installFakeNativeOps(t, func(*fakeNativeOps, time.Duration) opWaitResult {
		return opWaitResult{hr: hrOperationTimeout, doc: `{"Error":-2143878888,"ErrorMessage":"still pending"}`}
	})
	_, err := hcsRunContext(t.Context(), "HcsEnumerateComputeSystems", func(uintptr) uintptr { return 0 })
	var he *hcsError
	if !errors.As(err, &he) || he.hr != hrOperationTimeout || !he.waited || !strings.Contains(err.Error(), "still pending") {
		t.Fatalf("error = %v, want the waited HCS timeout with its diagnostic", err)
	}
	if len(f.slices) != int(hcsOperationTimeout/opWaitInterval) || f.closes != 1 {
		t.Fatalf("%d slices, %d closes; want the full %v budget in %v slices and one close", len(f.slices), f.closes, hcsOperationTimeout, opWaitInterval)
	}
}

func TestHCSRunContextLiveContextReturnsResultAndFailure(t *testing.T) { //nolint:paralleltest // Not parallel: replaces nativeOperations.
	installFakeNativeOps(t, func(f *fakeNativeOps, _ time.Duration) opWaitResult {
		if len(f.slices) == 1 {
			return opWaitResult{hr: hrOperationTimeout}
		}
		return opWaitResult{doc: "[]"}
	})
	doc, err := hcsRunContext(t.Context(), "HcsEnumerateComputeSystems", func(uintptr) uintptr { return 0 })
	if err != nil || doc != "[]" {
		t.Fatalf("result = %q, %v, want the document after one timed-out slice", doc, err)
	}
	installFakeNativeOps(t, func(*fakeNativeOps, time.Duration) opWaitResult {
		return opWaitResult{hr: 0x80070005, doc: "denied"}
	})
	_, err = hcsRunContext(t.Context(), "HcsEnumerateComputeSystems", func(uintptr) uintptr { return 0 })
	var he *hcsError
	if !errors.As(err, &he) || he.hr != 0x80070005 || !he.waited || he.result != "denied" {
		t.Fatalf("error = %v, want the genuine HCS failure", err)
	}
	installFakeNativeOps(t, func(*fakeNativeOps, time.Duration) opWaitResult { return opWaitResult{} })
	_, err = hcsRunContext(t.Context(), "HcsEnumerateComputeSystems", func(uintptr) uintptr { return 0x80070005 })
	if !errors.As(err, &he) || he.waited || he.hr != 0x80070005 {
		t.Fatalf("error = %v, want the rejected call", err)
	}
}
