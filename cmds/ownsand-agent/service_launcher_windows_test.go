// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/service"
)

// launcherFixture runs the launcher through the real service handler with
// injected machine steps. The injected process start creates events instead of
// processes, so that the tests control when the "payload" starts and exits.
type launcherFixture struct {
	t *testing.T
	// Errors that the steps return; nil means that the step succeeds.
	directoryErr, prepareErr, startErr error
	// missingPayload makes the payload inspection fail.
	missingPayload bool
	// startGate holds the process start until it is closed.
	startGate chan struct{}
	payload   string
	logPath   string
	// logFailure makes the service log unavailable, with this reason.
	logFailure string

	statuses chan svc.Status
	requests chan svc.ChangeRequest

	mu         sync.Mutex
	events     []string
	startCalls int
	execute    struct {
		specific bool
		exit     uint32
	}
}

func newLauncherFixture(t *testing.T) *launcherFixture {
	t.Helper()
	dir := t.TempDir()
	f := &launcherFixture{
		t:        t,
		payload:  filepath.Join(dir, "payload.exe"),
		logPath:  filepath.Join(dir, "agent.log"),
		statuses: make(chan svc.Status, 256),
		requests: make(chan svc.ChangeRequest),
	}
	if err := os.WriteFile(f.payload, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	prevInterval := startPendingInterval
	startPendingInterval = 10 * time.Millisecond
	t.Cleanup(func() { startPendingInterval = prevInterval })
	prevLog := prepareServiceLog
	t.Cleanup(func() { prepareServiceLog = prevLog })
	prepareServiceLog = func(string) (*os.File, string) {
		if f.logFailure != "" {
			return nil, f.logFailure
		}
		file, err := os.Create(f.logPath)
		if err != nil {
			t.Error(err)
			return nil, "create failed"
		}
		return file, ""
	}
	return f
}

func (f *launcherFixture) processOps() payloadProcessOps {
	exit := make(chan struct{})
	var exitOnce sync.Once
	ops := windowsPayloadProcessOps()
	ops.start = func(context.Context, windows.Handle, string, []string, *os.File) (windows.ProcessInformation, error) {
		f.mu.Lock()
		f.startCalls++
		f.mu.Unlock()
		if f.startGate != nil {
			<-f.startGate
		}
		if f.startErr != nil {
			return windows.ProcessInformation{}, f.startErr
		}
		process, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			return windows.ProcessInformation{}, err
		}
		thread, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			windows.CloseHandle(process)
			return windows.ProcessInformation{}, err
		}
		return windows.ProcessInformation{Process: process, Thread: thread, ProcessId: 1}, nil
	}
	ops.wait = func(_ windows.Handle, cancel <-chan struct{}) (uint32, error) {
		select {
		case <-exit:
			return 0, nil
		case <-cancel:
			return 0, context.Canceled
		}
	}
	ops.signal = func(uint32) error {
		exitOnce.Do(func() { close(exit) })
		return nil
	}
	ops.freeConsole = func() {}
	return ops
}

// start runs the launcher in the background and returns a function that waits
// for its exit code. Startup events go to f.events.
func (f *launcherFixture) start() func() int {
	f.t.Helper()
	return f.startWith(func(message string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.events = append(f.events, message)
		return nil
	})
}

func (f *launcherFixture) startWith(report func(string) error) func() int {
	f.t.Helper()
	ops := launcherOps{
		directory: func() (string, error) { return filepath.Dir(f.payload), f.directoryErr },
		prepare: func(string, func(string, error)) (service.Payload, error) {
			path := f.payload
			if f.missingPayload {
				path = filepath.Join(filepath.Dir(f.payload), "missing", "payload.exe")
			}
			return service.Payload{Path: path}, f.prepareErr
		},
		run: func(ctx context.Context, exe string, args []string, stderr *os.File, started func()) (int, error) {
			processOps := f.processOps()
			processOps.started = started
			return runPayloadProcessWith(ctx, exe, args, stderr, processOps)
		},
	}
	dispatch := func(name string, h svc.Handler) error {
		specific, exit := h.Execute(nil, f.requests, f.statuses)
		f.execute.specific, f.execute.exit = specific, exit
		return nil
	}
	codes := make(chan int, 1)
	go func() {
		codes <- runServiceLauncherWithOps(config.Config{StateDir: "ignored"}, nil, dispatch, report, ops)
	}()
	return func() int {
		select {
		case code := <-codes:
			return code
		case <-time.After(30 * time.Second):
			f.t.Fatal("the launcher did not finish")
			return 0
		}
	}
}

func (f *launcherFixture) reported() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.events...)
}

// drainStatuses returns every status reported so far.
func (f *launcherFixture) drainStatuses() []svc.Status {
	var all []svc.Status
	for {
		select {
		case s := <-f.statuses:
			all = append(all, s)
		default:
			return all
		}
	}
}

func TestLauncherReportsRunningAfterProcessStart(t *testing.T) {
	f := newLauncherFixture(t)
	f.startGate = make(chan struct{})
	wait := f.start()

	// The process start is held: the service stays StartPending, advances its
	// checkpoint and accepts no controls.
	if s := nextStatus(t, f.statuses); s.State != svc.StartPending || s.Accepts != 0 {
		t.Fatalf("first status = %+v, want StartPending without controls", s)
	}
	var checkpoint uint32
	for checkpoint < 2 {
		s := nextStatus(t, f.statuses)
		if s.State != svc.StartPending || s.Accepts != 0 {
			t.Fatalf("status while the process start is pending = %+v, want StartPending without controls", s)
		}
		if s.CheckPoint < checkpoint {
			t.Fatalf("checkpoint went back from %d to %d", checkpoint, s.CheckPoint)
		}
		checkpoint = s.CheckPoint
	}
	close(f.startGate)
	for {
		s := nextStatus(t, f.statuses)
		if s.State == svc.StartPending {
			continue
		}
		if s.State != svc.Running || s.Accepts != svc.AcceptStop|svc.AcceptShutdown {
			t.Fatalf("status after the process start = %+v, want Running accepting stop and shutdown", s)
		}
		break
	}
	f.requests <- svc.ChangeRequest{Cmd: svc.Stop}
	if code := wait(); code != exitOK {
		t.Fatalf("launcher exit code = %d, want %d", code, exitOK)
	}
	for _, s := range f.drainStatuses() {
		if s.State == svc.Running {
			t.Fatalf("Running reported twice: %+v", s)
		}
	}
	if events := f.reported(); len(events) != 0 {
		t.Fatalf("startup events = %q, want none", events)
	}
}

func TestLauncherFailedProcessStartReportsNoRunning(t *testing.T) {
	f := newLauncherFixture(t)
	f.startErr = &os.PathError{Op: "CreateProcess", Path: filepath.Join("secret-dir", "payload.exe"), Err: windows.ERROR_ACCESS_DENIED}
	wait := f.start()
	if code := wait(); code != exitError {
		t.Fatalf("launcher exit code = %d, want %d", code, exitError)
	}
	if f.startCalls != 1 {
		t.Fatalf("process start calls = %d, want 1", f.startCalls)
	}
	statuses := f.drainStatuses()
	if len(statuses) == 0 || statuses[0].State != svc.StartPending {
		t.Fatalf("statuses = %+v, want StartPending first", statuses)
	}
	for _, s := range statuses {
		if s.State == svc.Running {
			t.Fatalf("reported Running although the process did not start: %+v", s)
		}
	}
	if !f.execute.specific || f.execute.exit != uint32(exitError) {
		t.Fatalf("Execute = (%v, %d), want the service-specific error status", f.execute.specific, f.execute.exit)
	}
	log, err := os.ReadFile(f.logPath)
	if err != nil || !strings.Contains(string(log), "run the service payload") || !strings.Contains(string(log), "launch the service payload") {
		t.Fatalf("log = %q, %v, want the launch diagnostic", log, err)
	}
}

func TestLauncherStopDuringPendingProcessStartStartsNoPayload(t *testing.T) {
	f := newLauncherFixture(t)
	f.startGate = make(chan struct{})
	wait := f.start()
	if s := nextStatus(t, f.statuses); s.State != svc.StartPending {
		t.Fatalf("first status = %+v, want StartPending", s)
	}
	// A pending service receives no controls from the service control manager,
	// but a request that arrives anyway cancels the launch.
	f.requests <- svc.ChangeRequest{Cmd: svc.Stop}
	close(f.startGate)
	wait()
	for _, s := range f.drainStatuses() {
		if s.State == svc.Running {
			t.Fatalf("reported Running for a canceled launch: %+v", s)
		}
	}
}

// TestLauncherReportsFailureWithoutServiceLog covers the launcher failures
// with a missing or writable service log and with an Event Log that fails.
func TestLauncherReportsFailureWithoutServiceLog(t *testing.T) {
	const secret = "secret-state-dir"
	denied := &os.PathError{Op: "open", Path: filepath.Join(secret, "launcher"), Err: windows.ERROR_ACCESS_DENIED}
	for _, tc := range []struct {
		name      string
		configure func(*launcherFixture)
		operation string
		logged    string
	}{
		{"launcher directory", func(f *launcherFixture) { f.directoryErr = denied }, "find its directory", "find the service launcher directory"},
		{"payload recovery", func(f *launcherFixture) { f.prepareErr = denied }, "recover the service payload", "recover the service payload"},
		{"payload inspection", func(f *launcherFixture) { f.missingPayload = true }, "inspect the service payload", "inspect the service payload"},
		{"process start", func(f *launcherFixture) { f.startErr = denied }, "run the service payload", "launch the service payload"},
	} {
		for _, logAvailable := range []bool{false, true} {
			for _, eventFails := range []bool{false, true} {
				name := tc.name + "/log unavailable"
				if logAvailable {
					name = tc.name + "/log writable"
				}
				if eventFails {
					name += "/event log fails"
				}
				t.Run(name, func(t *testing.T) {
					f := newLauncherFixture(t)
					tc.configure(f)
					const logFailure = "could not open agent.log (Windows error 5: Access is denied.)"
					if !logAvailable {
						f.logFailure = logFailure
					}
					var events []string
					report := func(message string) error {
						events = append(events, message)
						if eventFails {
							return errors.New("event log unavailable")
						}
						return nil
					}
					if code := f.startWith(report)(); code != exitError {
						t.Fatalf("launcher exit code = %d, want %d", code, exitError)
					}
					if !f.execute.specific || f.execute.exit != uint32(exitError) {
						t.Fatalf("Execute = (%v, %d), want the service-specific error status", f.execute.specific, f.execute.exit)
					}
					for _, s := range f.drainStatuses() {
						if s.State == svc.Running {
							t.Fatalf("reported Running for a failed launch: %+v", s)
						}
					}
					if logAvailable {
						if len(events) != 0 {
							t.Fatalf("Event Log reports = %q, want none while the service log works", events)
						}
						data, err := os.ReadFile(f.logPath)
						if err != nil || !strings.Contains(string(data), tc.logged) {
							t.Fatalf("log = %q, %v, want the diagnostic %q", data, err, tc.logged)
						}
						return
					}
					if len(events) != 2 || events[0] != logFailure {
						t.Fatalf("Event Log reports = %q, want the log failure and the launcher failure", events)
					}
					want := "the service launcher could not " + tc.operation
					if !strings.HasPrefix(events[1], want) {
						t.Fatalf("launcher failure report = %q, want prefix %q", events[1], want)
					}
					if strings.Contains(events[1], secret) || strings.Contains(events[1], f.payload) {
						t.Fatalf("launcher failure report %q contains a path", events[1])
					}
					if tc.name != "payload inspection" && !strings.Contains(events[1], "Windows error 5") {
						t.Fatalf("launcher failure report = %q, want the Windows error code", events[1])
					}
				})
			}
		}
	}
}
