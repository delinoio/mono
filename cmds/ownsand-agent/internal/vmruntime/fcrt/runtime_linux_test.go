// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// writeExecutable writes a script that a test then executes.
//
// Executing a file that any process still holds open for writing fails with
// ETXTBSY ("text file busy"). The write descriptor is close-on-exec, but a
// fork that races with this write copies the table, including the descriptor,
// into a child that keeps it until its own exec completes. Parallel tests fork
// constantly, so the race made exec of a freshly written script fail
// intermittently. Go's os/exec holds syscall.ForkLock for writing across each
// fork, so holding it for reading across open, write and close keeps every
// in-process fork entirely before the open or after the close, and no child
// inherits the descriptor. This is not a retry and needs no removal: it is the
// supported way to keep a descriptor out of concurrent children.
func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
}

// versionProbeCheck runs Capabilities against a stand-in binary script and
// returns the firecracker-binary check with the elapsed time.
func versionProbeCheck(t *testing.T, ctx context.Context, script string) (*ownsandv1.HypervisorCheck, time.Duration) {
	t.Helper()
	return versionProbeCheckFile(t, ctx, "#!/bin/sh\n"+script)
}

// versionProbeCheckFile is versionProbeCheck for a stand-in whose complete file
// content, including the interpreter line, the caller supplies.
func versionProbeCheckFile(t *testing.T, ctx context.Context, content string) (*ownsandv1.HypervisorCheck, time.Duration) {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "firecracker")
	writeExecutable(t, binary, content)
	r, err := New(Options{Binary: binary, Kernel: "/nonexistent", Rootfs: "/nonexistent", Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	caps := r.Capabilities(ctx)
	elapsed := time.Since(start)
	i := slices.IndexFunc(caps.Checks, func(c *ownsandv1.HypervisorCheck) bool {
		return c.GetCheckId() == "firecracker-binary"
	})
	if i < 0 {
		t.Fatal("missing firecracker-binary check")
	}
	return caps.Checks[i], elapsed
}

// processGone reports whether pid no longer runs. A zombie that nobody has
// reaped yet counts as gone: it holds no pipe and executes nothing.
func processGone(pid int) bool {
	if err := unix.Kill(pid, 0); err != nil {
		return err == unix.ESRCH
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		// A process that exits between the signal check and this read makes the
		// read fail with ENOENT or ESRCH; either way it is gone.
		return true
	}
	// The state is the first field after the parenthesised command name.
	s := string(stat)
	i := strings.LastIndexByte(s, ')')
	return i >= 0 && i+2 < len(s) && s[i+2] == 'Z'
}

// fixtureChildren records the pid of every child that a stand-in script starts
// and, at test cleanup, kills each of them and verifies that none still runs.
// The cleanup runs after the test body, so it also covers a failed assertion.
type fixtureChildren struct {
	pidFile string
	// shellFile receives the pid of the stand-in shell itself, and reachedFile
	// is created when the shell reaches its intended exit path.
	shellFile   string
	reachedFile string
}

func newFixtureChildren(t *testing.T) *fixtureChildren {
	t.Helper()
	dir := t.TempDir()
	c := &fixtureChildren{
		pidFile:     filepath.Join(dir, "children.pid"),
		shellFile:   filepath.Join(dir, "shell.pid"),
		reachedFile: filepath.Join(dir, "reached"),
	}
	t.Cleanup(func() {
		data, err := os.ReadFile(c.pidFile)
		if err != nil {
			return
		}
		var pids []int
		for _, field := range strings.Fields(string(data)) {
			if pid, err := strconv.Atoi(field); err == nil {
				pids = append(pids, pid)
				_ = unix.Kill(pid, unix.SIGKILL)
			}
		}
		for _, pid := range pids {
			deadline := time.Now().Add(5 * time.Second)
			for !processGone(pid) && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if !processGone(pid) {
				t.Errorf("fixture child %d still runs after teardown", pid)
			}
		}
	})
	return c
}

// recorded returns the number of pids recorded so far.
func (c *fixtureChildren) recorded() int {
	data, err := os.ReadFile(c.pidFile)
	if err != nil {
		return 0
	}
	return len(strings.Fields(string(data)))
}

// readinessBound limits how long a test waits for its fixture to report that
// it reached the condition under test.
const readinessBound = 3 * time.Second

var (
	errFixtureReady    = errors.New("fixture reached its intended wait")
	errFixtureNotReady = errors.New("fixture did not reach its intended wait in time")
)

// pids returns the pids recorded so far.
func (c *fixtureChildren) pids() []int {
	data, err := os.ReadFile(c.pidFile)
	if err != nil {
		return nil
	}
	var pids []int
	for _, field := range strings.Fields(string(data)) {
		if pid, err := strconv.Atoi(field); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

// holdingPipe returns nil when exactly want children recorded their pids, each
// still runs and each still has a pipe as its standard output: the pipe that
// the probe reads.
func (c *fixtureChildren) holdingPipe(want int) error {
	pids := c.pids()
	if len(pids) != want {
		return fmt.Errorf("%d children recorded their pids, want %d", len(pids), want)
	}
	for _, pid := range pids {
		if processGone(pid) {
			return fmt.Errorf("child %d no longer runs", pid)
		}
		target, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/fd/1")
		if err != nil {
			return fmt.Errorf("read standard output of child %d: %w", pid, err)
		}
		if !strings.HasPrefix(target, "pipe:") {
			return fmt.Errorf("standard output of child %d is %q, not a pipe", pid, target)
		}
	}
	return nil
}

// cancelWhenReady cancels the context with errFixtureReady once n children run
// with an open output pipe. If they do not within readinessBound, or the
// context ends first, it cancels with errFixtureNotReady or leaves the earlier
// cause in place. A test then reads context.Cause to tell cancellation after
// readiness from a fixture that never started: a fixed delay could cancel
// before a child recorded its pid, which would leave that child running
// unobserved and let a start failure pass as a cancellation.
func (c *fixtureChildren) cancelWhenReady(ctx context.Context, n int, cancel context.CancelCauseFunc) {
	go func() {
		deadline := time.Now().Add(readinessBound)
		for ctx.Err() == nil && time.Now().Before(deadline) {
			if c.holdingPipe(n) == nil {
				cancel(errFixtureReady)
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel(errFixtureNotReady)
	}()
}

// exiting returns script lines that record the shell's pid, print banner, mark
// that the intended exit path was reached and exit with status zero.
func (c *fixtureChildren) exiting(banner string) string {
	return "echo $$ > '" + c.shellFile + "'\necho '" + banner + "'\n: > '" + c.reachedFile + "'\nexit 0\n"
}

// verifyHeldPipeAfterExit returns nil when the fixture shows positive evidence
// of both conditions the held-pipe test needs: the shell reached its exit path
// and ended, and one background child still holds the output pipe.
func (c *fixtureChildren) verifyHeldPipeAfterExit() error {
	if _, err := os.Stat(c.reachedFile); err != nil {
		return fmt.Errorf("fixture shell did not reach its exit path: %w", err)
	}
	data, err := os.ReadFile(c.shellFile)
	if err != nil {
		return fmt.Errorf("fixture shell did not record its pid: %w", err)
	}
	shell, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return fmt.Errorf("fixture shell pid %q: %w", data, err)
	}
	if !processGone(shell) {
		return fmt.Errorf("fixture shell %d still runs after its exit path", shell)
	}
	return c.holdingPipe(1)
}

// background returns script lines that start `sleep 30` in the background and
// record its pid.
func (c *fixtureChildren) background() string {
	return "sleep 30 &\necho $! >> '" + c.pidFile + "'\n"
}

// foreground returns a script line that runs `sleep 30` in the foreground and
// records its pid. The inner shell appends its own pid and then execs sleep,
// which keeps that pid, so the recorded pid is the one that holds the pipe.
func (c *fixtureChildren) foreground() string {
	return "sh -c 'echo $$ >> \"$1\"; exec sleep 30' sh '" + c.pidFile + "'\n"
}

func TestCapabilitiesVersionProbeNormal(t *testing.T) {
	t.Parallel()
	check, _ := versionProbeCheck(t, t.Context(), "echo 'Firecracker "+PinnedVersion+"'\n")
	if !check.GetPassed() || check.GetDetail() != "Firecracker "+PinnedVersion {
		t.Fatalf("version probe = %v", check)
	}
}

func TestCapabilitiesVersionProbePinnedVersionMatch(t *testing.T) {
	t.Parallel()
	advisory := "; this agent is tested with Firecracker " + PinnedVersion
	tests := []struct {
		name   string
		banner string
		want   string
	}{
		{"exact", "Firecracker " + PinnedVersion, "Firecracker " + PinnedVersion},
		{"release candidate", "Firecracker v1.17.0-rc.1", "Firecracker v1.17.0-rc.1" + advisory},
		{"newer patch", "Firecracker v1.17.1", "Firecracker v1.17.1" + advisory},
		{"extra digit", "Firecracker v1.17.01", "Firecracker v1.17.01" + advisory},
		{"quoted pinned version", "unknown (expected " + PinnedVersion + ")", "unknown (expected " + PinnedVersion + ")" + advisory},
		{"missing product name", PinnedVersion, PinnedVersion + advisory},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check, _ := versionProbeCheck(t, t.Context(), "echo '"+tc.banner+"'\n")
			if !check.GetPassed() || check.GetDetail() != tc.want {
				t.Fatalf("version probe = %v, want passed with detail %q", check, tc.want)
			}
		})
	}
}

func TestCapabilitiesVersionProbeFailureKeepsDetail(t *testing.T) {
	t.Parallel()
	check, _ := versionProbeCheck(t, t.Context(), "echo 'Firecracker v1.17.1'\nexit 1\n")
	if check.GetPassed() || check.GetDetail() != "firecracker is not installed or does not run" {
		t.Fatalf("failed version probe = %v", check)
	}
}

func TestCapabilitiesVersionProbePipeHeldAfterExit(t *testing.T) {
	t.Parallel()
	children := newFixtureChildren(t)
	check, elapsed := versionProbeCheck(t, t.Context(), children.background()+children.exiting("Firecracker "+PinnedVersion))
	// A failed check alone also results from a stand-in that never started, so
	// first require evidence that the shell exited while the helper held the
	// output pipe.
	if err := children.verifyHeldPipeAfterExit(); err != nil {
		t.Fatalf("setup failure: %v (probe result %v)", err, check)
	}
	if check.GetPassed() {
		t.Fatalf("version probe passed with an output pipe held open: %v", check)
	}
	// The helper holds the pipe for 30 s; the probe must stop after the
	// one-second wait delay, well before its own five-second deadline.
	if elapsed >= 4*time.Second {
		t.Fatalf("version probe took %v with a held output pipe", elapsed)
	}
}

func TestCapabilitiesVersionProbeContextCancel(t *testing.T) {
	t.Parallel()
	children := newFixtureChildren(t)
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	// Cancel only once both the background and the foreground child run with
	// the output pipe open, so the shell is killed while its children hold it.
	children.cancelWhenReady(ctx, 2, cancel)
	// The shell waits for a foreground child, so cancellation kills the shell
	// while its child still holds the output pipe.
	check, elapsed := versionProbeCheck(t, ctx, children.background()+children.foreground()+"echo never\n")
	if err := verifyCancelledAfterReady(ctx); err != nil {
		t.Fatalf("setup failure: %v (probe result %v after %v)", err, check, elapsed)
	}
	if check.GetPassed() {
		t.Fatalf("version probe passed after cancellation: %v", check)
	}
	if elapsed >= 4*time.Second {
		t.Fatalf("version probe took %v after cancellation", elapsed)
	}
}

// verifyCancelledAfterReady returns nil when ctx ended because the fixture
// reported readiness. Any other cause is a setup failure: no cause means the
// probe returned before the fixture was ready, and a different cause means the
// fixture never became ready or the caller's context ended first.
func verifyCancelledAfterReady(ctx context.Context) error {
	switch cause := context.Cause(ctx); {
	case cause == nil:
		return errors.New("probe returned before the fixture signalled readiness")
	case errors.Is(cause, errFixtureReady):
		return nil
	default:
		return fmt.Errorf("fixture was not ready when the context ended: %w", cause)
	}
}

// The fixture checks must fail, as setup failures, when the stand-in cannot
// start. An absent interpreter makes the probe fail immediately with the same
// failed check that the real conditions produce.
func TestCapabilitiesVersionProbeFixtureRejectsStartFailure(t *testing.T) {
	t.Parallel()
	const absentInterpreter = "#!/nonexistent/interpreter\n"

	t.Run("held pipe", func(t *testing.T) {
		t.Parallel()
		children := newFixtureChildren(t)
		check, _ := versionProbeCheckFile(t, t.Context(), absentInterpreter+children.background()+children.exiting("Firecracker "+PinnedVersion))
		if check.GetPassed() {
			t.Fatalf("probe passed for a stand-in that cannot start: %v", check)
		}
		if err := children.verifyHeldPipeAfterExit(); err == nil {
			t.Fatal("held-pipe verification accepted a stand-in that never started")
		}
	})

	t.Run("cancel", func(t *testing.T) {
		t.Parallel()
		children := newFixtureChildren(t)
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		children.cancelWhenReady(ctx, 2, cancel)
		check, _ := versionProbeCheckFile(t, ctx, absentInterpreter+children.background()+children.foreground())
		if check.GetPassed() {
			t.Fatalf("probe passed for a stand-in that cannot start: %v", check)
		}
		if err := verifyCancelledAfterReady(ctx); err == nil {
			t.Fatal("cancel verification accepted a stand-in that never started")
		}
	})
}

// A context that ended before the stand-in could signal readiness is a setup
// failure, whether the caller canceled it or it hit its deadline.
func TestVerifyCancelledAfterReady(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func() context.Context
		ok    bool
	}{
		{"ready", func() context.Context {
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(errFixtureReady)
			return ctx
		}, true},
		{"pending", func() context.Context { return context.Background() }, false},
		{"not ready", func() context.Context {
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(errFixtureNotReady)
			return ctx
		}, false},
		{"pre-canceled", func() context.Context {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := verifyCancelledAfterReady(tc.setup()); (err == nil) != tc.ok {
				t.Fatalf("verifyCancelledAfterReady = %v, want ok %v", err, tc.ok)
			}
		})
	}
}
