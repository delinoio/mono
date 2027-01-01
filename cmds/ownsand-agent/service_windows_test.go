// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/service"
)

func checkServiceEnvironment(definition, name, want string) error {
	for line := range strings.SplitSeq(definition, "\n") {
		if !strings.HasPrefix(line, "reg.exe add ") {
			continue
		}
		args, err := windows.DecomposeCommandLine(line)
		if err != nil {
			return fmt.Errorf("decode service registry command: %w", err)
		}
		if len(args) != 12 || args[3] != "/v" || args[4] != service.WindowsEnvironmentValue ||
			args[5] != "/t" || args[6] != "REG_MULTI_SZ" || args[9] != "/d" {
			return fmt.Errorf("unexpected service registry command: %q", line)
		}
		// The CLI fixture sets only the variable under test, so /d has one entry.
		if expected := name + "=" + want; args[10] != expected {
			return fmt.Errorf("service registry environment = %q, want %q", args[10], expected)
		}
		return nil
	}
	return errors.New("missing service registry environment command")
}

// `service print` must fail before it prints any command when the state
// directory holds a percent-delimited literal that Command Prompt expands, and
// it must keep printing the commands for an ordinary path with spaces.
func TestServicePrintRejectsPercentStateDirectory(t *testing.T) { //nolint:paralleltest // Not parallel: clearAgentEnv changes the process environment.
	clearAgentEnv(t)
	root := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := run([]string{"service", "print", "--state-dir", filepath.Join(root, "%TEMP%", "state")}, nil, &stdout, &stderr)
	if code != exitError {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitError, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want no partial command sequence", stdout.String())
	}
	msg := stderr.String()
	if !strings.Contains(msg, config.EnvStateDir) || !strings.Contains(msg, "service install") || strings.Contains(msg, "%TEMP%") {
		t.Fatalf("stderr = %q, want the variable name and service install but not the value", msg)
	}

	stdout.Reset()
	stderr.Reset()
	plain := filepath.Join(root, "nested dir", "state dir")
	if code := run([]string{"service", "print", "--state-dir", plain}, nil, &stdout, &stderr); code != exitOK {
		t.Fatalf("plain path: exit code = %d, stderr %q", code, stderr.String())
	}
	if err := checkServiceEnvironment(stdout.String(), config.EnvStateDir, plain); err != nil {
		t.Fatal(err)
	}
}

func TestServiceLauncherDirectorySecurity(t *testing.T) {
	t.Parallel()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("creating the launcher directory needs an elevated administrator")
	}
	parent := t.TempDir()
	dir := filepath.Join(parent, "launcher")
	for range 2 {
		if err := createLauncherDirectory(dir); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(parent, "existing")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := createLauncherDirectory(other); err == nil {
		t.Fatal("accepted an existing directory without the launcher DACL")
	}
}

// executeHandler drives handler.Execute with a fake runner. When stop is
// true, the test sends a stop request and the runner returns its outcome
// after the context ends; otherwise the runner returns at once.
func executeHandler(t *testing.T, code int, updated, stop bool) (h *handler, specific bool, exit uint32) {
	t.Helper()
	h = &handler{run: func(ctx context.Context, _ config.Config) (int, bool) {
		signalServiceReady(ctx)
		if stop {
			<-ctx.Done()
		}
		return code, updated
	}}
	requests := make(chan svc.ChangeRequest, 1)
	status := make(chan svc.Status, 8)
	if stop {
		requests <- svc.ChangeRequest{Cmd: svc.Stop}
	}
	type result struct {
		specific bool
		exit     uint32
	}
	res := make(chan result, 1)
	go func() {
		s, e := h.Execute(nil, requests, status)
		res <- result{s, e}
	}()
	select {
	case r := <-res:
		return h, r.specific, r.exit
	case <-time.After(10 * time.Second):
		t.Fatal("Execute did not return")
	}
	return nil, false, 0
}

func TestHandlerReportsTheRestartStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		code          int
		updated, stop bool
		specific      bool
		exit          uint32
	}{
		{"installed update", 0, true, false, true, 75},
		{"error", 1, false, false, true, 1},
		{"not enrolled or removed", 3, false, false, false, 0},
		{"clean stop", 0, false, false, false, 0},
		{"stop request while the agent later fails", 1, false, true, false, 0},
	} {
		h, specific, exit := executeHandler(t, tc.code, tc.updated, tc.stop)
		if specific != tc.specific || exit != tc.exit {
			t.Errorf("%s: Execute = (%v, %d), want (%v, %d)", tc.name, specific, exit, tc.specific, tc.exit)
		}
		// The public exit code of `run` does not change with the reported status.
		if h.code != tc.code {
			t.Errorf("%s: public exit code = %d, want %d", tc.name, h.code, tc.code)
		}
	}
}

// executeHandlerWithPendingControl stages a ready agent completion and a
// pending control request in one Execute call. The status consumer holds
// after StartPending, so Execute blocks at its next report while the test
// queues the pending requests and lets the run function return. When the
// consumer resumes, Go picks between the ready outcome and request cases at
// random; both orders must end in the same status and exit.
func executeHandlerWithPendingControl(t *testing.T, code int, updated bool, pending []svc.ChangeRequest) (h *handler, specific bool, exit uint32, reports []svc.Status) {
	t.Helper()
	release := make(chan struct{})
	var releaseOnce sync.Once
	letComplete := func() { releaseOnce.Do(func() { close(release) }) }
	ready := make(chan struct{})
	requests := make(chan svc.ChangeRequest, len(pending)+1)
	status := make(chan svc.Status)
	resumeDrain := make(chan struct{})
	var resumeOnce sync.Once
	releaseDrain := func() { resumeOnce.Do(func() { close(resumeDrain) }) }
	stopDrain := make(chan struct{})
	var stopOnce sync.Once
	stopStatusDrain := func() { stopOnce.Do(func() { close(stopDrain) }) }
	var collected []svc.Status
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		for first := true; ; first = false {
			select {
			case s := <-status:
				collected = append(collected, s)
				if first {
					select {
					case <-resumeDrain:
					case <-stopDrain:
						return
					}
				}
			case <-stopDrain:
				return
			}
		}
	}()
	h = &handler{run: func(ctx context.Context, _ config.Config) (int, bool) {
		signalServiceReady(ctx)
		close(ready)
		<-release
		return code, updated
	}}
	type result struct {
		specific bool
		exit     uint32
	}
	res := make(chan result, 1)
	execDone := make(chan struct{})
	go func() {
		defer close(execDone)
		s, e := h.Execute(nil, requests, status)
		res <- result{s, e}
	}()
	t.Cleanup(func() {
		letComplete()
		releaseDrain()
		timer := time.NewTimer(10 * time.Second)
		defer timer.Stop()
		select {
		case <-execDone:
		case <-timer.C:
			t.Error("Execute did not return during cleanup")
		}
		stopStatusDrain()
		select {
		case <-drainDone:
		case <-timer.C:
			t.Error("the status drain did not finish during cleanup")
		}
	})
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("the run function did not signal readiness")
	}
	for _, req := range pending {
		requests <- req
	}
	letComplete()
	// Give the run goroutine time to hand its outcome to Execute while the
	// status drain still holds the next report, so the following select sees
	// both cases. This affects only which case Go selects, never the result.
	time.Sleep(time.Millisecond)
	releaseDrain()
	select {
	case r := <-res:
		stopStatusDrain()
		select {
		case <-drainDone:
		case <-time.After(10 * time.Second):
			t.Fatal("the status drain did not finish")
		}
		return h, r.specific, r.exit, collected
	case <-time.After(10 * time.Second):
		t.Fatal("Execute did not return")
	}
	return nil, false, 0, nil
}

func TestHandlerReportsSuccessForPendingStopAtCompletion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		code    int
		updated bool
	}{
		{"error", exitError, false},
		{"installed update", exitOK, true},
	} {
		for _, control := range []struct {
			name string
			cmd  svc.Cmd
		}{
			{"stop", svc.Stop},
			{"shutdown", svc.Shutdown},
		} {
			t.Run(tc.name+"/"+control.name, func(t *testing.T) {
				for i := range 100 {
					h, specific, exit, reports := executeHandlerWithPendingControl(t, tc.code, tc.updated, []svc.ChangeRequest{{Cmd: control.cmd}})
					if specific || exit != 0 {
						t.Fatalf("iteration %d: Execute = (%v, %d), want success (false, 0)", i, specific, exit)
					}
					if h.code != tc.code {
						t.Fatalf("iteration %d: public exit code = %d, want %d", i, h.code, tc.code)
					}
					if len(reports) < 2 || reports[0].State != svc.StartPending || reports[len(reports)-1].State != svc.StopPending {
						t.Fatalf("iteration %d: reports = %+v, want StartPending first and StopPending last", i, reports)
					}
					for _, report := range reports[1 : len(reports)-1] {
						if report.State != svc.Running {
							t.Fatalf("iteration %d: unexpected report %+v before StopPending (reports %+v)", i, report, reports)
						}
					}
				}
			})
		}
	}
}

func TestHandlerKeepsRestartStatusWithPendingInterrogate(t *testing.T) {
	t.Parallel()
	echo := svc.Status{State: svc.StartPending, CheckPoint: 99}
	for _, tc := range []struct {
		name         string
		code         int
		updated      bool
		wantSpecific bool
		wantExit     uint32
	}{
		{"error", exitError, false, true, exitError},
		{"installed update", exitOK, true, true, service.ExitWindowsRestart},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i := range 100 {
				h, specific, exit, reports := executeHandlerWithPendingControl(t, tc.code, tc.updated, []svc.ChangeRequest{{Cmd: svc.Interrogate, CurrentStatus: echo}})
				if specific != tc.wantSpecific || exit != tc.wantExit {
					t.Fatalf("iteration %d: Execute = (%v, %d), want (%v, %d)", i, specific, exit, tc.wantSpecific, tc.wantExit)
				}
				if h.code != tc.code {
					t.Fatalf("iteration %d: public exit code = %d, want %d", i, h.code, tc.code)
				}
				echoes := 0
				for _, report := range reports {
					if report == echo {
						echoes++
					}
					if report.State == svc.StopPending {
						t.Fatalf("iteration %d: reported StopPending without a stop request (reports %+v)", i, reports)
					}
				}
				if echoes != 1 {
					t.Fatalf("iteration %d: interrogate echoes = %d, want 1 (reports %+v)", i, echoes, reports)
				}
			}
		})
	}
}

func TestTakePendingStop(t *testing.T) {
	t.Parallel()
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

func TestStartupDiagnosticForInvalidConfiguration(t *testing.T) {
	clearAgentEnv(t)
	const rawLevel = "fixture-invalid-level"
	const rawPath = "Private Fixture State"
	const fallbackPath = "Fallback State"
	t.Setenv(config.EnvLogLevel, rawLevel)
	wantSetting := "invalid OWNSAND_AGENT_LOG_LEVEL: expected debug, info, warn or error"
	buildDirectArgs := func(dir string) []string {
		return []string{"run", "--state-dir", dir}
	}
	buildLauncherArgs := func(dir string) []string {
		return []string{"service", "launch", "run", "--state-dir=" + dir}
	}
	for _, tc := range []struct {
		name       string
		args       func(string) []string
		fallback   bool
		blockMkdir bool
		blockOpen  bool
		eventError error
		wantEvent  string
	}{
		{name: "direct run diagnostic", args: buildDirectArgs},
		{name: "launcher service", args: buildLauncherArgs},
		{name: "directory creation fails", args: buildDirectArgs, blockMkdir: true, wantEvent: "could not prepare the service state directory"},
		{name: "file open fails", args: buildLauncherArgs, blockOpen: true, wantEvent: "could not open agent.log"},
		{name: "Event Log write fails", args: buildDirectArgs, blockOpen: true, eventError: errors.New("write failed"), wantEvent: "could not open agent.log"},
		{name: "missing flag", args: func(string) []string { return []string{"run"} }, fallback: true},
		{name: "blank value", args: func(string) []string { return []string{"run", "--state-dir=  "} }, fallback: true},
		{name: "missing value", args: func(string) []string { return []string{"run", "--state-dir"} }, fallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.blockMkdir {
				requireElevatedServiceLogTest(t)
			}
			root := t.TempDir()
			explicit := filepath.Join(root, rawPath)
			fallback := filepath.Join(root, fallbackPath)
			// The diagnostic uses the environment value as it is, so the fixture
			// holds no padding: a leading space before a drive letter is not a
			// valid Windows path (the padding case is in TestConfigErrorStateDir).
			t.Setenv(config.EnvStateDir, fallback)
			dir := explicit
			otherDir := fallback
			if tc.fallback {
				dir, otherDir = fallback, explicit
			}
			path := filepath.Join(dir, "agent.log")
			if tc.blockMkdir {
				if err := os.WriteFile(dir, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.blockOpen {
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			dispatch := func(name string, h svc.Handler) error {
				if name != service.Name {
					t.Fatalf("dispatched service %q, want %q", name, service.Name)
				}
				// The log setup runs inside Execute, after the dispatcher started.
				status := make(chan svc.Status, 8)
				specific, exit := h.Execute(nil, make(chan svc.ChangeRequest), status)
				if !specific || exit != exitUsage {
					t.Fatalf("Execute = (%v, %d), want (true, %d)", specific, exit, exitUsage)
				}
				if tc.wantEvent == "" {
					assertServiceStateACL(t, dir, true)
					assertServiceStateACL(t, path, false)
				}
				return nil
			}
			var events []string
			writeEvent := func(message string) error {
				events = append(events, message)
				return tc.eventError
			}
			var stderr bytes.Buffer
			report := func(cfgErr error, explicitStateDir string, _ io.Writer) int {
				return runServiceConfigError(cfgErr, explicitStateDir, dispatch, writeEvent)
			}
			code := runWithConfigErrorHandler(tc.args(explicit), nil, io.Discard, &stderr, report)
			if code != exitUsage || stderr.Len() != 0 {
				t.Fatalf("run = %d, want %d, stderr = %q", code, exitUsage, stderr.String())
			}
			if _, err := os.Stat(otherDir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected use of directory %q: %v", otherDir, err)
			}
			if tc.wantEvent != "" {
				if len(events) != 1 || !strings.HasPrefix(events[0], tc.wantEvent) || !strings.Contains(events[0], wantSetting) {
					t.Fatalf("events = %q, want one event with %q and %q", events, tc.wantEvent, wantSetting)
				}
				if strings.Contains(events[0], rawPath) || strings.Contains(events[0], rawLevel) {
					t.Fatalf("event exposes an environment value: %q", events[0])
				}
				return
			}
			if len(events) != 0 {
				t.Fatalf("events = %q with a working log file", events)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			log := string(data)
			if strings.Count(log, `"msg":"invalid configuration"`) != 1 || !strings.Contains(log, wantSetting) || strings.Contains(log, rawPath) || strings.Contains(log, fallbackPath) || strings.Contains(log, rawLevel) {
				t.Fatalf("unexpected log contents: %s", log)
			}
		})
	}
}

// TestStartupDiagnosticForInvalidRunArguments checks that an invalid `run`
// command line with a valid environment connects to the service control
// manager and reports the usage error through the service log, in the direct
// and the launcher form.
func TestStartupDiagnosticForInvalidRunArguments(t *testing.T) {
	clearAgentEnv(t)
	const rawFlag = "secret-flag-name"
	for _, tc := range []struct {
		name     string
		args     func(explicit string) []string
		fallback bool
		want     string
	}{
		{"missing value", func(string) []string { return []string{"run", "--state-dir"} }, true, "invalid run arguments: flag needs an argument: -state-dir"},
		{"unknown flag", func(dir string) []string { return []string{"run", "--state-dir=" + dir, "--" + rawFlag} }, true, "invalid run arguments: unknown flag"},
		{"launcher unknown flag", func(string) []string { return []string{"service", "launch", "run", "--" + rawFlag} }, true, "invalid run arguments: unknown flag"},
		{"service manager", func(dir string) []string { return []string{"run", "--state-dir", dir, "--service-manager=" + rawFlag} }, false, "invalid run arguments: unknown service manager"},
		{"operand", func(dir string) []string { return []string{"run", "--state-dir", dir, rawFlag} }, false, "invalid run arguments: unexpected argument"},
		{"operand before flags", func(dir string) []string { return []string{"run", rawFlag, "--state-dir", dir} }, true, "invalid run arguments: unexpected argument"},
		{"launcher operand", func(dir string) []string { return []string{"service", "launch", "run", "--state-dir=" + dir, rawFlag} }, false, "invalid run arguments: unexpected argument"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireElevatedServiceLogTest(t)
			root := t.TempDir()
			explicit := filepath.Join(root, "Explicit State")
			fallback := filepath.Join(root, "Fallback State")
			t.Setenv(config.EnvStateDir, fallback)
			// A parse error hides the flags, so the diagnostic goes to the
			// environment directory.
			dir, otherDir := explicit, fallback
			if tc.fallback {
				dir, otherDir = fallback, explicit
			}
			dispatched := false
			dispatch := func(name string, h svc.Handler) error {
				dispatched = true
				specific, exit := h.Execute(nil, make(chan svc.ChangeRequest), make(chan svc.Status, 8))
				if !specific || exit != exitUsage {
					t.Fatalf("Execute = (%v, %d), want (true, %d)", specific, exit, exitUsage)
				}
				return nil
			}
			var events []string
			writeEvent := func(message string) error { events = append(events, message); return nil }
			var stderr bytes.Buffer
			report := func(err error, explicitStateDir string, _ io.Writer) int {
				return runServiceConfigError(err, explicitStateDir, dispatch, writeEvent)
			}
			code := runWithConfigErrorHandler(tc.args(explicit), nil, io.Discard, &stderr, report)
			if code != exitUsage || !dispatched || stderr.Len() != 0 || len(events) != 0 {
				t.Fatalf("run = %d, dispatched = %v, stderr = %q, events = %q", code, dispatched, stderr.String(), events)
			}
			if _, err := os.Stat(otherDir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected use of directory %q: %v", otherDir, err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "agent.log"))
			if err != nil {
				t.Fatal(err)
			}
			log := string(data)
			if strings.Count(log, `"msg":"invalid configuration"`) != 1 || !strings.Contains(log, tc.want) || strings.Contains(log, rawFlag) {
				t.Fatalf("unexpected log contents: %s", log)
			}
		})
	}
}

func TestConfigErrorStateDir(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		explicit string
		env      map[string]string
		want     string
	}{
		{"explicit", `C:\Agent State`, map[string]string{config.EnvStateDir: `C:\Fallback State`}, `C:\Agent State`},
		{"set", "", map[string]string{config.EnvStateDir: ` C:\agent-state `}, ` C:\agent-state `},
		{"relative with a leading space", "", map[string]string{config.EnvStateDir: ` rel\dir`}, ` rel\dir`},
		{"blank", "", map[string]string{config.EnvStateDir: "  "}, config.DefaultStateDir()},
		{"unset", "", nil, config.DefaultStateDir()},
	} {
		lookup := func(k string) (string, bool) { v, ok := tc.env[k]; return v, ok }
		if got := configErrorStateDir(tc.explicit, lookup); got != tc.want {
			t.Errorf("%s: configErrorStateDir = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// serviceLogGate holds the service log setup of a fixture until the test
// releases it. The test owns the gate, not the fake dispatcher: the setup
// reports a test-local failure and releases the gate itself when it starts
// before the service was dispatched, so the fixture never blocks on a gate
// that only the dispatcher would close. A Cleanup closes the gate too.
type serviceLogGate struct {
	report       func(format string, args ...any)
	dispatched   atomic.Bool
	setupStarted chan struct{}
	releaseSetup chan struct{}
	startedOnce  sync.Once
	releaseOnce  sync.Once
}

func newServiceLogGate(report func(format string, args ...any)) *serviceLogGate {
	return &serviceLogGate{report: report, setupStarted: make(chan struct{}), releaseSetup: make(chan struct{})}
}

// release opens the gate. It is safe to call more than once.
func (g *serviceLogGate) release() { g.releaseOnce.Do(func() { close(g.releaseSetup) }) }

// markDispatched records that the service control manager was reached.
func (g *serviceLogGate) markDispatched() { g.dispatched.Store(true) }

// enterSetup is the start of the substituted log setup. After dispatch it
// holds the setup until release. Before dispatch it reports the ordering
// failure, opens the gate and returns, so that the caller does not block.
func (g *serviceLogGate) enterSetup(wait time.Duration) {
	g.startedOnce.Do(func() { close(g.setupStarted) })
	if !g.dispatched.Load() {
		g.report("the log setup started before the service was dispatched")
		g.release()
		return
	}
	select {
	case <-g.releaseSetup:
	case <-time.After(wait):
		g.report("the held log setup was not released within %v", wait)
		g.release()
	}
}

// TestServiceLogSetupRunsAfterDispatch holds the log setup and checks that the
// handler reached the service control manager and reported Running first: a
// blocking state directory must not end in a start timeout. A setup that
// starts before dispatch fails the case without blocking the test.
func TestServiceLogSetupRunsAfterDispatch(t *testing.T) { //nolint:paralleltest // Not parallel: replaces prepareServiceLog.
	for _, tc := range []struct {
		name       string
		cfgErr     error
		failure    string
		wantCode   int
		wantEvents []string
	}{
		{name: "valid configuration", wantCode: exitOK},
		{name: "invalid configuration", cfgErr: errors.New("invalid"), wantCode: exitUsage},
		{name: "setup failure", failure: "could not open agent.log", wantCode: exitOK, wantEvents: []string{"could not open agent.log"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "agent.log")
			// t.Errorf is safe from the goroutines that run the setup.
			gate := newServiceLogGate(t.Errorf)
			t.Cleanup(gate.release)
			prev := prepareServiceLog
			t.Cleanup(func() { prepareServiceLog = prev })
			var opened *os.File
			prepareServiceLog = func(string) (*os.File, string) {
				gate.enterSetup(10 * time.Second)
				if tc.failure != "" {
					return nil, tc.failure
				}
				f, err := os.Create(logPath)
				if err != nil {
					t.Error(err)
					return nil, "create failed"
				}
				opened = f
				return f, ""
			}
			dispatch := func(name string, h svc.Handler) error {
				gate.markDispatched()
				status := make(chan svc.Status, 8)
				done := make(chan struct{})
				go func() {
					defer close(done)
					h.Execute(nil, make(chan svc.ChangeRequest), status)
				}()
				// StartPending and Running are reported while the setup is held.
				for _, want := range []svc.State{svc.StartPending, svc.Running} {
					select {
					case s := <-status:
						if s.State != want {
							t.Errorf("reported state %v, want %v", s.State, want)
						}
					case <-time.After(10 * time.Second):
						t.Errorf("state %v not reported while the log setup is held", want)
					}
				}
				select {
				case <-gate.setupStarted:
				case <-time.After(10 * time.Second):
					t.Error("log setup did not start after dispatch")
				}
				gate.release()
				select {
				case <-done:
				case <-time.After(10 * time.Second):
					t.Error("Execute did not return")
				}
				return nil
			}
			var events []string
			prevStderr := os.Stderr
			var stderrDuringRun *os.File
			// The service runs in a goroutine, so that a setup that starts
			// before dispatch cannot block the test goroutine.
			finished := make(chan int, 1)
			go func() {
				finished <- runUnderServiceManager(config.Config{StateDir: "ignored"}, tc.cfgErr, dispatch, func(message string) error {
					events = append(events, message)
					return nil
				}, func(context.Context, config.Config, *os.File) (int, bool) {
					stderrDuringRun = os.Stderr
					return exitOK, false
				})
			}()
			var code int
			select {
			case code = <-finished:
			case <-time.After(30 * time.Second):
				gate.release()
				t.Fatal("the service did not finish")
			}
			if !gate.dispatched.Load() {
				t.Fatal("the service was never dispatched")
			}
			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d", code, tc.wantCode)
			}
			if !reflect.DeepEqual(events, tc.wantEvents) {
				t.Errorf("startup events = %q, want %q", events, tc.wantEvents)
			}
			if os.Stderr != prevStderr {
				t.Error("standard error was not restored")
			}
			if tc.failure == "" && tc.cfgErr == nil && stderrDuringRun != opened {
				t.Error("the agent did not run with the service log as standard error")
			}
			if opened != nil {
				if _, err := opened.Write([]byte("x")); err == nil {
					t.Error("the service log is still open")
				}
				// The handler logs its exit status to the log, so it is not empty.
				if data, err := os.ReadFile(logPath); err != nil || !strings.Contains(string(data), "agent exits under the Windows service") {
					t.Errorf("log = %q, %v, want the exit status line", data, err)
				}
			}
		})
	}
}

// nextStatus returns the next reported status or fails after the timeout.
func nextStatus(t *testing.T, status <-chan svc.Status) svc.Status {
	t.Helper()
	select {
	case s := <-status:
		return s
	case <-time.After(10 * time.Second):
		t.Fatal("the service did not report a status")
	}
	return svc.Status{}
}

// awaitRunning reads statuses until the handler reports Running. The budget
// covers the whole wait: StartPending checkpoints do not restart it.
func awaitRunning(status <-chan svc.Status, budget time.Duration) (svc.Status, error) {
	deadline := time.After(budget)
	for {
		select {
		case s := <-status:
			switch s.State {
			case svc.StartPending:
				continue
			case svc.Running:
				return s, nil
			default:
				return s, fmt.Errorf("status while waiting for Running = %+v", s)
			}
		case <-deadline:
			return svc.Status{}, fmt.Errorf("the service did not report Running within %v", budget)
		}
	}
}

// startHandler runs Execute of a handler with run, and returns its statuses
// and a channel that closes when Execute returns. The cleanup, also after a
// failure, calls releaseGates and joins the worker.
func startHandler(t *testing.T, run func(context.Context, config.Config) (int, bool), releaseGates func()) (<-chan svc.Status, <-chan struct{}) {
	t.Helper()
	h := &handler{run: run}
	status := make(chan svc.Status, 64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.Execute(nil, make(chan svc.ChangeRequest), status)
	}()
	t.Cleanup(func() {
		releaseGates()
		deadline := time.After(10 * time.Second)
		for {
			select {
			case <-done:
				return
			case <-status:
				// Keep a handler that blocks on a status send moving.
			case <-deadline:
				t.Error("Execute did not return")
				return
			}
		}
	})
	return status, done
}

// shortenStartPendingInterval makes the handler advance its checkpoint often.
// Call it before startHandler, so that the interval is restored after the
// worker is joined.
func shortenStartPendingInterval(t *testing.T) {
	t.Helper()
	prev := startPendingInterval
	startPendingInterval = 10 * time.Millisecond
	t.Cleanup(func() { startPendingInterval = prev })
}

func TestHandlerReportsRunningOnlyAfterReadiness(t *testing.T) { //nolint:paralleltest // Not parallel: replaces startPendingInterval.
	shortenStartPendingInterval(t)
	release := make(chan struct{})
	finish := make(chan struct{})
	releasePreparation := sync.OnceFunc(func() { close(release) })
	finishRun := sync.OnceFunc(func() { close(finish) })
	status, done := startHandler(t, func(ctx context.Context, _ config.Config) (int, bool) {
		<-release
		signalServiceReady(ctx)
		signalServiceReady(ctx)
		<-finish
		return exitOK, false
	}, func() {
		releasePreparation()
		finishRun()
	})
	if s := nextStatus(t, status); s.State != svc.StartPending || s.Accepts != 0 {
		t.Fatalf("first status = %+v, want StartPending without controls", s)
	}
	// While the preparation is blocked, the service advances the checkpoint
	// and never reports Running.
	if s := nextStatus(t, status); s.State != svc.StartPending || s.CheckPoint == 0 || s.Accepts != 0 {
		t.Fatalf("status during preparation = %+v, want StartPending with an advanced checkpoint", s)
	}
	releasePreparation()
	s, err := awaitRunning(status, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if s.Accepts != svc.AcceptStop|svc.AcceptShutdown {
		t.Fatalf("status after readiness = %+v, want Running accepting stop and shutdown", s)
	}
	finishRun()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Execute did not return")
	}
	for len(status) > 0 {
		if s := <-status; s.State == svc.Running {
			t.Fatalf("Running reported twice")
		}
	}
}

func TestHandlerReportsPreparationFailureWithoutRunning(t *testing.T) {
	t.Parallel()
	h := &handler{run: func(context.Context, config.Config) (int, bool) {
		return exitError, false
	}}
	status := make(chan svc.Status, 8)
	specific, exit := h.Execute(nil, make(chan svc.ChangeRequest), status)
	if !specific || exit != uint32(exitError) {
		t.Fatalf("Execute = (%v, %d), want the service-specific error status", specific, exit)
	}
	if h.code != exitError {
		t.Fatalf("exit code = %d, want %d", h.code, exitError)
	}
	close(status)
	for s := range status {
		if s.State == svc.Running {
			t.Fatalf("reported Running before the launcher was ready: %+v", s)
		}
	}
}
