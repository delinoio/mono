// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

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

// processGone reports whether pid is confirmed not to run. A zombie that nobody
// has reaped yet counts as gone: it holds no pipe and executes nothing. A probe
// that cannot tell (see processAliveWith) does not confirm the exit.
func processGone(pid int) bool {
	alive, err := processAliveWith(readProcStat, pid)
	return err == nil && !alive
}

// waitChildEnded polls until pid is confirmed ended. After wait it returns the
// result of the last probe: the child still runs, or its state cannot be read.
func waitChildEnded(read procStatReader, pid int, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		err := errProcessEnded(read, pid, "teardown")
		if err == nil || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// fixtureOwnerEnv marks the children of one fixtureChildren in their
// environment. Its value is the pid record of the fixture, which is unique.
const fixtureOwnerEnv = "FCRT_TEST_FIXTURE_OWNER"

// fixtureChildren records the pid of every child that a stand-in script starts
// and, at test cleanup, kills each of them that still runs and verifies that it
// ended. A recorded child can end and leave its pid to another process before
// the cleanup, so the cleanup signals only a process that carries the mark of
// the fixture. The cleanup runs after the test body, so it also covers a failed
// assertion.
type fixtureChildren struct {
	pidFile string
	// shellFile receives the pid of the stand-in shell itself, and reachedFile
	// is created when the shell reaches its intended exit path.
	shellFile   string
	reachedFile string
}

// shellQuote returns s as one POSIX shell word. It wraps s in single quotes and
// writes each embedded single quote as '\” (close the quote, add an escaped
// quote, reopen the quote), so a path such as "Pat's scratch" stays one word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// newFixtureChildren returns a fixture in a fresh temporary directory whose
// stand-in script must record want child pids in pidFile. See
// newFixtureChildrenIn.
func newFixtureChildren(t *testing.T, want int) *fixtureChildren {
	t.Helper()
	return newFixtureChildrenIn(t, t.TempDir(), want)
}

// newFixtureChildrenIn is newFixtureChildren with the fixture files in dir.
//
// At cleanup the fixture requires exactly want recorded pids and reports any
// other count as a fixture-setup failure: a script that could not write its
// record would otherwise leave a child running unobserved and let a negative
// probe check pass for the wrong reason. A stand-in that cannot start leaves no
// record on purpose, so those tests pass want 0.
func newFixtureChildrenIn(t *testing.T, dir string, want int) *fixtureChildren {
	t.Helper()
	// Teardown opens a pidfd of every child, so a host without usable pidfds
	// must skip before any child starts. Registering the cleanup after the
	// check leaves nothing to tear down in that case.
	requireOrphanCleanupPrerequisites(t)
	c := &fixtureChildren{
		pidFile:     filepath.Join(dir, "children.pid"),
		shellFile:   filepath.Join(dir, "shell.pid"),
		reachedFile: filepath.Join(dir, "reached"),
	}
	t.Cleanup(func() {
		if err := c.teardown(want); err != nil {
			t.Error(err)
		}
	})
	return c
}

// teardown releases every recorded child, also when the record does not hold
// the want pids.
func (c *fixtureChildren) teardown(want int) error {
	pids, err := c.consumeRecord(want)
	if err != nil {
		err = fmt.Errorf("fixture setup failure: %w", err)
	}
	errs := []error{err}
	for _, pid := range pids {
		errs = append(errs, c.release(pid))
	}
	return errors.Join(errs...)
}

// release kills the fixture child pid and waits for it to end. It does nothing
// when that child already ended, also when another process has its pid now.
// The process handle is opened before the ownership check, so the signal
// reaches the checked process or none.
func (c *fixtureChildren) release(pid int) error {
	handle, err := newLinuxProcs().open(pid)
	if errors.Is(err, errProcessGone) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open fixture child %d: %w", pid, err)
	}
	defer handle.close()
	env, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	// Linux shows an empty environment while a process runs execve, and a
	// child can be in the exec of its sleep right after it recorded its pid.
	// Read again until the new image is in place. A process that ended or that
	// really has no environment stays empty and ends the wait.
	for end := time.Now().Add(time.Second); err == nil && len(env) == 0 && !processGone(pid) && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
		env, err = os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	}
	switch {
	case procEntryGone(err), errors.Is(err, os.ErrPermission):
		// Ended, or a process that the test must not inspect: not a child of
		// this fixture.
		return nil
	case err != nil:
		return fmt.Errorf("read the environment of fixture child %d: %w", pid, err)
	case !slices.Contains(strings.Split(string(env), "\x00"), fixtureOwnerEnv+"="+c.pidFile):
		return nil
	}
	if err := handle.kill(); err != nil && !errors.Is(err, errProcessGone) {
		return fmt.Errorf("kill fixture child %d: %w", pid, err)
	}
	if err := waitChildEnded(readProcStat, pid, 5*time.Second); err != nil {
		return fmt.Errorf("fixture child: %w", err)
	}
	return nil
}

// consumeRecord returns the pids recorded in pidFile, and an error when the
// record is missing or does not hold exactly want pids. A missing file is
// correct only when want is 0, the case of a stand-in that cannot start.
func (c *fixtureChildren) consumeRecord(want int) ([]int, error) {
	data, err := os.ReadFile(c.pidFile)
	if err != nil {
		if want == 0 && errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read pid record: %w", err)
	}
	var pids []int
	for _, field := range strings.Fields(string(data)) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			return pids, fmt.Errorf("pid record %s holds %q: %w", c.pidFile, field, err)
		}
		pids = append(pids, pid)
	}
	if len(pids) != want {
		return pids, fmt.Errorf("%d pids recorded in %s, want %d", len(pids), c.pidFile, want)
	}
	return pids, nil
}

// TestWaitChildEndedNeedsConfirmedExit checks that the fixture teardown does
// not take a failed read of the process state as the exit of the child.
func TestWaitChildEndedNeedsConfirmedExit(t *testing.T) {
	t.Parallel()
	stat := func(content string) procStatReader {
		return func(int) ([]byte, error) { return []byte(content), nil }
	}
	fail := func(err error) procStatReader {
		return func(int) ([]byte, error) { return nil, err }
	}
	tests := []struct {
		name    string
		read    procStatReader
		wantErr string
	}{
		{name: "permission error", read: fail(os.ErrPermission), wantErr: "cannot observe"},
		{name: "I/O error", read: fail(syscall.EIO), wantErr: "cannot observe"},
		{name: "vanished", read: fail(os.ErrNotExist)},
		{name: "zombie", read: stat("42 (sleep) Z 1 42 42 0 -1")},
		{name: "still running", read: stat("42 (sleep) S 1 42 42 0 -1"), wantErr: "still alive"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := waitChildEnded(tc.read, 42, 20*time.Millisecond)
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("waitChildEnded = %v, want error %q", err, tc.wantErr)
			}
		})
	}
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
	return "echo $$ > " + shellQuote(c.shellFile) + "\necho " + shellQuote(banner) + "\n: > " + shellQuote(c.reachedFile) + "\nexit 0\n"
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

// mark returns the shell assignment that gives one command the mark of the
// fixture.
func (c *fixtureChildren) mark() string {
	return fixtureOwnerEnv + "=" + shellQuote(c.pidFile) + " "
}

// background returns script lines that start `sleep 30` in the background and
// wait until its pid is recorded. The child records its own pid, as in
// foreground: a pid from $! can name a forked shell that has not run its
// command yet and so does not carry the mark, and teardown would leave it.
func (c *fixtureChildren) background() string {
	file := shellQuote(c.pidFile)
	return c.mark() + "sh -c 'echo $$ >> \"$1\"; exec sleep 30' sh " + file + " &\n" +
		"until grep -qsx \"$!\" " + file + "; do sleep 0.01; done\n"
}

// foreground returns a script line that runs `sleep 30` in the foreground and
// records its pid. The inner shell appends its own pid and then execs sleep,
// which keeps that pid, so the recorded pid is the one that holds the pipe.
func (c *fixtureChildren) foreground() string {
	return c.mark() + "sh -c 'echo $$ >> \"$1\"; exec sleep 30' sh " + shellQuote(c.pidFile) + "\n"
}

func TestFixtureChildrenTeardownStopsRunningChildren(t *testing.T) {
	t.Parallel()
	c := &fixtureChildren{pidFile: filepath.Join(t.TempDir(), "children.pid")}
	cmd := exec.Command("/bin/sh", "-c", c.background()+c.foreground())
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdout.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(readinessBound)
	for c.holdingPipe(2) != nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := c.holdingPipe(2); err != nil {
		t.Errorf("setup failure: %v", err)
	}
	pids := c.pids()
	if err := c.teardown(2); err != nil {
		t.Fatal(err)
	}
	for _, pid := range pids {
		if !processGone(pid) {
			t.Errorf("fixture child %d still runs after teardown", pid)
		}
	}
}

// A recorded pid can name another process after the fixture child ended. The
// processes here are children of this test, so no unrelated process is at
// risk.
func TestFixtureChildrenTeardownLeavesUnownedProcesses(t *testing.T) {
	t.Parallel()
	requireOrphanCleanupPrerequisites(t)
	c := &fixtureChildren{pidFile: filepath.Join(t.TempDir(), "children.pid")}
	record := func(pid int) {
		t.Helper()
		if err := os.WriteFile(c.pidFile, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	start := func(owner string) *exec.Cmd {
		t.Helper()
		cmd := exec.Command("sleep", "30")
		cmd.Env = append(os.Environ(), fixtureOwnerEnv+"="+owner)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		})
		return cmd
	}

	ended := start(c.pidFile)
	if err := ended.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = ended.Wait()
	record(ended.Process.Pid)
	if err := c.teardown(1); err != nil {
		t.Fatalf("teardown with an ended child: %v", err)
	}

	// Models a reused pid: the process has the mark of another fixture.
	other := start(c.pidFile + ".other")
	record(other.Process.Pid)
	if err := c.teardown(1); err != nil {
		t.Fatalf("teardown with a reused pid: %v", err)
	}
	// A SIGKILL from the teardown would end the process before this SIGTERM.
	if err := other.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := other.Wait(); !errors.As(err, &exit) {
		t.Fatalf("wait for the unowned process: %v", err)
	}
	if status, ok := exit.Sys().(syscall.WaitStatus); !ok || status.Signal() != syscall.SIGTERM {
		t.Fatalf("unowned process ended with %v, want SIGTERM only", exit)
	}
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
		{"separate build suffix", "Firecracker " + PinnedVersion + " custom-build", "Firecracker " + PinnedVersion + " custom-build" + advisory},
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
	checkPipeHeldAfterExit(t, newFixtureChildren(t, 1))
}

func checkPipeHeldAfterExit(t *testing.T, children *fixtureChildren) {
	t.Helper()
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
	checkContextCancel(t, newFixtureChildren(t, 2))
}

func checkContextCancel(t *testing.T, children *fixtureChildren) {
	t.Helper()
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
