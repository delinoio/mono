// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
)

func TestLauncherSkipsCanceledPayloadStart(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ops := windowsPayloadProcessOps()
	starts := 0
	ops.start = func(context.Context, windows.Handle, string, []string, *os.File) (windows.ProcessInformation, error) {
		starts++
		return windows.ProcessInformation{}, errors.New("unexpected payload start")
	}
	code, err := runPayloadProcessWith(ctx, os.Args[0], nil, nil, ops)
	if code != exitOK || err != nil || starts != 0 {
		t.Fatalf("canceled launch: code %d, error %v, start calls %d", code, err, starts)
	}
}

func TestLauncherSkipsCanceledNativeProcessCreation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ops := windowsPayloadProcessOps()
	var process windows.Handle
	ops.start = func(ctx context.Context, job windows.Handle, exe string, args []string, stderr *os.File) (windows.ProcessInformation, error) {
		cancel()
		child, err := startPayloadProcess(ctx, job, exe, args, stderr)
		process = child.Process
		return child, err
	}
	ops.signal = func(uint32) error { return errors.New("unexpected payload process") }
	ops.freeConsole = func() {}
	code, err := runPayloadProcessWith(ctx, os.Args[0], []string{"-test.run=^$"}, nil, ops)
	if code != exitOK || err != nil || process != 0 {
		t.Fatalf("canceled native launch: code %d, error %v, process handle %v", code, err, process)
	}
}

func TestHandlerStopsDuringPayloadPreparation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		cmd  svc.Cmd
	}{
		{"stop", svc.Stop},
		{"shutdown", svc.Shutdown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deadline, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			preparing := make(chan struct{})
			op := windowsPayloadProcessOps()
			starts := 0
			op.start = func(context.Context, windows.Handle, string, []string, *os.File) (windows.ProcessInformation, error) {
				starts++
				return windows.ProcessInformation{}, errors.New("unexpected payload start")
			}
			h := &handler{run: func(ctx context.Context, _ config.Config) (int, bool) {
				close(preparing)
				select {
				case <-ctx.Done():
				case <-deadline.Done():
					return exitError, false
				}
				code, err := runPayloadProcessWith(ctx, os.Args[0], nil, nil, op)
				if err != nil {
					t.Errorf("launch payload after preparation: %v", err)
					return exitError, false
				}
				return code, false
			}}
			requests := make(chan svc.ChangeRequest, 1)
			status := make(chan svc.Status, 3)
			type outcome struct {
				specific bool
				exit     uint32
			}
			result := make(chan outcome, 1)
			go func() {
				specific, exit := h.Execute(nil, requests, status)
				result <- outcome{specific, exit}
			}()
			wantStatus := func(want svc.State) {
				t.Helper()
				select {
				case got := <-status:
					if got.State != want {
						t.Fatalf("service status = %v, want %v", got.State, want)
					}
				case <-deadline.Done():
					t.Fatalf("service did not report %v: %v", want, deadline.Err())
				}
			}
			wantStatus(svc.StartPending)
			select {
			case <-preparing:
			case <-deadline.Done():
				t.Fatal("the launcher did not enter preparation")
			}
			// The launcher is not ready, so Running is not reported.
			select {
			case got := <-status:
				t.Fatalf("service status %v during preparation, want none", got.State)
			case <-time.After(50 * time.Millisecond):
			}
			requests <- svc.ChangeRequest{Cmd: tc.cmd}
			wantStatus(svc.StopPending)
			select {
			case got := <-result:
				if got.specific || got.exit != 0 || h.code != exitOK || starts != 0 {
					t.Fatalf("service exit: specific %t, status %d, code %d, payload start calls %d", got.specific, got.exit, h.code, starts)
				}
			case <-deadline.Done():
				t.Fatal("the service did not finish after cancellation")
			}
		})
	}
}

// TestHandlerKeepsStartPendingDuringPayloadLaunch holds the payload process
// start through a checkpoint and then injects a launch failure. The service
// stays StartPending with advancing checkpoints, never reports Running, and
// ends with the launch diagnostic and the service-specific error status.
func TestHandlerKeepsStartPendingDuringPayloadLaunch(t *testing.T) { //nolint:paralleltest // Not parallel: replaces startPendingInterval.
	shortenStartPendingInterval(t)
	launchErr := errors.New("synthetic payload launch failure")
	startEntered := make(chan struct{})
	releaseStart := make(chan struct{})
	ops := windowsPayloadProcessOps()
	ops.start = func(context.Context, windows.Handle, string, []string, *os.File) (windows.ProcessInformation, error) {
		close(startEntered)
		<-releaseStart
		return windows.ProcessInformation{}, launchErr
	}
	launchFailure := make(chan error, 1)
	h := &handler{run: func(ctx context.Context, _ config.Config) (int, bool) {
		_, err := runPayloadProcessWith(ctx, os.Args[0], nil, nil, ops)
		launchFailure <- err
		if err != nil {
			return exitError, false
		}
		return exitOK, false
	}}
	status := make(chan svc.Status, 64)
	type outcome struct {
		specific bool
		exit     uint32
	}
	result := make(chan outcome, 1)
	go func() {
		specific, exit := h.Execute(nil, make(chan svc.ChangeRequest), status)
		result <- outcome{specific, exit}
	}()
	if s := nextStatus(t, status); s.State != svc.StartPending || s.Accepts != 0 {
		t.Fatalf("first status = %+v, want StartPending without controls", s)
	}
	select {
	case <-startEntered:
	case <-time.After(10 * time.Second):
		t.Fatal("the launcher did not reach the payload start")
	}
	for {
		s := nextStatus(t, status)
		if s.State != svc.StartPending || s.Accepts != 0 {
			t.Fatalf("status while the payload start is pending = %+v, want StartPending without controls", s)
		}
		if s.CheckPoint > 0 {
			break
		}
	}
	close(releaseStart)
	var got outcome
	select {
	case got = <-result:
	case <-time.After(10 * time.Second):
		t.Fatal("the service did not finish after the payload launch failed")
	}
	if !got.specific || got.exit != uint32(exitError) || h.code != exitError {
		t.Fatalf("service outcome = %+v, public code %d, want service-specific %d", got, h.code, exitError)
	}
	if err := <-launchFailure; !errors.Is(err, launchErr) || !strings.Contains(err.Error(), "launch the service payload") {
		t.Fatalf("launch failure = %v, want the launch diagnostic", err)
	}
	for len(status) > 0 {
		if s := <-status; s.State != svc.StartPending {
			t.Fatalf("status after the failed launch = %+v, want StartPending only and no Running", s)
		}
	}
}

// TestHandlerReportsRunningAfterPayloadStart holds the payload start through
// a checkpoint, starts the payload successfully, holds its waiter, and then
// requests a stop. Running is reported once, only after the start, and the
// stop request ends the payload and reports StopPending.
func TestHandlerReportsRunningAfterPayloadStart(t *testing.T) { //nolint:paralleltest // Not parallel: replaces startPendingInterval.
	shortenStartPendingInterval(t)
	const fakeProcess, fakeThread = windows.Handle(0x2001), windows.Handle(0x2002)
	startEntered := make(chan struct{})
	releaseStart := make(chan struct{})
	waiterStarted := make(chan struct{})
	payloadExited := make(chan struct{})
	var exitOnce sync.Once
	ops := windowsPayloadProcessOps()
	ops.start = func(context.Context, windows.Handle, string, []string, *os.File) (windows.ProcessInformation, error) {
		close(startEntered)
		<-releaseStart
		return windows.ProcessInformation{Process: fakeProcess, Thread: fakeThread, ProcessId: 42}, nil
	}
	ops.wait = func(windows.Handle, <-chan struct{}) (uint32, error) {
		close(waiterStarted)
		<-payloadExited
		return exitOK, nil
	}
	ops.signal = func(uint32) error {
		exitOnce.Do(func() { close(payloadExited) })
		return nil
	}
	ops.freeConsole = func() {}
	ops.closeHandle = func(handle windows.Handle) error {
		if handle == fakeProcess || handle == fakeThread {
			return nil
		}
		return windows.CloseHandle(handle)
	}
	h := &handler{run: func(ctx context.Context, _ config.Config) (int, bool) {
		code, err := runPayloadProcessWith(ctx, os.Args[0], nil, nil, ops)
		if err != nil {
			t.Errorf("run the payload: %v", err)
			return exitError, false
		}
		return code, false
	}}
	requests := make(chan svc.ChangeRequest, 1)
	status := make(chan svc.Status, 64)
	type outcome struct {
		specific bool
		exit     uint32
	}
	result := make(chan outcome, 1)
	go func() {
		specific, exit := h.Execute(nil, requests, status)
		result <- outcome{specific, exit}
	}()
	if s := nextStatus(t, status); s.State != svc.StartPending || s.Accepts != 0 {
		t.Fatalf("first status = %+v, want StartPending without controls", s)
	}
	select {
	case <-startEntered:
	case <-time.After(10 * time.Second):
		t.Fatal("the launcher did not reach the payload start")
	}
	for {
		s := nextStatus(t, status)
		if s.State != svc.StartPending || s.Accepts != 0 {
			t.Fatalf("status while the payload start is pending = %+v, want StartPending without controls", s)
		}
		if s.CheckPoint > 0 {
			break
		}
	}
	close(releaseStart)
	s, err := awaitRunning(status, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if s.Accepts != svc.AcceptStop|svc.AcceptShutdown {
		t.Fatalf("status after the payload start = %+v, want Running accepting stop and shutdown", s)
	}
	select {
	case <-waiterStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("the payload waiter did not start")
	}
	requests <- svc.ChangeRequest{Cmd: svc.Stop}
	if s := nextStatus(t, status); s.State != svc.StopPending {
		t.Fatalf("status after the stop request = %+v, want StopPending", s)
	}
	select {
	case got := <-result:
		if got != (outcome{}) || h.code != exitOK {
			t.Fatalf("service outcome = %+v, public code %d, want a clean stop", got, h.code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the service did not finish after the stop request")
	}
	for len(status) > 0 {
		if s := <-status; s.State == svc.Running {
			t.Fatalf("Running reported twice: %+v", s)
		}
	}
}

// TestHandlerStopsWhilePayloadStartIsPending requests a stop while the
// payload start is blocked. The service never reports Running, the canceled
// start returns no launch error, and the stop completes as a clean stop.
func TestHandlerStopsWhilePayloadStartIsPending(t *testing.T) { //nolint:paralleltest // Not parallel: replaces startPendingInterval.
	shortenStartPendingInterval(t)
	startEntered := make(chan struct{})
	ops := windowsPayloadProcessOps()
	ops.start = func(ctx context.Context, _ windows.Handle, _ string, _ []string, _ *os.File) (windows.ProcessInformation, error) {
		close(startEntered)
		<-ctx.Done()
		return windows.ProcessInformation{}, ctx.Err()
	}
	launchResult := make(chan error, 1)
	h := &handler{run: func(ctx context.Context, _ config.Config) (int, bool) {
		code, err := runPayloadProcessWith(ctx, os.Args[0], nil, nil, ops)
		launchResult <- err
		if err != nil {
			return exitError, false
		}
		return code, false
	}}
	requests := make(chan svc.ChangeRequest, 1)
	status := make(chan svc.Status, 64)
	type outcome struct {
		specific bool
		exit     uint32
	}
	result := make(chan outcome, 1)
	go func() {
		specific, exit := h.Execute(nil, requests, status)
		result <- outcome{specific, exit}
	}()
	if s := nextStatus(t, status); s.State != svc.StartPending || s.Accepts != 0 {
		t.Fatalf("first status = %+v, want StartPending without controls", s)
	}
	select {
	case <-startEntered:
	case <-time.After(10 * time.Second):
		t.Fatal("the launcher did not reach the payload start")
	}
	requests <- svc.ChangeRequest{Cmd: svc.Stop}
	stopDeadline := time.After(10 * time.Second)
waitStopped:
	for {
		select {
		case s := <-status:
			switch s.State {
			case svc.StartPending:
				if s.Accepts != 0 {
					t.Fatalf("status while the payload start is pending = %+v, want no accepted controls", s)
				}
			case svc.StopPending:
				break waitStopped
			default:
				t.Fatalf("status after the stop request during the payload start = %+v, want StopPending", s)
			}
		case <-stopDeadline:
			t.Fatal("the service did not report StopPending")
		}
	}
	select {
	case got := <-result:
		if got != (outcome{}) || h.code != exitOK {
			t.Fatalf("service outcome = %+v, public code %d, want a clean stop", got, h.code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the service did not finish after the stop request")
	}
	if err := <-launchResult; err != nil {
		t.Fatalf("canceled payload start returned %v", err)
	}
	for len(status) > 0 {
		if s := <-status; s.State != svc.StopPending {
			t.Fatalf("status after the stop during the payload start = %+v, want no Running", s)
		}
	}
}

func TestLauncherStopsPayloadProcess(t *testing.T) {
	const role = "OWNSAND_TEST_LAUNCHER_ROLE"
	const readyPath = "OWNSAND_TEST_PAYLOAD_READY"

	switch os.Getenv(role) {
	case "payload":
		// Console-launched programs can inherit a setting that ignores Ctrl+C.
		if ok, _, err := setConsoleCtrlHandler.Call(0, 1); ok == 0 {
			t.Fatalf("ignore Ctrl+C in the payload: %v", err)
		}
		ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt)
		defer stop()
		if err := os.WriteFile(os.Getenv(readyPath), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
			t.Fatal("the payload did not receive the console interrupt")
		}
		return
	case "launcher":
		t.Setenv(role, "payload")
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		go func() {
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if _, err := os.Stat(os.Getenv(readyPath)); err == nil {
						stop()
						return
					}
				}
			}
		}()
		code, err := runPayloadProcess(ctx, os.Args[0], []string{"-test.run=^TestLauncherStopsPayloadProcess$"}, os.Stderr)
		if err != nil || code != exitOK {
			t.Fatalf("stop the payload: code %d, error %v", code, err)
		}
		return
	}

	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLauncherStopsPayloadProcess$")
	child.Env = append(os.Environ(), role+"=launcher", readyPath+"="+filepath.Join(t.TempDir(), "ready"))
	child.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
	if output, err := child.CombinedOutput(); err != nil {
		t.Fatalf("launch and stop a payload: %v\n%s", err, output)
	}
}

const stubbornPayloadFixture = "ownsand-test-stubborn-payload"

func stubbornPayloadArgs(ready string) []string {
	return []string{"-test.run=^TestServicePayloadFixture$", "--", stubbornPayloadFixture, ready}
}

func TestServicePayloadFixture(t *testing.T) {
	t.Parallel()
	args := flag.Args()
	if len(args) != 2 || args[0] != stubbornPayloadFixture {
		t.Skip("run as a child of the Windows launcher tests")
	}
	signalCtx, stop := signal.NotifyContext(t.Context(), os.Interrupt)
	defer stop()
	if err := os.WriteFile(args[1], nil, 0o600); err != nil {
		t.Fatal(err)
	}
	lifetime := time.NewTimer(45 * time.Second)
	defer lifetime.Stop()
	select {
	case <-lifetime.C:
		return
	case <-signalCtx.Done():
		if err := os.WriteFile(args[1]+".interrupted", nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	<-lifetime.C
}

// TestLauncherReportsPayloadExitedBeforeStopSignal checks that a payload that
// exited before the console interrupt keeps its own exit code, both while the
// waiter has not yet returned and after it has returned.
func TestLauncherReportsPayloadExitedBeforeStopSignal(t *testing.T) {
	t.Parallel()
	const launcherRole = "ownsand-test-exited-launcher"
	const payloadRole = "ownsand-test-exited-payload"
	const payloadCode = 7

	args := flag.Args()
	if len(args) == 1 && args[0] == payloadRole {
		os.Exit(payloadCode)
	}
	if len(args) != 1 || args[0] != launcherRole {
		// The launcher frees its console before it attaches to the payload's.
		// Keep the parent test process attached to its own console.
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLauncherReportsPayloadExitedBeforeStopSignal$", "--", launcherRole)
		child.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
		if output, err := child.CombinedOutput(); err != nil {
			t.Fatalf("stop after the payload exited: %v\n%s", err, output)
		}
		return
	}

	for _, tc := range []struct {
		name string
		// waiterReturnsFirst orders the waiter's return before the signal
		// failure. Otherwise the waiter returns only after the launcher handled
		// the failure. The waiter never returns before the signal call, so the
		// launcher always takes the stop path.
		waiterReturnsFirst bool
	}{
		{"waiter pending", false},
		{"waiter returned", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ops := windowsPayloadProcessOps()
			ops.start = func(c context.Context, job windows.Handle, exe string, args []string, stderr *os.File) (windows.ProcessInformation, error) {
				child, err := startPayloadProcess(c, job, exe, args, stderr)
				if err != nil {
					return child, err
				}
				// Request the stop only after the payload exited.
				if state, err := windows.WaitForSingleObject(child.Process, 10_000); err != nil || state != windows.WAIT_OBJECT_0 {
					t.Errorf("wait for the payload fixture: state %#x, error %v", state, err)
				}
				cancel()
				return child, nil
			}
			release := make(chan struct{})
			returned := make(chan struct{})
			ops.wait = func(process windows.Handle, cancel <-chan struct{}) (uint32, error) {
				defer close(returned)
				code, err := waitPayloadProcess(process, cancel)
				<-release
				return code, err
			}
			signals := 0
			ops.signal = func(pid uint32) error {
				if tc.waiterReturnsFirst {
					close(release)
					<-returned
				} else {
					time.AfterFunc(500*time.Millisecond, func() { close(release) })
				}
				signals++
				if err := stopPayloadConsole(pid); err != nil {
					return err
				}
				// Windows can accept the interrupt for a short time after the
				// exit. Fail it here so that each run takes the failure branch.
				return windows.ERROR_ACCESS_DENIED
			}
			terminations := 0
			ops.terminate = func(job windows.Handle, code uint32) error {
				terminations++
				return windows.TerminateJobObject(job, code)
			}

			code, err := runPayloadProcessWith(ctx, os.Args[0],
				[]string{"-test.run=^TestLauncherReportsPayloadExitedBeforeStopSignal$", "--", payloadRole}, os.Stderr, ops)
			if signals != 1 {
				t.Errorf("signal calls = %d, want one", signals)
			}
			if code != payloadCode || err != nil || terminations != 0 {
				t.Fatalf("stop after the payload exited: code %d, error %v, termination calls %d", code, err, terminations)
			}
		})
	}
}

func waitForPayloadFixture(ctx context.Context, ready string) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, err := os.Stat(ready)
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func TestLauncherForcedStopWaitsForPayloadExit(t *testing.T) {
	t.Parallel()
	args := flag.Args()
	if len(args) != 2 || args[0] != "ownsand-test-forced-stop" {
		// The launcher attaches to the child's console. Keep the parent test
		// process attached to its own console.
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLauncherForcedStopWaitsForPayloadExit$", "--",
			"ownsand-test-forced-stop", filepath.Join(t.TempDir(), "ready"))
		child.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
		if output, err := child.CombinedOutput(); err != nil {
			t.Fatalf("force the payload to stop: %v\n%s", err, output)
		}
		return
	}

	ready := args[1]
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	readyResult := make(chan error, 1)
	go func() {
		readyCtx, stop := context.WithTimeout(ctx, 8*time.Second)
		defer stop()
		readyResult <- waitForPayloadFixture(readyCtx, ready)
		cancel()
	}()
	ops := windowsPayloadProcessOps()
	ops.stopTimeout = 3 * time.Second
	var collectedCode uint32
	var collectedErr error
	ops.wait = func(process windows.Handle, cancel <-chan struct{}) (uint32, error) {
		collectedCode, collectedErr = waitPayloadProcess(process, cancel)
		return collectedCode, collectedErr
	}
	code, err := runPayloadProcessWith(ctx, os.Args[0], stubbornPayloadArgs(ready), os.Stderr, ops)
	if err := <-readyResult; err != nil {
		t.Fatalf("wait for the payload to start: %v", err)
	}
	if code != 0 || err == nil || err.Error() != "the service payload did not stop within 3s" {
		t.Fatalf("force the payload to stop: code %d, error %v", code, err)
	}
	if _, err := os.Stat(ready + ".interrupted"); err != nil {
		t.Fatalf("the payload did not record the console interrupt: %v", err)
	}
	if collectedCode != 1 || collectedErr != nil {
		t.Fatalf("collected process exit: code %d, error %v", collectedCode, collectedErr)
	}
}

func TestHandlerCompletesAfterPayloadTerminationFails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		command   svc.Cmd
		signalErr error
		closeErr  error
		want      string
	}{
		{"stop after signal failure", svc.Stop, windows.ERROR_INVALID_HANDLE, nil, "signal the service payload to stop"},
		{"shutdown after grace expires", svc.Shutdown, nil, windows.ERROR_GEN_FAILURE, "the service payload did not stop within"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ready := filepath.Join(t.TempDir(), "ready")
			ops := windowsPayloadProcessOps()
			ops.signal = func(uint32) error { return tc.signalErr }
			ops.freeConsole = func() {}
			ops.stopTimeout = 0
			var job, process, observedProcess windows.Handle
			var jobCloses, processCloses, terminations int
			waiterStarted := make(chan struct{})
			waiterReturned := make(chan struct{})
			ops.start = func(ctx context.Context, handle windows.Handle, exe string, args []string, stderr *os.File) (windows.ProcessInformation, error) {
				// The extra job handle keeps the payload alive even after the
				// launcher closes its handle. Cleanup then triggers kill-on-close.
				duplicate := func(handle windows.Handle) (windows.Handle, error) {
					current := windows.CurrentProcess()
					var copy windows.Handle
					err := windows.DuplicateHandle(current, handle, current, &copy, 0, false, windows.DUPLICATE_SAME_ACCESS)
					if err == nil {
						t.Cleanup(func() { windows.CloseHandle(copy) })
					}
					return copy, err
				}
				job = handle
				if _, err := duplicate(job); err != nil {
					return windows.ProcessInformation{}, err
				}
				child, err := startPayloadProcess(ctx, job, exe, args, stderr)
				if err != nil {
					return child, err
				}
				process = child.Process
				observedProcess, err = duplicate(process)
				if err != nil {
					windows.CloseHandle(child.Thread)
					windows.CloseHandle(child.Process)
				}
				return child, err
			}
			ops.wait = func(process windows.Handle, cancel <-chan struct{}) (uint32, error) {
				close(waiterStarted)
				defer close(waiterReturned)
				return waitPayloadProcess(process, cancel)
			}
			ops.terminate = func(windows.Handle, uint32) error {
				terminations++
				return windows.ERROR_ACCESS_DENIED
			}
			ops.closeHandle = func(handle windows.Handle) error {
				if handle == process {
					processCloses++
					select {
					case <-waiterReturned:
					default:
						t.Error("the launcher closed the process handle before the waiter returned")
					}
				}
				err := windows.CloseHandle(handle)
				if handle == job {
					jobCloses++
					if err == nil {
						return tc.closeErr
					}
				}
				return err
			}

			launchResult := make(chan error, 1)
			h := &handler{run: func(ctx context.Context, _ config.Config) (int, bool) {
				ctx, cancel := context.WithCancel(ctx)
				defer cancel()
				stop := context.AfterFunc(t.Context(), cancel)
				defer stop()
				_, err := runPayloadProcessWith(ctx, os.Args[0], stubbornPayloadArgs(ready), os.Stderr, ops)
				launchResult <- err
				return exitError, false
			}}
			requests := make(chan svc.ChangeRequest, 1)
			status := make(chan svc.Status, 3)
			type outcome struct {
				specific bool
				exit     uint32
			}
			result := make(chan outcome, 1)
			go func() {
				specific, exit := h.Execute(nil, requests, status)
				result <- outcome{specific, exit}
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			wantStatus := func(want svc.State) {
				t.Helper()
				select {
				case got := <-status:
					if got.State != want {
						t.Fatalf("service status = %v, want %v", got.State, want)
					}
				case <-ctx.Done():
					t.Fatalf("service did not report %v: %v", want, ctx.Err())
				}
			}
			wantStatus(svc.StartPending)
			wantStatus(svc.Running)
			if err := waitForPayloadFixture(ctx, ready); err != nil {
				t.Fatalf("wait for the payload to start: %v", err)
			}
			select {
			case <-waiterStarted:
			case <-ctx.Done():
				t.Fatalf("payload waiter did not start: %v", ctx.Err())
			}
			requests <- svc.ChangeRequest{Cmd: tc.command}
			wantStatus(svc.StopPending)
			select {
			case got := <-result:
				if got != (outcome{}) || h.code != exitError {
					t.Fatalf("service outcome = %+v, launcher code = %d", got, h.code)
				}
			case <-ctx.Done():
				t.Fatalf("service stayed in StopPending: %v", ctx.Err())
			}
			err := <-launchResult
			if !errors.Is(err, windows.ERROR_ACCESS_DENIED) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("launcher error = %v, want termination error and %q", err, tc.want)
			}
			if tc.signalErr != nil && !errors.Is(err, tc.signalErr) {
				t.Errorf("launcher error = %v, want cause %v", err, tc.signalErr)
			}
			if tc.closeErr != nil && (!errors.Is(err, tc.closeErr) || !strings.Contains(err.Error(), "close the service payload job")) {
				t.Errorf("launcher error = %v, want job close error %v", err, tc.closeErr)
			}
			if terminations != 1 || jobCloses != 1 || processCloses != 1 {
				t.Errorf("termination calls = %d, job handle closes = %d, process handle closes = %d, want one each",
					terminations, jobCloses, processCloses)
			}
			if state, err := windows.WaitForSingleObject(observedProcess, 0); err != nil || state != uint32(windows.WAIT_TIMEOUT) {
				t.Fatalf("the launcher did not return while the payload was alive: wait status = %#x, error = %v", state, err)
			}
		})
	}
}

// syntheticPayload holds ops whose job termination succeeds. Its payload wait
// returns when the termination is observed (exitsOnTermination) or when the
// launcher cancels the waiter, and it counts terminations and job closes.
type syntheticPayload struct {
	ops           payloadProcessOps
	terminations  int
	jobCloses     int
	waiterDone    chan struct{}
	waiterCancels chan struct{}
	// exit is the result of a wait that returns after the termination
	// (exitsOnTermination). The default is an observed exit with code 1.
	exit func() (uint32, error)
}

func newSyntheticPayload(t *testing.T, exitsOnTermination bool) *syntheticPayload {
	t.Helper()
	const fakeProcess, fakeThread = windows.Handle(0x1001), windows.Handle(0x1002)
	p := &syntheticPayload{
		ops:           windowsPayloadProcessOps(),
		waiterDone:    make(chan struct{}),
		waiterCancels: make(chan struct{}),
		exit:          func() (uint32, error) { return 1, nil },
	}
	terminated := make(chan struct{})
	var job windows.Handle
	p.ops.stopTimeout = 0
	p.ops.exitTimeout = 100 * time.Millisecond
	p.ops.signal = func(uint32) error { return nil }
	p.ops.freeConsole = func() {}
	p.ops.start = func(_ context.Context, handle windows.Handle, _ string, _ []string, _ *os.File) (windows.ProcessInformation, error) {
		job = handle
		return windows.ProcessInformation{Process: fakeProcess, Thread: fakeThread}, nil
	}
	p.ops.wait = func(_ windows.Handle, cancel <-chan struct{}) (uint32, error) {
		defer close(p.waiterDone)
		select {
		case <-terminated:
			if exitsOnTermination {
				return p.exit()
			}
			<-cancel
			close(p.waiterCancels)
			return 0, context.Canceled
		case <-cancel:
			close(p.waiterCancels)
			return 0, context.Canceled
		}
	}
	p.ops.terminate = func(windows.Handle, uint32) error {
		p.terminations++
		close(terminated)
		return nil
	}
	p.ops.closeHandle = func(handle windows.Handle) error {
		switch handle {
		case fakeProcess, fakeThread:
			select {
			case <-p.waiterDone:
			default:
				t.Error("the launcher closed a payload handle before the waiter returned")
			}
			return nil
		case job:
			p.jobCloses++
			return windows.CloseHandle(handle)
		}
		return windows.CloseHandle(handle)
	}
	return p
}

func TestLauncherReportsUnconfirmedPayloadExitAfterTermination(t *testing.T) {
	t.Parallel()
	p := newSyntheticPayload(t, false)
	// Cancel from the start hook so that the launcher enters the stop path
	// with a running payload.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start := p.ops.start
	p.ops.start = func(c context.Context, job windows.Handle, exe string, args []string, stderr *os.File) (windows.ProcessInformation, error) {
		child, err := start(c, job, exe, args, stderr)
		cancel()
		return child, err
	}

	type result struct {
		code int
		err  error
	}
	finished := make(chan result, 1)
	started := time.Now()
	go func() {
		code, err := runPayloadProcessWith(ctx, os.Args[0], nil, nil, p.ops)
		finished <- result{code, err}
	}()
	var got result
	select {
	case got = <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("the launcher stayed blocked after the payload job termination succeeded")
	}
	if elapsed := time.Since(started); elapsed < p.ops.exitTimeout {
		t.Errorf("the launcher returned after %s, before the %s exit-observation deadline", elapsed, p.ops.exitTimeout)
	}
	if got.code != 0 || got.err == nil {
		t.Fatalf("unconfirmed exit: code %d, error %v", got.code, got.err)
	}
	for _, want := range []string{"the service payload did not stop within 0s", "exit was not confirmed within 100ms"} {
		if !strings.Contains(got.err.Error(), want) {
			t.Errorf("launcher error = %q, want it to contain %q", got.err, want)
		}
	}
	select {
	case <-p.waiterDone:
	default:
		t.Error("the launcher returned before the waiter did")
	}
	select {
	case <-p.waiterCancels:
	default:
		t.Error("the launcher did not cancel the waiter")
	}
	if p.terminations != 1 || p.jobCloses != 1 {
		t.Errorf("termination calls = %d, job handle closes = %d, want one each", p.terminations, p.jobCloses)
	}
}

func TestLauncherKeepsPromptExitAfterTermination(t *testing.T) {
	t.Parallel()
	p := newSyntheticPayload(t, true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start := p.ops.start
	p.ops.start = func(c context.Context, job windows.Handle, exe string, args []string, stderr *os.File) (windows.ProcessInformation, error) {
		child, err := start(c, job, exe, args, stderr)
		cancel()
		return child, err
	}
	// A long deadline shows that an observed exit does not wait for it.
	p.ops.exitTimeout = time.Minute
	code, err := runPayloadProcessWith(ctx, os.Args[0], nil, nil, p.ops)
	if code != 0 || err == nil || err.Error() != "the service payload did not stop within 0s" {
		t.Fatalf("forced stop with a prompt exit: code %d, error %v", code, err)
	}
	select {
	case <-p.waiterCancels:
		t.Error("the launcher canceled a waiter that observed the exit")
	default:
	}
	if p.terminations != 1 || p.jobCloses != 1 {
		t.Errorf("termination calls = %d, job handle closes = %d, want one each", p.terminations, p.jobCloses)
	}
}

// TestLauncherReportsFailedWaitAfterTermination checks that a waiter that
// returns an error before it observed the exit does not count as a confirmed
// exit: the error keeps the earlier stop error and adds the wait failure and
// the unconfirmed exit. A failed read of the exit code of an exited process is
// an observed exit and keeps only the stop error. The job handle is closed
// once in each case.
func TestLauncherReportsFailedWaitAfterTermination(t *testing.T) {
	t.Parallel()
	waitErr := errors.New("synthetic wait failure")
	exitCodeErr := &payloadExitCodeError{err: errors.New("synthetic exit code failure")}
	for _, tc := range []struct {
		name        string
		exit        func() (uint32, error)
		wantContain []string
		wantWraps   error
		wantExact   string
	}{
		{
			name:        "wait failure",
			exit:        func() (uint32, error) { return 0, waitErr },
			wantContain: []string{"the service payload did not stop within 0s", waitErr.Error(), "exit was not confirmed"},
			wantWraps:   waitErr,
		},
		{
			name:      "exit code read failure",
			exit:      func() (uint32, error) { return 0, exitCodeErr },
			wantExact: "the service payload did not stop within 0s",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newSyntheticPayload(t, true)
			p.exit = tc.exit
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			start := p.ops.start
			p.ops.start = func(c context.Context, job windows.Handle, exe string, args []string, stderr *os.File) (windows.ProcessInformation, error) {
				child, err := start(c, job, exe, args, stderr)
				cancel()
				return child, err
			}
			// A long deadline shows that the failed wait does not wait for it.
			p.ops.exitTimeout = time.Minute
			code, err := runPayloadProcessWith(ctx, os.Args[0], nil, nil, p.ops)
			if code != 0 || err == nil {
				t.Fatalf("forced stop: code %d, error %v", code, err)
			}
			if tc.wantExact != "" && err.Error() != tc.wantExact {
				t.Errorf("launcher error = %q, want %q", err, tc.wantExact)
			}
			for _, want := range tc.wantContain {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("launcher error = %q, want it to contain %q", err, want)
				}
			}
			if tc.wantWraps != nil && !errors.Is(err, tc.wantWraps) {
				t.Errorf("launcher error = %q, want it to wrap %v", err, tc.wantWraps)
			}
			if p.terminations != 1 || p.jobCloses != 1 {
				t.Errorf("termination calls = %d, job handle closes = %d, want one each", p.terminations, p.jobCloses)
			}
		})
	}
}
