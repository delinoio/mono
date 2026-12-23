// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	connectrpc "connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

// runCapturingStderr runs run with args and returns its exit code and what
// it wrote to os.Stderr.
func runCapturingStderr(t *testing.T, args []string, processors ...sdklog.Processor) (int, string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	code := run(context.Background(), args, nil, processors...)
	os.Stderr = orig
	w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	return code, string(out)
}

func TestRunRejectsInvalidLogLevel(t *testing.T) {
	for _, level := range []string{"ınfo", "ınfo+1", "info+1", "warn-2", "İNFO", "verbose"} {
		// An invalid level must stop run before it starts a listener. If a
		// level wrongly passes validation, run reaches the invalid clock
		// mode check and exits with code 2 before it listens or opens
		// state, so the stderr assertion fails promptly instead of the
		// test serving forever.
		code, stderr := runCapturingStderr(t, []string{"--log-level", level, "--clock", "bogus"})
		if code != 2 {
			t.Errorf("log level %q: exit code %d, want 2", level, code)
		}
		want := "ownsand-guest: invalid log level \"" + level + "\"\n"
		if stderr != want {
			t.Errorf("log level %q: stderr %q, want %q", level, stderr, want)
		}
	}
}

func TestRunAcceptsASCIICaseFoldedLogLevel(t *testing.T) {
	// An invalid clock mode makes run return 2 right after the level check,
	// so the test reaches the step after level parsing without starting a
	// listener.
	for _, level := range []string{"DEBUG", "Warn", "Error", "iNfO"} {
		code, stderr := runCapturingStderr(t, []string{"--log-level", level, "--clock", "bogus"})
		if code != 2 {
			t.Errorf("log level %q: exit code %d, want 2", level, code)
		}
		if strings.Contains(stderr, "invalid log level") {
			t.Errorf("log level %q rejected: %q", level, stderr)
		}
		if !strings.Contains(stderr, "invalid clock mode") {
			t.Errorf("log level %q: stderr %q does not reach the clock check", level, stderr)
		}
	}
}

func TestRunWriteRecordDirectoryFailureOmitsPath(t *testing.T) {
	const marker = "private-guest-state"
	stateDir := filepath.Join(t.TempDir(), marker)
	if err := os.Mkdir(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "writes"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	code, stderr := runCapturingStderr(t, []string{
		"--listen", "tcp://127.0.0.1:0", "--state-dir", stateDir,
		"--clock", "ignore", "--log-level", "error",
	})
	if code != 1 {
		t.Fatalf("exit code %d, want 1; stderr %q", code, stderr)
	}
	var record map[string]string
	if err := json.Unmarshal([]byte(stderr), &record); err != nil {
		t.Fatalf("decode startup diagnostic: %v; stderr %q", err, stderr)
	}
	if record["level"] != "ERROR" || record["msg"] != "start failed" {
		t.Fatalf("unexpected startup diagnostic: %v", record)
	}
	want := "guest: create write record directory: " + syscall.ENOTDIR.Error()
	if record["error"] != want {
		t.Errorf("startup error = %q, want %q", record["error"], want)
	}
	if strings.Contains(stderr, marker) {
		t.Errorf("startup diagnostic contains the state path: %q", stderr)
	}
}

type guestLogProcessor struct {
	records []sdklog.Record
	closed  bool
}

func (*guestLogProcessor) Enabled(context.Context, sdklog.EnabledParameters) bool { return true }
func (*guestLogProcessor) ForceFlush(context.Context) error                       { return nil }

func (p *guestLogProcessor) OnEmit(_ context.Context, record *sdklog.Record) error {
	p.records = append(p.records, record.Clone())
	return nil
}

func (p *guestLogProcessor) Shutdown(context.Context) error {
	p.closed = true
	return nil
}

func TestRunListenFailureLogOmitsSocketPath(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	// Use SDK defaults so inherited limits cannot drop or truncate the component.
	t.Setenv("OTEL_LOGRECORD_ATTRIBUTE_COUNT_LIMIT", "128")
	t.Setenv("OTEL_LOGRECORD_ATTRIBUTE_VALUE_LENGTH_LIMIT", "-1")
	processor := &guestLogProcessor{}
	t.Chdir(t.TempDir())
	// The parent directory does not exist, so the bind fails.
	code, stderr := runCapturingStderr(t,
		startupFixtureArgs("unix://no-such-dir-secret/guest-secret.sock", "state", fixtureLogLevelArgs...), processor)
	if code != 1 {
		t.Fatalf("exit code %d, want 1; stderr %q", code, stderr)
	}
	if !strings.Contains(stderr, `"level":"ERROR","msg":"listen failed","component":"ownsand-guest"`) || !strings.Contains(stderr, "bind unix socket") {
		t.Fatalf("stderr %q does not report the bind failure", stderr)
	}
	for _, leak := range []string{"no-such-dir-secret", "guest-secret"} {
		if strings.Contains(stderr, leak) {
			t.Fatalf("stderr contains %q: %q", leak, stderr)
		}
	}
	if len(processor.records) != 1 || !processor.closed {
		t.Fatalf("SDK record count = %d, shutdown called = %t", len(processor.records), processor.closed)
	}
	record := processor.records[0]
	if record.Body().AsString() != "listen failed" || record.SeverityText() != "ERROR" || record.Severity() != 17 {
		t.Fatalf("SDK body and severity = %v, %v, %s", record.Body(), record.Severity(), record.SeverityText())
	}
	fields := make(map[string]string)
	record.WalkAttributes(func(kv attribute.KeyValue) bool {
		fields[string(kv.Key)] = kv.Value.AsString()
		return true
	})
	if len(fields) != 1 || fields["component"] != "ownsand-guest" {
		t.Fatalf("SDK fields = %v, want guest component only", fields)
	}
}

// syncBuffer is a log sink that run's goroutine and the test share.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// helperProcess is one run of the helper in a goroutine.
type helperProcess struct {
	stop context.CancelFunc
	code chan int
	// finished closes after run returned, whoever read code.
	finished chan struct{}
	log      *syncBuffer
}

// startupFixtureArgs returns the arguments of a fixture that starts the
// helper on listen. It passes --grow-disk=false so that an inherited
// OWNSAND_GUEST_GROW_DISK=1 cannot make a test run the disk growth of the
// platform on the machine that runs the tests: the flag overrides the
// environment default. It does not set --log-level, because a caller that
// tests the log level selection supplies its own; fixtures that need a known
// level pass fixtureLogLevelArgs. extra flags follow the defaults.
func startupFixtureArgs(listen, stateDir string, extra ...string) []string {
	return append([]string{"--listen", listen, "--state-dir", stateDir, "--clock", "ignore", "--grow-disk=false"}, extra...)
}

// fixtureLogLevelArgs pins the log level of a fixture to info, so that an
// invalid OWNSAND_GUEST_LOG_LEVEL in the caller's shell cannot make run
// exit during level validation before the branch that the test targets.
// Tests of the level validation itself pass their own --log-level.
var fixtureLogLevelArgs = []string{"--log-level", "info"}

func TestStartupFixtureArgsDisableDiskGrowth(t *testing.T) {
	// The caller's environment enables disk growth.
	t.Setenv(envGrowDisk, "1")
	args := startupFixtureArgs("unix://g.sock", "state")
	if !slices.Contains(args, "--grow-disk=false") {
		t.Fatalf("fixture args %v do not disable disk growth", args)
	}
	if got := startupFixtureArgs("unix://g.sock", "state", "--log-level", "error"); !slices.Equal(got[len(got)-2:], []string{"--log-level", "error"}) {
		t.Fatalf("fixture args %v drop the extra flags", got)
	}
}

func startHelper(t *testing.T, sock, stateDir string) *helperProcess {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h := &helperProcess{stop: cancel, code: make(chan int, 1), finished: make(chan struct{}), log: &syncBuffer{}}
	go func() {
		defer close(h.finished)
		h.code <- run(ctx, startupFixtureArgs("unix://"+sock, stateDir, fixtureLogLevelArgs...),
			func(string) (logOutput, error) { return logOutput{W: h.log}, nil })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-h.finished:
		case <-time.After(30 * time.Second):
		}
	})
	return h
}

// unixClient returns a GuestService client that dials the unix socket.
func unixClient(sock string) ownsandv1connect.GuestServiceClient {
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	hc := &http.Client{Transport: &http.Transport{
		Protocols: &protocols,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}}
	return ownsandv1connect.NewGuestServiceClient(hc, "http://guest")
}

// servingTimeout bounds how long waitServing waits for a helper that is still
// starting.
const servingTimeout = 20 * time.Second

// waitServing blocks until the helper on sock answers CheckReady and fails
// the test when it does not. See awaitServing for the arguments.
func waitServing(t *testing.T, sock string, code <-chan int, diagnostic func() string) {
	t.Helper()
	if err := awaitServing(sock, code, diagnostic, servingTimeout); err != nil {
		t.Fatal(err)
	}
}

// probeTimeout caps one CheckReady call. The overall deadline of the wait
// still applies when it is shorter.
const probeTimeout = 2 * time.Second

// retryInterval is the pause after a failed probe. The remaining budget caps
// it.
const retryInterval = 20 * time.Millisecond

// awaitServing waits until the helper on sock answers CheckReady. A dial
// alone is not enough: the listener accepts connections before the helper
// owns its state directory.
//
// code is the exit status channel of the helper run. A helper that exits
// before it serves ends the wait at once with its exit status, instead of
// leaving the test to wait for timeout; the failed wait consumes the status,
// so a caller that reads code later must not read it after an error.
// diagnostic returns the captured diagnostic of the helper (its log) and may
// be nil when the fixture captures none. timeout bounds the whole wait for a
// helper that is still starting, including each probe and each retry pause.
func awaitServing(sock string, code <-chan int, diagnostic func() string, timeout time.Duration) error {
	client := unixClient(sock)
	probe := func(ctx context.Context) error {
		_, err := client.CheckReady(ctx, connectrpc.NewRequest(&ownsandv1.CheckReadyRequest{}))
		return err
	}
	return awaitProbe(probe, code, diagnostic, timeout)
}

// awaitProbe runs probe until it succeeds before the overall deadline. The
// deadline binds each probe and each retry pause:
//   - A probe that succeeds at or after the deadline counts as a timeout.
//   - A probe that stalls, even one that ignores its context, ends the wait
//     at the deadline with the timeout diagnostic.
//   - The pause after a failed probe never runs past the deadline.
//   - Each probe also has its own probeTimeout cap.
func awaitProbe(probe func(ctx context.Context) error, code <-chan int, diagnostic func() string, timeout time.Duration) error {
	return awaitProbeEvery(probe, code, diagnostic, timeout, retryInterval)
}

// awaitProbeEvery is awaitProbe with an explicit retry interval. A test can
// give an interval that is far longer than any scheduling delay, so that it
// checks the budget cap without a tight wall-clock bound.
func awaitProbeEvery(probe func(ctx context.Context) error, code <-chan int, diagnostic func() string, timeout, interval time.Duration) error {
	deadline := time.Now().Add(timeout)
	overall, cancelOverall := context.WithDeadline(context.Background(), deadline)
	defer cancelOverall()
	exited := func(c int) error {
		return fmt.Errorf("helper exited with status %d before it started serving%s", c, diagnosticSuffix(diagnostic))
	}
	var lastErr error
	for time.Now().Before(deadline) {
		select {
		case c := <-code:
			return exited(c)
		default:
		}
		ctx, cancel := context.WithTimeout(overall, probeTimeout)
		// The buffer lets a probe that ignores ctx finish after the wait
		// returned, without leaking a blocked goroutine.
		result := make(chan error, 1)
		go func() { result <- probe(ctx) }()
		var err error
		select {
		case err = <-result:
		case <-ctx.Done():
			err = ctx.Err()
		}
		cancel()
		if err == nil {
			if time.Now().Before(deadline) {
				return nil
			}
			err = context.DeadlineExceeded
		}
		lastErr = err
		wait := min(interval, time.Until(deadline))
		if wait <= 0 {
			break
		}
		timer := time.NewTimer(wait)
		select {
		case c := <-code:
			timer.Stop()
			return exited(c)
		case <-timer.C:
		}
	}
	return fmt.Errorf("helper did not start serving within %v (last CheckReady error: %v)%s", timeout, lastErr, diagnosticSuffix(diagnostic))
}

// diagnosticSuffix formats the captured diagnostic for a failure message.
func diagnosticSuffix(diagnostic func() string) string {
	if diagnostic == nil {
		return ""
	}
	return "; log " + diagnostic()
}

func waitExit(t *testing.T, h *helperProcess) int {
	t.Helper()
	select {
	case code := <-h.code:
		return code
	case <-time.After(30 * time.Second):
		t.Fatal("helper did not exit")
		return -1
	}
}

// maxSocketPath is the longest socket path the tests bind. The unix socket
// address of Windows holds 108 bytes including the terminating NUL, and macOS
// holds 104, so this leaves room for the longest platform limit.
const maxSocketPath = 100

// socketFileNameBudget is the room shortSocketDir keeps for the separator and
// the longest socket file name that the fixtures create ("a.sock", "g.sock").
const socketFileNameBudget = len(`\`) + len("g.sock")

// shortSocketDir returns a new directory whose path leaves room for a socket
// file name within the unix socket path limit (104 bytes on macOS, 108 on
// Windows). The directory of t.TempDir contains the test name and sits under
// the long TMPDIR of macOS, so a socket path built on it exceeds the limit and
// the bind fails. Windows has no /tmp, and its temporary directory
// (%TEMP%) can be long too, so it tries %TEMP% first and then shorter roots
// until the full socket path fits.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	var bases []string
	if runtime.GOOS == "windows" {
		bases = []string{os.TempDir()}
		if root := os.Getenv("SystemRoot"); root != "" {
			bases = append(bases, filepath.Join(root, "Temp"))
		}
		if drive := os.Getenv("SystemDrive"); drive != "" {
			bases = append(bases, drive+`\`)
		}
	} else {
		bases = []string{"/tmp"}
	}
	for _, base := range bases {
		// Reject a base whose directory cannot fit before creating it. MkdirTemp
		// adds a separator and "ogs" plus a random number (up to 10 digits).
		if len(base)+len("ogs")+10+1+socketFileNameBudget > maxSocketPath {
			continue
		}
		dir, err := os.MkdirTemp(base, "ogs")
		if err != nil {
			continue
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		if len(dir)+socketFileNameBudget > maxSocketPath {
			t.Fatalf("socket directory %q leaves no room for a socket file name", dir)
		}
		return dir
	}
	t.Fatalf("no temporary directory short enough for a unix socket path in %v", bases)
	return ""
}

func TestSecondHelperDoesNotTouchStateOfRunningHelper(t *testing.T) {
	stateDir := t.TempDir()
	sockDir := shortSocketDir(t)
	sock1 := filepath.Join(sockDir, "a.sock")
	sock2 := filepath.Join(sockDir, "b.sock")

	first := startHelper(t, sock1, stateDir)
	waitServing(t, sock1, first.code, first.log.String)
	// A retained read snapshot of the running helper.
	snapshot := filepath.Join(stateDir, "reads", "snapshot")
	if err := os.WriteFile(snapshot, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertSnapshot := func(when string) {
		t.Helper()
		if data, err := os.ReadFile(snapshot); err != nil || string(data) != "kept" {
			t.Fatalf("snapshot %s: %q, %v", when, data, err)
		}
	}

	// Same listener and same state directory: the bind fails.
	dup := startHelper(t, sock1, stateDir)
	if code := waitExit(t, dup); code != 1 {
		t.Fatalf("duplicate helper exit code %d, want 1; log %s", code, dup.log)
	}
	if !strings.Contains(dup.log.String(), "listen failed") {
		t.Fatalf("duplicate helper log %q does not report the listen failure", dup.log)
	}
	assertSnapshot("after the duplicate launch")
	waitServing(t, sock1, first.code, first.log.String) // The first helper still answers on its socket.

	// Another listener, same state directory: the state directory lock
	// fails the start, and the helper gives up its listener.
	other := startHelper(t, sock2, stateDir)
	if code := waitExit(t, other); code != 1 {
		t.Fatalf("helper on another listener exit code %d, want 1; log %s", code, other.log)
	}
	if log := other.log.String(); !strings.Contains(log, "start failed") || !strings.Contains(log, "state directory is in use") {
		t.Fatalf("helper on another listener log %q does not report the state directory lock", log)
	}
	for _, leak := range []string{stateDir, sockDir} {
		if strings.Contains(other.log.String(), leak) {
			t.Fatalf("log contains a path: %q", other.log)
		}
	}
	if _, err := os.Stat(sock2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the failed helper left its socket: %v", err)
	}
	assertSnapshot("after the start on another listener")
	waitServing(t, sock1, first.code, first.log.String)

	// After the first helper stopped, a replacement starts and reclaims
	// the obsolete snapshot.
	first.stop()
	if code := waitExit(t, first); code != 0 {
		t.Fatalf("first helper exit code %d, want 0; log %s", code, first.log)
	}
	replacement := startHelper(t, sock2, stateDir)
	waitServing(t, sock2, replacement.code, replacement.log.String)
	if _, err := os.Stat(snapshot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("obsolete snapshot survived the replacement: %v", err)
	}
	replacement.stop()
	if code := waitExit(t, replacement); code != 0 {
		t.Fatalf("replacement exit code %d, want 0; log %s", code, replacement.log)
	}
}

// TestAwaitServingReportsAnEarlyHelperExit checks that a helper that exits
// during the readiness wait ends the wait at once with its exit status and
// its captured log, not after the timeout for a helper that is still starting.
func TestAwaitServingReportsAnEarlyHelperExit(t *testing.T) {
	// A state directory that is a file makes the helper exit with status 1
	// before it serves.
	state := filepath.Join(t.TempDir(), "occupied")
	writeFile(t, state, "a file, not a directory")
	sock := filepath.Join(shortSocketDir(t), "g.sock")
	h := startHelper(t, sock, state)

	// The timeout is far above the time that the early exit needs.
	const timeout = 30 * time.Second
	start := time.Now()
	err := awaitServing(sock, h.code, h.log.String, timeout)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("awaitServing succeeded for a helper that exited")
	}
	if !strings.Contains(err.Error(), "exited with status 1") {
		t.Fatalf("error %q does not report the exit status", err)
	}
	if !strings.Contains(err.Error(), "; log ") || h.log.String() == "" || !strings.Contains(err.Error(), h.log.String()) {
		t.Fatalf("error %q does not carry the captured log %q", err, h.log)
	}
	if strings.Contains(err.Error(), "did not start serving") {
		t.Fatalf("error %q reports a timeout", err)
	}
	if elapsed >= timeout/2 {
		t.Fatalf("the early exit took %v to report", elapsed)
	}
}

// TestAwaitServingTimesOutForAHelperThatIsStillStarting checks that the
// timeout still applies when no helper exit arrives.
func TestAwaitServingTimesOutForAHelperThatIsStillStarting(t *testing.T) {
	sock := filepath.Join(shortSocketDir(t), "g.sock") // nothing listens here
	err := awaitServing(sock, make(chan int), nil, 200*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not start serving") {
		t.Fatalf("error %v, want the start timeout", err)
	}
}

// TestAwaitProbeEnforcesTheOverallDeadline checks that the overall deadline
// binds each probe and each retry pause.
func TestAwaitProbeEnforcesTheOverallDeadline(t *testing.T) {
	const budget = 300 * time.Millisecond
	const timeoutDiagnostic = "did not start serving"
	// The slack covers scheduling delay, not a probe or a pause.
	const slack = 150 * time.Millisecond

	tests := []struct {
		name    string
		probe   func(ctx context.Context) error
		wantErr bool
		maxTime time.Duration
	}{
		{
			name: "success before the deadline",
			probe: func(context.Context) error {
				time.Sleep(50 * time.Millisecond)
				return nil
			},
			maxTime: budget,
		},
		{
			name: "success after the deadline",
			probe: func(context.Context) error {
				time.Sleep(budget + 100*time.Millisecond)
				return nil
			},
			wantErr: true,
			maxTime: budget + slack,
		},
		{
			name: "stalled probe that observes cancellation",
			probe: func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			},
			wantErr: true,
			maxTime: budget + slack,
		},
		{
			name: "stalled probe that ignores its context",
			probe: func(context.Context) error {
				time.Sleep(5 * time.Second)
				return nil
			},
			wantErr: true,
			maxTime: budget + slack,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			err := awaitProbe(tc.probe, make(chan int), nil, budget)
			elapsed := time.Since(start)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), timeoutDiagnostic) {
					t.Fatalf("error %v, want the start timeout", err)
				}
			} else if err != nil {
				t.Fatalf("error %v, want success", err)
			}
			if elapsed > tc.maxTime {
				t.Fatalf("the wait took %v, want at most %v", elapsed, tc.maxTime)
			}
		})
	}
}

// TestAwaitProbeCapsTheRetryPauseByTheRemainingBudget checks that a failed
// probe near the deadline does not leave the wait pausing past it.
func TestAwaitProbeCapsTheRetryPauseByTheRemainingBudget(t *testing.T) {
	// The budget is far shorter than the retry interval, so a fixed pause
	// would overrun it by about the whole interval. The wide gap keeps the
	// check independent of runner scheduling delays.
	const budget = 5 * time.Millisecond
	const interval = 10 * time.Second
	probe := func(context.Context) error { return errors.New("not ready") }
	start := time.Now()
	err := awaitProbeEvery(probe, make(chan int), nil, budget, interval)
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "did not start serving") || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("error %v, want the start timeout with the last probe error", err)
	}
	if elapsed >= interval/2 {
		t.Fatalf("the wait took %v, want less than half of the %v retry interval", elapsed, interval)
	}
}

// TestAwaitProbeKeepsTheProbeTimeoutCap checks that one probe is cut off at
// probeTimeout when the overall deadline is far away.
func TestAwaitProbeKeepsTheProbeTimeoutCap(t *testing.T) {
	var limit time.Duration
	probe := func(ctx context.Context) error {
		d, ok := ctx.Deadline()
		if !ok {
			return errors.New("the probe context has no deadline")
		}
		limit = time.Until(d)
		return nil
	}
	if err := awaitProbe(probe, make(chan int), nil, time.Minute); err != nil {
		t.Fatal(err)
	}
	if limit <= 0 || limit > probeTimeout {
		t.Fatalf("probe deadline %v away, want within %v", limit, probeTimeout)
	}
}

// TestRunReportsInvalidLogLevelThroughTheHook checks that a service-style
// hook receives the fixed message instead of standard error, that the log
// never opens, and that the message omits the rejected value.
func TestRunReportsInvalidLogLevelThroughTheHook(t *testing.T) {
	const sentinel = "sentinel-level"
	var messages []string
	opened := false
	openLog := func(string) (logOutput, error) {
		opened = true
		return logOutput{W: io.Discard}, nil
	}
	code := runWithHooks(context.Background(), []string{"--log-level", sentinel, "--state-dir", "private-state-sentinel"}, openLog,
		runHooks{invalidLogLevel: func(m string) { messages = append(messages, m) }})
	if code != 2 || opened {
		t.Fatalf("exit code %d, log opened %t; want 2, false", code, opened)
	}
	if len(messages) != 1 || messages[0] != invalidLogLevelMessage {
		t.Fatalf("got messages %q, want one %q", messages, invalidLogLevelMessage)
	}
	for _, want := range []string{"--log-level", envLogLevel, "debug, info, warn or error"} {
		if !strings.Contains(messages[0], want) {
			t.Errorf("message %q lacks %q", messages[0], want)
		}
	}
	if strings.Contains(messages[0], sentinel) || strings.Contains(messages[0], "private-state") {
		t.Errorf("message %q leaks a rejected value or path", messages[0])
	}
}

// TestRunReportsArgumentParseFailuresThroughTheHook checks that a
// service-style hook receives the fixed message for a flag that does not
// parse, that the parser writes nothing to standard error, that the log
// never opens, and that the message omits the rejected argument and path.
func TestRunReportsArgumentParseFailuresThroughTheHook(t *testing.T) {
	const sentinel = "sentinel-argument"
	for name, args := range map[string][]string{
		"unknown flag":      {"--" + sentinel, "--state-dir", "private-state-sentinel"},
		"missing value":     {"--state-dir"},
		"malformed boolean": {"--grow-disk=" + sentinel, "--state-dir", "private-state-sentinel"},
	} {
		t.Run(name, func(t *testing.T) {
			var messages []string
			opened := false
			openLog := func(string) (logOutput, error) {
				opened = true
				return logOutput{W: io.Discard}, nil
			}
			code := runWithHooks(context.Background(), args, openLog,
				runHooks{invalidArguments: func(m string) { messages = append(messages, m) }})
			if code != 2 || opened {
				t.Fatalf("exit code %d, log opened %t; want 2, false", code, opened)
			}
			if len(messages) != 1 || messages[0] != invalidArgumentsMessage {
				t.Fatalf("got messages %q, want one %q", messages, invalidArgumentsMessage)
			}
			if strings.Contains(messages[0], sentinel) || strings.Contains(messages[0], "private-state") {
				t.Errorf("message %q leaks a rejected argument or path", messages[0])
			}
		})
	}
}

// TestRunKeepsTheParserOutputWithoutTheArgumentsHook checks that a
// foreground run still reports a flag that does not parse on standard
// error and returns 2.
func TestRunKeepsTheParserOutputWithoutTheArgumentsHook(t *testing.T) {
	// Not parallel: it replaces the process standard error.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = w
	code := run(context.Background(), []string{"--no-such-flag"}, nil)
	os.Stderr = saved
	_ = w.Close()
	out, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	if code != 2 || !strings.Contains(string(out), "no-such-flag") {
		t.Fatalf("exit code %d, standard error %q; want 2 and the parser text", code, out)
	}
}

// TestRunLogsInvalidClockModeThroughTheServiceLog checks the clock error
// record of a run with a log output, also at the error level.
func TestRunLogsInvalidClockModeThroughTheServiceLog(t *testing.T) {
	for _, level := range []string{"info", "error"} {
		var buf bytes.Buffer
		code := run(context.Background(), []string{"--clock", "sentinel-clock", "--log-level", level, "--state-dir", "private-state-sentinel"},
			func(string) (logOutput, error) { return logOutput{W: &buf}, nil })
		if code != 2 {
			t.Fatalf("level %s: exit code %d, want 2", level, code)
		}
		var rec map[string]any
		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		if len(lines) != 1 {
			t.Fatalf("level %s: got %d records %q, want 1", level, len(lines), lines)
		}
		if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
			t.Fatal(err)
		}
		if rec["level"] != "ERROR" || rec["msg"] != invalidClockMessage {
			t.Errorf("level %s: record %v", level, rec)
		}
		if strings.Contains(lines[0], "sentinel") {
			t.Errorf("level %s: record %q leaks a rejected value or path", level, lines[0])
		}
	}
}

// failingWriter fails every write with err.
type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestRunPrintsTheVersionOnceAndExitsWithZero(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	code := runWithHooks(context.Background(), []string{"-version"}, nil, runHooks{stdout: &stdout, stderr: &stderr})
	if code != 0 {
		t.Fatalf("exit code %d, want 0; stderr %q", code, stderr.String())
	}
	if want := version + "\n"; stdout.String() != want {
		t.Fatalf("stdout %q, want %q", stdout.String(), want)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr %q, want empty", stderr.String())
	}
}

func TestRunVersionWriteFailureExitsWithOneAndReportsOnStderr(t *testing.T) {
	t.Parallel()
	var stderr bytes.Buffer
	// The path of an os.File write error is not reported; the cause is.
	writeErr := &fs.PathError{Op: "write", Path: "/private-sentinel/stdout", Err: syscall.ENOSPC}
	code := runWithHooks(context.Background(), []string{"-version"}, nil, runHooks{stdout: failingWriter{err: writeErr}, stderr: &stderr})
	if code != 1 {
		t.Fatalf("exit code %d, want 1", code)
	}
	got := stderr.String()
	if !strings.HasPrefix(got, "ownsand-guest: write version: write: ") || !strings.Contains(got, syscall.ENOSPC.Error()) {
		t.Fatalf("stderr %q does not report the write failure", got)
	}
	if strings.Contains(got, "private-sentinel") {
		t.Fatalf("stderr leaks the path: %q", got)
	}
}
