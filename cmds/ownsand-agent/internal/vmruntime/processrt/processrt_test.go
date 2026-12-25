// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

var guestBinary string

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run builds the guest helper into a temporary directory, runs the tests and
// returns the exit code. The directory is removed on every path, including a
// failed helper build; a panic or os.Exit before the deferred cleanup would
// leak it.
func run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "ownsand-processrt-test-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create harness temp dir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)
	guestBinary = filepath.Join(dir, "ownsand-guest")
	if err := buildGuestHelper(context.Background(), "go", guestBinary, guestBuildTimeout); err != nil {
		fmt.Fprintf(os.Stderr, "build guest helper: %v\n", err)
		return 1
	}
	// The process runtime starts the helper with the environment of this test
	// binary, and the helper exits before it listens when its inherited
	// OWNSAND_GUEST_LOG_LEVEL is invalid. Pin a known level, before any test
	// runs, so a log level in the caller's shell cannot stop the fixtures
	// before their assertions. The helper still validates its level.
	if err := os.Setenv("OWNSAND_GUEST_LOG_LEVEL", "info"); err != nil {
		fmt.Fprintf(os.Stderr, "pin guest log level: %v\n", err)
		return 1
	}
	return m.Run()
}

// guestBuildTimeout bounds the helper build in TestMain. The `go test`
// timeout only starts when m.Run does, so a stalled build would otherwise
// hang until an outer watchdog kills the process and skips the deferred
// removal of the scratch directory.
const guestBuildTimeout = 5 * time.Minute

// guestBuildWaitDelay bounds how long a build waits for its output pipes after
// the deadline kills the build command. A descendant of the command can keep
// the pipes open, which would otherwise block the wait past the deadline.
const guestBuildWaitDelay = 2 * time.Second

// buildGuestHelper builds the guest helper into output with the given go
// command. It stops the build when timeout elapses and returns an error that
// names the timeout and includes the captured build output.
func buildGuestHelper(ctx context.Context, goCommand, output string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, goCommand, "build", "-o", output, "github.com/delinoio/mono/cmds/ownsand-guest")
	cmd.WaitDelay = guestBuildWaitDelay
	out, err := cmd.CombinedOutput()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("timed out after %s: %w\n%s", timeout, ctx.Err(), out)
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, out)
	}
	return nil
}

// fakeGoProbeEnv makes a fake go command exit at once. waitExecutable sets it.
const fakeGoProbeEnv = "OWNSAND_FAKE_GO_PROBE"

// writeFakeGo writes an executable shell script that stands in for the go
// command and returns its path. It returns only after the kernel accepts the
// script for execution.
func writeFakeGo(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "go")
	body := "#!/bin/sh\n[ -n \"$" + fakeGoProbeEnv + "\" ] && exit 0\n" + script + "\n"
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	waitExecutable(t, path)
	return path
}

// waitExecutable waits until the kernel executes the file at path. Another
// test of the package can fork a process between the creation of the file
// and its close. That child keeps the descriptor, which is open for writing,
// until it calls exec, and the kernel refuses to execute a file that has a
// writer with "text file busy" (ETXTBSY; golang/go#22315). The refusal ends
// when the last such child has called exec, and no new child can inherit the
// descriptor after the close, so one successful run proves that the file
// stays executable.
func waitExecutable(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		cmd := exec.Command(path)
		cmd.Env = append(os.Environ(), fakeGoProbeEnv+"=1")
		err := cmd.Run()
		if err == nil {
			return
		}
		if !errors.Is(err, syscall.ETXTBSY) || time.Now().After(deadline) {
			t.Fatalf("run the fake go command %s: %v", path, err)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestBuildGuestHelperTimeout(t *testing.T) {
	t.Parallel()
	// The holder child inherits the output pipes, so the build only returns in
	// time when the wait delay stops waiting for them. The shell waits for the
	// holder and is killed at the deadline. The test cleanup kills the holder.
	holder := newPipeHolder(t)
	fakeGo := writeFakeGo(t, "echo stalled-build-output\n"+holder.startScript()+"wait")
	start := time.Now()
	err := buildGuestHelper(t.Context(), fakeGo, filepath.Join(t.TempDir(), "out"), 200*time.Millisecond)
	if err == nil {
		t.Fatal("buildGuestHelper succeeded; want a timeout error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("buildGuestHelper error = %v; want context.DeadlineExceeded", err)
	}
	for _, want := range []string{"timed out after 200ms", "stalled-build-output"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("buildGuestHelper error = %q; want it to contain %q", err, want)
		}
	}
	if elapsed := time.Since(start); elapsed > 15*time.Second {
		t.Errorf("buildGuestHelper took %s; want it to stop shortly after the deadline", elapsed)
	}
}

func TestBuildGuestHelperFailureAndSuccess(t *testing.T) {
	t.Parallel()
	failing := writeFakeGo(t, "echo compile-error >&2\nexit 2")
	err := buildGuestHelper(t.Context(), failing, filepath.Join(t.TempDir(), "out"), time.Minute)
	if err == nil || !strings.Contains(err.Error(), "compile-error") || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("buildGuestHelper failing build error = %v; want a non-timeout error with the build output", err)
	}
	succeeding := writeFakeGo(t, "exit 0")
	if err := buildGuestHelper(t.Context(), succeeding, filepath.Join(t.TempDir(), "out"), time.Minute); err != nil {
		t.Errorf("buildGuestHelper successful build: %v", err)
	}
}

func TestParseProcessList(t *testing.T) {
	got, err := parseProcessList([]byte("    1     0     1\n 4242  4000  4242\n\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []process{{pid: 1, ppid: 0, pgid: 1}, {pid: 4242, ppid: 4000, pgid: 4242}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseProcessList = %v; want %v", got, want)
	}
	for _, bad := range []string{"1 2\n", "1 2 x\n", "1 2 3 4\n"} {
		if _, err := parseProcessList([]byte(bad)); err == nil {
			t.Errorf("parseProcessList(%q) succeeded; want an error", bad)
		}
	}
}

func TestGroupsBelow(t *testing.T) {
	procs := []process{
		{pid: 10, ppid: 1, pgid: 10},   // helper (root)
		{pid: 11, ppid: 10, pgid: 10},  // helper thread-like child in the helper group
		{pid: 20, ppid: 10, pgid: 20},  // exec worker, own group
		{pid: 21, ppid: 20, pgid: 20},  // child of the worker, same group
		{pid: 22, ppid: 20, pgid: 22},  // grandchild in its own group
		{pid: 30, ppid: 10, pgid: 30},  // second exec worker
		{pid: 40, ppid: 1, pgid: 40},   // unrelated process
		{pid: 41, ppid: 40, pgid: 40},  // unrelated child
		{pid: 50, ppid: 22, pgid: 99},  // below the grandchild, agent group
		{pid: 51, ppid: 22, pgid: 51},  // below the grandchild
		{pid: 60, ppid: 1, pgid: 60},   // detached: parent is init
		{pid: 61, ppid: 999, pgid: 61}, // parent missing from the list
	}
	got := groupsBelow(procs, 10, map[int]bool{0: true, 1: true, 10: true, 99: true})
	want := []int{20, 22, 30, 51}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("groupsBelow = %v; want %v", got, want)
	}
}

// processState returns the trimmed `ps` state of pid. Blank output on both
// streams with exit status 1 means the process is absent.
func processState(ctx context.Context, pid int) (string, error) {
	cmd := exec.CommandContext(ctx, "ps", "-o", "stat=", "-p", strconv.Itoa(pid))
	// A descendant of a fixture can keep the output pipes open after ps exits.
	cmd.WaitDelay = 100 * time.Millisecond
	out, err := cmd.Output()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", fmt.Errorf("ps: %w", ctxErr)
	}
	state := strings.TrimSpace(string(out))
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		stderr := strings.TrimSpace(string(exitErr.Stderr))
		if exitErr.ExitCode() == 1 && state == "" && stderr == "" {
			return "", nil
		}
		return "", fmt.Errorf("ps: %w (stdout %q, stderr %q)", err, state, stderr)
	}
	if err != nil {
		return "", fmt.Errorf("ps: %w", err)
	}
	if state == "" {
		return "", errors.New("ps: missing process state")
	}
	return state, nil
}

// waitState waits until the state of pid starts with one of the letters in
// want ("" in want means the process is gone or a zombie).
func waitState(t *testing.T, what string, pid int, want ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		state, err := processState(ctx, pid)
		if err != nil {
			t.Fatalf("%s (pid %d): probe failed: %v", what, pid, err)
		}
		for _, w := range want {
			if (w == "" && (state == "" || strings.HasPrefix(state, "Z"))) || (w != "" && strings.HasPrefix(state, w)) {
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s (pid %d): %v, last state %q; want one of %q", what, pid, ctx.Err(), state, want)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestProcessState(t *testing.T) {
	pid := os.Getpid()
	tests := []struct {
		name       string
		script     string
		wantState  string
		wantPrefix string
		wantError  string
	}{
		{name: "absent", script: "exit 1"},
		{name: "zombie", script: "printf ' Z+\\n'", wantState: "Z+"},
		{name: "running", script: "printf ' R\\n'", wantState: "R", wantPrefix: "R"},
		{name: "stopped", script: "printf ' T+\\n'", wantState: "T+", wantPrefix: "T"},
		{name: "diagnostic", script: "printf 'cannot read process state\\n' >&2; exit 1", wantError: "cannot read process state"},
		{name: "exit 2", script: "exit 2", wantError: "exit status 2"},
		{name: "exit 1 with state", script: "printf 'T\\n'; exit 1", wantError: `stdout "T"`},
		{name: "blank success", script: "printf ' \\n'", wantError: "missing process state"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			installPSFixture(t, tt.script)
			ctx, cancel := context.WithTimeout(t.Context(), psTimeout)
			defer cancel()
			state, err := processState(ctx, pid)
			if tt.wantError != "" {
				if state != "" || err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("processState = %q, %v; want an empty state and an error containing %q", state, err, tt.wantError)
				}
				return
			}
			if state != tt.wantState || err != nil {
				t.Fatalf("processState = %q, %v; want %q and no error", state, err, tt.wantState)
			}
			waitState(t, tt.name, pid, tt.wantPrefix)
		})
	}
	t.Run("missing executable", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if state, err := processState(t.Context(), pid); state != "" || !errors.Is(err, exec.ErrNotFound) {
			t.Fatalf("processState = %q, %v; want an empty state and exec.ErrNotFound", state, err)
		}
	})
	t.Run("canceled context", func(t *testing.T) {
		installPSFixture(t, "exit 1")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if state, err := processState(ctx, pid); state != "" || !errors.Is(err, context.Canceled) {
			t.Fatalf("processState = %q, %v; want an empty state and context.Canceled", state, err)
		}
	})
	t.Run("deadline during probe", func(t *testing.T) {
		installPSFixture(t, "exec /bin/sleep 5")
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
		defer cancel()
		if state, err := processState(ctx, pid); state != "" || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("processState = %q, %v; want an empty state and context.DeadlineExceeded", state, err)
		}
		if elapsed := time.Since(start); elapsed >= 3*time.Second {
			t.Fatalf("processState took %v after a 250ms deadline", elapsed)
		}
	})
}

// startWorker runs `sh -c "sleep 300 & echo $! $$; wait"` as an exec in the
// sandbox. The guest helper starts the shell in a process group of its own,
// so neither the shell nor the sleep process is in the helper's group. It
// returns the process IDs of the shell and of the sleep process.
func startWorker(t *testing.T, v vmruntime.VM) (shell, sleeper int) {
	t.Helper()
	return startWorkerCommand(t, v, "sleep 300 & echo $! $$; wait")
}

func startWorkerCommand(t *testing.T, v vmruntime.VM, script string) (shell, child int) {
	t.Helper()
	// The deadline only bounds a stream that delivers neither a terminal
	// event nor the PID line; awaitWorkerPIDs fails on ExecExited at once.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	client := guestclient.New(v.Dial)
	t.Cleanup(client.Close)
	execID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	s := client.Serve(ctx)
	t.Cleanup(func() { _ = s.CloseResponse() })
	req := &ownsandv1.ExecRequest{
		OrganizationId: "0192f4b6-7c3a-7def-8abc-0123456789ab",
		SandboxId:      v.SandboxID(),
		ExecId:         execID,
		Command:        []string{"sh", "-c", script},
		BindingSalt:    make([]byte, 32),
	}
	if err := s.Send(&ownsandv1.ServeRequest{Frame: datapath.MustNewFrame(1, v.SandboxID(), req)}); err != nil {
		t.Fatal(err)
	}
	shell, child, err = awaitWorkerPIDs(s.Receive)
	if err != nil {
		t.Fatal(err)
	}
	return shell, child
}

// awaitWorkerPIDs reads exec events from receive until stdout holds the
// newline-terminated line "<child> <shell>" that the worker script prints, and
// returns the shell PID and the child PID. The RPC stays open after the
// command ends, so it ends the wait as soon as the command reports ExecExited
// or ExecFailed, with the status and the stdout and stderr received so far.
// Without a terminal event, receive's own error (the stream deadline) ends it.
func awaitWorkerPIDs(receive func() (*ownsandv1.ServeResponse, error)) (shell, child int, err error) {
	var stdout, stderr strings.Builder
	for {
		resp, err := receive()
		if err != nil {
			return 0, 0, fmt.Errorf("exec stream: %w (stdout %q, stderr %q)", err, stdout.String(), stderr.String())
		}
		ev := resp.GetFrame().GetExecEvent()
		if f := ev.GetFailed(); f != nil {
			return 0, 0, fmt.Errorf("exec failed: %v (stdout %q, stderr %q)", f, stdout.String(), stderr.String())
		}
		if exited := ev.GetExited(); exited != nil {
			return 0, 0, fmt.Errorf("worker exited before it printed its PIDs: %s (stdout %q, stderr %q)",
				describeExecExit(exited), stdout.String(), stderr.String())
		}
		stdout.Write(ev.GetStdout().GetData())
		stderr.Write(ev.GetStderr().GetData())
		if fields := strings.Fields(stdout.String()); len(fields) == 2 && strings.HasSuffix(stdout.String(), "\n") {
			child, err = strconv.Atoi(fields[0])
			if err != nil {
				return 0, 0, fmt.Errorf("child PID %q: %w", fields[0], err)
			}
			shell, err = strconv.Atoi(fields[1])
			if err != nil {
				return 0, 0, fmt.Errorf("shell PID %q: %w", fields[1], err)
			}
			return shell, child, nil
		}
	}
}

// describeExecExit names how a command ended: its exit code or signal, and
// whether the exec timeout stopped it.
func describeExecExit(exited *ownsandv1.ExecExited) string {
	var how string
	switch exited.GetStatus().(type) {
	case *ownsandv1.ExecExited_Signal:
		how = fmt.Sprintf("signal %d", exited.GetSignal())
	default:
		how = fmt.Sprintf("exit code %d", exited.GetExitCode())
	}
	if exited.GetTimedOut() {
		how += " (exec timeout)"
	}
	return how
}

// longSandboxDir returns a sandbox directory whose path alone exceeds the
// 104-byte unix socket path limit of macOS, so that a socket inside it could
// not be bound there.
func longSandboxDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), strings.Repeat("d", maxTestSocketPath), "sb")
	if len(dir) <= maxTestSocketPath {
		t.Fatalf("sandbox directory %s is not longer than %d bytes", dir, maxTestSocketPath)
	}
	return dir
}

// maxTestSocketPath is the longest unix socket path that macOS accepts.
const maxTestSocketPath = 103

// shortTMPDIRRoot is the fixed short directory that holds the private TMPDIR
// of a test. It does not depend on the TMPDIR of the process: a TMPDIR that an
// earlier test (or an earlier pass of one test) set would nest the new
// directory inside the old one and make the socket path longer on every pass.
func shortTMPDIRRoot() string {
	if info, err := os.Stat("/tmp"); err == nil && info.IsDir() {
		return "/tmp"
	}
	return os.TempDir()
}

// privateShortTMPDIR creates a short private directory below a fixed short
// root, makes it the TMPDIR of the test and returns it. t.Setenv restores the
// previous TMPDIR when the test or subtest that calls it ends, and the
// directory is removed then. t.TempDir() is not used: it embeds the test name,
// which pushes the socket path (TMPDIR/osb-*/g.sock) over the 103-byte unix
// socket path limit of macOS. Not for parallel tests: t.Setenv forbids them.
func privateShortTMPDIR(t *testing.T) string {
	t.Helper()
	tmp, err := os.MkdirTemp(shortTMPDIRRoot(), "pt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	t.Setenv("TMPDIR", tmp)
	return tmp
}

// A repeated call in one test must not nest the private TMPDIR and must keep
// the socket path far below the limit (the margin covers the random suffixes
// that os.MkdirTemp and newSocket add, and a longer root such as a macOS
// /private/tmp).
func TestPrivateShortTMPDIRStaysShort(t *testing.T) {
	// Not parallel: privateShortTMPDIR sets TMPDIR.
	const margin = 20
	for pass := 0; pass < 3; pass++ {
		t.Run(strconv.Itoa(pass), func(t *testing.T) {
			first := privateShortTMPDIR(t)
			second := privateShortTMPDIR(t)
			if filepath.Dir(second) != filepath.Dir(first) {
				t.Errorf("second private TMPDIR %s is nested below %s's root %s", second, first, filepath.Dir(first))
			}
			// The longest socket path: a 10-digit MkdirTemp suffix for each
			// directory, as in "pt1234567890/osb-1234567890/g.sock".
			socket := filepath.Join(second, socketDirPrefix+"1234567890", "g.sock")
			if len(socket) > maxTestSocketPath-margin {
				t.Errorf("socket path %s has %d bytes; want at most %d", socket, len(socket), maxTestSocketPath-margin)
			}
		})
	}
}

func newRuntime(t *testing.T) *Runtime {
	t.Helper()
	rt, err := New(guestBinary, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	closeRuntimeOnCleanup(t, rt)
	return rt
}

// closeRuntimeOnCleanup closes rt when the test ends and then kills every
// helper that Close left alive.
//
// Close ends with an error, and leaves the helper alive and stopped, when the
// helper is not observed stopped (see stopHelper). Every helper writes to the
// stderr of the test binary, so one that outlives the test keeps the pipe of
// `go test` open: go test prints PASS and then waits the 1m WaitDelay before it
// reports "Test I/O incomplete" and fails the package. The sweep makes sure
// that no helper survives a test, and the error makes the test fail instead of
// leaving the leak to the next run.
func closeRuntimeOnCleanup(t *testing.T, rt *Runtime) {
	t.Helper()
	// Cleanups run last to first: register the sweep first so that it runs
	// after Close.
	t.Cleanup(func() {
		rt.mu.Lock()
		leftover := make([]*vm, 0, len(rt.vms))
		for _, v := range rt.vms {
			leftover = append(leftover, v)
		}
		rt.mu.Unlock()
		for _, v := range leftover {
			if v.hasExited() {
				continue
			}
			t.Errorf("helper of sandbox %s outlived Close; killing it", v.id)
			_ = v.helper.signal(sigKill)
			select {
			case <-v.exited:
			case <-time.After(10 * time.Second):
				t.Errorf("helper of sandbox %s did not exit after SIGKILL", v.id)
			}
		}
	})
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Errorf("close the runtime: %v", err)
		}
	})
}

// useStopSeams installs observe as the observation of the helper's state and
// wait as the wait for the helper to stop (see vm.observeStopped and
// vm.stopWait), and removes both when the test ends. The cleanup of the
// runtime stops the helper through the same fields, so a seam that stayed
// installed would make that stop wait for a helper that never reports stopped,
// give up with the helper stopped and alive, and leak it.
func useStopSeams(t *testing.T, h *vm, observe func(context.Context, int) (bool, error), wait time.Duration) {
	t.Helper()
	h.observeStopped, h.stopWait = observe, wait
	t.Cleanup(func() { h.observeStopped, h.stopWait = nil, 0 })
}

// TestRelativeGuestBinaryResolvesAgainstAgentDirectory checks that a relative
// helper path is validated and launched against the same base, although the
// helper starts with the sandbox root as its working directory.
func TestRelativeGuestBinaryResolvesAgainstAgentDirectory(t *testing.T) {
	data, err := os.ReadFile(guestBinary)
	if err != nil {
		t.Fatal(err)
	}
	agentDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(agentDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "bin", "ownsand-guest"), data, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(agentDir)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	if _, err := New(filepath.Join("bin", "missing-guest"), logger); err == nil {
		t.Fatal("New accepted a missing relative helper")
	}
	rt, err := New(filepath.Join("bin", "ownsand-guest"), logger)
	if err != nil {
		t.Fatal(err)
	}
	closeRuntimeOnCleanup(t, rt)
	v := createSandbox(t, rt)
	if err := rt.Delete(context.Background(), v.SandboxID()); err != nil {
		t.Fatal(err)
	}
}

func TestGuestBinaryTraversesSymlinkBeforeParent(t *testing.T) {
	agentDir := t.TempDir()
	t.Chdir(agentDir)
	for _, path := range []string{"lexical", "physical/nested"} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../physical/nested", "lexical/link"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("lexical/ownsand-guest", []byte("#!/bin/sh\nexit 42\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	const physicalHelper = "physical/ownsand-guest"
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	const relative = "lexical/link/../ownsand-guest"
	for _, tc := range []struct{ name, path string }{
		{name: "relative", path: relative},
		{name: "absolute", path: agentDir + "/" + relative},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Give the helper symlink a different target before construction
			// so the runtime must follow its updated target at launch.
			if err := os.Symlink("../lexical/ownsand-guest", physicalHelper); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(physicalHelper) })
			rt, err := New(tc.path, logger)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(physicalHelper); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(guestBinary, physicalHelper); err != nil {
				t.Fatal(err)
			}
			closeRuntimeOnCleanup(t, rt)
			createSandbox(t, rt)
		})
	}
}

func createSandbox(t *testing.T, rt *Runtime) vmruntime.VM {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	v, err := rt.Create(context.Background(), vmruntime.Spec{
		SandboxID: id,
		Dir:       longSandboxDir(t),
		GuestOS:   hostGuestOS,
		BaseImage: hostBaseImage,
	})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestLifecycleSignalsReachExecWorkers checks that pause, resume and delete
// of one sandbox stop, continue and kill the exec worker processes of that
// sandbox, which run in process groups of their own, and leave the worker of
// a second sandbox alone.
func TestLifecycleSignalsReachExecWorkers(t *testing.T) {
	rt := newRuntime(t)
	a := createSandbox(t, rt)
	b := createSandbox(t, rt)
	aShell, aSleep := startWorker(t, a)
	bShell, bSleep := startWorker(t, b)

	// The workers are not in the helper's process group; this is the
	// condition that the helper-group signal missed.
	helper, err := rt.lookup(a.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	aHelper := helper.helper.pid
	for _, pid := range []int{aShell, aSleep} {
		pgid, err := syscall.Getpgid(pid)
		if err != nil || pgid == aHelper {
			t.Fatalf("worker pid %d: process group %d, %v; want a group other than the helper group %d", pid, pgid, err, aHelper)
		}
	}
	running := func(what string, pids ...int) {
		t.Helper()
		for _, pid := range pids {
			waitState(t, what, pid, "S", "R")
		}
	}
	running("initial worker A", aShell, aSleep)
	running("initial worker B", bShell, bSleep)

	if err := rt.Pause(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{aShell, aSleep} {
		waitState(t, "paused worker A", pid, "T")
	}
	running("worker B while A is paused", bShell, bSleep)

	if err := rt.Resume(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	running("resumed worker A", aShell, aSleep)
	running("worker B after A resumed", bShell, bSleep)

	// Delete a paused sandbox: the workers must die although they are
	// stopped.
	if err := rt.Pause(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if err := rt.Delete(context.Background(), a.SandboxID()); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{aShell, aSleep} {
		// A killed process can stay a zombie until its adopter reaps it.
		waitState(t, "deleted worker A", pid, "")
	}
	running("worker B after A deleted", bShell, bSleep)

	if err := rt.Delete(context.Background(), b.SandboxID()); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{bShell, bSleep} {
		waitState(t, "deleted worker B", pid, "")
	}
}

// TestDeleteRunningSandboxKillsExecWorkers covers Delete without a prior
// pause.
func TestDeleteRunningSandboxKillsExecWorkers(t *testing.T) {
	rt := newRuntime(t)
	v := createSandbox(t, rt)
	shell, sleeper := startWorker(t, v)
	if err := rt.Delete(context.Background(), v.SandboxID()); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "deleted worker", pid, "")
	}
}

// TestDeleteNeverContinuesHelperBeforeKill checks the order of the signals
// that Delete sends to the helper of a running and of a paused sandbox: the
// helper is stopped and then killed, and never continued in between. A
// continued helper can handle a request that it received before the stop and
// start an exec worker after Delete enumerated the workers, and nothing kills
// that worker. The race is too short to hit reliably with a real exec, so the
// test asserts the order of the signals, and still checks that the workers
// that already run die.
func TestDeleteNeverContinuesHelperBeforeKill(t *testing.T) {
	for _, paused := range []bool{false, true} {
		name := "running"
		if paused {
			name = "paused"
		}
		t.Run(name, func(t *testing.T) {
			rt := newRuntime(t)
			m := createSandbox(t, rt)
			shell, sleeper := startWorker(t, m)
			h, err := rt.lookup(m.SandboxID())
			if err != nil {
				t.Fatal(err)
			}
			helperPID := h.helper.pid
			if paused {
				if err := rt.Pause(context.Background(), m); err != nil {
					t.Fatal(err)
				}
			}
			var signals []syscall.Signal
			h.onSignal = func(sig syscall.Signal) { signals = append(signals, sig) }
			if err := rt.Delete(context.Background(), m.SandboxID()); err != nil {
				t.Fatal(err)
			}
			if len(signals) == 0 || signals[len(signals)-1] != syscall.SIGKILL {
				t.Fatalf("signals to the helper during Delete = %v; want them to end with SIGKILL", signals)
			}
			for _, sig := range signals {
				if sig == syscall.SIGCONT {
					t.Fatalf("signals to the helper during Delete = %v; want no SIGCONT before the SIGKILL", signals)
				}
			}
			for _, pid := range []int{shell, sleeper, helperPID} {
				waitState(t, "process after Delete", pid, "")
			}
		})
	}
}

// TestPauseFailureContinuesHelper checks rollback and retry after a helper
// stop confirmation or worker enumeration fails.
func TestPauseFailureContinuesHelper(t *testing.T) {
	for _, stage := range []string{"helper stop", "worker enumeration"} {
		t.Run(stage, func(t *testing.T) {
			rt := newRuntime(t)
			v := createSandbox(t, rt)
			shell, sleeper := startWorker(t, v)
			helper, err := rt.lookup(v.SandboxID())
			if err != nil {
				t.Fatal(err)
			}
			helperPID := helper.helper.pid

			if stage == "helper stop" {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				useStopSeams(t, helper, func(probeCtx context.Context, _ int) (bool, error) {
					cancel()
					<-probeCtx.Done()
					return true, nil
				}, 0)
				err = rt.Pause(ctx, v)
				useStopSeams(t, helper, nil, 0)
				if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "processrt: wait for the helper of sandbox "+v.SandboxID()+" to stop:") {
					t.Fatalf("Pause = %v; want a helper stop error wrapping context.Canceled", err)
				}
			} else {
				listErr := errors.New("worker enumeration failed")
				helper.listProcesses = func(context.Context) ([]process, error) { return nil, listErr }
				err = rt.Pause(context.Background(), v)
				helper.listProcesses = nil
				if !errors.Is(err, listErr) || !strings.HasPrefix(err.Error(), "processrt: list exec process groups of sandbox "+v.SandboxID()+":") {
					t.Fatalf("Pause = %v; want a worker enumeration error wrapping %v", err, listErr)
				}
			}
			waitState(t, "helper after the failed Pause", helperPID, "S", "R")
			for _, pid := range []int{shell, sleeper} {
				waitState(t, "worker after the failed Pause", pid, "S", "R")
			}

			if err := rt.Pause(context.Background(), v); err != nil {
				t.Fatal(err)
			}
			waitState(t, "helper after the second Pause", helperPID, "T")
			for _, pid := range []int{shell, sleeper} {
				waitState(t, "worker after the second Pause", pid, "T")
			}
			if err := rt.Resume(context.Background(), v); err != nil {
				t.Fatal(err)
			}
			waitState(t, "helper after Resume", helperPID, "S", "R")
			for _, pid := range []int{shell, sleeper} {
				waitState(t, "worker after Resume", pid, "S", "R")
			}
		})
	}
}

// TestResumeFailureKeepsSandboxStopped checks that a Resume that fails while
// it lists the exec process groups with a canceled context leaves the helper
// and the workers stopped. The sandbox manager
// keeps the sandbox in the paused state when Resume fails, so a helper that
// ran again would be recorded as paused, and its exec timeouts could kill the
// stopped workers. A retry of Resume must continue the whole sandbox.
func TestResumeFailureKeepsSandboxStopped(t *testing.T) {
	rt := newRuntime(t)
	v := createSandbox(t, rt)
	shell, sleeper := startWorker(t, v)
	helper, err := rt.lookup(v.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	helperPID := helper.helper.pid

	if err := rt.Pause(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := rt.Resume(canceled, v); err == nil {
		t.Fatal("Resume with a canceled context succeeded; want an error")
	}
	waitState(t, "helper after the failed Resume", helperPID, "T")
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after the failed Resume", pid, "T")
	}

	// The retry continues the helper and the workers.
	if err := rt.Resume(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	waitState(t, "helper after the retried Resume", helperPID, "S", "R")
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after the retried Resume", pid, "S", "R")
	}
}

func TestParseProcStatState(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
		want byte
	}{
		{"running", "42 (ownsand-guest) S 1 42 42 0 -1", 'S'},
		{"stopped", "42 (ownsand-guest) T 1 42 42 0 -1\n", 'T'},
		{"name with spaces and parentheses", "42 (a b) T) T 1 42", 'T'},
		{"zombie", "42 (x) Z 1 42", 'Z'},
	} {
		got, err := parseProcStatState([]byte(tc.data))
		if err != nil || got != tc.want {
			t.Errorf("%s: parseProcStatState = %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "42 x S 1", "42 (x)", "42 (x) ST 1"} {
		if _, err := parseProcStatState([]byte(bad)); err == nil {
			t.Errorf("parseProcStatState(%q) succeeded; want an error", bad)
		}
	}
}

func TestStateIsStopped(t *testing.T) {
	for _, state := range []byte("TtZXx") {
		if !stateIsStopped(state) {
			t.Errorf("stateIsStopped(%q) = false; want true", state)
		}
	}
	for _, state := range []byte("SRDIW") {
		if stateIsStopped(state) {
			t.Errorf("stateIsStopped(%q) = true; want false", state)
		}
	}
}

func TestPSStopped(t *testing.T) {
	tests := []struct {
		name    string
		script  string
		stopped bool
		wantErr bool
	}{
		{name: "absent", script: "exit 1", stopped: true},
		{name: "stopped", script: "printf ' T+\n'", stopped: true},
		{name: "dead", script: "printf 'Z\n'", stopped: true},
		{name: "running", script: "printf 'R\n'"},
		{name: "exit 2", script: "exit 2", wantErr: true},
		{name: "terminated", script: "kill -KILL $$", wantErr: true},
		{name: "diagnostic", script: "printf 'cannot read process state\n' >&2; exit 1", wantErr: true},
		{name: "exit 1 with state", script: "printf 'T\n'; exit 1", wantErr: true},
		{name: "empty success", script: "exit 0", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			installPSFixture(t, tt.script)
			stopped, err := psStopped(context.Background(), os.Getpid())
			if stopped != tt.stopped || (err != nil) != tt.wantErr {
				t.Fatalf("psStopped = %v, %v; want stopped=%v, error=%v", stopped, err, tt.stopped, tt.wantErr)
			}
		})
	}
	t.Run("missing executable", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if stopped, err := psStopped(context.Background(), os.Getpid()); stopped || !errors.Is(err, exec.ErrNotFound) {
			t.Fatalf("psStopped = %v, %v; want false, exec.ErrNotFound", stopped, err)
		}
	})
	t.Run("canceled context", func(t *testing.T) {
		installPSFixture(t, "exit 1")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if stopped, err := psStopped(ctx, os.Getpid()); stopped || !errors.Is(err, context.Canceled) {
			t.Fatalf("psStopped = %v, %v; want false, context.Canceled", stopped, err)
		}
	})
}

func TestPSStoppedDeadlineRetainsCompletedFailure(t *testing.T) {
	installPSFixture(t, "exit 2")
	out, probeErr := exec.Command("ps").Output()
	// Model the deadline firing after ps exits but before its result is checked.
	stopped, err := psStoppedResult(out, probeErr, context.DeadlineExceeded)
	var exitErr *exec.ExitError
	if stopped || !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("probe result = %v, %v; want false and ps exit 2", stopped, err)
	}
}

// pipeHoldingPSScript returns a fake ps script that prints a plausible result
// and exits successfully while a background child keeps the inherited stdout
// pipe open until the test cleanup kills it.
func pipeHoldingPSScript(t *testing.T) string {
	t.Helper()
	return "printf '%s\\n' \"$PSFIXTURE_OUTPUT\"\n" + newPipeHolder(t).startScript()
}

// TestPSStoppedBoundsOutputWait checks that a descendant of ps that holds the
// output pipe cannot block the probe past psWaitDelay, and that the incomplete
// probe is an error, never a stopped observation.
func TestPSStoppedBoundsOutputWait(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv changes PATH.
	installPSFixture(t, pipeHoldingPSScript(t))
	t.Setenv("PSFIXTURE_OUTPUT", "T")
	start := time.Now()
	stopped, err := psStopped(context.Background(), os.Getpid())
	if elapsed := time.Since(start); elapsed >= 3*time.Second {
		t.Fatalf("psStopped blocked for %v; want about psWaitDelay (%v)", elapsed, psWaitDelay)
	}
	if stopped || !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("psStopped = %v, %v; want false, exec.ErrWaitDelay", stopped, err)
	}
}

func TestPSStoppedResultTreatsWaitDelayAsIncomplete(t *testing.T) {
	t.Parallel()
	stopped, err := psStoppedResult([]byte("T\n"), exec.ErrWaitDelay, nil)
	if stopped || !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("psStoppedResult = %v, %v; want false, exec.ErrWaitDelay", stopped, err)
	}
}

func installPSFixture(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// TestHelperStoppedObservesRealHelper checks the observation of a real helper
// process through both the /proc reader and the `ps` reader: a running helper
// is not stopped, a SIGSTOP stops it, a SIGCONT runs it again, and a reaped
// process counts as stopped. On macOS only the `ps` reader runs.
func TestHelperStoppedObservesRealHelper(t *testing.T) {
	rt := newRuntime(t)
	m := createSandbox(t, rt)
	h, err := rt.lookup(m.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	pid := h.helper.pid
	readers := map[string]func() (bool, error){
		"ps": func() (bool, error) { return psStopped(context.Background(), pid) },
	}
	if runtime.GOOS == "linux" {
		readers["proc"] = func() (bool, error) { return procThreadsStopped(context.Background(), pid) }
		readers["processStopped"] = func() (bool, error) { return processStopped(context.Background(), pid) }
	}
	wait := func(name string, want bool, read func() (bool, error)) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			got, err := read()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if got == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: stopped = %v; want %v", name, got, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	for name, read := range readers {
		wait(name+" running helper", false, read)
	}
	if err := h.signalHelper(sigStop); err != nil {
		t.Fatal(err)
	}
	for name, read := range readers {
		wait(name+" stopped helper", true, read)
	}
	if err := h.signalHelper(sigCont); err != nil {
		t.Fatal(err)
	}
	for name, read := range readers {
		wait(name+" continued helper", false, read)
	}
	if err := rt.Delete(context.Background(), m.SandboxID()); err != nil {
		t.Fatal(err)
	}
	for name, read := range readers {
		wait(name+" deleted helper", true, read)
	}
}

// TestPauseEnumeratesOnlyAfterHelperIsObservedStopped checks that the workers
// keep running during pending helper observations and that Pause lists them
// only after the observer confirms the helper has stopped.
func TestPauseEnumeratesOnlyAfterHelperIsObservedStopped(t *testing.T) {
	rt := newRuntime(t)
	m := createSandbox(t, rt)
	shell, sleeper := startWorker(t, m)
	h, err := rt.lookup(m.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	const pendingObservations = 4
	var observations, firstStoppedAt int
	observe := func(ctx context.Context, pid int) (bool, error) {
		observations++
		var stopped bool
		var err error
		if observations > pendingObservations {
			stopped, err = processStopped(ctx, pid)
			if stopped && err == nil {
				if firstStoppedAt == 0 {
					firstStoppedAt = observations
				}
				return true, nil
			}
		}
		for _, workerPID := range []int{shell, sleeper} {
			state, err := processState(ctx, workerPID)
			if err != nil {
				t.Errorf("worker %d before the helper was observed stopped (call %d): probe failed: %v", workerPID, observations, err)
			} else if strings.HasPrefix(state, "T") {
				t.Errorf("worker %d stopped (state %q) before the helper was observed stopped (call %d)", workerPID, state, observations)
			}
		}
		return stopped, err
	}
	useStopSeams(t, h, observe, 0)
	var listedWorkers bool
	h.listProcesses = func(ctx context.Context) ([]process, error) {
		listedWorkers = true
		if firstStoppedAt == 0 {
			t.Errorf("worker enumeration started before helper stop confirmation (after %d observations)", observations)
		}
		return listProcesses(ctx)
	}
	t.Cleanup(func() { h.listProcesses = nil })
	if err := rt.Pause(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if observations < pendingObservations+1 {
		t.Errorf("observations of the helper = %d; want at least %d", observations, pendingObservations+1)
	}
	if firstStoppedAt == 0 {
		t.Error("Pause returned without observing the helper stop")
	}
	if !listedWorkers {
		t.Error("Pause returned without enumerating workers")
	}
	for _, pid := range []int{h.helper.pid, shell, sleeper} {
		waitState(t, "process after Pause", pid, "T")
	}
	h.listProcesses = nil
	useStopSeams(t, h, nil, 0)
	if err := rt.Resume(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	waitState(t, "worker after Resume", shell, "S", "R")
}

// observeLateStop returns a stopped state after the wait context expires.
func observeLateStop(ctx context.Context, _ int) (bool, error) {
	if _, ok := ctx.Deadline(); ok {
		<-ctx.Done()
	}
	return true, nil
}

// TestPauseRollsBackWhenHelperDoesNotStop checks that Pause rejects a late
// stopped state, leaves the workers running, and continues the helper.
func TestPauseRollsBackWhenHelperDoesNotStop(t *testing.T) {
	rt := newRuntime(t)
	m := createSandbox(t, rt)
	shell, sleeper := startWorker(t, m)
	h, err := rt.lookup(m.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	helperPID := h.helper.pid
	var signals []syscall.Signal
	h.onSignal = func(sig syscall.Signal) { signals = append(signals, sig) }
	useStopSeams(t, h, observeLateStop, 100*time.Millisecond)

	err = rt.Pause(context.Background(), m)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "did not stop") {
		t.Fatalf("Pause = %v; want a did-not-stop error", err)
	}
	if want := []syscall.Signal{syscall.SIGSTOP, syscall.SIGCONT}; !reflect.DeepEqual(signals, want) {
		t.Errorf("signals to the helper = %v; want %v", signals, want)
	}
	waitState(t, "helper after the failed Pause", helperPID, "S", "R")
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after the failed Pause", pid, "S", "R")
	}

	// A later Pause works once the helper is observed stopped.
	useStopSeams(t, h, nil, 0)
	if err := rt.Pause(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{helperPID, shell, sleeper} {
		waitState(t, "process after the second Pause", pid, "T")
	}
}

// TestDeleteFailsWhenHelperDoesNotStop checks that a late stopped state leaves
// the sandbox tracked and its processes alive, so Delete can retry.
func TestDeleteFailsWhenHelperDoesNotStop(t *testing.T) {
	rt := newRuntime(t)
	m := createSandbox(t, rt)
	shell, sleeper := startWorker(t, m)
	h, err := rt.lookup(m.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	helperPID := h.helper.pid
	var signals []syscall.Signal
	h.onSignal = func(sig syscall.Signal) { signals = append(signals, sig) }
	useStopSeams(t, h, observeLateStop, 100*time.Millisecond)

	err = rt.Delete(context.Background(), m.SandboxID())
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "did not stop") {
		t.Fatalf("Delete = %v; want a did-not-stop error", err)
	}
	if len(signals) == 0 || signals[0] != syscall.SIGSTOP {
		t.Fatalf("signals to the helper = %v; want SIGSTOP first", signals)
	}
	for _, sig := range signals {
		switch sig {
		case syscall.SIGKILL:
			t.Fatalf("signals to the helper = %v; want no SIGKILL while the helper is not observed stopped", signals)
		case syscall.SIGCONT:
			t.Fatalf("signals to the helper = %v; want no SIGCONT: the failed Delete keeps the helper stopped for the retry", signals)
		}
	}
	// The helper stays stopped until the retry, as the signals show.
	waitState(t, "helper after the failed Delete", helperPID, "T")
	if _, err := rt.lookup(m.SandboxID()); err != nil {
		t.Fatalf("sandbox after the failed Delete: %v; want it tracked", err)
	}
	if _, err := os.Stat(h.dir); err != nil {
		t.Errorf("sandbox directory after the failed Delete: %v; want it kept", err)
	}
	if h.hasExited() {
		t.Fatal("the helper died although it was not observed stopped")
	}
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after the failed Delete", pid, "S", "R")
	}

	useStopSeams(t, h, nil, 0)
	if err := rt.Delete(context.Background(), m.SandboxID()); err != nil {
		t.Fatalf("retried Delete: %v", err)
	}
	for _, pid := range []int{shell, sleeper, helperPID} {
		waitState(t, "process after the retried Delete", pid, "")
	}
	if _, err := rt.lookup(m.SandboxID()); err == nil {
		t.Error("sandbox is still tracked after the retried Delete")
	}
}

// TestLifecycleEnumeratesOnlyAfterHelperPSStopped uses the real helper and
// exec workers. The observer runs psStopped on Linux as well as on macOS.
func TestLifecycleEnumeratesOnlyAfterHelperPSStopped(t *testing.T) {
	operations := []struct {
		name string
		run  func(*Runtime, vmruntime.VM) error
	}{
		{name: "Pause", run: func(rt *Runtime, m vmruntime.VM) error { return rt.Pause(context.Background(), m) }},
		{name: "Delete", run: func(rt *Runtime, m vmruntime.VM) error { return rt.Delete(context.Background(), m.SandboxID()) }},
	}
	for _, op := range operations {
		for _, failure := range []string{"persistent", "transient", "deadline"} {
			t.Run(op.name+"/"+failure, func(t *testing.T) {
				rt := newRuntime(t)
				m := createSandbox(t, rt)
				shell, sleeper := startWorker(t, m)
				h, err := rt.lookup(m.SandboxID())
				if err != nil {
					t.Fatal(err)
				}
				realPS, err := exec.LookPath("ps")
				if err != nil {
					t.Fatal(err)
				}
				oldPath := os.Getenv("PATH")
				failed := filepath.Join(t.TempDir(), "failed")
				t.Setenv("PROCESSRT_TEST_PS", realPS)
				t.Setenv("PROCESSRT_TEST_PS_FAILURE", failure)
				t.Setenv("PROCESSRT_TEST_PS_FAILED", failed)
				installPSFixture(t, `
if [ "$1" = "-A" ]; then
    exec "$PROCESSRT_TEST_PS" "$@"
elif [ "$PROCESSRT_TEST_PS_FAILURE" = "deadline" ]; then
    printf '%s\n' "$$" > "$PROCESSRT_TEST_PS_FAILED" || exit 3
    exec /bin/sleep 30
elif [ "$PROCESSRT_TEST_PS_FAILURE" = "persistent" ]; then
    exit 2
elif [ ! -e "$PROCESSRT_TEST_PS_FAILED" ]; then
    touch "$PROCESSRT_TEST_PS_FAILED" || exit 3
    exit 2
fi
exec "$PROCESSRT_TEST_PS" "$@"
`)
				observations := 0
				observedStopped := false
				listings := 0
				h.listProcesses = func(ctx context.Context) ([]process, error) {
					listings++
					return listProcesses(ctx)
				}
				var probeErr error
				wait := 500 * time.Millisecond
				if failure == "transient" {
					wait = 0 // Use the real timeout while waiting for the stop signal to take effect.
				}
				useStopSeams(t, h, func(ctx context.Context, pid int) (bool, error) {
					if listings != 0 {
						t.Fatalf("process table was read before the helper stop was confirmed")
					}
					stopped, err := psStopped(ctx, pid)
					probeErr = err
					observations++
					if observations == 1 && failure != "deadline" {
						var exitErr *exec.ExitError
						if stopped || !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
							t.Errorf("first observation = %v, %v; want false and ps exit 2", stopped, err)
						}
					}
					observedStopped = stopped && err == nil
					return stopped, err
				}, wait)

				start := time.Now()
				err = op.run(rt, m)
				elapsed := time.Since(start)
				t.Setenv("PATH", oldPath)
				if failure != "transient" {
					if failure == "deadline" {
						if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "ps:") || !errors.Is(probeErr, context.DeadlineExceeded) || observations != 1 || elapsed >= psTimeout/2 {
							t.Fatalf("%s = %v, last probe = %v, probes = %d, elapsed = %s; want one probe canceled by the %s wait", op.name, err, probeErr, observations, elapsed, wait)
						}
						data, readErr := os.ReadFile(failed)
						pid, pidErr := strconv.Atoi(strings.TrimSpace(string(data)))
						if readErr != nil || pidErr != nil || pid <= 0 {
							t.Fatalf("read ps fixture PID: %q, %v, %v", data, readErr, pidErr)
						}
						if killErr := syscall.Kill(pid, 0); !errors.Is(killErr, syscall.ESRCH) {
							t.Fatalf("ps fixture status = %v; want the canceled process reaped", killErr)
						}
					} else {
						var exitErr *exec.ExitError
						if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
							t.Fatalf("%s = %v; want both context.DeadlineExceeded and ps exit 2", op.name, err)
						}
					}
					if listings != 0 {
						t.Fatal("process table was read after helper stop confirmation failed")
					}
					if _, err := rt.lookup(m.SandboxID()); err != nil {
						t.Fatalf("sandbox after failed %s: %v", op.name, err)
					}
					mustExist(t, h.dir)
					if h.hasExited() {
						t.Fatal("the helper exited while the stop probe was failing")
					}
					if op.name == "Pause" {
						waitState(t, "helper after failed Pause", h.helper.pid, "S", "R")
					}
					for _, pid := range []int{shell, sleeper} {
						waitState(t, "worker after failed "+op.name, pid, "S", "R")
					}
					useStopSeams(t, h, nil, 0)
					if err := op.run(rt, m); err != nil {
						t.Fatalf("retried %s: %v", op.name, err)
					}
					return
				}

				if err != nil {
					t.Fatal(err)
				}
				if observations < 2 || !observedStopped || listings == 0 {
					t.Fatalf("%s did not confirm the helper stop and list workers after the failed probe", op.name)
				}
			})
		}
	}
}

// sharedStopDeadlineWindow is the stop budget in
// TestWaitHelperStoppedSharesDeadline. The subtests run on the fake clock of
// a synctest bubble, so the window costs no real time and no pause of the
// test between the two probes can move the deadline.
const sharedStopDeadlineWindow = 2 * time.Second

func TestWaitHelperStoppedSharesDeadline(t *testing.T) {
	t.Run("local", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			// The local wait budget is the earlier bound: the caller has no
			// deadline.
			testSharedHelperStopDeadline(t, context.Background(), sharedStopDeadlineWindow, sharedStopDeadlineWindow)
		})
	})
	t.Run("caller", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			// The caller deadline is the earlier bound, so the probes share it
			// and not the later local wait budget. The context is created inside
			// the bubble to use its fake clock.
			ctx, cancel := context.WithTimeout(context.Background(), sharedStopDeadlineWindow)
			defer cancel()
			testSharedHelperStopDeadline(t, ctx, 5*sharedStopDeadlineWindow, sharedStopDeadlineWindow)
		})
	})
}

func TestWaitHelperStoppedReportsPSFailureAtCallerDeadline(t *testing.T) {
	installPSFixture(t, "exit 2")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	h := &vm{helper: helperProcess{pid: os.Getpid()}, observeStopped: psStopped}
	err := h.waitHelperStopped(ctx)
	var exitErr *exec.ExitError
	if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("wait = %v; want both context.DeadlineExceeded and ps exit 2", err)
	}
}

// testSharedHelperStopDeadline runs in a synctest bubble. wait is the local
// stop budget and want is the budget of the earlier bound, so the probes must
// share the absolute deadline that is want after the start of the bubble.
func testSharedHelperStopDeadline(t *testing.T, ctx context.Context, wait, want time.Duration) {
	t.Helper()
	wantDeadline := time.Now().Add(want)
	var deadlines []time.Time
	var probeErr error
	h := &vm{helper: helperProcess{pid: 1}}
	useStopSeams(t, h, func(probeCtx context.Context, _ int) (bool, error) {
		deadline, ok := probeCtx.Deadline()
		if !ok {
			t.Fatal("probe has no stop deadline")
		}
		deadlines = append(deadlines, deadline)
		if len(deadlines) == 1 {
			return false, nil
		}
		<-probeCtx.Done()
		probeErr = probeCtx.Err()
		return false, probeErr
	}, wait)
	err := h.waitHelperStopped(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait = %v; want context.DeadlineExceeded", err)
	}
	if !errors.Is(probeErr, context.DeadlineExceeded) {
		t.Errorf("second probe = %v; want context.DeadlineExceeded", probeErr)
	}
	if len(deadlines) != 2 || !deadlines[0].Equal(deadlines[1]) {
		t.Fatalf("probe deadlines = %v; want two probes with the same deadline", deadlines)
	}
	if !deadlines[0].Equal(wantDeadline) {
		t.Errorf("probe deadline = %s; want %s", deadlines[0], wantDeadline)
	}
}

// TestWaitHelperStoppedExitedHelper checks that a reaped helper counts as
// stopped without any observation, because the observation would address a
// process ID that another process can hold.
func TestWaitHelperStoppedExitedHelper(t *testing.T) {
	rt := newRuntime(t)
	m := createSandbox(t, rt)
	h := killHelperAndWait(t, rt, m)
	useStopSeams(t, h, func(context.Context, int) (bool, error) {
		t.Error("observed a reaped helper")
		return false, nil
	}, 0)
	start := time.Now()
	if err := h.waitHelperStopped(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("wait for a reaped helper took %s; want it to return at once", elapsed)
	}
}

// TestWaitHelperStoppedEndsWhenHelperExitsDuringWait checks that a helper
// that exits while the runtime waits for its stop ends the wait without an
// error.
func TestWaitHelperStoppedEndsWhenHelperExitsDuringWait(t *testing.T) {
	rt := newRuntime(t)
	m := createSandbox(t, rt)
	h, err := rt.lookup(m.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	// Kill the helper once, from the first observation: the helper cannot be
	// reaped before it was killed, so the process ID is still its own.
	var kill sync.Once
	useStopSeams(t, h, func(context.Context, int) (bool, error) {
		kill.Do(func() { go func() { _ = syscall.Kill(h.helper.pid, syscall.SIGKILL) }() })
		return false, nil
	}, 10*time.Second)
	if err := h.waitHelperStopped(context.Background()); err != nil {
		t.Fatalf("wait for a helper that exits: %v", err)
	}
	if !h.hasExited() {
		t.Error("wait ended before the helper exited")
	}
}

// TestPauseFailsWhenHelperExitsDuringStopWait checks that Pause rejects a
// helper that was reaped after the runtime accepted the SIGSTOP and before it
// confirmed the stop. The wait counts a reaped helper as stopped for Delete,
// but a pause of a dead helper must fail without a rollback that reports an
// uncertain state.
func TestPauseFailsWhenHelperExitsDuringStopWait(t *testing.T) {
	rt := newRuntime(t)
	m := createSandbox(t, rt)
	h, err := rt.lookup(m.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	var kill sync.Once
	useStopSeams(t, h, func(context.Context, int) (bool, error) {
		kill.Do(func() { go func() { _ = syscall.Kill(h.helper.pid, syscall.SIGKILL) }() })
		return false, nil
	}, 10*time.Second)

	err = rt.Pause(context.Background(), m)
	if !errors.Is(err, errHelperExited) {
		t.Fatalf("Pause of a helper that exited during the stop wait = %v; want errHelperExited", err)
	}
	if errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Errorf("Pause = %v; want no uncertain state for a dead helper", err)
	}
	// Delete of a reaped helper still cleans up.
	if err := rt.Delete(context.Background(), m.SandboxID()); err != nil {
		t.Fatalf("Delete of the reaped helper: %v", err)
	}
}

// TestWaitHelperStoppedReportsObservationError checks that an observation
// that keeps failing ends in a timeout error that names the cause, and that a
// canceled context ends the wait at once.
func TestWaitHelperStoppedReportsObservationError(t *testing.T) {
	rt := newRuntime(t)
	m := createSandbox(t, rt)
	h, err := rt.lookup(m.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("ps is broken")
	observations := 0
	useStopSeams(t, h, func(context.Context, int) (bool, error) {
		observations++
		if observations == 1 {
			return false, cause
		}
		return false, nil
	}, 100*time.Millisecond)
	if err := h.waitHelperStopped(context.Background()); !errors.Is(err, cause) {
		t.Errorf("wait with a failing observation = %v; want it to wrap %v", err, cause)
	}
	if observations < 2 {
		t.Fatalf("observations = %d; want a running observation after the probe error", observations)
	}

	useStopSeams(t, h, func(context.Context, int) (bool, error) {
		t.Error("started a probe after caller cancellation")
		return true, nil
	}, 10*time.Second)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := h.waitHelperStopped(canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("wait with a canceled context = %v; want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("wait with a canceled context took %s; want it to return at once", elapsed)
	}
}

// killHelperAndWait kills the helper of v by its positive process ID, so that
// only the helper dies, and waits until the runtime has reaped it. It returns
// the helper.
func killHelperAndWait(t *testing.T, rt *Runtime, v vmruntime.VM) *vm {
	t.Helper()
	h, err := rt.lookup(v.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(h.helper.pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case <-v.Exited():
	case <-time.After(10 * time.Second):
		t.Fatal("the helper did not exit")
	}
	return h
}

// bystanderAsReusedGroup starts an unrelated process that leads a process
// group of its own and makes h address that group, as if the operating system
// gave the process ID of the reaped helper to it. It returns the bystander's
// process ID. A signal that the runtime still sends to the helper's group
// reaches the bystander.
func bystanderAsReusedGroup(t *testing.T, h *vm) int {
	t.Helper()
	cmd := exec.Command("sleep", "300")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	h.helper = helperProcess{
		pid:    cmd.Process.Pid,
		signal: func(sig syscall.Signal) error { return syscall.Kill(-cmd.Process.Pid, sig) },
	}
	waitState(t, "bystander", cmd.Process.Pid, "S", "R")
	return cmd.Process.Pid
}

// TestExitedHelperReceivesNoSignal checks that Pause, Resume and Delete send no
// signal to the process group of a helper that was reaped, because the
// operating system may have given that process ID to another process group,
// and that they report the exited helper instead of a raw ESRCH.
func TestExitedHelperReceivesNoSignal(t *testing.T) {
	rt := newRuntime(t)
	v := createSandbox(t, rt)
	h := killHelperAndWait(t, rt, v)
	bystander := bystanderAsReusedGroup(t, h)

	for name, call := range map[string]func() error{
		"Pause":  func() error { return rt.Pause(context.Background(), v) },
		"Resume": func() error { return rt.Resume(context.Background(), v) },
	} {
		err := call()
		if !errors.Is(err, errHelperExited) {
			t.Errorf("%s after the helper exited = %v; want errHelperExited", name, err)
		}
		var errno syscall.Errno
		if errors.As(err, &errno) {
			t.Errorf("%s after the helper exited = %v; want no syscall error", name, err)
		}
		waitState(t, "bystander after "+name, bystander, "S", "R")
	}

	start := time.Now()
	if err := rt.Delete(context.Background(), v.SandboxID()); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Delete of an exited helper took %v; want no wait for the helper", d)
	}
	waitState(t, "bystander after Delete", bystander, "S", "R")
	if _, err := os.Stat(h.dir); !os.IsNotExist(err) {
		t.Errorf("sandbox directory after Delete: %v; want it removed", err)
	}
	if h.socketDir != "" {
		mustNotExist(t, h.socketDir)
	}
	if _, err := rt.lookup(v.SandboxID()); err == nil {
		t.Error("sandbox is still tracked after Delete")
	}
}

// TestDeleteWithCanceledContextKillsWorkers checks that a Delete whose caller
// context is already canceled still kills the exec workers: the process
// listing that finds them must not use the canceled context, because the
// workers would lose their only handle when the helper dies.
func TestDeleteWithCanceledContextKillsWorkers(t *testing.T) {
	rt := newRuntime(t)
	v := createSandbox(t, rt)
	shell, sleeper := startWorker(t, v)
	h, err := rt.lookup(v.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	helperPID := h.helper.pid

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := rt.Delete(canceled, v.SandboxID()); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after Delete with a canceled context", pid, "")
	}
	waitState(t, "helper after Delete with a canceled context", helperPID, "")
	if _, err := os.Stat(h.dir); !os.IsNotExist(err) {
		t.Errorf("sandbox directory after Delete: %v; want it removed", err)
	}
}

// TestDeleteRetryAfterListingFailure checks that a Delete that cannot list the
// exec workers returns an error, keeps the sandbox tracked, leaves the helper
// alive, and that a retry kills the workers and the helper.
func TestDeleteRetryAfterListingFailure(t *testing.T) {
	rt := newRuntime(t)
	v := createSandbox(t, rt)
	shell, sleeper := startWorker(t, v)
	h, err := rt.lookup(v.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	helperPID := h.helper.pid

	listErr := errors.New("worker enumeration failed")
	h.listProcesses = func(context.Context) ([]process, error) { return nil, listErr }
	err = rt.Delete(context.Background(), v.SandboxID())
	h.listProcesses = nil
	if !errors.Is(err, listErr) {
		t.Fatalf("Delete = %v; want an error wrapping %v", err, listErr)
	}
	if _, err := rt.lookup(v.SandboxID()); err != nil {
		t.Fatalf("sandbox after the failed Delete: %v; want it tracked", err)
	}
	if h.hasExited() {
		t.Fatal("the helper died although the workers were not found")
	}
	// The failed Delete stopped the helper before it listed the workers and
	// must not resume it, so the retry starts from a stopped helper.
	waitState(t, "helper after the failed Delete", helperPID, "T")
	if stopped, err := psStopped(context.Background(), helperPID); err != nil || !stopped {
		t.Fatalf("psStopped(helper) after the failed Delete = %v, %v; want true, nil", stopped, err)
	}
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after the failed Delete", pid, "S", "R", "T")
	}

	if err := rt.Delete(context.Background(), v.SandboxID()); err != nil {
		t.Fatalf("retried Delete: %v", err)
	}
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after the retried Delete", pid, "")
	}
	waitState(t, "helper after the retried Delete", helperPID, "")
	if _, err := rt.lookup(v.SandboxID()); err == nil {
		t.Error("sandbox is still tracked after the retried Delete")
	}
}

// TestDeleteKillsWorkersWithUnreadableGroupMember checks that a Delete whose
// listing has an unreadable live member in a discovered worker group still
// kills the discovered groups before it reports the error. The helper stays
// stopped and tracked, and a retry with a readable listing completes.
func TestDeleteKillsWorkersWithUnreadableGroupMember(t *testing.T) {
	rt := newRuntime(t)
	v := createSandbox(t, rt)
	shell, sleeper := startWorker(t, v)
	h, err := rt.lookup(v.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	helperPID := h.helper.pid

	// The sleep process is a live member of the shell's group, but its
	// listing entry is unreadable.
	h.listProcesses = func(ctx context.Context) ([]process, error) {
		procs, err := listProcesses(ctx)
		if err != nil {
			return nil, err
		}
		kept := procs[:0]
		for _, p := range procs {
			if p.pid != sleeper {
				kept = append(kept, p)
			}
		}
		return append(kept, process{pid: sleeper, ppid: -1, pgid: -1, unreadable: true}), nil
	}
	err = rt.Delete(context.Background(), v.SandboxID())
	h.listProcesses = nil
	if err == nil {
		t.Fatal("Delete succeeded although a tracked worker is unreadable; want the confirmation error")
	}
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after the failed Delete", pid, "")
	}
	if _, err := rt.lookup(v.SandboxID()); err != nil {
		t.Fatalf("sandbox after the failed Delete: %v; want it tracked", err)
	}
	if h.hasExited() {
		t.Fatal("the helper died although Delete reported an error")
	}

	if err := rt.Delete(context.Background(), v.SandboxID()); err != nil {
		t.Fatalf("retried Delete: %v", err)
	}
	waitState(t, "helper after the retried Delete", helperPID, "")
	if _, err := rt.lookup(v.SandboxID()); err == nil {
		t.Error("sandbox is still tracked after the retried Delete")
	}
}

// silentHelperScript is a test-owned stand-in for the guest binary. It records
// its PID in the file that $SILENT_HELPER_PID_FILE names and then waits
// without ever listening on the socket, so the runtime's readiness wait runs
// until its context ends.
const silentHelperScript = `#!/bin/sh
echo "$$" > "$SILENT_HELPER_PID_FILE.tmp" && mv "$SILENT_HELPER_PID_FILE.tmp" "$SILENT_HELPER_PID_FILE"
exec sleep 600
`

// createJoinBudget bounds how long a fixture waits for a Create that it
// canceled to return.
const createJoinBudget = 30 * time.Second

// createResult is the outcome of one Create call.
type createResult struct {
	vm  vmruntime.VM
	err error
}

// createRun is one Create call that runs in a goroutine of its own. The result
// channel carries the outcome and may be consumed or ignored; finished closes
// when Create has returned and so tells a join whether the call still owns the
// sandbox directories, whether or not a test consumed the result.
type createRun struct {
	cancel   context.CancelFunc
	result   chan createResult
	finished chan struct{}
}

// startCreateRun runs create in a goroutine with a context that the run owns
// and registers a cleanup that cancels the context, calls release (which wakes
// whatever holds create back, such as a closed gate) and joins the goroutine.
// Cleanups run last to first, so call it after every cleanup that frees a
// resource that create uses (the runtime cleanup that newRuntime registers and
// the removal of a private TMPDIR): the join then runs before them and no
// teardown races a Create that is still pending. release must be safe to call
// more than once. afterJoin, when set, runs in the cleanup once Create has
// returned and before the cleanups that free the resources.
func startCreateRun(t *testing.T, create func(context.Context) (vmruntime.VM, error), release, afterJoin func()) *createRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	run := &createRun{cancel: cancel, result: make(chan createResult, 1), finished: make(chan struct{})}
	t.Cleanup(func() {
		if !run.stop(release, createJoinBudget) {
			t.Errorf("Create was still running %v after the test canceled it and released its hold; its sandbox directories stay owned by it", createJoinBudget)
			return
		}
		if afterJoin != nil {
			afterJoin()
		}
	})
	go func() {
		defer close(run.finished)
		m, err := create(ctx)
		run.result <- createResult{m, err}
	}()
	return run
}

// stop cancels the run, calls release and waits up to budget for Create to
// return. It reports whether Create returned.
func (r *createRun) stop(release func(), budget time.Duration) bool {
	r.cancel()
	if release != nil {
		release()
	}
	select {
	case <-r.finished:
		return true
	case <-time.After(budget):
		return false
	}
}

// returned reports whether Create has returned.
func (r *createRun) returned() bool {
	select {
	case <-r.finished:
		return true
	default:
		return false
	}
}

// timeoutDiagnostic reports that what did not happen within budget and, when
// stop did not see Create return in time, the delayed join.
func timeoutDiagnostic(what string, budget time.Duration, joined bool, joinBudget time.Duration) error {
	if joined {
		return fmt.Errorf("%s within %v", what, budget)
	}
	return fmt.Errorf("%s within %v; Create was still pending %v after cancellation", what, budget, joinBudget)
}

// failedReadinessFixture is the outcome of a Create whose helper started but
// never became ready and whose context was canceled after the helper started.
type failedReadinessFixture struct {
	spec       vmruntime.Spec
	tmp        string
	helperPID  int
	createErr  error
	listCalls  int
	rt         *Runtime
	helperGone bool
	run        *createRun
}

// failedReadinessOptions tunes runFailedReadinessFixture. The zero value runs
// the real Create with the production budgets.
type failedReadinessOptions struct {
	// startBudget is how long the helper has to publish its PID.
	startBudget time.Duration
	// joinBudget is how long Create has to return after the startup timeout.
	joinBudget time.Duration
	// create replaces rt.Create, to hold the call back before the helper
	// starts. It receives the context that the fixture cancels.
	create func(ctx context.Context, rt *Runtime, spec vmruntime.Spec) (vmruntime.VM, error)
	// release wakes whatever create holds back. The cleanup calls it before
	// it joins Create, and it may run more than once.
	release func()
	// afterJoin runs in the cleanup once Create has returned, before the
	// runtime is closed and the private TMPDIR is removed.
	afterJoin func(f *failedReadinessFixture)
}

// runFailedReadinessFixture runs Create against a runtime whose helper binary
// is binary. It returns an error, and not a test failure, when Create fails
// before the helper starts, so that a test can show that such a failure does
// not satisfy the fixture.
func runFailedReadinessFixture(t *testing.T, binary string) (*failedReadinessFixture, error) {
	t.Helper()
	return runFailedReadinessFixtureWith(t, binary, failedReadinessOptions{})
}

// runFailedReadinessFixtureWith is runFailedReadinessFixture with budgets and
// holds that a test controls. The fixture is returned together with an error
// whenever one was created, so that a test can inspect what the failed run
// left behind.
func runFailedReadinessFixtureWith(t *testing.T, binary string, opts failedReadinessOptions) (*failedReadinessFixture, error) {
	t.Helper()
	if opts.startBudget == 0 {
		opts.startBudget = 10 * time.Second
	}
	if opts.joinBudget == 0 {
		opts.joinBudget = createJoinBudget
	}
	pidFile := filepath.Join(t.TempDir(), "helper.pid")
	t.Setenv("SILENT_HELPER_PID_FILE", pidFile)
	// A private, short TMPDIR receives the socket directory, so that the
	// check below does not see the socket directories of other test packages
	// that run at the same time.
	tmp := privateShortTMPDIR(t)

	rt := newRuntime(t)
	rt.guestBinary = binary
	f := &failedReadinessFixture{tmp: tmp, rt: rt}
	// The seam fails every process listing and counts it: the cleanup of a
	// failed start must not list processes on either platform.
	var mu sync.Mutex
	rt.listProcesses = func(context.Context) ([]process, error) {
		mu.Lock()
		f.listCalls++
		mu.Unlock()
		return nil, errors.New("process listing is unavailable")
	}
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	f.spec = vmruntime.Spec{SandboxID: id, Dir: longSandboxDir(t), GuestOS: hostGuestOS, BaseImage: hostBaseImage}

	create := func(ctx context.Context) (vmruntime.VM, error) {
		if opts.create != nil {
			return opts.create(ctx, rt, f.spec)
		}
		return rt.Create(ctx, f.spec)
	}
	// Register the join cleanup now, after the cleanups that free the
	// runtime and the private TMPDIR: it runs before them, on every return
	// below, so a Create that outlives its fixture still owns both.
	run := startCreateRun(t, create, opts.release, func() {
		if opts.afterJoin != nil {
			opts.afterJoin(f)
		}
	})
	f.run = run
	deadline := time.After(opts.startBudget)
	for f.helperPID == 0 {
		select {
		case res := <-run.result:
			return f, fmt.Errorf("Create returned before the helper started: %v", res.err)
		case <-deadline:
			// Cancel only: the hold stays in place, so a Create that cannot
			// be interrupted is reported as pending. The cleanup releases it.
			joined := run.stop(nil, opts.joinBudget)
			return f, timeoutDiagnostic("the helper did not start", opts.startBudget, joined, opts.joinBudget)
		case <-time.After(10 * time.Millisecond):
		}
		if data, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
				f.helperPID = pid
			}
		}
	}
	// The helper started and has not reported readiness: cancel now.
	run.cancel()
	select {
	case res := <-run.result:
		f.createErr = res.err
	case <-time.After(createJoinBudget):
		t.Fatal("Create did not return after its context was canceled")
	}
	f.helperGone = errors.Is(syscall.Kill(f.helperPID, 0), syscall.ESRCH)
	return f, nil
}

// TestFailedStartCleanupDoesNotNeedProcessListing checks that a Create whose
// helper started but does not become ready kills the helper and removes the
// sandbox even when the process listing is unavailable. The runtime
// runs this cleanup once inside Create; the manager retries Delete from its
// tick only when the sandbox stays tracked, so the first attempt must finish
// the cleanup itself. The helper was never handed out, so
// it has no exec workers that the listing would have to find.
func TestFailedStartCleanupDoesNotNeedProcessListing(t *testing.T) {
	script := filepath.Join(t.TempDir(), "silent-guest")
	if err := os.WriteFile(script, []byte(silentHelperScript), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := runFailedReadinessFixture(t, script)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(f.createErr, context.Canceled) || !strings.Contains(f.createErr.Error(), "not ready") {
		t.Fatalf("Create error = %v; want a readiness-wait error that wraps context.Canceled", f.createErr)
	}
	if !f.helperGone {
		_ = syscall.Kill(f.helperPID, syscall.SIGKILL)
		t.Errorf("helper PID %d is still alive after the failed Create", f.helperPID)
	}
	if _, err := f.rt.lookup(f.spec.SandboxID); err == nil {
		t.Error("sandbox is still tracked after the failed Create; the caller cannot retry the cleanup")
	}
	if _, err := os.Stat(f.spec.Dir); !os.IsNotExist(err) {
		t.Errorf("sandbox directory after the failed Create: %v; want it removed", err)
	}
	if entries, err := os.ReadDir(f.tmp); err != nil || len(entries) != 0 {
		t.Errorf("socket directory entries after the failed Create: %v, %v; want none", entries, err)
	}
	if f.listCalls != 0 {
		t.Errorf("process listing calls during the failed start cleanup = %d; want 0", f.listCalls)
	}
}

// TestFailedStartCleanupFixtureRejectsPreLaunchFailure shows that the fixture
// above cannot pass on a Create that fails before the helper starts: with a
// missing helper binary the helper never records its PID.
func TestFailedStartCleanupFixtureRejectsPreLaunchFailure(t *testing.T) {
	if _, err := runFailedReadinessFixture(t, filepath.Join(t.TempDir(), "missing-guest")); err == nil {
		t.Fatal("the fixture accepted a Create that failed before the helper started")
	}
}

// stalledHelperScript is a test-owned stand-in for the guest binary that
// stalls before it publishes its PID. It records that it launched in the file
// that $STALL_HELPER_LAUNCHED_FILE names, waits until the file that
// $STALL_HELPER_GATE_FILE names exists, and then behaves like silentHelperScript.
const stalledHelperScript = `#!/bin/sh
echo "$$" > "$STALL_HELPER_LAUNCHED_FILE"
while [ ! -e "$STALL_HELPER_GATE_FILE" ]; do
	sleep 0.02
done
echo "$$" > "$SILENT_HELPER_PID_FILE.tmp" && mv "$SILENT_HELPER_PID_FILE.tmp" "$SILENT_HELPER_PID_FILE"
exec sleep 600
`

// stalledHelper writes stalledHelperScript, whose gate is never opened, and
// returns its path and the file in which it records that it launched.
func stalledHelper(t *testing.T) (script, launchedFile string) {
	t.Helper()
	dir := t.TempDir()
	script = filepath.Join(dir, "stalled-guest")
	launchedFile = filepath.Join(dir, "launched")
	t.Setenv("STALL_HELPER_LAUNCHED_FILE", launchedFile)
	t.Setenv("STALL_HELPER_GATE_FILE", filepath.Join(dir, "gate"))
	if err := os.WriteFile(script, []byte(stalledHelperScript), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, launchedFile
}

// waitHelperGone reports whether the process whose PID launchedFile records, if
// any, exits. It checks the process itself and not the runtime's view of it,
// because the supervisor can still be reaping when Create returns.
func waitHelperGone(t *testing.T, launchedFile string) {
	t.Helper()
	data, err := os.ReadFile(launchedFile)
	if err != nil {
		return // the helper stand-in never launched
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Errorf("helper launch record %q: %v", data, err)
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	for !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Errorf("helper PID %d is still alive after the failed Create", pid)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// assertCreateLeftNothing checks that a Create that did not become ready has
// left no helper, tracked sandbox, sandbox directory or socket directory
// behind. tmp is the private TMPDIR that received the socket directory.
//
// An abandoned start returns before its background cleanup has proof that the
// helper exited, and that cleanup keeps the tracking and the directories until
// it has the proof. The check therefore waits for that cleanup to finish.
func assertCreateLeftNothing(t *testing.T, rt *Runtime, spec vmruntime.Spec, tmp, launchedFile string) {
	t.Helper()
	waitHelperGone(t, launchedFile)
	cleaned := func() bool {
		if _, err := rt.lookup(spec.SandboxID); err == nil {
			return false
		}
		if _, err := os.Stat(spec.Dir); !os.IsNotExist(err) {
			return false
		}
		entries, err := os.ReadDir(tmp)
		return err == nil && len(entries) == 0
	}
	for deadline := time.Now().Add(supervisorReapGrace + 5*time.Second); !cleaned() && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := rt.lookup(spec.SandboxID); err == nil {
		t.Error("sandbox is still tracked after the failed Create")
	}
	if _, err := os.Stat(spec.Dir); !os.IsNotExist(err) {
		t.Errorf("sandbox directory after the failed Create: %v; want it removed", err)
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Errorf("socket directory entries after the failed Create: %v, %v; want none", entries, err)
	}
}

// assertFailedCreateLeftNothing is assertCreateLeftNothing for the failed
// readiness fixture, which also checks that the cleanup listed no process.
func assertFailedCreateLeftNothing(t *testing.T, f *failedReadinessFixture, launchedFile string) {
	t.Helper()
	assertCreateLeftNothing(t, f.rt, f.spec, f.tmp, launchedFile)
	if f.listCalls != 0 {
		t.Errorf("process listing calls during the failed start cleanup = %d; want 0", f.listCalls)
	}
}

// TestFailedStartFixtureReportsStartupTimeout stalls the helper before it
// publishes its PID, so that the startup timer fires while Create waits for
// readiness. Create returns after the cancellation, so the fixture reports the
// startup timeout alone, and the failed start leaves nothing behind.
func TestFailedStartFixtureReportsStartupTimeout(t *testing.T) {
	script, launched := stalledHelper(t)
	f, err := runFailedReadinessFixtureWith(t, script, failedReadinessOptions{
		startBudget: 300 * time.Millisecond,
		afterJoin: func(f *failedReadinessFixture) {
			assertFailedCreateLeftNothing(t, f, launched)
		},
	})
	if want := "the helper did not start within 300ms"; err == nil || err.Error() != want {
		t.Fatalf("fixture error = %v; want %q", err, want)
	}
	if !f.run.returned() {
		t.Error("the fixture returned its timeout while Create was still pending")
	}
}

// TestFailedStartFixtureReportsPendingCreate holds Create back before it
// starts the helper, ignoring cancellation, so that the startup timer fires
// and Create is still pending after the join budget. The fixture reports both
// the startup timeout and the pending Create, keeps the runtime and the
// private TMPDIR owned until Create has finished, and then finds nothing left.
func TestFailedStartFixtureReportsPendingCreate(t *testing.T) {
	script, launched := stalledHelper(t)
	hold := make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	f, err := runFailedReadinessFixtureWith(t, script, failedReadinessOptions{
		startBudget: 100 * time.Millisecond,
		joinBudget:  100 * time.Millisecond,
		create: func(ctx context.Context, rt *Runtime, spec vmruntime.Spec) (vmruntime.VM, error) {
			<-hold // the stall: not interruptible by ctx
			return rt.Create(ctx, spec)
		},
		release: release,
		afterJoin: func(f *failedReadinessFixture) {
			if _, err := os.Stat(f.tmp); err != nil {
				t.Errorf("private TMPDIR when Create finished: %v; want it still owned by the fixture", err)
			}
			assertFailedCreateLeftNothing(t, f, launched)
		},
	})
	want := "the helper did not start within 100ms; Create was still pending 100ms after cancellation"
	if err == nil || err.Error() != want {
		t.Fatalf("fixture error = %v; want %q", err, want)
	}
	if f.run.returned() {
		t.Error("Create returned although the stall was not released")
	}
	if _, err := os.Stat(f.tmp); err != nil {
		t.Errorf("private TMPDIR while Create is pending: %v; want it kept", err)
	}
}

// errAfterContext reports context.Canceled from its Err method after the
// first n calls, so a test cancels the snapshot copy at a fixed entry
// without timing.
type errAfterContext struct {
	context.Context
	left int
}

func (c *errAfterContext) Err() error {
	if c.left <= 0 {
		return context.Canceled
	}
	c.left--
	return nil
}

// snapshotSource writes a snapshot with files disk files and returns it.
func snapshotSource(t *testing.T, files int) *vmruntime.SnapshotSource {
	t.Helper()
	snapDir := t.TempDir()
	disk := filepath.Join(snapDir, diskDir)
	if err := os.MkdirAll(disk, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range files {
		if err := os.WriteFile(filepath.Join(disk, fmt.Sprintf("f%d", i)), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &vmruntime.SnapshotSource{SnapshotID: "snap", Dir: snapDir}
}

// helperProcessesOf returns the lines of the process listing that mention dir.
// The listing requests unlimited command width (-ww): a width-limited
// listing, which ps uses when COLUMNS is narrow, cuts the long sandbox path
// and hides a live helper from the search.
func helperProcessesOf(t *testing.T, dir string) []string {
	t.Helper()
	out, err := exec.Command("ps", "-ww", "-axo", "command").Output()
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, dir) {
			lines = append(lines, line)
		}
	}
	return lines
}

// TestCanceledSnapshotRestoreStartsNoHelper checks that a restore that is
// canceled during the snapshot copy, or right after it, returns the context
// error, removes the partial sandbox directory and starts no helper.
func TestCanceledSnapshotRestoreStartsNoHelper(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files int
		// calls is the number of Err calls that pass before the cancellation.
		calls int
	}{
		// The root entry and two files pass; the third file sees the cancellation.
		{name: "during the copy", files: 20, calls: 4},
		// Only the root entry is copied; the check before the helper start sees it.
		{name: "after the copy", files: 0, calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newRuntime(t)
			id, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			spec := vmruntime.Spec{
				SandboxID: id,
				Dir:       longSandboxDir(t),
				GuestOS:   hostGuestOS,
				BaseImage: hostBaseImage,
				Snapshot:  snapshotSource(t, tc.files),
			}
			// A private, short TMPDIR receives the socket directory. It is
			// set after the fixtures above, which live in the test's own
			// temporary directory.
			tmp := privateShortTMPDIR(t)
			_, err = rt.Create(&errAfterContext{Context: context.Background(), left: tc.calls}, spec)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Create error = %v; want context.Canceled", err)
			}
			if _, err := rt.lookup(id); err == nil {
				t.Error("sandbox is tracked after the canceled restore")
			}
			if _, err := os.Stat(spec.Dir); !os.IsNotExist(err) {
				t.Errorf("sandbox directory after the canceled restore: %v; want it removed", err)
			}
			if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
				t.Errorf("TMPDIR entries after the canceled restore: %v, %v; want none", entries, err)
			}
			if lines := helperProcessesOf(t, spec.Dir); len(lines) != 0 {
				t.Errorf("helper processes after the canceled restore: %v", lines)
			}
		})
	}
}

type errFuncContext struct {
	context.Context
	errFunc func() error
}

func (c errFuncContext) Err() error { return c.errFunc() }

func TestFailedCreateSocketDirectoryCleanup(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the process runtime uses filesystem sockets on macOS")
	}
	for _, scenario := range []struct {
		name   string
		cancel bool
	}{
		{name: "canceled restore", cancel: true},
		{name: "helper launch failure"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Run("immediate cleanup", func(t *testing.T) {
				testFailedCreateSocketDirectoryCleanup(t, scenario.cancel, false)
			})
			t.Run("retry cleanup", func(t *testing.T) {
				if os.Geteuid() == 0 {
					t.Skip("socket directory removal must run without root privileges")
				}
				testFailedCreateSocketDirectoryCleanup(t, scenario.cancel, true)
			})
		})
	}
}

func testFailedCreateSocketDirectoryCleanup(t *testing.T, cancelRestore, blockRemoval bool) {
	t.Helper()
	vmsDir := t.TempDir()
	rt := newRuntimeWithVMsDir(t, vmsDir)
	closeRuntimeOnCleanup(t, rt)
	spec := vmruntime.Spec{
		SandboxID: "sb",
		Dir:       filepath.Join(vmsDir, "sb"),
		GuestOS:   hostGuestOS,
		BaseImage: hostBaseImage,
		Snapshot:  snapshotSource(t, 0),
	}
	missingHelper := filepath.Join(vmsDir, "missing-guest-helper")
	if !cancelRestore {
		// The constructor checks the binary. Use a missing path at launch time.
		rt.guestBinary = missingHelper
	}

	socketBase := privateShortTMPDIR(t)
	t.Cleanup(func() {
		if err := os.Chmod(socketBase, 0o700); err != nil {
			t.Error(err)
		}
	})

	ctx := t.Context()
	record := filepath.Join(spec.Dir, socketDirFile)
	var socketDir string
	restoreCtx := errFuncContext{Context: ctx, errFunc: func() error {
		path, err := recordedSocketDir(spec.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if path == "" {
			return ctx.Err()
		}
		socketDir = path
		if blockRemoval {
			// Withhold write access to the parent so RemoveAll cannot unlink
			// the socket directory even when the directory is empty.
			if err := os.Chmod(socketBase, 0o500); err != nil {
				t.Fatal(err)
			}
		}
		if cancelRestore {
			return context.Canceled
		}
		return ctx.Err()
	}}
	_, err := rt.Create(restoreCtx, spec)
	if socketDir == "" {
		t.Fatalf("Create did not record a socket directory: %v", err)
	}
	if cancelRestore {
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Create error = %v; want context.Canceled", err)
		}
		if lines := helperProcessesOf(t, spec.Dir); len(lines) != 0 {
			t.Errorf("helper processes after the canceled restore: %v", lines)
		}
	} else {
		// The macOS supervisor sends the helper's launch error as text.
		want := fmt.Sprintf("guest supervisor startup: fork/exec %s: %s", missingHelper, syscall.ENOENT)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("Create error = %v; want %q", err, want)
		}
	}
	if errors.Is(err, os.ErrPermission) != blockRemoval {
		t.Fatalf("Create error = %v; want cleanup permission error: %t", err, blockRemoval)
	}
	if _, err := rt.lookup(spec.SandboxID); err == nil {
		t.Fatal("sandbox is tracked after failed Create")
	}

	fresh := newRuntimeWithVMsDir(t, vmsDir)
	if blockRemoval {
		assertRetained := func(operation string) {
			t.Helper()
			if data, err := os.ReadFile(record); err != nil || string(data) != socketDir {
				t.Fatalf("socket record after failed %s = %q, %v; want %q", operation, data, err, socketDir)
			}
			mustExist(t, socketDir)
		}
		assertRetained("Create")
		if err := fresh.Delete(ctx, spec.SandboxID); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("Delete error = %v; want a permission error", err)
		}
		assertRetained("Delete")
		if err := os.Chmod(socketBase, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := fresh.Delete(ctx, spec.SandboxID); err != nil {
			t.Fatalf("Delete after restoring access: %v", err)
		}
	}
	mustNotExist(t, socketDir)
	mustNotExist(t, spec.Dir)
	if err := fresh.Delete(ctx, spec.SandboxID); err != nil {
		t.Fatalf("idempotent Delete: %v", err)
	}
}

// gatedHelperScript is a test-owned stand-in for the guest binary. It records
// its PID in the file that $GATED_HELPER_LAUNCHED_FILE names, waits until the
// file that $GATED_HELPER_HOLD_FILE names exists, records that it started in the
// file that $GATED_HELPER_STARTED_FILE names (the startup marker), waits until
// the file that $GATED_HELPER_GATE_FILE names exists, and then replaces itself
// with the real guest helper that $OWNSAND_TEST_REAL_GUEST names. The helper
// listens on the socket, and so answers the readiness probe of the runtime,
// only after the gate opens.
const gatedHelperScript = `#!/bin/sh
echo "$$" > "$GATED_HELPER_LAUNCHED_FILE"
while [ ! -e "$GATED_HELPER_HOLD_FILE" ]; do
	sleep 0.02
done
: > "$GATED_HELPER_STARTED_FILE"
while [ ! -e "$GATED_HELPER_GATE_FILE" ]; do
	sleep 0.02
done
exec "$OWNSAND_TEST_REAL_GUEST" "$@"
`

// restoreBudgets are the waits of a snapshot restore test.
type restoreBudgets struct {
	// start is how long the helper has to record the startup marker.
	start time.Duration
	// result is how long Create has to return after the gate opens.
	result time.Duration
	// join is how long Create has to return after the test canceled it.
	join time.Duration
}

var defaultRestoreBudgets = restoreBudgets{start: 10 * time.Second, result: 30 * time.Second, join: createJoinBudget}

// restoreFixture is a snapshot restore that runs against the gated helper
// stand-in. Create runs in a goroutine of its own, and the cleanup of the
// fixture cancels it, opens the gate and joins it before the runtime cleanup
// that newRuntime registered takes either of its snapshots, whether or not a
// test consumed the result.
type restoreFixture struct {
	rt           *Runtime
	spec         vmruntime.Spec
	tmp          string
	launchedFile string
	startedFile  string
	openHold     func()
	openGate     func()
	run          *createRun
}

// newRestoreFixture prepares a restore of a snapshot with files files and
// starts Create. The helper stand-in waits for openHold before it records the
// startup marker and for openGate before it becomes the real helper. afterJoin,
// when set, runs in the cleanup once Create has returned.
func newRestoreFixture(t *testing.T, files int, afterJoin func(*restoreFixture)) *restoreFixture {
	t.Helper()
	workDir := t.TempDir()
	fx := &restoreFixture{
		launchedFile: filepath.Join(workDir, "launched"),
		startedFile:  filepath.Join(workDir, "started"),
	}
	holdFile := filepath.Join(workDir, "hold")
	gateFile := filepath.Join(workDir, "gate")
	wrapper := filepath.Join(workDir, "guest")
	t.Setenv("OWNSAND_TEST_REAL_GUEST", guestBinary)
	t.Setenv("GATED_HELPER_LAUNCHED_FILE", fx.launchedFile)
	t.Setenv("GATED_HELPER_HOLD_FILE", holdFile)
	t.Setenv("GATED_HELPER_STARTED_FILE", fx.startedFile)
	t.Setenv("GATED_HELPER_GATE_FILE", gateFile)
	if err := os.WriteFile(wrapper, []byte(gatedHelperScript), 0o700); err != nil {
		t.Fatal(err)
	}
	openFile := func(name string) func() {
		return sync.OnceFunc(func() {
			if err := os.WriteFile(name, nil, 0o600); err != nil {
				t.Error(err)
			}
		})
	}
	fx.openHold = openFile(holdFile)
	fx.openGate = openFile(gateFile)
	// A private, short TMPDIR receives the socket directory, so that a test
	// sees only the socket directory of its own sandbox.
	tmp := privateShortTMPDIR(t)
	fx.tmp = tmp

	fx.rt = newRuntime(t)
	fx.rt.guestBinary = wrapper
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	fx.spec = vmruntime.Spec{
		SandboxID: id,
		Dir:       longSandboxDir(t),
		GuestOS:   hostGuestOS,
		BaseImage: hostBaseImage,
		Snapshot:  snapshotSource(t, files),
	}
	// The cleanup registers after newRuntime, so it runs before the runtime
	// cleanup. Opening both files lets a stand-in that waits for them exit or
	// become the real helper, which the canceled Create then stops.
	fx.run = startCreateRun(t, func(ctx context.Context) (vmruntime.VM, error) {
		return fx.rt.Create(ctx, fx.spec)
	}, func() { fx.openHold(); fx.openGate() }, func() {
		if afterJoin != nil {
			afterJoin(fx)
		}
	})
	return fx
}

// awaitStarted waits for the startup marker of the helper stand-in. On a
// timeout it cancels Create, waits for it and reports the startup-marker phase.
func (fx *restoreFixture) awaitStarted(b restoreBudgets) error {
	deadline := time.After(b.start)
	for {
		if _, err := os.Stat(fx.startedFile); err == nil {
			return nil
		}
		select {
		case res := <-fx.run.result:
			return fmt.Errorf("Create returned before the helper started: %v", res.err)
		case <-deadline:
			joined := fx.run.stop(nil, b.join)
			return timeoutDiagnostic("startup-marker phase: the helper did not start", b.start, joined, b.join)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// awaitResult waits for the result of Create after the gate opened. On a
// timeout it cancels Create, waits for it and reports the post-gate phase.
func (fx *restoreFixture) awaitResult(b restoreBudgets) (createResult, error) {
	select {
	case res := <-fx.run.result:
		return res, nil
	case <-time.After(b.result):
		joined := fx.run.stop(nil, b.join)
		return createResult{}, timeoutDiagnostic("post-gate phase: Create did not return after the gate opened", b.result, joined, b.join)
	}
}

// TestSnapshotRestoreStartsAndWaitsForGuest checks that an uncanceled restore
// copies the snapshot disk, starts the helper and returns only when the helper
// is ready: Create stays blocked while the helper has started but does not
// answer readiness, and succeeds after it does.
func TestSnapshotRestoreStartsAndWaitsForGuest(t *testing.T) {
	fx := newRestoreFixture(t, 5, nil)
	fx.openHold()

	// The helper stand-in started, so the readiness wait of Create is pending.
	if err := fx.awaitStarted(defaultRestoreBudgets); err != nil {
		t.Fatal(err)
	}
	// Create must not complete while the helper holds readiness. This bounded
	// wait can only miss a Create that returns later than the window, so it
	// never fails a correct Create.
	select {
	case res := <-fx.run.result:
		t.Fatalf("Create returned (%v) while the helper had not answered readiness", res.err)
	case <-time.After(500 * time.Millisecond):
	}

	fx.openGate()
	res, err := fx.awaitResult(defaultRestoreBudgets)
	if err != nil {
		t.Fatal(err)
	}
	if res.err != nil {
		t.Fatalf("Create after the helper became ready: %v", res.err)
	}

	if _, err := os.Stat(filepath.Join(fx.spec.Dir, rootDir, "f4")); err != nil {
		t.Errorf("snapshot file missing from the restored root: %v", err)
	}
	if lines := helperProcessesOf(t, fx.spec.Dir); len(lines) == 0 {
		t.Error("no helper process runs after the restore")
	}
	if err := fx.rt.Delete(context.Background(), fx.spec.SandboxID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fx.spec.Dir); !os.IsNotExist(err) {
		t.Errorf("sandbox directory after Delete: %v; want it removed", err)
	}
}

// TestSnapshotRestoreTimeoutBeforeStartMarkerJoinsCreate holds the helper
// before its startup marker and lets the startup deadline expire. The fixture
// reports the startup-marker phase, and its cleanup waits for Create and finds
// no helper, tracked sandbox or socket directory.
func TestSnapshotRestoreTimeoutBeforeStartMarkerJoinsCreate(t *testing.T) {
	fx := newRestoreFixture(t, 2, func(fx *restoreFixture) {
		assertCreateLeftNothing(t, fx.rt, fx.spec, fx.tmp, fx.launchedFile)
	})
	b := restoreBudgets{start: 300 * time.Millisecond, result: time.Second, join: defaultRestoreBudgets.join}
	err := fx.awaitStarted(b)
	if want := "startup-marker phase: the helper did not start within 300ms"; err == nil || err.Error() != want {
		t.Fatalf("awaitStarted = %v; want %q", err, want)
	}
	if !fx.run.returned() {
		t.Error("the timeout was reported while Create was still pending")
	}
}

// TestSnapshotRestoreJoinsCreateThatRegistersLate delays the registration of
// the sandbox after the helper launched, opens the gate and lets the result
// deadline expire. The fixture reports the post-gate phase and the delayed
// join, keeps the runtime owned until Create has registered and failed, and
// then finds no helper, tracked sandbox or socket directory. It retries the
// scenario a few times, because it can hold the registration only if it takes
// the runtime lock before Create reaches it.
func TestSnapshotRestoreJoinsCreateThatRegistersLate(t *testing.T) {
	const attempts = 5
	for attempt := 1; attempt <= attempts; attempt++ {
		late := false
		t.Run(fmt.Sprintf("attempt-%d", attempt), func(t *testing.T) {
			late = lateRegistrationAttempt(t)
		})
		if late || t.Failed() {
			return
		}
	}
	t.Fatalf("Create registered its sandbox before the test could delay the registration in %d attempts", attempts)
}

// lateRegistrationAttempt runs the late-registration scenario once. It
// returns false, after a clean teardown, when Create had registered the
// sandbox before the test took the runtime lock.
func lateRegistrationAttempt(t *testing.T) (late bool) {
	t.Helper()
	fx := newRestoreFixture(t, 2, func(fx *restoreFixture) {
		assertCreateLeftNothing(t, fx.rt, fx.spec, fx.tmp, fx.launchedFile)
	})
	fx.openHold()
	// The runtime lock is the only lock between the helper launch and the
	// registration of the sandbox: hold it from the moment that Create
	// starts to restore the sandbox root, which precedes the helper launch,
	// until the test has seen the helper. Unlock before the join cleanup runs.
	unlock := sync.OnceFunc(fx.rt.mu.Unlock)
	restoring := filepath.Join(fx.spec.Dir, rootDir)
	locked := false
	deadline := time.Now().Add(10 * time.Second)
	for !locked {
		if time.Now().After(deadline) {
			t.Fatal("Create did not start to restore the sandbox root within 10s")
		}
		if _, err := os.Stat(restoring); err == nil && fx.rt.mu.TryLock() {
			locked = true
		}
	}
	t.Cleanup(unlock)

	_, registered := fx.rt.vms[fx.spec.SandboxID]
	if registered {
		return false
	}
	// Create launches the helper and then blocks on the runtime lock.
	if err := fx.awaitStarted(defaultRestoreBudgets); err != nil {
		t.Fatal(err)
	}
	fx.openGate()
	b := restoreBudgets{start: defaultRestoreBudgets.start, result: 200 * time.Millisecond, join: 200 * time.Millisecond}
	_, err := fx.awaitResult(b)
	want := "post-gate phase: Create did not return after the gate opened within 200ms; Create was still pending 200ms after cancellation"
	if err == nil || err.Error() != want {
		t.Fatalf("awaitResult = %v; want %q", err, want)
	}
	if fx.run.returned() {
		t.Fatal("Create returned although the registration was held")
	}
	if _, registered := fx.rt.vms[fx.spec.SandboxID]; registered {
		t.Fatal("the sandbox registered although the test held the runtime lock")
	}
	// The helper runs, untracked by the runtime, while Create is pending.
	if data, err := os.ReadFile(fx.launchedFile); err != nil {
		t.Errorf("helper launch record: %v", err)
	} else if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err != nil || syscall.Kill(pid, 0) != nil {
		t.Errorf("helper %q is not running while Create is pending: %v", data, err)
	}

	// Let Create register the sandbox. Its context is canceled, so the
	// readiness wait fails and the failed start cleanup removes everything.
	unlock()
	if !fx.run.stop(nil, defaultRestoreBudgets.join) {
		t.Fatal("Create did not return after the registration was released")
	}
	res := <-fx.run.result
	if !errors.Is(res.err, context.Canceled) {
		t.Errorf("Create error = %v; want one that wraps context.Canceled", res.err)
	}
	// The cleanup of the fixture repeats the check after its own join.
	assertCreateLeftNothing(t, fx.rt, fx.spec, fx.tmp, fx.launchedFile)
	return true
}

// TestRelativeSandboxDirectoryKeepsHelperRecordsOutsideRoot checks that a
// sandbox directory given as a relative path (a relative agent state
// directory) gives the helper records (guest-state) the same place as an
// absolute one: next to the sandbox root, not inside it. The helper starts
// with the sandbox root as its working directory, so a relative --state-dir
// would resolve a second time below the root, where Snapshot copies the
// records into the snapshot disk.
func TestRelativeSandboxDirectoryKeepsHelperRecordsOutsideRoot(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(base)
	rt := newRuntime(t)
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	relDir := filepath.Join("state", "vms", id)
	m, err := rt.Create(context.Background(), vmruntime.Spec{
		SandboxID: id,
		Dir:       relDir,
		GuestOS:   hostGuestOS,
		BaseImage: hostBaseImage,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Create answered a readiness probe on the socket that Dial uses, so the
	// helper listens where the agent dials.
	c, err := m.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	h, err := rt.lookup(id)
	if err != nil {
		t.Fatal(err)
	}
	absDir := filepath.Join(base, relDir)
	if h.dir != absDir {
		t.Fatalf("sandbox directory of the runtime = %q; want the absolute %q", h.dir, absDir)
	}
	root := filepath.Join(absDir, rootDir)
	if cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", h.helper.pid)); err == nil && cwd != root {
		t.Errorf("helper working directory = %q; want the sandbox root %q", cwd, root)
	}
	// The helper keeps its records beside the root, and nothing named like
	// them exists inside the root.
	records := filepath.Join(absDir, stateDir)
	if st, err := os.Stat(records); err != nil || !st.IsDir() {
		t.Fatalf("helper records %s: %v, %v; want a directory", records, st, err)
	}
	assertNoGuestState := func(what, tree string) {
		t.Helper()
		err := filepath.WalkDir(tree, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Name() == stateDir {
				t.Errorf("%s contains %s", what, path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	assertNoGuestState("the sandbox root", root)

	snapshotDir := t.TempDir()
	if _, err := rt.Snapshot(context.Background(), m, snapshotDir); err != nil {
		t.Fatal(err)
	}
	assertNoGuestState("the snapshot disk", filepath.Join(snapshotDir, diskDir))

	if err := rt.Delete(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(absDir); !os.IsNotExist(err) {
		t.Errorf("sandbox directory after Delete: %v; want it removed", err)
	}
	if _, err := os.Stat(filepath.Join("state")); err != nil {
		t.Errorf("parent state directory after Delete: %v; want it kept", err)
	}
}

// TestSocketOutsideLongSandboxDirectory checks that the guest helper serves a
// sandbox whose directory is too long for a unix socket path inside it, and
// that Delete removes the socket directory with the sandbox.
func TestSocketOutsideLongSandboxDirectory(t *testing.T) {
	rt := newRuntime(t)
	m := createSandbox(t, rt)
	v, err := rt.lookup(m.SandboxID())
	if err != nil {
		t.Fatal(err)
	}
	if len(v.socket) > maxTestSocketPath {
		t.Fatalf("socket address has %d bytes; want at most %d", len(v.socket), maxTestSocketPath)
	}
	if v.socketDir != "" {
		if st, err := os.Stat(v.socketDir); err != nil || st.Mode().Perm() != 0o700 {
			t.Fatalf("socket directory: %v, %v; want a private directory", st, err)
		}
	}
	c, err := m.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if err := rt.Delete(context.Background(), m.SandboxID()); err != nil {
		t.Fatal(err)
	}
	if v.socketDir != "" {
		if _, err := os.Stat(v.socketDir); !os.IsNotExist(err) {
			t.Errorf("socket directory after Delete: %v; want it removed", err)
		}
	}
}

// newRuntimeWithVMsDir returns a runtime that knows vmsDir, as the agent
// builds it, and does not close the helpers on cleanup, so that a test can
// model an earlier agent process whose helpers outlived it.
func newRuntimeWithVMsDir(t *testing.T, vmsDir string) *Runtime {
	t.Helper()
	rt, err := NewWithOptions(Options{GuestBinary: guestBinary, VMsDir: vmsDir, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

// writeSandboxFiles writes the layout of a sandbox directory that a process
// runtime leaves behind: root with a user file and guest-state.
func writeSandboxFiles(t *testing.T, vmsDir, id string) string {
	t.Helper()
	dir := filepath.Join(vmsDir, id)
	for _, sub := range []string{rootDir, stateDir} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, rootDir, "user-file.txt"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("%s: %v; want it kept", path, err)
	}
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("%s: %v; want it removed", path, err)
	}
}

// TestDeleteUntrackedRemovesSandboxFiles checks that a runtime that did not
// create a sandbox (a restarted agent) removes its directory, that a second
// Delete and a Delete of an ID without a directory succeed, and that sibling
// sandboxes stay.
func TestDeleteUntrackedRemovesSandboxFiles(t *testing.T) {
	vmsDir := t.TempDir()
	// The earlier agent process created the sandbox with a real helper.
	earlier := newRuntimeWithVMsDir(t, vmsDir)
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := earlier.Create(context.Background(), vmruntime.Spec{SandboxID: id, Dir: filepath.Join(vmsDir, id), GuestOS: hostGuestOS, BaseImage: hostBaseImage}); err != nil {
		t.Fatal(err)
	}
	// The helper of an earlier agent process ends with that process; this
	// test stops it with the earlier runtime after the restarted runtime
	// removed the files.
	closeRuntimeOnCleanup(t, earlier)
	userFile := filepath.Join(vmsDir, id, rootDir, "user-file.txt")
	if err := os.WriteFile(userFile, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	sibling := writeSandboxFiles(t, vmsDir, "0192f4b6-7c3a-7def-8abc-000000000002")

	restarted := newRuntimeWithVMsDir(t, vmsDir)
	ctx := context.Background()
	if err := restarted.Delete(ctx, id); err != nil {
		t.Fatalf("Delete of an untracked sandbox: %v", err)
	}
	mustNotExist(t, filepath.Join(vmsDir, id))
	if err := restarted.Delete(ctx, id); err != nil {
		t.Fatalf("second Delete: %v", err)
	}
	if err := restarted.Delete(ctx, "0192f4b6-7c3a-7def-8abc-000000000003"); err != nil {
		t.Fatalf("Delete of an ID without a directory: %v", err)
	}
	mustExist(t, filepath.Join(sibling, rootDir, "user-file.txt"))
	mustExist(t, filepath.Join(sibling, stateDir))
}

// TestDeleteUntrackedWithoutVMsDirKeepsFiles checks that a runtime that does
// not know the sandbox directories keeps the earlier no-op for an untracked
// sandbox.
func TestDeleteUntrackedWithoutVMsDirKeepsFiles(t *testing.T) {
	vmsDir := t.TempDir()
	id := "0192f4b6-7c3a-7def-8abc-000000000001"
	dir := writeSandboxFiles(t, vmsDir, id)
	rt := newRuntime(t)
	if err := rt.Delete(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	mustExist(t, dir)
}

// TestDeleteUntrackedRejectsPathLikeIDs checks that an ID with more than one
// path element cannot address a directory outside the sandbox directories.
func TestDeleteUntrackedRejectsPathLikeIDs(t *testing.T) {
	base := t.TempDir()
	vmsDir := filepath.Join(base, "vms")
	if err := os.Mkdir(vmsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	rt := newRuntimeWithVMsDir(t, vmsDir)
	for _, id := range []string{"", ".", "..", "../outside", "a/b", `a\b`, outside} {
		if err := rt.Delete(context.Background(), id); err == nil {
			t.Errorf("Delete(%q) succeeded; want an error", id)
		}
	}
	mustExist(t, outside)
	mustExist(t, vmsDir)
}

// TestDeleteUntrackedRemovesRecordedSocketDirectory checks that Delete of an
// untracked sandbox removes the socket directory that the sandbox directory
// records (macOS keeps the socket outside the sandbox directory), and ignores
// a record that does not name a socket directory.
func TestDeleteUntrackedRemovesRecordedSocketDirectory(t *testing.T) {
	vmsDir := t.TempDir()
	socketDir, err := os.MkdirTemp(t.TempDir(), socketDirPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(socketDir, "g.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	unrelated := t.TempDir()
	id := "0192f4b6-7c3a-7def-8abc-000000000001"
	dir := writeSandboxFiles(t, vmsDir, id)
	if err := recordSocketDir(dir, socketDir); err != nil {
		t.Fatal(err)
	}
	otherID := "0192f4b6-7c3a-7def-8abc-000000000002"
	otherDir := writeSandboxFiles(t, vmsDir, otherID)
	// A record without the socket directory prefix is not removed.
	if err := recordSocketDir(otherDir, unrelated); err != nil {
		t.Fatal(err)
	}
	rt := newRuntimeWithVMsDir(t, vmsDir)
	for _, sandboxID := range []string{id, otherID} {
		if err := rt.Delete(context.Background(), sandboxID); err != nil {
			t.Fatal(err)
		}
	}
	mustNotExist(t, dir)
	mustNotExist(t, socketDir)
	mustNotExist(t, otherDir)
	mustExist(t, unrelated)
}

func TestDeleteUntrackedRetainsUnreadableSocketDirectoryRecord(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("socket record read must run without root privileges")
	}
	ctx := t.Context()
	vmsDir := t.TempDir()
	id := "0192f4b6-7c3a-7def-8abc-000000000001"
	dir := writeSandboxFiles(t, vmsDir, id)
	socketDir, err := os.MkdirTemp(t.TempDir(), socketDirPrefix)
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(socketDir, "g.sock")
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recordSocketDir(dir, socketDir); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, socketDirFile)
	if err := os.Chmod(record, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(record); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("read of restricted socket record = %v; want a permission error", err)
	}

	rt := newRuntimeWithVMsDir(t, vmsDir)
	if err := rt.Delete(ctx, id); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Delete with an unreadable socket record = %v; want a permission error", err)
	}
	mustExist(t, filepath.Join(dir, rootDir, "user-file.txt"))
	mustExist(t, record)
	mustExist(t, socket)
	if err := os.Chmod(record, 0o600); err != nil {
		t.Fatal(err)
	}

	// Block external cleanup to verify it happens before sandbox removal.
	if err := os.Chmod(socketDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(socketDir, 0o700); err != nil && !os.IsNotExist(err) {
			t.Errorf("restore socket directory permissions: %v", err)
		}
	})
	if err := rt.Delete(ctx, id); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Delete with a read-only socket directory = %v; want a permission error", err)
	}
	if data, err := os.ReadFile(record); err != nil || string(data) != socketDir {
		t.Fatalf("socket directory record after failed cleanup = %q, %v; want %q", data, err, socketDir)
	}
	if err := os.Chmod(socketDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := rt.Delete(ctx, id); err != nil {
		t.Fatalf("Delete after restoring access: %v", err)
	}
	mustNotExist(t, socketDir)
	mustNotExist(t, dir)
}

func TestDeleteRetainsSocketDirectoryRecordOnRemovalFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("socket directory removal must run without root privileges")
	}
	ctx := context.Background()
	vmsDir := t.TempDir()
	rt := newRuntimeWithVMsDir(t, vmsDir)
	closeRuntimeOnCleanup(t, rt)
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(vmsDir, id)
	v, err := rt.Create(ctx, vmruntime.Spec{SandboxID: id, Dir: dir, GuestOS: hostGuestOS, BaseImage: hostBaseImage})
	if err != nil {
		t.Fatal(err)
	}
	h := killHelperAndWait(t, rt, v)
	// Linux uses an abstract socket. Give that sandbox the same on-disk
	// cleanup record that Create writes for the filesystem socket on macOS.
	if h.socketDir == "" {
		h.socketDir, err = os.MkdirTemp(t.TempDir(), socketDirPrefix)
		if err != nil {
			t.Fatal(err)
		}
		if err := recordSocketDir(dir, h.socketDir); err != nil {
			t.Fatal(err)
		}
	}
	socketDir := h.socketDir
	// A nonempty read-only directory prevents RemoveAll from unlinking its
	// entries. An empty directory could still be removed from its parent.
	if err := os.WriteFile(filepath.Join(socketDir, "cleanup-test"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socketDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(socketDir, 0o700); err != nil && !os.IsNotExist(err) {
			t.Errorf("restore socket directory permissions: %v", err)
		}
	})
	if err := rt.Delete(ctx, id); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Delete with a read-only socket directory = %v; want a permission error", err)
	}
	if got, err := rt.lookup(id); err != nil || got != h {
		t.Fatalf("lookup after failed Delete = %p, %v; want the tracked sandbox %p", got, err, h)
	}
	record, err := os.ReadFile(filepath.Join(dir, socketDirFile))
	if err != nil || string(record) != socketDir {
		t.Fatalf("socket directory record after failed Delete = %q, %v; want %q", record, err, socketDir)
	}

	if err := os.Chmod(socketDir, 0o700); err != nil {
		t.Fatal(err)
	}
	restarted := newRuntimeWithVMsDir(t, vmsDir)
	if err := restarted.Delete(ctx, id); err != nil {
		t.Fatalf("Delete after restart: %v", err)
	}
	mustNotExist(t, socketDir)
	mustNotExist(t, dir)
	if err := restarted.Delete(ctx, id); err != nil {
		t.Fatalf("second Delete after restart: %v", err)
	}
}

// TestRecordSocketDirNoopWithoutSocketDirectory checks that a sandbox with an
// abstract socket (Linux) gets no record file.
func TestRecordSocketDirNoopWithoutSocketDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sb")
	if err := recordSocketDir(dir, ""); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, dir)
}

// TestCloseRemovesSandboxWhoseHelperExited checks that Close removes every
// tracked sandbox, including one whose helper exited, so that its files do
// not outlive the agent process.
func TestCloseRemovesSandboxWhoseHelperExited(t *testing.T) {
	vmsDir := t.TempDir()
	rt := newRuntimeWithVMsDir(t, vmsDir)
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	v, err := rt.Create(context.Background(), vmruntime.Spec{SandboxID: id, Dir: filepath.Join(vmsDir, id), GuestOS: hostGuestOS, BaseImage: hostBaseImage})
	if err != nil {
		t.Fatal(err)
	}
	h := killHelperAndWait(t, rt, v)
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, filepath.Join(vmsDir, id))
	if h.socketDir != "" {
		mustNotExist(t, h.socketDir)
	}
	rt.mu.Lock()
	tracked := len(rt.vms)
	rt.mu.Unlock()
	if tracked != 0 {
		t.Fatalf("%d sandboxes tracked after Close; want none", tracked)
	}
}

// writeHelper writes a placeholder guest helper named ownsand-guest in dir
// with the given mode and returns its path.
func writeHelper(t *testing.T, dir string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, "ownsand-guest")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o600); err != nil {
		t.Fatalf("write helper: %v", err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatalf("chmod helper: %v", err)
	}
	return p
}

func TestFindGuestBinaryFromSiblingExecutableWins(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv changes PATH.
	binDir, pathDir := t.TempDir(), t.TempDir()
	sibling := writeHelper(t, binDir, 0o755)
	writeHelper(t, pathDir, 0o755)
	t.Setenv("PATH", pathDir)
	if got := findGuestBinaryFrom(filepath.Join(binDir, "agent")); got != sibling {
		t.Fatalf("findGuestBinaryFrom = %q, want sibling %q", got, sibling)
	}
}

func TestFindGuestBinaryFromNonExecutableSiblingFallsThroughToPath(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv changes PATH.
	binDir, pathDir := t.TempDir(), t.TempDir()
	writeHelper(t, binDir, 0o644)
	onPath := writeHelper(t, pathDir, 0o755)
	t.Setenv("PATH", pathDir)
	if got := findGuestBinaryFrom(filepath.Join(binDir, "agent")); got != onPath {
		t.Fatalf("findGuestBinaryFrom = %q, want PATH helper %q", got, onPath)
	}
}

func TestFindGuestBinaryFromNoExecutableCandidate(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv changes PATH.
	binDir, pathDir := t.TempDir(), t.TempDir()
	writeHelper(t, binDir, 0o644)
	t.Setenv("PATH", pathDir)
	if got := findGuestBinaryFrom(filepath.Join(binDir, "agent")); got != "" {
		t.Fatalf("findGuestBinaryFrom = %q, want empty", got)
	}
}
