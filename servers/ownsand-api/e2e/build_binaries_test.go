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
		build: func(root, _ string) error {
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
		dir, err := builder()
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
		dir, err := builder()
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
	first, err := builder()
	if err != nil {
		t.Fatal(err)
	}
	second, err := builder()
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
	bin, args := helperArgs()
	var builds atomic.Int32
	f.steps.build = func(_, dir string) error {
		builds.Add(1)
		if err := os.WriteFile(filepath.Join(dir, "partial"), []byte("x"), 0o600); err != nil {
			t.Error(err)
		}
		return runBuildCommand(stalledBuildBudget, dir, stalledBuildEnv(helperBlock), bin, args...)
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
			dirs[i], errs[i] = builder()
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
