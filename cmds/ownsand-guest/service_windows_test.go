// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

func TestServiceLogSetupFailurePreservesExitCode(t *testing.T) {
	for _, tc := range []struct {
		name      string
		prepare   func(*testing.T, string)
		operation string
		code      windows.Errno
	}{
		{
			name: "mkdir",
			prepare: func(t *testing.T, state string) {
				writeFile(t, state, "occupied")
			},
			operation: "could not create the service state directory",
			code:      windows.ERROR_PATH_NOT_FOUND,
		},
		{
			name: "open",
			prepare: func(t *testing.T, state string) {
				if err := os.MkdirAll(filepath.Join(state, logFile), 0o700); err != nil {
					t.Fatal(err)
				}
			},
			operation: "could not open guest.log",
			code:      windows.ERROR_ACCESS_DENIED,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "private-state")
			tc.prepare(t, state)
			var events []string
			h := &serviceHandler{
				args: []string{"--state-dir", state, "--log-level", "info"},
				reportStartupError: func(message string) error {
					events = append(events, message)
					return errors.New("event log unavailable")
				},
			}
			specific, code := h.Execute(nil, nil, make(chan svc.Status, 2))
			if !specific || code != 1 || h.code != 1 {
				t.Fatalf("service-specific = %t, code = %d, process exit = %d; want true, 1, 1", specific, code, h.code)
			}
			want := fmt.Sprintf("%s (Windows error %d: %v)", tc.operation, tc.code, tc.code)
			if len(events) != 1 || events[0] != want || strings.Contains(events[0], "private-state") {
				t.Fatalf("got events %q, want one event %q", events, want)
			}
		})
	}
}

func TestServiceLogFailureOmitsUnknownCause(t *testing.T) {
	err := &logSetupError{operation: openGuestLog, cause: errors.New("private state path")}
	if got := serviceLogFailure(err); got != "could not open guest.log" {
		t.Fatalf("unexpected diagnostic %q", got)
	}
}

// TestOpenServiceLogKeepsArchiveHeldByAnotherHandle reproduces the Windows
// failure that the portable tests stand in for: a handle without
// FILE_SHARE_DELETE (the share mode of os.Open) on the archive makes the
// rename of the log fail with a sharing violation. It needs no elevation.
func TestOpenServiceLogKeepsArchiveHeldByAnotherHandle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logFile)
	archive := path + ".1"
	// One byte over the limit; Truncate extends the file with zeros.
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	// An open handle keeps Windows from deleting the temporary directory, so
	// a failure before the explicit close must still close the handles.
	fOpen := true
	t.Cleanup(func() {
		if fOpen {
			_ = f.Close()
		}
	})
	if err := f.Truncate(logRotateBytes + 1); err != nil {
		t.Fatal(err)
	}
	fOpen = false
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, archive, "archive content")

	held, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	heldOpen := true
	t.Cleanup(func() {
		if heldOpen {
			_ = held.Close()
		}
	})

	h := &serviceHandler{reportStartupError: func(message string) error {
		t.Errorf("unexpected startup event: %s", message)
		return nil
	}}
	first, err := h.openServiceLog(dir)
	if err != nil {
		t.Fatalf("openServiceLog with a held archive: %v", err)
	}
	firstOpen := true
	t.Cleanup(func() {
		if firstOpen {
			_ = first.Close()
		}
	})
	if len(first.Notes) != 1 {
		t.Fatalf("got %d notes with a held archive, want 1", len(first.Notes))
	}
	firstOpen = false
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, archive); got != "archive content" {
		t.Fatalf("archive %q after the failed rotation", got)
	}

	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	heldOpen = false
	second, err := h.openServiceLog(dir)
	if err != nil {
		t.Fatalf("openServiceLog after the release: %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if len(second.Notes) != 0 {
		t.Fatalf("got %d notes after the release, want none", len(second.Notes))
	}
	st, err := os.Stat(archive)
	if err != nil || st.Size() != logRotateBytes+1 {
		t.Fatalf("the log did not rotate to the archive: %v, %v", st, err)
	}
	if st, err := os.Stat(path); err != nil || st.Size() != 0 {
		t.Fatalf("the new active log is not empty: %v, %v", st, err)
	}
}

// executeFixture runs Execute with a stand-in for the helper and records
// the statuses that it reports.
type executeFixture struct {
	// handler is the service handler under test. Read its code only after
	// finish returned.
	handler  *serviceHandler
	requests chan svc.ChangeRequest
	status   chan svc.Status
	hooks    chan runHooks
	result   chan executeResult
	// wait bounds the delivery of a control and the start of the helper.
	wait time.Duration
	// abort ends the stand-in helper when the test ends, so that a failed
	// assertion does not leave it waiting for a stop that never comes.
	abort     chan struct{}
	abortOnce sync.Once
	// done closes after Execute returned and its result is queued in result.
	// Unlike result, it stays readable after finish consumed the result, so
	// the teardown can wait for Execute without taking the result.
	done chan struct{}
}

// abortHelper ends the stand-in helper. It is safe to call more than once.
func (f *executeFixture) abortHelper() { f.abortOnce.Do(func() { close(f.abort) }) }

// fixtureWait is the default bound of every wait of the execute fixture, so
// that a regression fails with a diagnostic instead of hanging until the
// test timeout.
const fixtureWait = 10 * time.Second

type executeResult struct {
	specific bool
	code     uint32
}

// startExecute starts Execute with serve as its helper. serve receives the
// context and the hooks of the helper. The context also ends when the test
// ends.
func startExecute(t *testing.T, serve func(context.Context, runHooks) int) *executeFixture {
	t.Helper()
	return startExecuteWith(t, make(chan svc.ChangeRequest), make(chan svc.Status, 64), serve)
}

// startExecuteWith is startExecute with the request and status channels of
// the caller, so that a test can queue requests before Execute reads them
// or hold Execute at a status report.
func startExecuteWith(t *testing.T, requests chan svc.ChangeRequest, status chan svc.Status, serve func(context.Context, runHooks) int) *executeFixture {
	t.Helper()
	f := &executeFixture{
		requests: requests,
		status:   status,
		hooks:    make(chan runHooks, 1),
		result:   make(chan executeResult, 1),
		wait:     fixtureWait,
		abort:    make(chan struct{}),
		done:     make(chan struct{}),
	}
	t.Cleanup(f.abortHelper)
	h := &serviceHandler{
		reportStartupError: func(string) error { return nil },
		serve: func(ctx context.Context, _ []string, _ func(string) (logOutput, error), hooks runHooks) int {
			f.hooks <- hooks
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			go func() {
				select {
				case <-f.abort:
					cancel()
				case <-ctx.Done():
				}
			}()
			return serve(ctx, hooks)
		},
	}
	f.handler = h
	go func() {
		specific, code := h.Execute(nil, f.requests, f.status)
		f.result <- executeResult{specific, code}
		close(f.done)
	}()
	return f
}

// controlName names a control request for a diagnostic.
func controlName(cmd svc.Cmd) string {
	switch cmd {
	case svc.Stop:
		return "Stop"
	case svc.Shutdown:
		return "Shutdown"
	case svc.Interrogate:
		return "Interrogate"
	case svc.Pause:
		return "Pause"
	case svc.Continue:
		return "Continue"
	}
	return fmt.Sprintf("Cmd(%d)", uint32(cmd))
}

// trySend hands req to Execute over the unbuffered request channel, as the
// service control manager does. It returns an error that names the control
// when Execute returned first or does not take the control within f.wait.
// An early result stays queued for finish.
func (f *executeFixture) trySend(req svc.ChangeRequest) error {
	timer := time.NewTimer(f.wait)
	defer timer.Stop()
	select {
	case f.requests <- req:
		return nil
	case r := <-f.result:
		f.result <- r
		return fmt.Errorf("the service handler returned (service-specific %t, code %d) before it took the %s control", r.specific, r.code, controlName(req.Cmd))
	case <-timer.C:
		return fmt.Errorf("the service handler did not take the %s control within %v", controlName(req.Cmd), f.wait)
	}
}

// send is trySend that fails the test on an error.
func (f *executeFixture) send(t *testing.T, req svc.ChangeRequest) {
	t.Helper()
	if err := f.trySend(req); err != nil {
		t.Fatal(err)
	}
}

// tryStartedHooks waits for the hooks of the helper. It returns an error
// when Execute returned without starting the helper or does not start it
// within f.wait. An early result stays queued for finish.
func (f *executeFixture) tryStartedHooks() (runHooks, error) {
	timer := time.NewTimer(f.wait)
	defer timer.Stop()
	select {
	case hooks := <-f.hooks:
		return hooks, nil
	case r := <-f.result:
		f.result <- r
		return runHooks{}, fmt.Errorf("the service handler returned (service-specific %t, code %d) before it started the helper", r.specific, r.code)
	case <-timer.C:
		return runHooks{}, fmt.Errorf("the service handler did not start the helper within %v", f.wait)
	}
}

// startedHooks is tryStartedHooks that fails the test on an error.
func (f *executeFixture) startedHooks(t *testing.T) runHooks {
	t.Helper()
	hooks, err := f.tryStartedHooks()
	if err != nil {
		t.Fatal(err)
	}
	return hooks
}

func (f *executeFixture) next(t *testing.T) svc.Status {
	t.Helper()
	select {
	case s := <-f.status:
		return s
	case <-time.After(f.wait):
		t.Fatal("no status report")
		return svc.Status{}
	}
}

func (f *executeFixture) finish(t *testing.T) executeResult {
	t.Helper()
	select {
	case r := <-f.result:
		return r
	case <-time.After(f.wait):
		t.Fatal("Execute did not return")
		return executeResult{}
	}
}

// noStatus fails when Execute reports a status within d.
func (f *executeFixture) noStatus(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case s := <-f.status:
		t.Fatalf("unexpected status %+v", s)
	case <-time.After(d):
	}
}

// newIdleFixture returns a fixture without a running Execute, with the
// bound of a negative control.
func newIdleFixture(wait time.Duration) *executeFixture {
	return &executeFixture{
		requests: make(chan svc.ChangeRequest),
		status:   make(chan svc.Status, 1),
		hooks:    make(chan runHooks, 1),
		result:   make(chan executeResult, 1),
		wait:     wait,
		abort:    make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// TestExecuteFixtureReportsAControlThatExecuteDoesNotTake covers the
// failure reports of the fixture: a control that nobody takes and a service
// handler that returned early fail within the bound and name the control.
func TestExecuteFixtureReportsAControlThatExecuteDoesNotTake(t *testing.T) {
	t.Parallel()
	t.Run("missed control", func(t *testing.T) {
		t.Parallel()
		f := newIdleFixture(50 * time.Millisecond)
		start := time.Now()
		err := f.trySend(svc.ChangeRequest{Cmd: svc.Shutdown})
		if err == nil || !strings.Contains(err.Error(), "Shutdown") || !strings.Contains(err.Error(), "did not take") {
			t.Fatalf("trySend = %v, want a timeout that names the Shutdown control", err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("trySend took %v, want the fixture bound", elapsed)
		}
	})
	t.Run("early exit", func(t *testing.T) {
		t.Parallel()
		// A long bound shows that the early exit ends the wait, not the bound.
		f := newIdleFixture(time.Minute)
		f.result <- executeResult{specific: true, code: 3}
		err := f.trySend(svc.ChangeRequest{Cmd: svc.Stop})
		if err == nil || !strings.Contains(err.Error(), "Stop") || !strings.Contains(err.Error(), "code 3") {
			t.Fatalf("trySend = %v, want the early exit that names the Stop control", err)
		}
		if r := f.finish(t); !r.specific || r.code != 3 {
			t.Fatalf("finish = %+v, want the early result", r)
		}
	})
	t.Run("delivered", func(t *testing.T) {
		t.Parallel()
		f := newIdleFixture(time.Minute)
		got := make(chan svc.Cmd, 1)
		go func() { got <- (<-f.requests).Cmd }()
		if err := f.trySend(svc.ChangeRequest{Cmd: svc.Interrogate}); err != nil {
			t.Fatal(err)
		}
		if cmd := <-got; cmd != svc.Interrogate {
			t.Fatalf("Execute took %v, want Interrogate", cmd)
		}
	})
	t.Run("helper not started", func(t *testing.T) {
		t.Parallel()
		f := newIdleFixture(50 * time.Millisecond)
		if _, err := f.tryStartedHooks(); err == nil || !strings.Contains(err.Error(), "did not start the helper") {
			t.Fatalf("tryStartedHooks = %v, want a timeout", err)
		}
	})
	t.Run("early exit before the helper", func(t *testing.T) {
		t.Parallel()
		f := newIdleFixture(time.Minute)
		f.result <- executeResult{specific: true, code: 2}
		if _, err := f.tryStartedHooks(); err == nil || !strings.Contains(err.Error(), "code 2") {
			t.Fatalf("tryStartedHooks = %v, want the early exit", err)
		}
	})
	t.Run("helper started", func(t *testing.T) {
		t.Parallel()
		f := newIdleFixture(time.Minute)
		f.hooks <- runHooks{}
		if _, err := f.tryStartedHooks(); err != nil {
			t.Fatal(err)
		}
	})
}

// TestExecuteFixtureReleasesTheHelperWhenTheTestEnds checks that the
// cleanup of the fixture ends a helper that waits for a stop which a failed
// test never sends.
func TestExecuteFixtureReleasesTheHelperWhenTheTestEnds(t *testing.T) {
	t.Parallel()
	returned := make(chan struct{})
	t.Run("abandoned helper", func(t *testing.T) {
		f := startExecute(t, func(ctx context.Context, _ runHooks) int {
			defer close(returned)
			<-ctx.Done()
			return 0
		})
		f.startedHooks(t)
		// The subtest ends without a stop request.
	})
	select {
	case <-returned:
	case <-time.After(fixtureWait):
		t.Fatal("the helper still runs after the test that started it ended")
	}
}

func TestServiceHeldStartupDoesNotReportRunning(t *testing.T) {
	f := startExecute(t, func(ctx context.Context, _ runHooks) int {
		<-ctx.Done()
		return 0
	})
	pending := f.next(t)
	if pending.State != svc.StartPending || pending.Accepts != 0 || pending.WaitHint == 0 {
		t.Fatalf("first status %+v, want StartPending with a wait hint and no accepted controls", pending)
	}
	hooks := f.startedHooks(t)
	// The helper has not signalled readiness: the service stays pending.
	f.noStatus(t, 300*time.Millisecond)
	hooks.ready()
	running := f.next(t)
	if running.State != svc.Running || running.Accepts != svc.AcceptStop|svc.AcceptShutdown {
		t.Fatalf("status after readiness %+v, want Running accepting stop and shutdown", running)
	}
	// A second signal changes nothing.
	hooks.ready()
	f.noStatus(t, 100*time.Millisecond)
	f.send(t, svc.ChangeRequest{Cmd: svc.Stop})
	if s := f.next(t); s.State != svc.StopPending {
		t.Fatalf("status after stop %+v, want StopPending", s)
	}
	if r := f.finish(t); r.specific || r.code != 0 {
		t.Fatalf("Execute = %+v, want a plain exit", r)
	}
}

func TestServiceStartupFailureReturnsItsExitCodeWithoutRunning(t *testing.T) {
	f := startExecute(t, func(context.Context, runHooks) int { return 3 })
	r := f.finish(t)
	if !r.specific || r.code != 3 {
		t.Fatalf("Execute = %+v, want service-specific code 3", r)
	}
	close(f.status)
	for s := range f.status {
		if s.State == svc.Running {
			t.Fatalf("a failed startup reported Running: %+v", s)
		}
	}
}

// TestServiceInjectedStopDuringStartupEndsTheStartup injects a stop request
// straight into the handler's request channel while the startup is held. A
// real Service Control Manager can reject a stop request in StartPending
// because the service accepts no controls then (see
// TestServiceHeldStartupDoesNotReportRunning), so this checks only that a
// request that already reached the handler cancels the startup and ends the
// service cleanly.
func TestServiceInjectedStopDuringStartupEndsTheStartup(t *testing.T) {
	cancelled := make(chan struct{})
	f := startExecute(t, func(ctx context.Context, _ runHooks) int {
		<-ctx.Done()
		close(cancelled)
		return 0
	})
	if s := f.next(t); s.State != svc.StartPending || s.Accepts != 0 {
		t.Fatalf("first status %+v, want StartPending with no accepted controls", s)
	}
	f.send(t, svc.ChangeRequest{Cmd: svc.Stop})
	if s := f.next(t); s.State != svc.StopPending {
		t.Fatalf("status after the injected stop %+v, want StopPending", s)
	}
	if r := f.finish(t); r.specific || r.code != 0 {
		t.Fatalf("Execute = %+v, want a plain exit", r)
	}
	select {
	case <-cancelled:
	default:
		t.Fatal("the injected stop did not cancel the helper's context")
	}
}

func TestServiceStopWaitsForTheHelperToReturn(t *testing.T) {
	released := make(chan struct{})
	f := startExecute(t, func(ctx context.Context, hooks runHooks) int {
		hooks.ready()
		<-ctx.Done()
		// The disk growth child is reaped after the cancellation.
		time.Sleep(300 * time.Millisecond)
		close(released)
		return 0
	})
	f.next(t)
	if s := f.next(t); s.State != svc.Running {
		t.Fatalf("status %+v, want Running", s)
	}
	f.send(t, svc.ChangeRequest{Cmd: svc.Shutdown})
	if s := f.next(t); s.State != svc.StopPending {
		t.Fatalf("status after shutdown %+v, want StopPending", s)
	}
	f.finish(t)
	select {
	case <-released:
	default:
		t.Fatal("Execute returned before the helper returned")
	}
}

// TestServiceAcceptedStopExitsZeroWhenTheHelperFailsWhileStopping covers the
// stop branch of Execute deterministically: the helper fails only after the
// stop cancelled its context, so Execute reads the failure code while it
// waits for the helper. The accepted stop wins for the SCM result and for the
// process exit status. A helper that fails by itself keeps its code (see
// TestServiceHelperFailureWithoutStopKeepsItsExitCode).
func TestServiceAcceptedStopExitsZeroWhenTheHelperFailsWhileStopping(t *testing.T) {
	for _, ready := range []bool{false, true} {
		for _, cmd := range []svc.Cmd{svc.Stop, svc.Shutdown} {
			t.Run(fmt.Sprintf("ready=%v/cmd=%v", ready, cmd), func(t *testing.T) {
				f := startExecute(t, func(ctx context.Context, hooks runHooks) int {
					if ready {
						hooks.ready()
					}
					<-ctx.Done()
					return 3
				})
				f.next(t)
				if ready {
					if s := f.next(t); s.State != svc.Running {
						t.Fatalf("status %+v, want Running", s)
					}
				}
				f.send(t, svc.ChangeRequest{Cmd: cmd})
				if s := f.next(t); s.State != svc.StopPending {
					t.Fatalf("status after the stop %+v, want StopPending", s)
				}
				if r := f.finish(t); r.specific || r.code != 0 {
					t.Fatalf("Execute = %+v, want a plain exit", r)
				}
				if f.handler.code != 0 {
					t.Fatalf("process exit = %d, want 0 after an accepted stop", f.handler.code)
				}
			})
		}
	}
}

// acceptedStopWait bounds every wait of the accepted-stop test, so that a
// regression fails with a diagnostic instead of hanging until the test
// timeout.
const acceptedStopWait = 10 * time.Second

// statusCollector consumes the statuses of Execute on its own goroutine, as
// svc.Run does, so that Execute never waits for the test to read a report. It
// records every report and holds the consumer after the first report until
// resume is closed, which keeps Execute blocked at its next report.
type statusCollector struct {
	mu       sync.Mutex
	reports  []svc.Status
	resume   chan struct{}
	quit     chan struct{}
	finished chan struct{}
	once     sync.Once
	quitOnce sync.Once
}

func collectStatuses(status <-chan svc.Status) *statusCollector {
	c := &statusCollector{
		resume:   make(chan struct{}),
		quit:     make(chan struct{}),
		finished: make(chan struct{}),
	}
	go func() {
		defer close(c.finished)
		for first := true; ; first = false {
			select {
			case s := <-status:
				c.mu.Lock()
				c.reports = append(c.reports, s)
				c.mu.Unlock()
			case <-c.quit:
				return
			}
			if first {
				select {
				case <-c.resume:
				case <-c.quit:
					return
				}
			}
		}
	}()
	return c
}

// release lets the consumer take further reports.
func (c *statusCollector) release() { c.once.Do(func() { close(c.resume) }) }

// stop ends the consumer, joins its goroutine within wait and returns the
// reports that it recorded. Call it only after Execute returned: Execute
// sends no report then, and a report that is still in flight would be lost.
// It is safe to call more than once; every call joins the goroutine.
func (c *statusCollector) stop(wait time.Duration) ([]svc.Status, error) {
	c.release()
	c.quitOnce.Do(func() { close(c.quit) })
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-c.finished:
	case <-timer.C:
		return nil, fmt.Errorf("the status collector did not finish within %v after it was stopped", wait)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]svc.Status(nil), c.reports...), nil
}

// teardownStatusCollector ends a test that uses a statusCollector, on the
// success path and after an early failure alike, in one fixed order:
//
//  1. releaseGates lets the producer and the consumer proceed.
//  2. The consumer keeps draining until the producer (Execute) returned, so
//     the producer never blocks at a report that nobody takes.
//  3. The consumer is stopped and joined.
//
// Every wait is bounded by wait. The returned error names each phase that
// timed out, so a hang reports where it stopped. The collector is stopped
// even when the producer did not return, so that the consumer goroutine does
// not outlive the test. The function is idempotent and returns the reports
// that the collector recorded.
func teardownStatusCollector(collector *statusCollector, releaseGates func(), producerDone <-chan struct{}, wait time.Duration) ([]svc.Status, error) {
	releaseGates()
	collector.release()
	var errs []error
	timer := time.NewTimer(wait)
	select {
	case <-producerDone:
	case <-timer.C:
		errs = append(errs, fmt.Errorf("teardown phase \"wait for Execute to return\": Execute did not return within %v", wait))
	}
	timer.Stop()
	reports, err := collector.stop(wait)
	if err != nil {
		errs = append(errs, fmt.Errorf("teardown phase \"join the status collector\": %w", err))
	}
	return reports, errors.Join(errs...)
}

// teardown is teardownStatusCollector for the Execute of the fixture. It
// also aborts the stand-in helper, so that Execute can return after an
// early failure that left the helper waiting.
func (f *executeFixture) teardown(collector *statusCollector, releaseGates func(), wait time.Duration) ([]svc.Status, error) {
	f.abortHelper()
	return teardownStatusCollector(collector, releaseGates, f.done, wait)
}

// interrogateEcho is the CurrentStatus of the interrogate request of the
// accepted-stop test. Execute echoes it, which tells the echo from the
// reports of the service itself.
var interrogateEcho = svc.Status{State: svc.StartPending, CheckPoint: 99}

// TestServiceAcceptedStopWinsOverHelperFailure checks the invariant that a
// stop or shutdown request that Execute accepted before the helper failed
// ends the service as StopPending and a plain exit, never as the failure code
// that the recovery actions restart.
//
// The status consumer holds after the first report, so Execute blocks at its
// next report (the Running report, or the echo of an interrogate request when
// the helper does not signal readiness). While Execute is blocked there, the
// test queues the stop request and then lets the helper fail, so that Execute
// finds the helper's exit and the request ready together. Go picks between
// ready cases at random, so the loop covers the drain of takePendingStop and
// the stop case of the loop. The assertions hold for every order and do not
// depend on the scheduler; only the share of iterations that reach the drain
// does. TestTakePendingStop covers the drain deterministically. Every wait is
// bounded, and the status consumer runs on its own goroutine, so Execute can
// never wait for the test and the test never waits for the helper behind
// Execute.
func TestServiceAcceptedStopWinsOverHelperFailure(t *testing.T) {
	for _, ready := range []bool{false, true} {
		for _, cmd := range []svc.Cmd{svc.Stop, svc.Shutdown} {
			t.Run(fmt.Sprintf("ready=%v/cmd=%v", ready, cmd), func(t *testing.T) {
				for i := 0; i < 100; i++ {
					runAcceptedStopIteration(t, i, ready, cmd)
				}
			})
		}
	}
}

func runAcceptedStopIteration(t *testing.T, i int, ready bool, cmd svc.Cmd) {
	t.Helper()
	wait := func(what string, ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(acceptedStopWait):
			t.Fatalf("iteration %d: timed out after %v waiting for %s", i, acceptedStopWait, what)
		}
	}
	release := make(chan struct{})
	returned := make(chan struct{})
	var releaseOnce sync.Once
	letHelperFail := func() { releaseOnce.Do(func() { close(release) }) }
	status := make(chan svc.Status)
	collector := collectStatuses(status)
	f := startExecuteWith(t, make(chan svc.ChangeRequest, 4), status, func(_ context.Context, hooks runHooks) int {
		if ready {
			hooks.ready()
		}
		<-release
		close(returned)
		return 3
	})
	// Registered after the fixture, so it runs before the fixture's own
	// cleanup. When the test fails before the happy path ends, it releases the
	// gates, waits for Execute while the collector keeps draining, and then
	// joins the collector. The happy path runs the same teardown below.
	t.Cleanup(func() {
		if _, err := f.teardown(collector, letHelperFail, acceptedStopWait); err != nil {
			t.Errorf("iteration %d: %v", i, err)
		}
	})
	// Execute reports StartPending before it starts the helper, so the first
	// report has to be consumed first. The consumer does that on its own
	// goroutine; the helper is running once its hooks arrive.
	select {
	case <-f.hooks:
	case <-time.After(acceptedStopWait):
		t.Fatalf("iteration %d: timed out after %v waiting for Execute to start the helper", i, acceptedStopWait)
	}
	if !ready {
		// Without readiness Execute has no report of its own to block at:
		// make it block at the echo of an interrogate request instead.
		f.requests <- svc.ChangeRequest{Cmd: svc.Interrogate, CurrentStatus: interrogateEcho}
	}
	// The stop request is queued before the helper fails.
	f.requests <- svc.ChangeRequest{Cmd: cmd}
	letHelperFail()
	wait("the helper to return", returned)
	// Give the helper goroutine time to hand its exit code to Execute. This
	// only affects how often the drain path runs, never the assertions.
	time.Sleep(time.Millisecond)
	collector.release()
	r := f.finish(t)
	reports, err := f.teardown(collector, letHelperFail, acceptedStopWait)
	if err != nil {
		t.Fatalf("iteration %d: %v", i, err)
	}
	// Drop the echo of the interrogate request, which is not a report of the
	// service itself.
	var got []svc.Status
	for _, s := range reports {
		if s != interrogateEcho {
			got = append(got, s)
		}
	}
	if len(got) < 2 || got[0].State != svc.StartPending {
		t.Fatalf("iteration %d: reports %+v, want StartPending first and StopPending last", i, reports)
	}
	middle := got[1 : len(got)-1]
	if last := got[len(got)-1]; last.State != svc.StopPending {
		t.Fatalf("iteration %d: last report %+v, want StopPending (reports %+v)", i, last, reports)
	}
	for _, s := range middle {
		if s.State != svc.Running {
			t.Fatalf("iteration %d: unexpected report %+v before StopPending (reports %+v)", i, s, reports)
		}
		if !ready {
			t.Fatalf("iteration %d: Running reported without helper readiness (reports %+v)", i, reports)
		}
	}
	if len(middle) > 1 {
		t.Fatalf("iteration %d: %d Running reports, want at most one (reports %+v)", i, len(middle), reports)
	}
	if r.specific || r.code != 0 {
		t.Fatalf("iteration %d: Execute = %+v, want a plain exit because the accepted stop wins (reports %+v)", i, r, reports)
	}
	// The process exit status is the handler's code after svc.Run succeeds.
	if f.handler.code != 0 {
		t.Fatalf("iteration %d: process exit = %d, want 0 because the accepted stop wins (reports %+v)", i, f.handler.code, reports)
	}
}

// TestStatusCollectorTeardownAfterAnEarlyExit covers the teardown that a
// test runs when it fails before the happy path reaches the collector stop.
// The fake producer stands for Execute: it sends a report after the collector
// paused and, like Execute, never closes the status channel. The teardown has
// to release the gates, keep the collector draining until the producer
// returned, and then join the collector, so that no collector goroutine
// outlives the cleanup.
func TestStatusCollectorTeardownAfterAnEarlyExit(t *testing.T) {
	t.Parallel()
	first := svc.Status{State: svc.StartPending}
	second := svc.Status{State: svc.StopPending, CheckPoint: 2}
	status := make(chan svc.Status)
	collector := collectStatuses(status)
	producerDone := make(chan struct{})
	firstTaken := make(chan struct{})
	go func() {
		defer close(producerDone)
		status <- first
		close(firstTaken)
		// The collector holds after the first report, so this report blocks
		// until the teardown releases the collector.
		status <- second
	}()
	select {
	case <-firstTaken:
	case <-time.After(fixtureWait):
		t.Fatal("the collector did not take the first report")
	}
	select {
	case <-producerDone:
		t.Fatal("the producer sent its second report although the collector was paused")
	case <-time.After(50 * time.Millisecond):
	}
	// The early exit: the test body ends here without stopping the collector.
	gatesReleased := false
	reports, err := teardownStatusCollector(collector, func() { gatesReleased = true }, producerDone, fixtureWait)
	if err != nil {
		t.Fatalf("teardown: %v", err)
	}
	if !gatesReleased {
		t.Fatal("the teardown did not release the gates")
	}
	select {
	case <-producerDone:
	default:
		t.Fatal("the producer did not complete before the teardown returned")
	}
	select {
	case <-collector.finished:
	default:
		t.Fatal("the collector goroutine outlived the teardown")
	}
	if len(reports) != 2 || reports[0] != first || reports[1] != second {
		t.Fatalf("reports %+v, want the first and the second report", reports)
	}
	// The teardown is idempotent: a second call joins the same goroutine and
	// returns the same reports.
	again, err := teardownStatusCollector(collector, func() {}, producerDone, fixtureWait)
	if err != nil || len(again) != 2 {
		t.Fatalf("second teardown = %+v, %v, want the same two reports", again, err)
	}
}

// TestStatusCollectorTeardownNamesTheTimedOutPhase checks that a producer
// that does not return fails the teardown within the bound, names the phase,
// and still joins the collector.
func TestStatusCollectorTeardownNamesTheTimedOutPhase(t *testing.T) {
	t.Parallel()
	status := make(chan svc.Status)
	collector := collectStatuses(status)
	producerDone := make(chan struct{}) // Never closes: the producer hangs.
	start := time.Now()
	_, err := teardownStatusCollector(collector, func() {}, producerDone, 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "wait for Execute to return") {
		t.Fatalf("teardown = %v, want a timeout in the phase that waits for Execute", err)
	}
	if strings.Contains(err.Error(), "join the status collector") {
		t.Fatalf("teardown = %v, want the collector join to succeed", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("teardown took %v, want it bounded by the wait", elapsed)
	}
	select {
	case <-collector.finished:
	default:
		t.Fatal("the collector goroutine outlived the teardown after the Execute timeout")
	}
}

func TestServiceHelperFailureWithoutStopKeepsItsExitCode(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseHelper := func() { releaseOnce.Do(func() { close(release) }) }
	// Release the helper when an assertion fails before the happy path does.
	t.Cleanup(releaseHelper)
	f := startExecuteWith(t, make(chan svc.ChangeRequest, 4), make(chan svc.Status, 64), func(_ context.Context, hooks runHooks) int {
		hooks.ready()
		<-release
		return 3
	})
	f.next(t)
	if s := f.next(t); s.State != svc.Running {
		t.Fatalf("status %+v, want Running", s)
	}
	// An interrogate request is not a stop.
	f.requests <- svc.ChangeRequest{Cmd: svc.Interrogate, CurrentStatus: svc.Status{State: svc.Running}}
	if s := f.next(t); s.State != svc.Running {
		t.Fatalf("interrogate echo %+v, want Running", s)
	}
	releaseHelper()
	if r := f.finish(t); !r.specific || r.code != 3 || f.handler.code != 3 {
		t.Fatalf("Execute = %+v, process exit = %d, want service-specific code 3 and process exit 3", r, f.handler.code)
	}
}

func TestTakePendingStop(t *testing.T) {
	for _, tc := range []struct {
		name    string
		queued  []svc.Cmd
		want    bool
		echoes  int
		pending int
	}{
		{name: "none"},
		{name: "stop", queued: []svc.Cmd{svc.Stop}, want: true},
		{name: "shutdown", queued: []svc.Cmd{svc.Shutdown}, want: true},
		{name: "interrogate only", queued: []svc.Cmd{svc.Interrogate}, echoes: 1},
		{name: "stop behind interrogate", queued: []svc.Cmd{svc.Interrogate, svc.Stop}, want: true, echoes: 1},
		{name: "ignores other controls", queued: []svc.Cmd{svc.Pause, svc.Continue}},
		{name: "stops at the first stop", queued: []svc.Cmd{svc.Stop, svc.Shutdown}, want: true, pending: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan svc.ChangeRequest, 4)
			status := make(chan svc.Status, 4)
			for _, cmd := range tc.queued {
				requests <- svc.ChangeRequest{Cmd: cmd, CurrentStatus: svc.Status{State: svc.Running}}
			}
			if got := takePendingStop(requests, status); got != tc.want {
				t.Fatalf("takePendingStop = %v, want %v", got, tc.want)
			}
			if len(status) != tc.echoes {
				t.Fatalf("%d status echoes, want %d", len(status), tc.echoes)
			}
			if len(requests) != tc.pending {
				t.Fatalf("%d requests left, want %d", len(requests), tc.pending)
			}
		})
	}
}

func TestServiceInterrogateEchoesTheCurrentStatus(t *testing.T) {
	f := startExecute(t, func(ctx context.Context, _ runHooks) int {
		<-ctx.Done()
		return 0
	})
	f.next(t)
	want := svc.Status{State: svc.StartPending, CheckPoint: 7}
	f.send(t, svc.ChangeRequest{Cmd: svc.Interrogate, CurrentStatus: want})
	if got := f.next(t); got != want {
		t.Fatalf("status after interrogate %+v, want %+v", got, want)
	}
	f.send(t, svc.ChangeRequest{Cmd: svc.Stop})
	f.next(t)
	f.finish(t)
}

// TestServiceReportsInvalidLogLevelAndKeepsExitCode runs the real startup
// path with an invalid level from the environment. The service must report
// one fixed Event Log message, leave guest.log unopened and return code 2
// even when the Event Log write fails.
func TestServiceReportsInvalidLogLevelAndKeepsExitCode(t *testing.T) {
	const sentinel = "sentinel-level"
	t.Setenv(envLogLevel, sentinel)
	state := filepath.Join(t.TempDir(), "private-state")
	var events []string
	h := &serviceHandler{
		args: []string{"--state-dir", state},
		reportStartupError: func(message string) error {
			events = append(events, message)
			return errors.New("event log unavailable")
		},
	}
	specific, code := h.Execute(nil, nil, make(chan svc.Status, 2))
	if !specific || code != 2 || h.code != 2 {
		t.Fatalf("service-specific = %t, code = %d, process exit = %d; want true, 2, 2", specific, code, h.code)
	}
	if len(events) != 1 || events[0] != invalidLogLevelMessage {
		t.Fatalf("got events %q, want one %q", events, invalidLogLevelMessage)
	}
	if strings.Contains(events[0], sentinel) || strings.Contains(events[0], "private-state") {
		t.Fatalf("event %q leaks a rejected value or path", events[0])
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("the state directory was touched: %v", err)
	}
}

// TestServiceReportsArgumentParseFailureAndKeepsExitCode runs the real
// startup path with a service argument that does not parse. The service
// must report one fixed Event Log message without the argument or the
// state path, leave the state directory untouched and return code 2 even
// when the Event Log write fails.
func TestServiceReportsArgumentParseFailureAndKeepsExitCode(t *testing.T) {
	const sentinel = "sentinel-argument"
	state := filepath.Join(t.TempDir(), "private-state")
	var events []string
	h := &serviceHandler{
		args: []string{"--state-dir", state, "--" + sentinel},
		reportStartupError: func(message string) error {
			events = append(events, message)
			return errors.New("event log unavailable")
		},
	}
	specific, code := h.Execute(nil, nil, make(chan svc.Status, 2))
	if !specific || code != 2 || h.code != 2 {
		t.Fatalf("service-specific = %t, code = %d, process exit = %d; want true, 2, 2", specific, code, h.code)
	}
	if len(events) != 1 || events[0] != invalidArgumentsMessage {
		t.Fatalf("got events %q, want one %q", events, invalidArgumentsMessage)
	}
	if strings.Contains(events[0], sentinel) || strings.Contains(events[0], "private-state") {
		t.Fatalf("event %q leaks a rejected argument or path", events[0])
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("the state directory was touched: %v", err)
	}
}

// TestServiceLogsInvalidClockModeToGuestLog checks the clock error record
// in the real guest.log and the preserved exit code.
func TestServiceLogsInvalidClockModeToGuestLog(t *testing.T) {
	const sentinel = "sentinel-clock"
	t.Setenv(envClock, sentinel)
	state := t.TempDir()
	h := &serviceHandler{
		args:               []string{"--state-dir", state, "--log-level", "error"},
		reportStartupError: func(m string) error { t.Errorf("unexpected event: %s", m); return nil },
	}
	specific, code := h.Execute(nil, nil, make(chan svc.Status, 2))
	if !specific || code != 2 {
		t.Fatalf("service-specific = %t, code = %d; want true, 2", specific, code)
	}
	log := readFile(t, filepath.Join(state, logFile))
	// The JSON log handler escapes each backslash of a Windows path, so the
	// raw log never contains the state path. Check the decoded fields.
	records, err := parseLogRecords(log)
	if err != nil {
		t.Fatalf("unexpected guest.log %q: %v", log, err)
	}
	messages := 0
	for _, r := range records {
		if r["msg"] == invalidClockMessage {
			messages++
		}
	}
	if messages != 1 {
		t.Fatalf("got %d %q records in guest.log %q, want 1", messages, invalidClockMessage, log)
	}
	if err := recordLeaks(records, sentinel, state, filepath.Clean(state), filepath.ToSlash(state)); err != nil {
		t.Fatalf("guest.log leaks a rejected value or path: %v", err)
	}
}

// TestWindowsVolumeAPIFindsTheSystemVolume runs the real volume enumeration,
// mount path query and drive type query, without a flush (a flush needs
// administrator rights). The volume of the system directory is fixed and
// mounted, so the enumeration reaches it and ends with io.EOF.
func TestWindowsVolumeAPIFindsTheSystemVolume(t *testing.T) {
	t.Parallel()
	systemRoot := strings.ToUpper(os.Getenv("SystemDrive")) + `\`
	api := windowsVolumeAPI{}
	e := api.enumerate()
	defer e.close()
	found := false
	for {
		guidPath, err := e.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("enumerate: %v", err)
		}
		if !strings.HasPrefix(guidPath, `\\?\Volume{`) || !strings.HasSuffix(guidPath, `\`) {
			t.Fatalf("volume path %q is not a GUID path with a trailing backslash", guidPath)
		}
		paths, err := api.mountPaths(guidPath)
		if err != nil {
			t.Fatalf("mount paths of %s: %v", guidPath, err)
		}
		for _, p := range paths {
			if strings.EqualFold(p, systemRoot) {
				found = true
				if got := api.driveType(p); got != driveTypeFixed {
					t.Fatalf("drive type of %s = %d, want fixed", p, got)
				}
			}
		}
	}
	if !found {
		t.Fatalf("no volume is mounted at %s", systemRoot)
	}
}
