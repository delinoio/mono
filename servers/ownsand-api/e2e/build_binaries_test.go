// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeBuildSteps returns build steps that create real temporary directories
// under t.TempDir and count their calls, so a test can check which
// directories remain.
type fakeBuildSteps struct {
	steps      buildSteps
	root       string
	builds     int
	rootCalls  int
	createdDir []string
}

func newFakeBuildSteps(t *testing.T, rootErr, buildErr error) *fakeBuildSteps {
	t.Helper()
	f := &fakeBuildSteps{root: t.TempDir()}
	f.steps = buildSteps{
		mkdirTemp: func() (string, error) {
			dir, err := os.MkdirTemp(f.root, "bin-")
			f.createdDir = append(f.createdDir, dir)
			return dir, err
		},
		moduleRoot: func() (string, error) {
			f.rootCalls++
			if rootErr != nil {
				return "", rootErr
			}
			return "/fake/root", nil
		},
		build: func(root, _ string, _ buildBudget) error {
			f.builds++
			if root != "/fake/root" {
				t.Errorf("build root = %q, want /fake/root", root)
			}
			return buildErr
		},
	}
	return f
}

// remaining returns the entries that are left in the directory that holds the
// temporary directories of the fake steps.
func (f *fakeBuildSteps) remaining(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(f.root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestBinaryBuilderReportsModuleRootFailureOnEveryCall(t *testing.T) {
	t.Parallel()
	f := newFakeBuildSteps(t, errors.New("go env GOMOD: simulated"), nil)
	builder := newBinaryBuilder(f.steps)
	for i := range 2 {
		dir, err := builder(time.Time{})
		if err == nil || !strings.Contains(err.Error(), "go env GOMOD: simulated") {
			t.Fatalf("call %d: err = %v, want it to contain the module root failure", i, err)
		}
		if dir != "" {
			t.Errorf("call %d: dir = %q, want empty on failure", i, dir)
		}
	}
	if f.builds != 0 {
		t.Errorf("go build ran %d times after the module root failed, want 0", f.builds)
	}
	if left := f.remaining(t); len(left) != 0 {
		t.Errorf("temporary directories remain: %v", left)
	}
}

func TestBinaryBuilderReportsBuildFailureOnEveryCall(t *testing.T) {
	t.Parallel()
	f := newFakeBuildSteps(t, nil, errors.New("go build: simulated"))
	builder := newBinaryBuilder(f.steps)
	for i := range 2 {
		dir, err := builder(time.Time{})
		if err == nil || !strings.Contains(err.Error(), "go build: simulated") {
			t.Fatalf("call %d: err = %v, want the build failure", i, err)
		}
		if dir != "" {
			t.Errorf("call %d: dir = %q, want empty on failure", i, dir)
		}
	}
	if f.builds != 1 {
		t.Errorf("build ran %d times, want 1", f.builds)
	}
	if left := f.remaining(t); len(left) != 0 {
		t.Errorf("temporary directories remain: %v", left)
	}
}

func TestBinaryBuilderBuildsOnce(t *testing.T) {
	t.Parallel()
	f := newFakeBuildSteps(t, nil, nil)
	builder := newBinaryBuilder(f.steps)
	first, err := builder(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := builder(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if first == "" || first != second {
		t.Errorf("directories = %q and %q, want the same non-empty directory", first, second)
	}
	if f.builds != 1 || f.rootCalls != 1 || len(f.createdDir) != 1 {
		t.Errorf("builds = %d, root lookups = %d, directories = %d; want 1 each", f.builds, f.rootCalls, len(f.createdDir))
	}
	if left := f.remaining(t); len(left) != 1 {
		t.Errorf("remaining entries = %v, want only the build directory", left)
	}
}

func TestFindModuleRootIncludesStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake go command is a shell script")
	}
	// A fake go command that fails and prints a reason to stderr.
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'simulated broken GOROOT' >&2\nexit 3\n"
	writeExecutable(t, filepath.Join(bin, "go"), []byte(script), 0o755)
	t.Setenv("PATH", bin)
	_, err := findModuleRoot()
	if err == nil || !strings.Contains(err.Error(), "go env GOMOD") || !strings.Contains(err.Error(), "simulated broken GOROOT") {
		t.Fatalf("err = %v, want it to contain go env GOMOD and the stderr text", err)
	}
}

func TestFindModuleRootWithoutGo(t *testing.T) {
	// A PATH without go makes the command fail to start; the error must still
	// name go env GOMOD.
	t.Setenv("PATH", t.TempDir())
	_, err := findModuleRoot()
	if err == nil || !strings.Contains(err.Error(), "go env GOMOD") {
		t.Fatalf("err = %v, want it to contain go env GOMOD", err)
	}
}

// stalledBuildBudget is the short budget of the stalled build tests. The
// tests allow stalledBuildSlack on top of it so a loaded machine does not fail
// them, while a build without a budget still blocks far longer.
var stalledBuildBudget = buildBudget{timeout: 300 * time.Millisecond, waitDelay: 300 * time.Millisecond}

const stalledBuildSlack = 15 * time.Second

// stalledBuildEnv makes the test binary act as the stalled build command.
func stalledBuildEnv(mode helperMode, extra ...string) []string {
	return append(append(os.Environ(), envHelperMode+"="+string(mode)), extra...)
}

// waitBuildResult returns the result of a build that runs in a goroutine and
// fails the test when it does not end within stalledBuildSlack.
func waitBuildResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(stalledBuildSlack):
		t.Fatalf("the build did not end within %s of a %s budget", stalledBuildSlack, stalledBuildBudget.timeout)
		return nil
	}
}

// firedDeadline is a context that a test ends itself with
// context.DeadlineExceeded, like the timeout of runBuildCommand.
type firedDeadline struct {
	context.Context
	fired chan struct{}
}

func newFiredDeadline() *firedDeadline {
	return &firedDeadline{Context: context.Background(), fired: make(chan struct{})}
}

func (d *firedDeadline) Done() <-chan struct{} { return d.fired }

func (d *firedDeadline) Err() error {
	select {
	case <-d.fired:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// readinessHold owns the readiness connection that a stalled build helper
// dials. The fixture accepts the connection in a goroutine. Cleanup joins that
// goroutine and closes the accepted connection, whether Accept returned before
// or during teardown, so the helper never waits for EOF after the test ends.
type readinessHold struct {
	listener net.Listener
	// ready is closed after the goroutine stores the accepted connection.
	ready chan struct{}
	// stopped is closed when the accept goroutine returns.
	stopped chan struct{}
	// conn is set before ready and stopped are closed, and read only after
	// either channel is closed.
	conn net.Conn
}

func newReadinessHold(t *testing.T) *readinessHold {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := &readinessHold{listener: listener, ready: make(chan struct{}), stopped: make(chan struct{})}
	go func() {
		defer close(h.stopped)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		h.conn = conn
		close(h.ready)
	}()
	t.Cleanup(func() {
		// Closing the listener ends a pending Accept, so the join cannot block.
		// The join makes a connection accepted during teardown visible here.
		listener.Close()
		<-h.stopped
		if h.conn != nil {
			h.conn.Close()
		}
	})
	return h
}

func (h *readinessHold) addr() string { return h.listener.Addr().String() }

// awaitReady waits until the helper dials the readiness connection. It fails
// the test when the build ends first, so a deadline that expires before the
// helper reports readiness cannot satisfy a timeout assertion.
func (h *readinessHold) awaitReady(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case <-h.ready:
	case err := <-done:
		t.Fatalf("the command ended before it reported readiness: %v", err)
	case <-time.After(stalledBuildSlack):
		t.Fatalf("the command did not report readiness within %s", stalledBuildSlack)
	}
}

func TestReadinessHoldClosesConnectionAcceptedDuringTeardown(t *testing.T) {
	t.Parallel()
	var client net.Conn
	t.Run("fixture", func(t *testing.T) {
		hold := newReadinessHold(t)
		conn, err := net.DialTimeout("tcp4", hold.addr(), 10*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		// The subtest ends without waiting for the accept goroutine, so the
		// connection becomes available to the fixture before or during cleanup.
		client = conn
	})
	defer client.Close()
	if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var probe [1]byte
	_, err := client.Read(probe[:])
	var netErr net.Error
	if err == nil || (errors.As(err, &netErr) && netErr.Timeout()) {
		t.Fatalf("read = %v, want the connection to be closed by the fixture cleanup", err)
	}
}

func TestRunBuildCommandKillsStalledCommand(t *testing.T) {
	t.Parallel()
	// The timeout fires only after the helper reports that its output is in the
	// pipes. A wall-clock budget counted from the start of the command raced the
	// start of the test binary, which can take longer than the budget on a loaded
	// Windows runner, so the error could miss the output.
	hold := newReadinessHold(t)
	bin, args := helperArgs()
	env := stalledBuildEnv(helperBlock, envHelperOutputHoldAddr+"="+hold.addr())
	ctx := newFiredDeadline()
	done := make(chan error, 1)
	go func() {
		done <- runBuildCommandContext(ctx, stalledBuildBudget, t.TempDir(), env, bin, args...)
	}()
	// The accepted connection stays open until the cleanup of the fixture, which
	// runs after the build returns.
	hold.awaitReady(t, done)
	start := time.Now()
	close(ctx.fired)
	err := waitBuildResult(t, done)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "timed out after") {
		t.Fatalf("err = %v, want a timeout error that wraps context.DeadlineExceeded", err)
	}
	if !strings.Contains(err.Error(), "out-final") {
		t.Errorf("err = %v, want it to keep the output of the command", err)
	}
	t.Logf("a stalled command ended %s after the timeout", time.Since(start))
}

func TestRunBuildCommandBoundsDescendantThatHoldsOutput(t *testing.T) {
	t.Parallel()
	// The helper starts a descendant that keeps the inherited output pipes open
	// until the fixture closes its connection, like a compiler that outlives go.
	// The timeout fires only after the descendant reports readiness through the
	// connection, so a deadline that kills the direct helper before it starts
	// the descendant fails the test instead of passing without an output drain.
	hold := newReadinessHold(t)
	bin, args := helperArgs()
	env := stalledBuildEnv(helperSpawn, envHelperOutputHoldAddr+"="+hold.addr())
	ctx := newFiredDeadline()
	done := make(chan error, 1)
	go func() {
		// An empty directory runs the command in the working directory of the
		// test binary. The descendant outlives the build until the cleanup of the
		// fixture closes its connection and exits asynchronously; a directory
		// under t.TempDir would still be the working directory of that process
		// when the test removes it, and Windows cannot remove such a directory.
		done <- runBuildCommandContext(ctx, stalledBuildBudget, "", env, bin, args...)
	}()
	hold.awaitReady(t, done)
	close(ctx.fired)
	err := waitBuildResult(t, done)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "timed out after") {
		t.Fatalf("err = %v, want a timeout error that wraps context.DeadlineExceeded", err)
	}
	if !strings.Contains(err.Error(), "out-final") {
		t.Errorf("err = %v, want it to keep the output of the descendant", err)
	}
}

func TestRunBuildCommandReportsFailureWithoutTimeout(t *testing.T) {
	t.Parallel()
	bin, args := helperArgs()
	budget := buildBudget{timeout: stalledBuildSlack, waitDelay: time.Second}
	err := runBuildCommand(budget, t.TempDir(), stalledBuildEnv(helperFail), bin, args...)
	if err == nil || errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "go build: ") || !strings.Contains(err.Error(), "out-final") {
		t.Fatalf("err = %v, want a plain build failure with the command output", err)
	}
	if err := runBuildCommand(budget, t.TempDir(), stalledBuildEnv(helperExit), bin, args...); err != nil {
		t.Fatalf("a successful command failed: %v", err)
	}
}

func TestBinaryBuilderReleasesEveryCallerAfterStalledBuild(t *testing.T) {
	t.Parallel()
	f := newFakeBuildSteps(t, nil, nil)
	f.steps.budget = stalledBuildBudget
	bin, args := helperArgs()
	var builds atomic.Int32
	f.steps.build = func(_, dir string, budget buildBudget) error {
		builds.Add(1)
		if err := os.WriteFile(filepath.Join(dir, "partial"), []byte("x"), 0o600); err != nil {
			t.Error(err)
		}
		return runBuildCommand(budget, dir, stalledBuildEnv(helperBlock), bin, args...)
	}
	builder := newBinaryBuilder(f.steps)
	const callers = 8
	var wg sync.WaitGroup
	errs := make([]error, callers)
	dirs := make([]string, callers)
	released := make(chan struct{})
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dirs[i], errs[i] = builder(time.Time{})
		}()
	}
	go func() {
		wg.Wait()
		close(released)
	}()
	select {
	case <-released:
	case <-time.After(stalledBuildSlack):
		t.Fatalf("callers still blocked %s after a build with a %s budget", stalledBuildSlack, stalledBuildBudget.timeout)
	}
	for i := range callers {
		if !errors.Is(errs[i], context.DeadlineExceeded) {
			t.Errorf("caller %d: err = %v, want the shared timeout error", i, errs[i])
		}
		if dirs[i] != "" {
			t.Errorf("caller %d: dir = %q, want empty on failure", i, dirs[i])
		}
		if errs[i] != errs[0] {
			t.Errorf("caller %d: error differs from the first caller's error", i)
		}
	}
	if n := builds.Load(); n != 1 {
		t.Errorf("build ran %d times, want 1", n)
	}
	if left := f.remaining(t); len(left) != 0 {
		t.Errorf("temporary directories remain: %v", left)
	}
}

// holdListener accepts the connection that a helper dials after it wrote its
// output, which signals that the output is in the pipes. The test closes the
// connection when it ends, so a helper that holds it does not outlive the test.
func holdListener(t *testing.T) (addr string, ready <-chan net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	conns := make(chan net.Conn, 1)
	go func() {
		if conn, err := listener.Accept(); err == nil {
			conns <- conn
		}
	}()
	t.Cleanup(func() {
		select {
		case conn := <-conns:
			conn.Close()
		default:
		}
	})
	return listener.Addr().String(), conns
}

// discoveryResult is the result of a module root lookup that runs in a
// goroutine.
type discoveryResult struct {
	root string
	err  error
}

func waitDiscoveryResult(t *testing.T, done <-chan discoveryResult) discoveryResult {
	t.Helper()
	select {
	case res := <-done:
		return res
	case <-time.After(stalledBuildSlack):
		t.Fatalf("the module root lookup did not end within %s of a %s budget", stalledBuildSlack, stalledBuildBudget.timeout)
		return discoveryResult{}
	}
}

func TestFindModuleRootResolvesModuleDirectory(t *testing.T) {
	t.Parallel()
	root, err := findModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root %q has no go.mod: %v", root, err)
	}
}

func TestFindModuleRootUsesBoundedBudget(t *testing.T) {
	t.Parallel()
	if moduleDiscoveryBudget.timeout != 2*time.Minute || moduleDiscoveryBudget.waitDelay != 10*time.Second {
		t.Fatalf("moduleDiscoveryBudget = %+v, want a two-minute timeout and a ten-second drain", moduleDiscoveryBudget)
	}
}

func TestDiscoverModuleRootReportsNonzeroExit(t *testing.T) {
	t.Parallel()
	bin, args := helperArgs()
	budget := buildBudget{timeout: stalledBuildSlack, waitDelay: time.Second}
	_, err := discoverModuleRoot(budget, stalledBuildEnv(helperFail), bin, args...)
	if err == nil || errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(err.Error(), "go env GOMOD: ") || !strings.Contains(err.Error(), "err-final") {
		t.Fatalf("err = %v, want a plain go env GOMOD failure with the stderr text", err)
	}
}

func TestDiscoverModuleRootKillsStalledCommand(t *testing.T) {
	t.Parallel()
	// The timeout fires only after the helper reports that its output is in the
	// pipes, so the error must keep its stderr; see
	// TestRunBuildCommandKillsStalledCommand.
	addr, ready := holdListener(t)
	bin, args := helperArgs()
	env := stalledBuildEnv(helperBlock, envHelperOutputHoldAddr+"="+addr)
	ctx := newFiredDeadline()
	done := make(chan discoveryResult, 1)
	go func() {
		root, err := discoverModuleRootContext(ctx, stalledBuildBudget, env, bin, args...)
		done <- discoveryResult{root, err}
	}()
	select {
	case <-ready:
	case res := <-done:
		t.Fatalf("the command ended before it wrote its output: %v", res.err)
	case <-time.After(stalledBuildSlack):
		t.Fatalf("the command did not report its output within %s", stalledBuildSlack)
	}
	close(ctx.fired)
	res := waitDiscoveryResult(t, done)
	if res.root != "" {
		t.Errorf("root = %q, want empty on failure", res.root)
	}
	if !errors.Is(res.err, context.DeadlineExceeded) || !strings.HasPrefix(res.err.Error(), "go env GOMOD: ") || !strings.Contains(res.err.Error(), "timed out after") {
		t.Fatalf("err = %v, want a go env GOMOD timeout error that wraps context.DeadlineExceeded", res.err)
	}
	if !strings.Contains(res.err.Error(), "err-final") {
		t.Errorf("err = %v, want it to keep the stderr of the command", res.err)
	}
}

func TestDiscoverModuleRootBoundsDescendantThatHoldsOutput(t *testing.T) {
	t.Parallel()
	// The helper starts a descendant that keeps the inherited output pipes open
	// until the test closes its connection, so only the drain allowance ends
	// the wait.
	addr, _ := holdListener(t)
	bin, args := helperArgs()
	env := stalledBuildEnv(helperSpawn, envHelperOutputHoldAddr+"="+addr)
	done := make(chan discoveryResult, 1)
	go func() {
		root, err := discoverModuleRoot(stalledBuildBudget, env, bin, args...)
		done <- discoveryResult{root, err}
	}()
	res := waitDiscoveryResult(t, done)
	if !errors.Is(res.err, context.DeadlineExceeded) || !strings.HasPrefix(res.err.Error(), "go env GOMOD: ") {
		t.Fatalf("err = %v, want a go env GOMOD error that wraps context.DeadlineExceeded", res.err)
	}
}

func TestBinaryBuilderReleasesEveryCallerAfterStalledDiscovery(t *testing.T) {
	t.Parallel()
	f := newFakeBuildSteps(t, nil, nil)
	bin, args := helperArgs()
	var lookups atomic.Int32
	f.steps.moduleRoot = func() (string, error) {
		lookups.Add(1)
		return discoverModuleRoot(stalledBuildBudget, stalledBuildEnv(helperBlock), bin, args...)
	}
	builder := newBinaryBuilder(f.steps)
	const callers = 8
	var wg sync.WaitGroup
	errs := make([]error, callers)
	dirs := make([]string, callers)
	released := make(chan struct{})
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dirs[i], errs[i] = builder(time.Time{})
		}()
	}
	go func() {
		wg.Wait()
		close(released)
	}()
	select {
	case <-released:
	case <-time.After(stalledBuildSlack):
		t.Fatalf("callers still blocked %s after a lookup with a %s budget", stalledBuildSlack, stalledBuildBudget.timeout)
	}
	for i := range callers {
		if !errors.Is(errs[i], context.DeadlineExceeded) || !strings.HasPrefix(errs[i].Error(), "go env GOMOD: ") {
			t.Errorf("caller %d: err = %v, want the shared go env GOMOD timeout error", i, errs[i])
		}
		if dirs[i] != "" {
			t.Errorf("caller %d: dir = %q, want empty on failure", i, dirs[i])
		}
		if errs[i] != errs[0] {
			t.Errorf("caller %d: error differs from the first caller's error", i)
		}
	}
	if n := lookups.Load(); n != 1 {
		t.Errorf("module root lookup ran %d times, want 1", n)
	}
	if f.builds != 0 {
		t.Errorf("go build ran %d times after the lookup timed out, want 0", f.builds)
	}
	if len(f.createdDir) != 1 {
		t.Errorf("created %d scratch directories, want 1", len(f.createdDir))
	}
	if left := f.remaining(t); len(left) != 0 {
		t.Errorf("temporary directories remain: %v", left)
	}
}

func TestFitBuildBudget(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	base := buildBudget{timeout: 15 * time.Minute, waitDelay: 10 * time.Second}
	tests := []struct {
		name      string
		deadline  time.Time
		wantTime  time.Duration
		wantError bool
	}{
		// Go's default package alarm of ten minutes leaves 9m40s for the command.
		{name: "default package alarm", deadline: now.Add(10 * time.Minute), wantTime: 9*time.Minute + 40*time.Second},
		{name: "shorter timeout", deadline: now.Add(time.Minute), wantTime: 40 * time.Second},
		{name: "smallest budget", deadline: now.Add(20*time.Second + time.Millisecond), wantTime: time.Millisecond},
		{name: "longer timeout keeps the cap", deadline: now.Add(time.Hour), wantTime: 15 * time.Minute},
		{name: "exactly the cap", deadline: now.Add(15*time.Minute + 20*time.Second), wantTime: 15 * time.Minute},
		{name: "only drain and reserve remain", deadline: now.Add(20 * time.Second), wantError: true},
		{name: "less than drain and reserve", deadline: now.Add(5 * time.Second), wantError: true},
		{name: "deadline passed", deadline: now.Add(-time.Second), wantError: true},
		{name: "disabled package alarm", deadline: time.Time{}, wantTime: 15 * time.Minute},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := fitBuildBudget(base, tc.deadline, now)
			if tc.wantError {
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "go build: ") {
					t.Fatalf("err = %v, want a go build error that wraps context.DeadlineExceeded", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.timeout != tc.wantTime || got.waitDelay != base.waitDelay {
				t.Errorf("budget = %+v, want timeout %s and waitDelay %s", got, tc.wantTime, base.waitDelay)
			}
		})
	}
}

func TestGoBuildStepsUseFifteenMinuteBudget(t *testing.T) {
	t.Parallel()
	want := buildBudget{timeout: 15 * time.Minute, waitDelay: 10 * time.Second}
	if goBuildSteps.budget != want {
		t.Fatalf("goBuildSteps.budget = %+v, want %+v", goBuildSteps.budget, want)
	}
}

func TestBinaryBuilderPassesFittedBudgetToBuild(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	f := newFakeBuildSteps(t, nil, nil)
	f.steps.now = func() time.Time { return now }
	f.steps.budget = buildBudget{timeout: 15 * time.Minute, waitDelay: 10 * time.Second}
	var got buildBudget
	f.steps.build = func(_, _ string, budget buildBudget) error {
		f.builds++
		got = budget
		return nil
	}
	builder := newBinaryBuilder(f.steps)
	if _, err := builder(now.Add(10 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	if want := 9*time.Minute + 40*time.Second; got.timeout != want || got.waitDelay != 10*time.Second {
		t.Errorf("build budget = %+v, want timeout %s and waitDelay 10s", got, want)
	}
	// The first caller's deadline decides: a later caller gets the same result.
	if _, err := builder(now.Add(time.Second)); err != nil {
		t.Fatalf("a later caller with a shorter deadline got %v, want the cached result", err)
	}
	if f.builds != 1 {
		t.Errorf("build ran %d times, want 1", f.builds)
	}
}

func TestBinaryBuilderSkipsBuildWhenDeadlineIsExhausted(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	f := newFakeBuildSteps(t, nil, nil)
	f.steps.now = func() time.Time { return now }
	f.steps.budget = buildBudget{timeout: 15 * time.Minute, waitDelay: 10 * time.Second}
	builder := newBinaryBuilder(f.steps)
	const callers = 4
	var wg sync.WaitGroup
	errs := make([]error, callers)
	dirs := make([]string, callers)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dirs[i], errs[i] = builder(now.Add(15 * time.Second))
		}()
	}
	wg.Wait()
	for i := range callers {
		if !errors.Is(errs[i], context.DeadlineExceeded) || !strings.Contains(errs[i].Error(), "go build: ") {
			t.Errorf("caller %d: err = %v, want a go build error that wraps context.DeadlineExceeded", i, errs[i])
		}
		if dirs[i] != "" {
			t.Errorf("caller %d: dir = %q, want empty on failure", i, dirs[i])
		}
		if errs[i] != errs[0] {
			t.Errorf("caller %d: error differs from the first caller's error", i)
		}
	}
	if f.builds != 0 {
		t.Errorf("build ran %d times without time left, want 0", f.builds)
	}
	if f.rootCalls != 1 || len(f.createdDir) != 1 {
		t.Errorf("root lookups = %d, directories = %d; want 1 each", f.rootCalls, len(f.createdDir))
	}
	if left := f.remaining(t); len(left) != 0 {
		t.Errorf("temporary directories remain: %v", left)
	}
}

func TestBinaryBuilderEndsStalledBuildWithinRemainingBudget(t *testing.T) {
	t.Parallel()
	// The fixed clock leaves the build the stalled budget: the remaining time
	// minus the drain allowance and the cleanup reserve.
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	f := newFakeBuildSteps(t, nil, nil)
	f.steps.now = func() time.Time { return now }
	f.steps.budget = buildBudget{timeout: 15 * time.Minute, waitDelay: stalledBuildBudget.waitDelay}
	deadline := now.Add(buildCleanupReserve + stalledBuildBudget.waitDelay + stalledBuildBudget.timeout)
	bin, args := helperArgs()
	var got buildBudget
	f.steps.build = func(_, dir string, budget buildBudget) error {
		f.builds++
		got = budget
		if err := os.WriteFile(filepath.Join(dir, "partial"), []byte("x"), 0o600); err != nil {
			t.Error(err)
		}
		return runBuildCommand(budget, dir, stalledBuildEnv(helperBlock), bin, args...)
	}
	builder := newBinaryBuilder(f.steps)
	for i := range 2 {
		dir, err := builder(deadline)
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "timed out after "+stalledBuildBudget.timeout.String()) {
			t.Fatalf("call %d: err = %v, want a timeout after the remaining budget", i, err)
		}
		if dir != "" {
			t.Errorf("call %d: dir = %q, want empty on failure", i, dir)
		}
	}
	if got != stalledBuildBudget {
		t.Errorf("build budget = %+v, want %+v", got, stalledBuildBudget)
	}
	if f.builds != 1 {
		t.Errorf("build ran %d times, want 1", f.builds)
	}
	if left := f.remaining(t); len(left) != 0 {
		t.Errorf("temporary directories remain: %v", left)
	}
}
