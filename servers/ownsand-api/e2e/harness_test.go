// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsand "github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/internal/fsutil"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

// EnvE2E turns the end-to-end suite on. The suite also needs
// OWNSAND_TEST_DATABASE_URL (see dbtest).
const EnvE2E = "OWNSAND_E2E"

const (
	testIssuer   = "http://e2e-issuer.invalid/oidc"
	testAudience = "https://ownsand.api.delino.io"
	testKeyID    = "e2e-key"
)

// stack is one running control plane with one enrolled agent.
type stack struct {
	t        *testing.T
	bins     string
	apiURL   string
	stunAddr string
	key      *ecdsa.PrivateKey
	userSub  string
	orgID    string
	// deviceID is the device of the first agent.
	deviceID string
	agents   []agentProc
	apiKey   string
	logs     *logSink
	objects  *fakeS3
	// apiEnv and api are the environment and process of the control plane,
	// so a test can kill it and start it again over the same database. The
	// name of api prefixes its lines in logs.
	apiEnv      []string
	api         *proc
	apiRestarts int
	// work is the directory of the agent state directories.
	work string
	// processRuntime is true when the agents use the process runtime, whose
	// snapshots hold only the files of the sandbox root.
	processRuntime bool
	// accounts is the fake delino-accounts API of usage reporting and
	// billing, and billingAccountID the billing account that the
	// organization is linked to, in which the user is the billing owner.
	accounts         *accountstest.Server
	billingAccountID string
}

// requireE2E skips unless the suite is enabled and a database is set.
func requireE2E(t *testing.T) {
	t.Helper()
	if os.Getenv(EnvE2E) != "1" {
		t.Skipf("%s is not 1; skipping the OwnSand end-to-end suite", EnvE2E)
	}
	dbtest.URL(t)
	if testing.Short() {
		t.Skip("skipping the end-to-end suite in -short mode")
	}
}

// linuxGuestRuntime is the agent runtime that runs the LINUX sandboxes of a
// stack that does not select its own runtime.
type linuxGuestRuntime int

const (
	// linuxGuestRuntimeProcess is the process runtime, on a Linux host.
	linuxGuestRuntimeProcess linuxGuestRuntime = iota
	// linuxGuestRuntimeVirtualization is the Virtualization.framework
	// runtime with the base image of TestLifecycleVirtualization, on a
	// macOS host.
	linuxGuestRuntimeVirtualization
	// linuxGuestRuntimeUnavailable means that the host cannot run the
	// LINUX sandboxes of the suite, so the test is skipped.
	linuxGuestRuntimeUnavailable
)

// defaultLinuxGuestRuntime selects the runtime of the LINUX sandboxes for a
// host of goos, and returns the skip reason when there is none. The process
// runtime runs the guest helper as a host process, so it runs only guests of
// the host OS (MACOS on a macOS host) and runs the suite's LINUX sandboxes
// only on Linux. On a macOS host, the Virtualization.framework runtime runs
// them when vzKernel and vzRootfs (OWNSAND_VZ_TEST_KERNEL and
// OWNSAND_VZ_TEST_ROOTFS) name the base image.
func defaultLinuxGuestRuntime(goos, vzKernel, vzRootfs string) (linuxGuestRuntime, string) {
	switch {
	case goos == "linux":
		return linuxGuestRuntimeProcess, ""
	case goos == "darwin" && vzKernel != "" && vzRootfs != "":
		return linuxGuestRuntimeVirtualization, ""
	case goos == "darwin":
		return linuxGuestRuntimeUnavailable, "the process runtime runs only guests of the host OS and the suite creates LINUX sandboxes; set " +
			envVZKernel + " and " + envVZRootfs + " to run them with the Virtualization.framework runtime on this macOS host"
	default:
		return linuxGuestRuntimeUnavailable, "the process runtime runs only guests of the host OS and the suite creates LINUX sandboxes; run it on a Linux or macOS host (" + goos + " host)"
	}
}

// noSandboxProcessRuntimeSkip returns the skip reason of a stack that creates
// no sandbox and selects no runtime, or "" when the host can run it. Such a
// stack still starts its agent with the process runtime, which exists only on
// Linux and macOS hosts: on any other host (Windows, FreeBSD and so on) the
// agent either fails to build or fails at startup, after the binaries are
// built and the test database is created. The guard is an allowlist of the
// supported hosts, so a new GOOS is skipped until the process runtime supports
// it.
func noSandboxProcessRuntimeSkip(goos string) string {
	switch goos {
	case "linux", "darwin":
		return ""
	default:
		return "the agent process runtime needs a Linux or macOS host, even for a test that creates no sandbox (" + goos + " host)"
	}
}

// moduleDiscoveryBudget bounds the lookup of the root go.mod. The lookup runs
// inside the shared builder before the build starts its own budget, so a
// stalled go command would otherwise block every caller of the builder and
// keep its scratch directory. The lookup only reads the environment, so the
// limit only has to end a stalled command.
var moduleDiscoveryBudget = buildBudget{timeout: 2 * time.Minute, waitDelay: 10 * time.Second}

// findModuleRoot returns the directory of the root go.mod. When go env fails,
// the error includes the stderr of the command, so the cause is not lost.
// When the command runs longer than moduleDiscoveryBudget, it is killed and
// the error wraps context.DeadlineExceeded.
func findModuleRoot() (string, error) {
	return discoverModuleRoot(moduleDiscoveryBudget, nil, "go", "env", "GOMOD")
}

// discoverModuleRoot runs the command that prints the path of the root go.mod
// and returns the directory of that path. A nil env inherits the environment
// of the test binary. Tests pass another command and a short budget to check
// the failure handling without the Go toolchain.
func discoverModuleRoot(budget buildBudget, env []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), budget.timeout)
	defer cancel()
	return discoverModuleRootContext(ctx, budget, env, name, args...)
}

// discoverModuleRootContext is discoverModuleRoot with the context that ends
// the command. The error reports budget.timeout when ctx ends.
func discoverModuleRootContext(ctx context.Context, budget buildBudget, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	// A descendant can keep the output pipe open after the kill; WaitDelay
	// bounds the wait for it.
	cmd.WaitDelay = budget.waitDelay
	out, err := cmd.Output()
	if err != nil {
		var detail string
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			if stderr := strings.TrimSpace(string(exitErr.Stderr)); stderr != "" {
				detail = ": " + stderr
			}
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf("go env GOMOD: timed out after %s (%w): %v%s", budget.timeout, ctx.Err(), err, detail)
		}
		return "", fmt.Errorf("go env GOMOD: %w%s", err, detail)
	}
	return filepath.Dir(strings.TrimSpace(string(out))), nil
}

// moduleRoot returns the directory of the root go.mod and fails the test when
// it cannot be resolved.
func moduleRoot(t *testing.T) string {
	t.Helper()
	root, err := findModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// buildSteps are the steps of one binary build. Tests replace them to check
// the failure handling without running the Go toolchain.
type buildSteps struct {
	// mkdirTemp creates the output directory.
	mkdirTemp func() (string, error)
	// moduleRoot resolves the directory of the root go.mod.
	moduleRoot func() (string, error)
	// build builds the binaries into dir from the module root within budget.
	build func(root, dir string, budget buildBudget) error
	// budget is the build budget before the package deadline limits it.
	budget buildBudget
	// now returns the current time. A nil now is time.Now. Tests set it to
	// check the budget with fixed timestamps.
	now func() time.Time
}

// buildBudget bounds one build command so a stalled toolchain cannot block
// every test that needs the binaries.
type buildBudget struct {
	// timeout is how long the command may run before it is killed.
	timeout time.Duration
	// waitDelay is how long the command may take to release its output pipes
	// after the kill, because toolchain descendants can keep them open.
	waitDelay time.Duration
}

// goBuildBudget is the budget of the real build. A cold build of the four
// binaries takes minutes; the limit only has to end a stalled build.
var goBuildBudget = buildBudget{timeout: 15 * time.Minute, waitDelay: 10 * time.Second}

// buildCleanupReserve is the time that stays after the build command and its
// output drain until the package deadline, for the error report and the
// removal of the scratch directory.
const buildCleanupReserve = 10 * time.Second

// fitBuildBudget limits the build budget to the time that remains until the
// package deadline. The command gets the remaining time minus the output-drain
// allowance (budget.waitDelay) and buildCleanupReserve, so the builder returns
// its error and removes its directory before Go's package alarm ends the test
// binary. A zero deadline means that Go supplied no package deadline
// (-timeout=0), and the budget stays unchanged. When no time remains, the
// error wraps context.DeadlineExceeded and the build must not start.
func fitBuildBudget(budget buildBudget, deadline, now time.Time) (buildBudget, error) {
	if deadline.IsZero() {
		return budget, nil
	}
	remaining := deadline.Sub(now)
	available := remaining - budget.waitDelay - buildCleanupReserve
	if available <= 0 {
		return budget, fmt.Errorf("go build: not started: %s remain until the test deadline, which is not more than the %s output drain and %s cleanup reserve (%w)",
			remaining.Round(time.Millisecond), budget.waitDelay, buildCleanupReserve, context.DeadlineExceeded)
	}
	budget.timeout = min(budget.timeout, available)
	return budget, nil
}

// runBuildCommand runs the go build command in dir and returns its combined
// output in the error when it fails. When the command runs longer than the
// budget, it is killed and the error wraps context.DeadlineExceeded. A nil env
// inherits the environment of the test binary. Tests pass another command to
// check the budget without the Go toolchain.
func runBuildCommand(budget buildBudget, dir string, env []string, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), budget.timeout)
	defer cancel()
	return runBuildCommandContext(ctx, budget, dir, env, name, args...)
}

// runBuildCommandContext is runBuildCommand with the context that ends the
// command. The error reports budget.timeout when ctx ends. A test passes a
// context it ends itself to fire the timeout at a chosen moment instead of
// racing a wall-clock timer against the start of the command.
func runBuildCommandContext(ctx context.Context, budget buildBudget, dir string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.WaitDelay = budget.waitDelay
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("go build: timed out after %s (%w): %v\n%s", budget.timeout, ctx.Err(), err, out)
	}
	return fmt.Errorf("go build: %v\n%s", err, out)
}

// goBuildSteps are the steps that build the real binaries.
var goBuildSteps = buildSteps{
	mkdirTemp:  func() (string, error) { return os.MkdirTemp("", "ownsand-e2e-bin-") },
	moduleRoot: findModuleRoot,
	budget:     goBuildBudget,
	build: func(root, dir string, budget buildBudget) error {
		return runBuildCommand(budget, root, nil, "go", "build", "-buildvcs=false", "-o", dir+string(filepath.Separator),
			"./servers/ownsand-api/cmd/ownsand-api", "./cmds/ownsand-agent", "./cmds/ownsand-guest", "./cmds/ownsand")
	},
}

// newBinaryBuilder returns a function that runs the steps once and returns the
// same directory or the same error on every call. A build that exceeds its
// budget is such an error, so it releases every caller. A step reports every failure
// as an error and never ends the calling goroutine: sync.Once treats a
// runtime.Goexit, such as t.Fatal, as a normal return, so later callers would
// get an unbuilt directory and no error. A failed build removes its directory.
//
// The returned function takes the deadline of the test binary, which is the
// zero time when there is none. Only the first call runs the steps, so its
// deadline limits the build; a later call with another deadline gets the
// same result.
func newBinaryBuilder(steps buildSteps) func(deadline time.Time) (string, error) {
	var (
		once sync.Once
		dir  string
		err  error
	)
	return func(deadline time.Time) (string, error) {
		once.Do(func() { dir, err = runBinaryBuild(steps, deadline) })
		return dir, err
	}
}

// runBinaryBuild runs the steps of one build. It fits the build budget to the
// deadline after the module root lookup, right before the build starts.
func runBinaryBuild(steps buildSteps, deadline time.Time) (string, error) {
	dir, err := steps.mkdirTemp()
	if err != nil {
		return "", err
	}
	root, err := steps.moduleRoot()
	if err == nil {
		now := time.Now
		if steps.now != nil {
			now = steps.now
		}
		var budget buildBudget
		budget, err = fitBuildBudget(steps.budget, deadline, now())
		if err == nil {
			err = steps.build(root, dir, budget)
		}
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

var (
	// buildDir is the directory of the built binaries, which TestMain removes.
	// It stays empty until a build succeeded.
	buildDir     string
	buildDirOnce sync.Once
	buildCached  = newBinaryBuilder(goBuildSteps)
)

// buildBinaries builds the control plane, agent, guest helper and CLI once
// per test binary run. Every call fails the test when the build failed.
//
// The first call fits the build to the deadline of the test binary: Go's
// package alarm kills the process without cleanup, so the build must end
// early enough for the builder to report its error and remove its directory.
// With -timeout=0, t.Deadline reports no deadline and the build keeps its own
// limit.
func buildBinaries(t *testing.T) string {
	t.Helper()
	deadline, _ := t.Deadline()
	dir, err := buildCached(deadline)
	if err != nil {
		t.Fatal(err)
	}
	buildDirOnce.Do(func() { buildDir = dir })
	return dir
}

func TestMain(m *testing.M) {
	runRestartStandIn()
	runLogtoStandIn()
	code := m.Run()
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

func freeTCPPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func freeUDPPort(t *testing.T) string {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().String()
}

// logSink keeps the output of the child processes and prints it when the
// test fails. Lines are prefixed with the process name and ": ".
type logSink struct {
	mu    sync.Mutex
	lines []string
	// scanners counts the scanner goroutines that still run, so a test can
	// check that a finished process released its log resources.
	scanners atomic.Int32
}

// writer returns a writer for one output stream of the process name. A
// goroutine stores the lines written to it until the writer is closed; the
// returned channel closes after that goroutine stored the last line and
// exited. exec.Cmd does not close a custom writer, so the owner must.
func (l *logSink) writer(name string) (io.WriteCloser, <-chan struct{}) {
	r, w := io.Pipe()
	done := make(chan struct{})
	l.scanners.Add(1)
	go func() {
		defer close(done)
		defer l.scanners.Add(-1)
		s := bufio.NewScanner(r)
		s.Buffer(make([]byte, 64<<10), 1<<20)
		for s.Scan() {
			l.mu.Lock()
			l.lines = append(l.lines, name+": "+s.Text())
			l.mu.Unlock()
		}
		// Closing the reader fails later writes of the process instead of
		// blocking it when the scan stopped on an error, such as a line that
		// is too long.
		_ = r.CloseWithError(s.Err())
	}()
	return w, done
}

func (l *logSink) dump(t *testing.T) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if os.Getenv("OWNSAND_E2E_LOGS") == "" && !t.Failed() {
		return
	}
	for _, line := range l.lines {
		t.Log(line)
	}
}

// hasLine reports whether the sink stored the exact prefixed line.
func (l *logSink) hasLine(line string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.lines, line)
}

// hasLineContaining reports whether the process name logged a line that
// contains text.
func (l *logSink) hasLineContaining(name, text string) bool {
	prefix := name + ": "
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if rest, ok := strings.CutPrefix(line, prefix); ok && strings.Contains(rest, text) {
			return true
		}
	}
	return false
}

type agentChannelEvent string

const (
	agentStateReport         agentChannelEvent = "agent_state_report"
	agentChannelDisconnected agentChannelEvent = "agent_channel_disconnected"
)

// hasStateReport reports whether the process logged a successful state
// report for the device. The control plane logs this event after marking
// the connection as reconciled, which is when placement can use it.
func (l *logSink) hasStateReport(name, deviceID string) bool {
	_, found := l.findAgentChannelEvent(name, deviceID, agentStateReport, 0)
	return found
}

// position returns the index of the next line that the sink will store.
func (l *logSink) position() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.lines)
}

// findAgentChannelEvent searches from position and returns the position
// immediately after the matching event.
func (l *logSink) findAgentChannelEvent(name, deviceID string, want agentChannelEvent, position int) (int, bool) {
	prefix := name + ": "
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, line := range l.lines[position:] {
		text, ok := strings.CutPrefix(line, prefix)
		if !ok {
			continue
		}
		var event struct {
			Msg      agentChannelEvent `json:"msg"`
			DeviceID string            `json:"device_id"`
			Current  bool              `json:"current"`
		}
		if json.Unmarshal([]byte(text), &event) != nil || event.Msg != want || event.DeviceID != deviceID {
			continue
		}
		if want == agentChannelDisconnected && !event.Current {
			continue
		}
		return position + i + 1, true
	}
	return 0, false
}

// agentChannelEventScan searches the log for a channel event from position, as
// (*logSink).findAgentChannelEvent does.
type agentChannelEventScan func(name, deviceID string, want agentChannelEvent, position int) (int, bool)

func (l *logSink) waitForAgentChannelEvent(ctx context.Context, name, deviceID string, want agentChannelEvent, position int) (int, error) {
	return l.waitForAgentChannelEventWith(ctx, l.findAgentChannelEvent, name, deviceID, want, position)
}

// waitForAgentChannelEventWith is the wait loop of waitForAgentChannelEvent
// with the log scan injected, so that tests can order a context ending after
// the waiter entered the scan.
func (l *logSink) waitForAgentChannelEventWith(ctx context.Context, scan agentChannelEventScan, name, deviceID string, want agentChannelEvent, position int) (int, error) {
	ticker := time.NewTicker(logWaitInterval)
	defer ticker.Stop()
	for {
		if err := pollPhaseContextErr(ctx); err != nil {
			return 0, fmt.Errorf("waiting for process %s to log %s for device %s from log position %d: %w", name, want, deviceID, position, err)
		}
		next, found := scan(name, deviceID, want, position)
		// The scan can outlast the context, so check again before reporting a match.
		if err := pollPhaseContextErr(ctx); err != nil {
			return 0, fmt.Errorf("waiting for process %s to log %s for device %s from log position %d: %w", name, want, deviceID, position, err)
		}
		if found {
			return next, nil
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

// proc is a child process that startProcess started.
type proc struct {
	name string
	cmd  *exec.Cmd
	// done closes after the process exited and its log writers are closed
	// and drained.
	done    chan struct{}
	waitErr error // Read only after done closes.
}

// processExitTimeout bounds each wait for a child process to exit: the wait
// after a graceful stop request and the wait after a kill.
const processExitTimeout = 15 * time.Second

// waitProcessDone reports whether p completed within timeout. A process
// completes after it exited and its log writers are closed and drained.
func waitProcessDone(p *proc, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-p.done:
		return true
	case <-timer.C:
		return false
	}
}

// killedProcessFailure describes a killed process that did not complete. An
// os.ErrProcessDone kill error is expected when the process already exited
// and only its log writers are still draining, so the message omits it.
func killedProcessFailure(p *proc, timeout time.Duration, killErr error) string {
	msg := fmt.Sprintf("the killed process %s did not exit within %s", p.name, timeout)
	if killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
		msg += fmt.Sprintf(" (kill failed: %v)", killErr)
	}
	return msg
}

// killProcess kills a child process that startProcess started and waits for
// it to exit, as a crash does: the process gets no chance to shut down.
func killProcess(t *testing.T, p *proc) {
	t.Helper()
	killErr := p.cmd.Process.Kill()
	if !waitProcessDone(p, processExitTimeout) {
		t.Fatal(killedProcessFailure(p, processExitTimeout, killErr))
	}
}

// cleanupReporter is the part of testing.T that stopProcess reports failures
// through.
type cleanupReporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// processStopper stops a child process at the end of a test. The signal and
// kill functions and the wait durations are fields so that tests can use a
// stand-in process without POSIX signals.
type processStopper struct {
	// signal asks the process to shut down gracefully.
	signal func(*proc) error
	// kill ends the process without a chance to shut down.
	kill func(*proc) error
	// gracePeriod is how long stopProcess waits after signal before it kills.
	gracePeriod time.Duration
	// killWait is how long stopProcess waits for completion after kill.
	killWait time.Duration
}

// osProcessStopper is the stopper for real child processes.
func osProcessStopper() processStopper {
	return processStopper{
		signal: func(p *proc) error { return p.cmd.Process.Signal(syscall.SIGTERM) },
		kill:   func(p *proc) error { return p.cmd.Process.Kill() },

		gracePeriod: processExitTimeout,
		killWait:    processExitTimeout,
	}
}

// stopProcess asks p to shut down, escalates to a kill after the grace period
// and waits for completion. When p still has not completed, it reports a
// bounded failure and returns, so later cleanup callbacks run.
func (s processStopper) stopProcess(r cleanupReporter, p *proc) {
	r.Helper()
	// An error here is expected when the process already exited.
	_ = s.signal(p)
	if waitProcessDone(p, s.gracePeriod) {
		return
	}
	killErr := s.kill(p)
	if !waitProcessDone(p, s.killWait) {
		r.Errorf("%s", killedProcessFailure(p, s.killWait, killErr))
	}
}

// launchProcess starts a child process and logs its output to logs. When the
// process exits, it closes both log writers and waits for their scanners
// before it closes the done channel of the process.
func launchProcess(logs *logSink, name string, env []string, bin string, args ...string) (*proc, error) {
	return launchProcessEnviron(logs, name, append(os.Environ(), env...), bin, args...)
}

// launchProcessEnviron is launchProcess with the complete environment of the
// child: it does not add the environment of the test run.
//
// A launch of the serving restart stand-in (envRestartStandIn=serve) also
// gives the child a stdin pipe that only this process holds, and tells it so
// with envRestartStandInOwnerPipe. The stand-in stops serving when the pipe
// closes, which the operating system does when this process exits, also when
// the owner is killed before its test cleanup runs. The real control plane
// and every other child keep the default stdin.
func launchProcessEnviron(logs *logSink, name string, environ []string, bin string, args ...string) (*proc, error) {
	cmd := exec.Command(bin, args...)
	if slices.Contains(environ, envRestartStandIn+"=serve") {
		// The pipe stays open until cmd.Wait returns: StdinPipe closes it
		// then, so it does not outlive the child in a long-lived owner.
		if _, err := cmd.StdinPipe(); err != nil {
			return nil, err
		}
		environ = append(slices.Clone(environ), envRestartStandInOwnerPipe+"=1")
	}
	cmd.Env = environ
	// Descendants can keep the output pipes open after the direct child exits.
	cmd.WaitDelay = 2 * time.Second
	stdout, stdoutDone := logs.writer(name)
	stderr, stderrDone := logs.writer(name)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	release := func() {
		_ = stdout.Close()
		_ = stderr.Close()
		<-stdoutDone
		<-stderrDone
	}
	if err := cmd.Start(); err != nil {
		release()
		return nil, err
	}
	p := &proc{name: name, cmd: cmd, done: make(chan struct{})}
	go func() {
		p.waitErr = cmd.Wait()
		release()
		close(p.done)
	}()
	return p, nil
}

// startProcess starts a child process and stops it when the test ends.
func startProcess(t *testing.T, logs *logSink, name string, env []string, bin string, args ...string) *proc {
	t.Helper()
	return startProcessFor(t, t, logs, name, env, bin, args...)
}

// startProcessFor reports launch failures to the caller and keeps the process
// running until its owner cleans up.
func startProcessFor(t, owner *testing.T, logs *logSink, name string, env []string, bin string, args ...string) *proc {
	t.Helper()
	return startProcessEnvironFor(t, owner, logs, name, append(os.Environ(), env...), bin, args...)
}

// apiChildEnviron returns the environment of a control plane child: the
// environment of the test run without its OpenTelemetry settings, followed by
// env, so a fixture's own OTEL_* variable reaches the child.
//
// The control plane reads OTEL_* variables through the OpenTelemetry SDK, so
// an inherited malformed OTEL_RESOURCE_ATTRIBUTES stops it before it becomes
// healthy, and an inherited OTLP endpoint enables log or metric export that
// the fixture did not ask for. The environment names are case-insensitive on
// Windows only.
func apiChildEnviron(parent, env []string) []string {
	out := make([]string, 0, len(parent)+len(env))
	for _, kv := range parent {
		if !isOTelEnvEntry(kv) {
			out = append(out, kv)
		}
	}
	return append(out, env...)
}

// isOTelEnvEntry reports whether the "NAME=value" entry sets a variable whose
// name starts with OTEL_.
func isOTelEnvEntry(kv string) bool {
	if runtime.GOOS == "windows" {
		kv = strings.ToUpper(kv)
	}
	return strings.HasPrefix(kv, "OTEL_")
}

// startAPIProcess starts a control plane child with apiChildEnviron and keeps
// it running until its owner cleans up. Every start of the control plane (the
// first start, the retries on new ports and the restart) uses it.
func startAPIProcess(t, owner *testing.T, logs *logSink, name string, env []string, bin string) *proc {
	t.Helper()
	return startProcessEnvironFor(t, owner, logs, name, apiChildEnviron(os.Environ(), env), bin)
}

// startProcessEnvironFor is startProcessFor with the complete environment of
// the child.
func startProcessEnvironFor(t, owner *testing.T, logs *logSink, name string, environ []string, bin string, args ...string) *proc {
	t.Helper()
	p, err := launchProcessEnviron(logs, name, environ, bin, args...)
	if err != nil {
		t.Fatalf("start %s: %v", name, err)
	}
	owner.Cleanup(func() {
		// Go cannot deliver SIGTERM to a child on Windows.
		if runtime.GOOS == "windows" {
			killProcess(owner, p)
			return
		}
		osProcessStopper().stopProcess(owner, p)
	})
	return p
}

// stackOptions configures newStack.
type stackOptions struct {
	// agents is the number of enrolled devices; zero means one.
	agents int
	// objects runs the fake S3 store and configures snapshot export.
	objects bool
	// agentEnv selects the agent runtime; nil means the runtime that
	// defaultLinuxGuestRuntime selects for the host.
	agentEnv []string
	// noSandboxes marks a test that creates no sandbox, so it runs with the
	// process runtime on Linux and macOS hosts and is skipped on other
	// hosts (see noSandboxProcessRuntimeSkip).
	noSandboxes bool
	// removeReadOnlyState removes the scratch tree of the stack with
	// fsutil.RemoveAll after the services stop and before Go removes the
	// temporary directory. Set it in a test that makes read-only
	// directories with files in the sandbox: an unprivileged process cannot
	// remove such a file, so the tree outlives an early failure.
	removeReadOnlyState bool
	// apiEnv adds settings to the environment of the control plane.
	apiEnv []string
}

// agentProc is one enrolled agent process.
type agentProc struct {
	deviceID string
	stateDir string
	// env and proc are the environment and process of the agent, so a test
	// can kill it and start it again over the same state directory.
	env  []string
	proc *proc
}

// newStack starts the control plane, creates an organization with a user
// token, enrolls and starts the agents with the runtime of the options (by
// default the process runtime on Linux and the Virtualization.framework
// runtime on macOS, see defaultLinuxGuestRuntime), sets device limits and
// creates an API key.
func newStack(t *testing.T, opts ...stackOptions) *stack {
	t.Helper()
	requireE2E(t)
	var o stackOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.agents == 0 {
		o.agents = 1
	}
	runtimeEnv := o.agentEnv
	if runtimeEnv == nil && o.noSandboxes {
		// Skip before buildBinaries and the test database, which the agent
		// build or startup failure on an unsupported host would otherwise
		// waste.
		if reason := noSandboxProcessRuntimeSkip(runtime.GOOS); reason != "" {
			t.Skip(reason)
		}
	}
	if runtimeEnv == nil && !o.noSandboxes {
		kernel, rootfs := os.Getenv(envVZKernel), os.Getenv(envVZRootfs)
		switch kind, reason := defaultLinuxGuestRuntime(runtime.GOOS, kernel, rootfs); kind {
		case linuxGuestRuntimeVirtualization:
			runtimeEnv = virtualizationAgentEnv(t, kernel, rootfs)
		case linuxGuestRuntimeUnavailable:
			t.Skip(reason)
		}
	}
	bins := buildBinaries(t)
	logs := &logSink{}
	t.Cleanup(func() { logs.dump(t) })
	work := t.TempDir()
	if o.removeReadOnlyState {
		// Registered before the services start, so it runs after their
		// stop callbacks (cleanups run in reverse registration order).
		removeWorkOnCleanup(t, work)
	}

	s := &stack{t: t, bins: bins, userSub: "e2e-user-" + randomSuffix(t), logs: logs}
	apiEnv := append(s.fixtureLogtoEnv(work),
		// The e2e clients connect to the server directly, so the TCP peer is
		// the client address for rate limits.
		"ALLOW_DIRECT_CLIENT_ADDRESS=true",
		"LOG_LEVEL=debug",
		"DATABASE_URL="+dbtest.NewURL(t),
	)
	if o.objects {
		s.objects = newFakeS3(t)
		apiEnv = append(apiEnv,
			"R2_ENDPOINT="+s.objects.url,
			"R2_BUCKET="+fakeBucket,
			"R2_ACCESS_KEY_ID=e2e-access-key",
			"R2_SECRET_ACCESS_KEY=e2e-secret-key",
			// The minimum part size, so a snapshot of a few MiB has
			// several parts.
			"SNAPSHOT_PART_SIZE_BYTES="+strconv.Itoa(e2ePartSize),
		)
	}
	// Billing: the control plane reports usage to, polls statuses from and
	// links organizations through a fake delino-accounts. The organization
	// below is linked to a billing account in good standing, so the suite
	// runs as an organization in good standing.
	s.accounts = accountstest.New(t, nil)
	apiEnv = append(apiEnv, s.accounts.Env()...)
	apiEnv = append(apiEnv, o.apiEnv...)
	s.work = work
	s.startAPI(apiEnv)

	ctx := s.ctx(2 * time.Minute)
	user := s.userClient(ownsand.TransportAuto)
	org, err := user.Organizations().Create(ctx, &ownsandv1.CreateOrganizationRequest{Name: "e2e"})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	s.orgID = org.GetOrganization().GetOrganizationId()
	s.billingAccountID = e2eBillingAccountID
	s.accounts.AddAccount(s.billingAccountID, "e2e", map[string]accountsv1.BillingAccountRole{s.userSub: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	if b := s.linkBilling(ctx); b.GetPhase() != ownsandv1.BillingPhase_BILLING_PHASE_ALLOWED {
		t.Fatalf("billing phase after the link = %v", b.GetPhase())
	}
	user = s.userClient(ownsand.TransportAuto)

	if runtimeEnv == nil {
		runtimeEnv = processRuntimeEnv(bins)
		s.processRuntime = true
	}
	for i := range o.agents {
		s.agents = append(s.agents, s.startAgent(ctx, user, work, i, runtimeEnv))
	}
	s.deviceID = s.agents[0].deviceID
	k, err := user.APIKeys().Create(ctx, &ownsandv1.CreateApiKeyRequest{OrganizationId: s.orgID, Name: "e2e"})
	if err != nil {
		t.Fatalf("CreateApiKey: %v", err)
	}
	s.apiKey = k.GetApiKeySecret()
	return s
}

// cleanupTB is the part of testing.TB that removeWorkOnCleanup uses.
type cleanupTB interface {
	Helper()
	Cleanup(func())
	Errorf(format string, args ...any)
}

// removeWorkOnCleanup registers a cleanup that removes the scratch tree work
// with fsutil.RemoveAll, which makes read-only directories writable first.
// An error from the removal fails the test and names work. Call it before
// the cleanups that stop the services that write below work, so it runs
// after them.
func removeWorkOnCleanup(t cleanupTB, work string) {
	t.Helper()
	t.Cleanup(func() {
		if err := fsutil.RemoveAll(work); err != nil {
			t.Errorf("remove scratch tree %s: %v", work, err)
		}
	})
}

// e2ePartSize is the export part size of the suite: the minimum, so a
// snapshot of a few MiB has several parts.
const e2ePartSize = 5 << 20

// e2eBillingAccountID is the billing account of the suite's organization.
const e2eBillingAccountID = "01900000-0000-7000-8000-0000000e2e01"

// bearerToken adds a bearer credential to each unary request.
type bearerToken func() string

func (b bearerToken) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		req.Header().Set("Authorization", "Bearer "+b())
		return next(ctx, req)
	}
}

func (b bearerToken) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (b bearerToken) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// billingClient returns a BillingService client of the user. The Go SDK has
// no billing client in this layer, so the suite calls the service
// directly.
func (s *stack) billingClient() ownsandv1connect.BillingServiceClient {
	return ownsandv1connect.NewBillingServiceClient(http.DefaultClient, s.apiURL, connect.WithInterceptors(bearerToken(s.userToken)))
}

// linkBilling links the organization to the suite's billing account (again)
// and returns the billing status from the response; a repeated link applies
// the current status that the fake delino-accounts returns.
func (s *stack) linkBilling(ctx context.Context) *ownsandv1.OrganizationBilling {
	s.t.Helper()
	resp, err := s.billingClient().LinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.LinkBillingAccountRequest{OrganizationId: s.orgID, BillingAccountId: s.billingAccountID}))
	if err != nil {
		s.t.Fatalf("LinkBillingAccount: %v", err)
	}
	return resp.Msg.GetBilling()
}

// agentBaseEnv returns the environment overrides of the agent processes of
// the fixture for enrollment, run and restarts. The fixture appends them to
// the inherited environment, where the last value of a name wins.
//
// The agent validates OWNSAND_AGENT_RELEASE_PUBLIC_KEYS before it dispatches
// any command, so an invalid value in the shell would stop enrollment. The
// fixture does not exercise release verification: it clears the key before
// runtimeEnv, so a runtime that sets its own value still overrides it.
func agentBaseEnv(stateDir, apiURL string, runtimeEnv []string) []string {
	env := append([]string{
		"OWNSAND_AGENT_RELEASE_PUBLIC_KEYS=",
		"OWNSAND_AGENT_STATE_DIR=" + stateDir,
		"OWNSAND_AGENT_LOG_LEVEL=debug",
		"NO_COLOR=1",
	}, runtimeEnv...)
	// Pin the run and restart origin even when the shell sets an override.
	return append(env, "OWNSAND_AGENT_API_URL="+apiURL)
}

// processRuntimeEnv returns the agent environment of the process runtime of
// the fixture. The agent starts the guest helper without a --log-level flag,
// so the helper reads OWNSAND_GUEST_LOG_LEVEL from the inherited environment
// and stops on an invalid value in the shell. The fixture does not exercise
// the guest log level, so it pins a valid one. The restart reuses this
// environment through agentProc.env.
func processRuntimeEnv(bins string) []string {
	return []string{
		"OWNSAND_AGENT_RUNTIME=process",
		"OWNSAND_AGENT_GUEST_BINARY=" + filepath.Join(bins, "ownsand-guest"),
		"OWNSAND_GUEST_LOG_LEVEL=info",
	}
}

// startAgent enrolls agent i, starts it and waits for its device to reconcile.
// It returns after the agent applies its initial limits.
func (s *stack) startAgent(ctx context.Context, user *ownsand.Client, work string, i int, runtimeEnv []string) agentProc {
	t := s.t
	t.Helper()
	tok, err := user.Devices().CreateEnrollmentToken(ctx, &ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: s.orgID, Ttl: durationpb.New(time.Hour)})
	if err != nil {
		t.Fatalf("CreateEnrollmentToken: %v", err)
	}
	stateDir := filepath.Join(work, fmt.Sprintf("agent-%d", i))
	agentEnv := agentBaseEnv(stateDir, s.apiURL, runtimeEnv)
	enroll := exec.CommandContext(ctx, filepath.Join(s.bins, "ownsand-agent"), "enroll", "--api-url", s.apiURL, "--name", fmt.Sprintf("e2e-device-%d", i))
	enroll.Env = append(os.Environ(), agentEnv...)
	enroll.Stdin = strings.NewReader(tok.GetEnrollmentToken() + "\n")
	if out, err := enroll.CombinedOutput(); err != nil {
		t.Fatalf("ownsand-agent enroll: %v\n%s", err, out)
	}
	agent := startProcess(t, s.logs, fmt.Sprintf("agent%d", i), agentEnv, filepath.Join(s.bins, "ownsand-agent"), "run")

	known := map[string]bool{}
	for _, a := range s.agents {
		known[a.deviceID] = true
	}
	deviceID := s.waitDeviceOnline(ctx, user, known, agent)
	limits := &ownsandv1.DeviceLimitsInput{
		VcpuCount:             proto.Int32(8),
		MemoryMib:             proto.Int64(16384),
		DiskGib:               proto.Int64(100),
		VcpuOvercommitPercent: proto.Int32(100),
	}
	if _, err := user.Devices().ReplaceLimits(ctx, &ownsandv1.ReplaceDeviceLimitsRequest{
		OrganizationId: s.orgID,
		DeviceId:       deviceID,
		Limits:         limits,
	}); err != nil {
		t.Fatalf("ReplaceDeviceLimits: %v", err)
	}
	if err := s.logs.waitForAgentLimits(ctx, agent, deviceID, limits); err != nil {
		t.Fatal(err)
	}
	return agentProc{deviceID: deviceID, stateDir: stateDir, env: agentEnv, proc: agent}
}

// killAgent kills agent i, as a crash does.
func (s *stack) killAgent(t *testing.T, i int) {
	t.Helper()
	killProcess(t, s.agents[i].proc)
}

// restartAgent starts agent i again over its state directory.
func (s *stack) restartAgent(t *testing.T, i int) {
	t.Helper()
	a := &s.agents[i]
	a.proc = startProcessFor(t, s.t, s.logs, fmt.Sprintf("agent%d-restarted", i), a.env, filepath.Join(s.bins, "ownsand-agent"), "run")
}

// killAPI kills the control plane, as a crash does.
func (s *stack) killAPI(t *testing.T) {
	t.Helper()
	killProcess(t, s.api)
}

// apiStartAttempts bounds the starts of the control plane on new ports.
const apiStartAttempts = 3

// startAPI starts the control plane on free ports with the environment env
// and waits until it is healthy.
//
// freeTCPPort and freeUDPPort close their listeners again, so another process
// (for example a test server of another package that go test runs at the
// same time) can take a port before the control plane binds it. The control
// plane then exits and logs server_exited with the structured
// startup_failure_reason=address_in_use (whatever the native error text is),
// and the other server can answer the health probe. startAPI then starts the
// control plane again on new ports, up to apiStartAttempts times (see
// shouldRetryAPIStart). Any other failure fails the test at once.
func (s *stack) startAPI(env []string) {
	s.t.Helper()
	for attempt := 1; ; attempt++ {
		addr := freeTCPPort(s.t)
		stunAddr := freeUDPPort(s.t)
		s.apiURL = "http://" + addr
		s.stunAddr = stunAddr
		s.apiEnv = append([]string{
			"ADDR=" + addr,
			"STUN_ADDR=" + stunAddr,
			"STUN_URLS=stun:" + stunAddr,
			// No e2e test reads /metrics, and the process inherits the
			// environment of the test run: a METRICS_ADDR of a running
			// local dev server would make the control plane fail to bind
			// it on every attempt. An empty value turns the listener off
			// (exec keeps the last value of a duplicate key). A fixture
			// that needs metrics can set its own METRICS_ADDR in env.
			"METRICS_ADDR=",
			// An empty relay origin makes SDK clients use this fixture's
			// API endpoint. A fixture can override it in env.
			"RELAY_ORIGIN=",
			// An empty direct database URL makes session work use the
			// fixture DATABASE_URL. An inherited value would open another
			// database for startup migrations and session-level operations.
			"DIRECT_DATABASE_URL=",
			// Disable inherited snapshot storage. Export fixtures supply
			// their fake store settings in env.
			"R2_ENDPOINT=",
			"R2_BUCKET=",
			"R2_ACCESS_KEY_ID=",
			"R2_SECRET_ACCESS_KEY=",
			"SNAPSHOT_PART_SIZE_BYTES=",
		}, env...)
		name := "api"
		if attempt > 1 {
			name = fmt.Sprintf("api-attempt%d", attempt)
		}
		s.api = startAPIProcess(s.t, s.t, s.logs, name, s.apiEnv, filepath.Join(s.bins, "ownsand-api"))
		// A 200 counts only after this process logged server_started for the
		// chosen address, so another server that took the port cannot stand in
		// for a control plane that is still loading its configuration or that
		// exits because it could not bind. The wait ends with errProcessExited
		// when the process exits (it logs server_exited first) and is bounded
		// by healthStartupBudget.
		owned := func() bool { return s.logs.hasServerStarted(name, addr) }
		err := pollReadyWhile(s.apiURL+"/healthz", healthStartupBudget, s.api.done, owned)
		if err == nil {
			return
		}
		if !shouldRetryAPIStart(err, attempt, s.logs, name) {
			s.t.Fatalf("the control plane did not become healthy: %v", err)
		}
		s.t.Logf("the control plane could not bind its ports (attempt %d); starting it on new ports", attempt)
	}
}

// restartAPI starts the control plane again on the same address over the
// same database and waits until the replacement process itself is healthy.
//
// The wait stops at once when the replacement exits, and an answer on the
// address counts only after the replacement logged "server_started", which
// it does after it bound the listener. Another server that holds the address
// therefore cannot stand in for the replacement.
func (s *stack) restartAPI(t *testing.T) {
	t.Helper()
	s.apiRestarts++
	name := fmt.Sprintf("api-restarted%d", s.apiRestarts)
	s.api = startAPIProcess(t, s.t, s.logs, name, s.apiEnv, filepath.Join(s.bins, "ownsand-api"))
	addr := strings.TrimPrefix(s.apiURL, "http://")
	owned := func() bool { return s.logs.hasServerStarted(name, addr) }
	if err := pollReadyWhile(s.apiURL+"/healthz", healthStartupBudget, s.api.done, owned); err != nil {
		t.Fatalf("the restarted control plane did not become healthy: %v", err)
	}
}

func randomSuffix(t *testing.T) string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", b)
}

func (s *stack) ctx(d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	s.t.Cleanup(cancel)
	return ctx
}

// healthStartupBudget bounds the whole wait for the control plane: every
// request and every retry delay stops when it expires.
const healthStartupBudget = 60 * time.Second

// healthPollInterval is the delay between health probes.
const healthPollInterval = 200 * time.Millisecond

// pollHealthy probes url until it answers 200. The budget covers the HTTP
// requests too, so a connection that is accepted but never answered cannot
// outlive it.
func pollHealthy(url string, budget time.Duration) error {
	return pollHealthyWhile(url, budget, nil)
}

// errProcessExited reports that the probed process exited before it became
// healthy.
var errProcessExited = errors.New("the process exited")

// pollHealthyWhile is pollHealthy that also stops with errProcessExited when
// exited closes. It returns nil when a 200 answer arrives before the deadline
// and exited is still open. A nil exited never closes.
//
// It does not show that the process behind exited gave the answer: while that
// process still runs, a 200 from another server on the same address counts.
// A caller that must know that the process owns the listener uses
// pollReadyWhile with an ownership check, as startAPI and restartAPI do.
func pollHealthyWhile(url string, budget time.Duration, exited <-chan struct{}) error {
	return pollReadyWhile(url, budget, exited, nil)
}

// errNotOwned describes a healthy answer that the probed process cannot be
// shown to have given yet.
var errNotOwned = errors.New("answered 200 before the process reported that it owns the listener")

// pollReadyWhile is pollHealthyWhile with a process-ownership check: when
// owned is not nil, a 200 counts only when the probe that received it started
// after owned reported true. owned is how the caller shows that the probed
// process itself bound the listener, for example by its "server_started" log
// record, so a 200 from another server that holds the address does not count
// even before the probed process has exited, and neither does a 200 that
// answers a probe that was already in flight when the record appeared.
// Readiness requires the ownership check to finish before the deadline.
//
// Every probe of the ownership-gated path uses a connection that the probe
// opens itself (see freshProbeTransport), so a connection that the client
// opened before the probed process bound the address cannot carry the answer.
//
// Process exit cancels any active probe. The poller checks for exit before
// starting a probe, after it returns, and before accepting readiness or
// reporting a timeout. A timeout keeps the last useful probe result.
func pollReadyWhile(url string, budget time.Duration, exited <-chan struct{}, owned func() bool) error {
	return pollReadyWith(url, budget, exited, owned, freshProbeTransport)
}

// freshProbeTransport returns a transport that opens a new connection for
// every request and keeps none, unlike http.DefaultTransport, which pools
// connections to the address across probes.
func freshProbeTransport() http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableKeepAlives = true
	return t
}

// pollReadyWith is pollReadyWhile with the transport of the ownership-gated
// probes. newTransport runs once per probe, after the ownership check of that
// probe. Without an ownership check, pollReadyWith probes with
// http.DefaultClient and does not call newTransport.
func pollReadyWith(url string, budget time.Duration, exited <-chan struct{}, owned func() bool, newTransport func() http.RoundTripper) error {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	if exited != nil {
		go func() {
			select {
			case <-exited:
				cancel()
			case <-ctx.Done():
			}
		}()
	}

	var lastErr error
	processExit := func() error {
		select {
		case <-exited:
			if lastErr == nil {
				return fmt.Errorf("%w before it became healthy", errProcessExited)
			}
			return fmt.Errorf("%w before it became healthy (last probe: %v)", errProcessExited, lastErr)
		default:
			return nil
		}
	}
	for {
		if err := processExit(); err != nil {
			return err
		}
		// ownedProbe is true when the process owned the listener before this
		// probe started. An answer to any other probe cannot show that the
		// process gave it, however the ownership check turns out meanwhile.
		ownedProbe := owned == nil
		client := http.DefaultClient
		if owned != nil {
			ownedProbe = owned()
			if err := processExit(); err != nil {
				return err
			}
			if err := pollPhaseContextErr(ctx); err != nil {
				// The ownership check used the budget. Keep the last probe
				// result when there is one.
				if lastErr != nil {
					err = lastErr
				}
				return fmt.Errorf("not healthy within %s: %w", budget, err)
			}
			client = &http.Client{Transport: newTransport()}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if owned != nil {
			client.CloseIdleConnections()
		}
		if err == nil {
			resp.Body.Close()
			switch {
			case resp.StatusCode != http.StatusOK:
				lastErr = fmt.Errorf("unexpected status %d", resp.StatusCode)
			case !ownedProbe:
				lastErr = errNotOwned
			}
		} else if ctx.Err() == nil || lastErr == nil {
			// Cancellation provides no new probe result. Keep any earlier result.
			lastErr = err
		}
		if err := processExit(); err != nil {
			return err
		}
		if err == nil && resp.StatusCode == http.StatusOK && ownedProbe {
			if err := pollPhaseContextErr(ctx); err != nil {
				return fmt.Errorf("not healthy within %s: %w", budget, err)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			if err := processExit(); err != nil {
				return err
			}
			return fmt.Errorf("not healthy within %s: %w", budget, lastErr)
		case <-time.After(healthPollInterval):
		}
	}
}

// fixtureLogtoEnv creates a signing key and configures the API child to
// validate tokens issued by userToken.
func (s *stack) fixtureLogtoEnv(work string) []string {
	t := s.t
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	jwks := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: testKeyID, Algorithm: string(jose.ES256), Use: "sig"}}}
	jwksJSON, err := json.Marshal(jwks)
	if err != nil {
		t.Fatal(err)
	}
	jwksFile := filepath.Join(work, "jwks.json")
	if err := os.WriteFile(jwksFile, jwksJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	s.key = key
	return []string{
		"LOGTO_ISSUER=" + testIssuer,
		"LOGTO_JWKS_FILE=" + jwksFile,
		"LOGTO_AUDIENCE=" + testAudience,
	}
}

// userToken signs an RFC 9068 access token of the stack's user for the test
// issuer.
func (s *stack) userToken() string {
	s.t.Helper()
	tok, err := s.signUserToken(s.userSub)
	if err != nil {
		s.t.Fatal(err)
	}
	return tok
}

// signUserToken signs an access token of sub that is valid for an hour. It
// does not fail the test, so a handler goroutine can call it.
func (s *stack) signUserToken(sub string) (string, error) {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: s.key},
		(&jose.SignerOptions{}).WithType("at+jwt").WithHeader("kid", testKeyID))
	if err != nil {
		return "", err
	}
	now := time.Now()
	claims := map[string]any{
		"iss":       testIssuer,
		"aud":       testAudience,
		"sub":       sub,
		"client_id": "e2e-console",
		"iat":       now.Unix(),
		"exp":       now.Add(time.Hour).Unix(),
		"scope":     "openid ownsand:use",
	}
	return jwt.Signed(signer).Claims(claims).Serialize()
}

func (s *stack) userClient(transport ownsand.Transport) *ownsand.Client {
	s.t.Helper()
	tok := s.userToken()
	c, err := ownsand.New(ownsand.Options{
		BaseURL:        s.apiURL,
		TokenSource:    func(context.Context) (string, error) { return tok, nil },
		OrganizationID: s.orgID,
		Transport:      transport,
		LookupEnv:      func(string) (string, bool) { return "", false },
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return c
}

func (s *stack) apiKeyClient(transport ownsand.Transport) *ownsand.Client {
	s.t.Helper()
	c, err := ownsand.New(ownsand.Options{
		BaseURL:        s.apiURL,
		APIKey:         s.apiKey,
		OrganizationID: s.orgID,
		Transport:      transport,
		LookupEnv:      func(string) (string, bool) { return "", false },
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return c
}

// deviceWaitTimeout bounds each device readiness wait.
const deviceWaitTimeout = time.Minute

// waitForAgentLimits waits for the agent to log the limits it applied. The
// ReplaceLimits response only confirms that the control plane stored them.
func (l *logSink) waitForAgentLimits(ctx context.Context, agent *proc, deviceID string, limits *ownsandv1.DeviceLimitsInput) error {
	ctx, cancel := context.WithTimeout(ctx, deviceWaitTimeout)
	defer cancel()
	ticker := time.NewTicker(logWaitInterval)
	defer ticker.Stop()
	notReady := func(err error) error {
		return fmt.Errorf("device %s: waiting for process %s to log configuration received with vcpu_limit=%d, memory_mib_limit=%d, disk_gib_limit=%d: %w",
			deviceID, agent.name, limits.GetVcpuCount(), limits.GetMemoryMib(), limits.GetDiskGib(), err)
	}
	for {
		matched := l.hasAgentConfiguration(agent.name, limits)
		select {
		case <-agent.done:
			return notReady(errProcessExited)
		default:
		}
		if err := pollPhaseContextErr(ctx); err != nil {
			return notReady(err)
		}
		if matched {
			return nil
		}
		select {
		case <-agent.done:
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

func (l *logSink) hasAgentConfiguration(name string, limits *ownsandv1.DeviceLimitsInput) bool {
	prefix := name + ": "
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		text, ok := strings.CutPrefix(line, prefix)
		if !ok {
			continue
		}
		var event struct {
			Msg       string `json:"msg"`
			VcpuCount int32  `json:"vcpu_limit"`
			MemoryMib int64  `json:"memory_mib_limit"`
			DiskGib   int64  `json:"disk_gib_limit"`
		}
		if json.Unmarshal([]byte(text), &event) == nil && event.Msg == "configuration received" &&
			event.VcpuCount == limits.GetVcpuCount() && event.MemoryMib == limits.GetMemoryMib() && event.DiskGib == limits.GetDiskGib() {
			return true
		}
	}
	return false
}

// waitForAgentChannelEvent waits for the current control plane process to
// log the event for this device and returns the position after that event.
func (s *stack) waitForAgentChannelEvent(ctx context.Context, deviceID string, want agentChannelEvent, position int) int {
	s.t.Helper()
	next, err := s.logs.waitForAgentChannelEvent(ctx, s.api.name, deviceID, want, position)
	if err != nil {
		s.t.Fatal(err)
	}
	return next
}

// waitDeviceOnline returns the ID of a device that is not in skip, is ONLINE
// and has been reconciled by the current control plane process. ONLINE is
// stored when the control plane handles the first state report, but placement
// only uses the device after the connection is marked as reconciled, which
// the control plane logs as agent_state_report afterwards. A sandbox created
// right after this returns must not race with that.
func (s *stack) waitDeviceOnline(ctx context.Context, c *ownsand.Client, skip map[string]bool, agent *proc) string {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(ctx, deviceWaitTimeout)
	defer cancel()
	apiName := s.api.name
	id, err := awaitDeviceReconciled(ctx, 200*time.Millisecond, skip,
		func(ctx context.Context) ([]string, error) {
			res, err := c.Devices().List(ctx, &ownsandv1.ListDevicesRequest{OrganizationId: s.orgID})
			if err != nil {
				return nil, err
			}
			var online []string
			for _, d := range res.GetDevices() {
				if d.GetState() == ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
					online = append(online, d.GetDeviceId())
				}
			}
			return online, nil
		},
		func(id string) bool { return s.logs.hasStateReport(apiName, id) },
		apiName, agent)
	if err != nil {
		s.t.Fatal(err)
	}
	return id
}

// awaitDeviceReconciled polls until a device that is not in skip is listed as
// online and reconciled(id) reports true, and returns its ID. When ctx ends
// first, the error names the condition that was missing. process names the
// control plane process for that message. When agent is non-nil, its exit
// cancels any active list request and ends the wait.
func awaitDeviceReconciled(ctx context.Context, interval time.Duration, skip map[string]bool,
	listOnline func(context.Context) ([]string, error), reconciled func(id string) bool, process string, agent *proc) (string, error) {
	var exited <-chan struct{}
	if agent != nil {
		exited = agent.done
		waitCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		ctx = waitCtx
		go func() {
			select {
			case <-exited:
				cancel()
			case <-waitCtx.Done():
			}
		}()
	}
	waitErr := func() error {
		select {
		case <-exited:
			err := errProcessExited
			if agent.waitErr != nil {
				err = fmt.Errorf("%w: %w", err, agent.waitErr)
			}
			return fmt.Errorf("waiting for device reconciliation from process %s: %w", agent.name, err)
		default:
			return pollPhaseContextErr(ctx)
		}
	}
	// Keep the last eligible online observation even if it disappears from a later list.
	pending := ""
	var contextErr error
poll:
	for {
		if contextErr = waitErr(); contextErr != nil {
			break
		}
		online, err := listOnline(ctx)
		if contextErr = waitErr(); contextErr != nil {
			break
		}
		if err != nil {
			return "", fmt.Errorf("ListDevices: %w", err)
		}
		for _, id := range online {
			if skip[id] {
				continue
			}
			pending = id
			ready := reconciled(id)
			if contextErr = waitErr(); contextErr != nil {
				break poll
			}
			if ready {
				return id, nil
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(interval):
		}
	}
	if errors.Is(contextErr, errProcessExited) {
		return "", contextErr
	}
	if pending == "" {
		return "", fmt.Errorf("the device did not come online: no new device is ONLINE: %w", contextErr)
	}
	return "", fmt.Errorf("device %s was observed ONLINE, but the harness could not confirm its agent_state_report within the wait (process %s): %w", pending, process, contextErr)
}

// cliResult is the result of one CLI run.
type cliResult struct {
	code   int
	stdout []byte
	stderr string
}

// cli runs the ownsand CLI with the API key and the organization.
func (s *stack) cli(t *testing.T, transport ownsand.Transport, stdin io.Reader, args ...string) cliResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(s.bins, "ownsand"), args...)
	cmd.Env = append(os.Environ(),
		"OWNSAND_API_URL="+s.apiURL,
		"OWNSAND_API_KEY="+s.apiKey,
		"OWNSAND_ORG="+s.orgID,
		"OWNSAND_TRANSPORT="+transport.String(),
		"OWNSAND_CONFIG_DIR="+t.TempDir(),
		"NO_COLOR=1",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdin = stdin
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("ownsand %v: %v", args, err)
		}
		code = ee.ExitCode()
	}
	return cliResult{code: code, stdout: stdout.Bytes(), stderr: stderr.String()}
}
