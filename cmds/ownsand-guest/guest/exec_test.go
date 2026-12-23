// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package guest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func execReq(t *testing.T, cmd ...string) *ownsandv1.ExecRequest {
	return &ownsandv1.ExecRequest{SandboxId: testSandbox, ExecId: newID(t), Command: cmd}
}

func TestExecOutputAndExitCode(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	req := execReq(t, "/bin/sh", "-c", `printf out; printf err >&2; echo "$FOO"; pwd; exit 3`)
	req.Env = map[string]string{"FOO": "bar"}
	req.WorkingDirectory = t.TempDir()
	evs := h.runExec(req)
	if evs[0].GetStarted().GetExecId() != req.GetExecId() || evs[0].GetStarted().GetStartTime() == nil {
		t.Fatalf("first event %v", evs[0])
	}
	stdout, stderr := outputs(evs)
	// `pwd` prints the physical path: the helper passes its own PWD, which
	// does not name the working directory, so the shell does not use it. On
	// macOS the TempDir path starts with /var, a symbolic link to
	// /private/var, so compare with the resolved path.
	wantDir, err := filepath.EvalSymlinks(req.GetWorkingDirectory())
	if err != nil {
		t.Fatal(err)
	}
	if stdout != "outbar\n"+wantDir+"\n" || stderr != "err" {
		t.Fatalf("stdout %q stderr %q", stdout, stderr)
	}
	last := evs[len(evs)-1].GetExited()
	if last.GetExitCode() != 3 || last.GetTimedOut() || last.GetEndTime() == nil {
		t.Fatalf("exited %v", last)
	}
}

func TestExecSignal(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	evs := h.runExec(execReq(t, "/bin/sh", "-c", "kill -KILL $$"))
	ex := evs[len(evs)-1].GetExited()
	if _, ok := ex.GetStatus().(*ownsandv1.ExecExited_Signal); !ok || ex.GetSignal() != int32(syscall.SIGKILL) {
		t.Fatalf("exited %v", ex)
	}
}

// largeOutputSize is the number of zero bytes that the large output fixture
// writes to stdout.
const largeOutputSize = 300000

// checkZeroOutput requires stdout chunks of at most 64 KiB at contiguous
// offsets that hold exactly size zero bytes, followed by a successful exit.
func checkZeroOutput(evs []*ownsandv1.ExecEvent, size int) error {
	var next int
	for _, ev := range evs {
		out := ev.GetStdout()
		if out == nil {
			continue
		}
		data := out.GetData()
		if out.GetOffset() != int64(next) || len(data) > 64<<10 {
			return fmt.Errorf("chunk offset %d size %d, want offset %d", out.GetOffset(), len(data), next)
		}
		if i := bytes.IndexFunc(data, func(r rune) bool { return r != 0 }); i >= 0 {
			return fmt.Errorf("nonzero byte at offset %d", next+i)
		}
		next += len(data)
	}
	if next != size {
		return fmt.Errorf("got %d bytes, want %d", next, size)
	}
	if len(evs) == 0 {
		return errors.New("no events")
	}
	// The exit code accessor returns zero for a missing event or a signal, so
	// check the event and status types too.
	last := evs[len(evs)-1].GetExited()
	status, ok := last.GetStatus().(*ownsandv1.ExecExited_ExitCode)
	if !ok || status.ExitCode != 0 || last.GetTimedOut() {
		return fmt.Errorf("terminal event %v, want exit code 0", evs[len(evs)-1])
	}
	return nil
}

func TestExecLargeOutputChunks(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	evs := h.runExec(execReq(t, "/bin/sh", "-c", fmt.Sprintf("head -c %d /dev/zero", largeOutputSize)))
	if err := checkZeroOutput(evs, largeOutputSize); err != nil {
		t.Fatal(err)
	}
}

func TestCheckZeroOutputRejects(t *testing.T) {
	t.Parallel()
	stdout := func(data ...byte) *ownsandv1.ExecEvent {
		return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: data}}}
	}
	exited := func(ex *ownsandv1.ExecExited) *ownsandv1.ExecEvent {
		return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: ex}}
	}
	success := exited(&ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{}})
	failed := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Failed{Failed: &ownsandv1.ExecFailed{}}}

	if err := checkZeroOutput([]*ownsandv1.ExecEvent{stdout(0, 0), success}, 2); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]*ownsandv1.ExecEvent{
		"nonzero data":  {stdout(0, 1), success},
		"failed event":  {stdout(0, 0), failed},
		"nonzero exit":  {stdout(0, 0), exited(&ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 1}})},
		"signal":        {stdout(0, 0), exited(&ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_Signal{Signal: 9}})},
		"no exit event": {stdout(0, 0)},
	}
	for name, evs := range cases {
		if checkZeroOutput(evs, 2) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestExecStartFailures(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	cases := []struct {
		req  *ownsandv1.ExecRequest
		want ownsandv1.ExecFailureReason
	}{
		{execReq(t, "/nonexistent/program"), ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND},
		{execReq(t, "no-such-program-ownsand"), ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND},
		{execReq(t, "/dev/null"), ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PERMISSION_DENIED},
	}
	bad := execReq(t, "/bin/true")
	bad.WorkingDirectory = "/nonexistent/dir"
	cases = append(cases, struct {
		req  *ownsandv1.ExecRequest
		want ownsandv1.ExecFailureReason
	}{bad, ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_WORKING_DIRECTORY_INVALID})
	for _, c := range cases {
		evs := h.runExec(c.req)
		if len(evs) != 2 || evs[0].GetStarted() == nil || evs[1].GetFailed().GetReason() != c.want {
			t.Errorf("%v: events %v", c.req.GetCommand(), evs)
		}
	}
}

func TestExecWorkingDirectory(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	file := filepath.Join(t.TempDir(), "plain-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		dir  string
	}{
		{"missing", filepath.Join(t.TempDir(), "missing")},
		{"regular file", file},
		{"below a regular file", filepath.Join(file, "child")},
	}
	for _, c := range cases {
		req := execReq(t, "/bin/true")
		req.WorkingDirectory = c.dir
		evs := h.runExec(req)
		if len(evs) != 2 || evs[0].GetStarted() == nil ||
			evs[1].GetFailed().GetReason() != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_WORKING_DIRECTORY_INVALID {
			t.Errorf("%s: events %v", c.name, evs)
		}
	}
}

func TestExecWorkingDirectoryInspectionFailure(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	h := newHarness(t, nil)
	locked := t.TempDir()
	dir := filepath.Join(locked, "work")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	req := execReq(t, "/bin/true")
	req.WorkingDirectory = dir
	assertWorkingDirectoryUninspectable(t, h.runExec(req), dir)
}

func TestExecWorkingDirectorySyntheticInspectionError(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	dir := t.TempDir()
	h.srv.execs.mu.Lock()
	h.srv.execs.statWorkingDirectory = func(name string) (fs.FileInfo, error) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: syscall.EIO}
	}
	h.srv.execs.mu.Unlock()
	req := execReq(t, "/bin/true")
	req.WorkingDirectory = dir
	assertWorkingDirectoryUninspectable(t, h.runExec(req), dir)
}

// assertWorkingDirectoryUninspectable checks that an inspection error that is
// not an absent path is OTHER and that the message names no path.
func assertWorkingDirectoryUninspectable(t *testing.T, evs []*ownsandv1.ExecEvent, dir string) {
	t.Helper()
	if len(evs) != 2 || evs[0].GetStarted() == nil {
		t.Fatalf("events %v", evs)
	}
	failed := evs[1].GetFailed()
	if failed.GetReason() != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER {
		t.Fatalf("reason %v, want OTHER", failed)
	}
	if failed.GetMessage() != "working directory could not be inspected" || strings.Contains(failed.GetMessage(), dir) {
		t.Fatalf("message %q", failed.GetMessage())
	}
}

func TestExecTimeoutTerminatesWithSIGTERM(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	req := execReq(t, "/bin/sh", "-c", "sleep 30")
	req.Timeout = durationpb.New(100 * time.Millisecond)
	start := time.Now()
	evs := h.runExec(req)
	ex := evs[len(evs)-1].GetExited()
	if !ex.GetTimedOut() || ex.GetSignal() != int32(syscall.SIGTERM) {
		t.Fatalf("exited %v", ex)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("timeout took too long")
	}
}

func TestExecTimeoutKillsAfterDelayedTrapSetup(t *testing.T) {
	t.Parallel()
	const message = "exec process group did not stop after SIGTERM; killing"
	h, handler, release := blockExecDiagnostic(t, message)
	h.srv.execs.mu.Lock()
	h.srv.execs.killGrace = 300 * time.Millisecond
	h.srv.execs.mu.Unlock()
	armed := controlExecTimeout(h)
	ready := filepath.Join(t.TempDir(), "leader.pid")
	// Delay trap installation past the former 200 ms first timeout.
	req := execReq(t, "/bin/sh", "-c", `sleep 0.6
trap '' TERM
printf '%s\n' "$$" > "$READY_FILE"
exec sleep 30`)
	req.Env = map[string]string{"READY_FILE": ready}
	req.Timeout = durationpb.New(200 * time.Millisecond)
	collect := h.startExecWithin(req)
	readPidFile(t, ready)
	deliverExecTimeout(t, armed)
	waitForExecDiagnostic(t, message, handler.entered)
	evs := collect()
	ex := evs[len(evs)-1].GetExited()
	if !ex.GetTimedOut() || ex.GetSignal() != int32(syscall.SIGKILL) {
		t.Fatalf("expected SIGKILL before unblocking %q, got %v", message, ex)
	}
	waitForEscalation(t, &h.srv.execs.escalations)
	release()
}

// pidRunning reports whether pid is a live process. A zombie that nothing
// reaped counts as dead, because the kill already took effect.
func pidRunning(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	if stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		if i := strings.LastIndexByte(string(stat), ')'); i >= 0 && strings.HasPrefix(strings.TrimSpace(string(stat)[i+1:]), "Z") {
			return false
		}
	}
	return true
}

// readPidFile waits for the fixture to write the pid of its background child.
func readPidFile(t *testing.T, path string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pid, err := waitForExecPID(ctx, path)
	if err != nil {
		t.Fatalf("wait for pid file %s: %v", path, err)
	}
	return pid
}

func waitForExecPID(ctx context.Context, path string) (int, error) {
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		if b, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
				return pid, nil
			}
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-poll.C:
		}
	}
}

func TestExecTimeoutReadinessWaitIsBounded(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	armed := controlExecTimeout(h)
	req := execReq(t, "/bin/sleep", "30")
	req.Timeout = durationpb.New(10 * time.Millisecond)
	collect := h.startExecWithin(req)
	missing := filepath.Join(t.TempDir(), "missing.pid")
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := waitForExecPID(ctx, missing); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected missing readiness to hit its deadline, got %v", err)
	}
	deliverExecTimeout(t, armed)
	evs := collect()
	if ex := evs[len(evs)-1].GetExited(); !ex.GetTimedOut() || ex.GetSignal() != int32(syscall.SIGTERM) {
		t.Fatalf("exited %v", ex)
	}
}

func TestExecTimeoutKillsGroupAfterParentExits(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	grace := time.Second
	h.srv.execs.mu.Lock()
	h.srv.execs.killGrace = grace
	h.srv.execs.mu.Unlock()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	// The leader exits on SIGTERM while its background child ignores SIGTERM.
	// The child has no output pipe, so cmd.Wait returns when the leader exits.
	// The child installs its trap after the former 500 ms first timeout.
	script := `trap 'exit 0' TERM
sh -c 'sleep 0.6; trap "" TERM; printf "%s\n" "$$" > "$1"; exec sleep 30' sh "$PID_FILE" >/dev/null 2>&1 &
while :; do sleep 0.05; done`
	req := execReq(t, "/bin/sh", "-c", script)
	req.Env = map[string]string{"PID_FILE": pidFile}
	req.Timeout = durationpb.New(500 * time.Millisecond)
	armed := controlExecTimeout(h)
	collect := h.startExecWithin(req)
	childPid := readPidFile(t, pidFile)
	deliverExecTimeout(t, armed)
	evs := collect()
	if err := requireExplicitZeroExit(evs[len(evs)-1], true); err != nil {
		t.Fatal(err)
	}
	// What the consumer sees of the child depends on its own scheduling, not
	// on the order of the producer: a slow consumer can read the exited event
	// after the grace period ended and the child is already dead. The
	// ordering of the event and the SIGKILL is covered with an injected timer
	// by TestExecTimeoutEscalationKillsGroupOnlyAfterGraceTimer. This test checks only
	// that the escalation still kills a group that survives its leader.
	deadline := time.Now().Add(grace + 5*time.Second)
	for pidRunning(childPid) {
		if time.Now().After(deadline) {
			t.Fatal("child ignoring SIGTERM survived the grace period")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestExecNoKillWhenCommandEndsBeforeTimeout(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	h.srv.execs.mu.Lock()
	h.srv.execs.killGrace = 100 * time.Millisecond
	h.srv.execs.mu.Unlock()
	pidFile, stopFile := execSurvivorFiles(t)
	req := execReq(t, append([]string{"/bin/sh", "-c", `"$@" >/dev/null 2>&1 & echo $! > "$PID_FILE"`, "sh"}, helperCommand()...)...)
	req.Env = map[string]string{
		"PID_FILE":        pidFile,
		helperModeEnv:     "sleep",
		helperPidFileEnv:  "",
		helperLifetimeEnv: helperLifetime.String(),
		helperStopFileEnv: stopFile,
		helperWaitFileEnv: "",
	}
	req.Timeout = durationpb.New(200 * time.Millisecond)
	// A real 200 ms timer raced the shell on a loaded runner: the timeout could
	// kill the command before it wrote the pid file. Hold the timeout until
	// the command has finished, and deliver it afterwards.
	armed := controlExecTimeout(h)
	collect := h.startExecWithin(req)
	evs := collect()
	childPid := readPidFile(t, pidFile)
	if err := requireExplicitSuccess(evs[len(evs)-1]); err != nil {
		t.Fatal(err)
	}
	// Neither the timeout nor the escalation may run for a finished command.
	// The exec stops its timer when the command ends, so delivery may report
	// that the timeout is no longer pending; a delivered timeout must still
	// not signal the finished command.
	select {
	case fire := <-armed:
		fire()
	case <-time.After(execFixtureBound):
		t.Fatal("the exec did not arm its timeout")
	}
	time.Sleep(time.Second)
	if !pidRunning(childPid) {
		t.Fatal("a command that ended before its timeout had its process group killed")
	}
}

func TestExecNoTimeoutWhenDescendantHoldsPipeAfterExit(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	h.srv.execs.mu.Lock()
	h.srv.execs.killGrace = 100 * time.Millisecond
	h.srv.execs.mu.Unlock()
	pidFile, stopFile := execSurvivorFiles(t)
	leaderFile := filepath.Join(filepath.Dir(pidFile), "leader.pid")
	// The descendant inherits the output pipes. Once Wait reaps the shell, the
	// guest must continue to drain its output without signaling the descendant.
	req := execReq(t, append([]string{"/bin/sh", "-c", `"$@" &
printf '%s\n' "$!" > "$PID_FILE"
printf '%s\n' "$$" > "$LEADER_FILE"`, "sh"}, helperCommand()...)...)
	req.Env = map[string]string{
		"PID_FILE":        pidFile,
		"LEADER_FILE":     leaderFile,
		helperModeEnv:     "sleep",
		helperPidFileEnv:  "",
		helperLifetimeEnv: helperLifetime.String(),
		helperStopFileEnv: stopFile,
		helperWaitFileEnv: "",
	}
	req.Timeout = durationpb.New(300 * time.Millisecond)
	armed := controlExecTimeout(h)
	collect := h.startExecWithin(req)
	leaderPid := readPidFile(t, leaderFile)
	childPid := readPidFile(t, pidFile)
	waitFor(t, "the foreground shell to be reaped", func() bool {
		return errors.Is(syscall.Kill(leaderPid, 0), syscall.ESRCH)
	})
	log, ok := h.srv.execs.lookup(req.GetExecId())
	if !ok {
		t.Fatal("exec log is missing")
	}
	if ev := log.Final(); ev != nil {
		t.Fatalf("exec ended before timeout delivery during drain: %v", ev)
	}
	deliverExecTimeout(t, armed)
	if ev := log.Final(); ev != nil {
		t.Fatalf("timeout ended the exec while the drain was pending: %v", ev)
	}
	evs := collect()
	if err := requireExplicitSuccess(evs[len(evs)-1]); err != nil {
		t.Fatal(err)
	}
	if !pidRunning(childPid) {
		t.Fatal("a command that exited before its timeout had its process group signaled")
	}
}

// firstExecExchangeTimeout bounds the first exec exchange of a test stream.
const firstExecExchangeTimeout = 10 * time.Second

// execFixtureLifetime is the request timeout of a fixture child that waits for
// a release file. It outlasts the stream deadlines of those tests, so a child
// that nobody released still ends within a bound, and cleanup that waits for
// the exec returns, instead of waiting for the package timeout.
const execFixtureLifetime = 30 * time.Second

// releaseFixtureChild creates the release file that ends a fixture child and
// reports a failed write, because a child that is not released stays alive
// until its lifetime ends.
func releaseFixtureChild(t *testing.T, release string) {
	t.Helper()
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Errorf("release fixture child: %v", err)
	}
}

// unexpectedFirstFrame is the error awaitStarted returns when the first frame
// of the stream is not an exec started event. It carries the received frame so
// that a test can tell this failure apart from a failed receive.
type unexpectedFirstFrame struct {
	frame *ownsandv1.DataFrame
}

func (e *unexpectedFirstFrame) Error() string {
	return fmt.Sprintf("first frame %v is not an exec started event", e.frame)
}

// awaitStarted receives the first frame of the stream and reports an error
// when it is not an exec started event, or when the stream context ends first.
// A frame that is not a started event is reported as *unexpectedFirstFrame; a
// failed receive keeps its own error wrapped.
func (s *stream) awaitStarted() error {
	resp, err := s.s.Receive()
	if err != nil {
		return fmt.Errorf("receive first exec event: %w", err)
	}
	if f := resp.GetFrame(); f.GetExecEvent().GetStarted() == nil {
		return &unexpectedFirstFrame{frame: f}
	}
	return nil
}

func TestAwaitStartedFailsOnMissingFirstEvent(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	s := h.open(ctx)
	start := time.Now()
	// Nothing is sent, so no first event arrives.
	if err := s.awaitStarted(); err == nil {
		t.Fatal("awaitStarted succeeded without a first event")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("missing first event took %v to fail", elapsed)
	}
	if ctx.Err() == nil {
		t.Fatal("stream context was not ended by its deadline")
	}
}

func TestAwaitStartedFailsOnUnexpectedFirstEvent(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), firstExecExchangeTimeout)
	defer cancel()
	s := h.open(ctx)
	s.send(1, &ownsandv1.AttachExecRequest{SandboxId: testSandbox, ExecId: newID(t)})
	err := s.awaitStarted()
	var unexpected *unexpectedFirstFrame
	if !errors.As(err, &unexpected) {
		t.Fatalf("awaitStarted error = %v, want the received unexpected first frame", err)
	}
	if got := unexpected.frame.GetStreamId(); got != 1 {
		t.Fatalf("first frame stream id = %d, want 1", got)
	}
	if got := unexpected.frame.GetError().GetCode(); got != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("first frame error code = %v, want %v", got, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND)
	}
	cancel()
	if ctx.Err() == nil {
		t.Fatal("stream context was not canceled")
	}
}

func TestExecRunsIndependentlyAndAttach(t *testing.T) {
	t.Parallel()
	// serveEnded receives one value for each Serve call that has returned on
	// the server side.
	serveEnded := make(chan struct{}, 4)
	h := newHarness(t, func(c *Config) { c.serveDone = func() { serveEnded <- struct{}{} } })
	markerPath := filepath.Join(t.TempDir(), "starts")
	req := execReq(t, "/bin/sh", "-c", `printf 'started\n' >> "$EXEC_MARKER" || exit 1
printf hello
sleep 0.3
printf world`)
	req.Env = map[string]string{"EXEC_MARKER": markerPath}
	requireOneStart := func() {
		t.Helper()
		marker, err := os.ReadFile(markerPath)
		if err != nil {
			t.Fatalf("read exec start marker: %v", err)
		}
		if string(marker) != "started\n" {
			t.Fatalf("exec start marker %q, want one start", marker)
		}
	}

	// The deadline bounds the first exchange; the deferred cancel releases the
	// first stream on every path. The explicit cancel below is idempotent.
	ctx, cancel := context.WithTimeout(context.Background(), firstExecExchangeTimeout)
	defer cancel()
	s := h.open(ctx)
	s.send(1, req)
	if err := s.awaitStarted(); err != nil {
		t.Fatal(err)
	}
	// End the first stream the way the production client does: close the
	// request body, then cancel the call. The command keeps running. Attach
	// only after the server finished the first Serve call, so that the attach
	// cannot overlap a handler that still serves the first stream.
	if err := s.s.CloseRequest(); err != nil {
		t.Fatalf("close first request body: %v", err)
	}
	cancel()
	select {
	case <-serveEnded:
	case <-time.After(firstExecExchangeTimeout):
		t.Fatal("the first Serve call did not return after the stream ended")
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	s2 := h.open(ctx2)
	s2.send(5, &ownsandv1.AttachExecRequest{SandboxId: testSandbox, ExecId: req.GetExecId(), StdoutOffset: 2})
	evs := s2.collectExec()
	stdout, _ := outputs(evs)
	if stdout != "lloworld" {
		t.Fatalf("attach events %v", evs)
	}
	if err := requireExplicitSuccess(evs[len(evs)-1]); err != nil {
		t.Fatalf("attach events %v: %v", evs, err)
	}
	requireOneStart()

	// A repeated exec request attaches from offset 0 and does not run the
	// command again.
	evs = h.runExec(req)
	if stdout, _ := outputs(evs); stdout != "helloworld" {
		t.Fatalf("repeated exec stdout %q", stdout)
	}
	if err := requireExplicitSuccess(evs[len(evs)-1]); err != nil {
		t.Fatalf("repeated exec: %v", err)
	}
	requireOneStart()

	s2.send(6, &ownsandv1.AttachExecRequest{SandboxId: testSandbox, ExecId: newID(t)})
	if f := s2.recv(); f.GetStreamId() != 6 || f.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("unknown attach %v", f)
	}
}

func TestExecRetention(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	req := execReq(t, "/bin/true")
	h.runExec(req)
	h.clock.Advance(9 * time.Minute)
	h.srv.Sweep()
	if _, ok := h.srv.execs.lookup(req.GetExecId()); !ok {
		t.Fatal("exec forgotten before 10 minutes")
	}
	h.clock.Advance(2 * time.Minute)
	h.srv.Sweep()
	if _, ok := h.srv.execs.lookup(req.GetExecId()); ok {
		t.Fatal("exec kept after 10 minutes")
	}
}

// TestExecKeepalive checks that a silent exec produces a keepalive event. The
// command stays alive until the test sees a keepalive after the start event,
// or until cleanup releases it, so a delayed Serve reader cannot observe an
// exec that already ended without any idle time.
func TestExecKeepalive(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(c *Config) { c.KeepaliveInterval = 50 * time.Millisecond })
	release := filepath.Join(t.TempDir(), "release")
	// Registered after newHarness, so it runs before the harness cleanup that
	// waits for the exec: a failing test never leaves the fixture running.
	t.Cleanup(func() { releaseFixtureChild(t, release) })
	req := execReq(t, "/bin/sh", "-c", `while [ ! -e "$RELEASE" ]; do sleep 0.02; done`)
	req.Env = map[string]string{"RELEASE": release}
	req.Timeout = durationpb.New(execFixtureLifetime)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s := h.open(ctx)
	s.send(1, req)

	started := false
	for {
		f := s.recv()
		if f.GetError() != nil {
			t.Fatalf("error frame: %v", f.GetError())
		}
		ev := f.GetExecEvent()
		switch ev.GetEvent().(type) {
		case *ownsandv1.ExecEvent_Started:
			started = true
		case *ownsandv1.ExecEvent_Keepalive:
			if !started {
				// The log records the start event only after the process
				// spawned, so a slow spawn legitimately gets keepalives
				// first. Only a keepalive after the start event counts.
				continue
			}
			if err := os.WriteFile(release, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			// The command is released: it must now exit successfully.
			for {
				ev := s.recv().GetExecEvent()
				switch ev.GetEvent().(type) {
				case *ownsandv1.ExecEvent_Failed:
					t.Fatalf("exec failed after release: %v", ev.GetFailed())
				case *ownsandv1.ExecEvent_Exited:
					if err := requireExplicitSuccess(ev); err != nil {
						t.Fatalf("exec after release: %v", err)
					}
					return
				}
			}
		case *ownsandv1.ExecEvent_Failed:
			t.Fatalf("exec failed before a keepalive: %v", ev.GetFailed())
		case *ownsandv1.ExecEvent_Exited:
			t.Fatal("command exited before a keepalive although it was held open")
		}
	}
}

func TestCommandEnvOverridesHelperEnv(t *testing.T) { //nolint:paralleltest // Changes the process environment.
	// Not parallel: t.Setenv changes the process environment read by commandEnv.
	const overrideKey = "OWNSAND_GUEST_TEST_VAR"
	const keepKey = "OWNSAND_GUEST_TEST_KEEP"
	t.Setenv(overrideKey, "helper")
	t.Setenv(keepKey, "helper")

	overrideCount := 0
	keepFound := false
	for _, entry := range commandEnv(map[string]string{overrideKey: "request"}) {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch key {
		case overrideKey:
			overrideCount++
			if value != "request" {
				t.Errorf("%s = %q, want %q", key, value, "request")
			}
		case keepKey:
			keepFound = true
			if value != "helper" {
				t.Errorf("%s = %q, want %q", key, value, "helper")
			}
		}
	}
	if overrideCount != 1 {
		t.Errorf("found %d entries for %s, want 1", overrideCount, overrideKey)
	}
	if !keepFound {
		t.Errorf("missing inherited environment entry for %s", keepKey)
	}
}

// TestServeOversizeFrameEndsStreamWhileExecRuns checks that a frame above the
// receive limit ends the Serve stream with resource_exhausted at once, also
// while an exec of that stream still runs, and that the exec keeps running.
func TestServeOversizeFrameEndsStreamWhileExecRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	release := filepath.Join(t.TempDir(), "release")
	// The exec ends only after the test creates the release file, so a Serve
	// that waits for its handlers before it cancels them cannot return
	// within the deadline below.
	req := execReq(t, "/bin/sh", "-c", `printf ready; while [ ! -e "$RELEASE" ]; do sleep 0.02; done; printf done`)
	req.Env = map[string]string{"RELEASE": release}
	req.Timeout = durationpb.New(execFixtureLifetime)
	t.Cleanup(func() { releaseFixtureChild(t, release) })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s := h.open(ctx)
	s.send(1, req)
	if f := s.recv(); f.GetExecEvent().GetStarted() == nil {
		t.Fatalf("first frame %v", f)
	}

	s.sendOversizeFrame()
	start := time.Now()
	var err error
	for err == nil {
		_, err = s.s.Receive()
	}
	if code := errorCode(err); code != connect.CodeResourceExhausted {
		t.Fatalf("receive error %v (code %v) after %v", err, code, time.Since(start))
	}
	if ctx.Err() != nil {
		t.Fatalf("stream error arrived only when the deadline ended: %v", err)
	}

	// The exec outlives the stream: it is still running, and an attach on a
	// new stream returns the kept output and the result.
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	s2 := h.open(ctx2)
	defer s2.s.CloseRequest()
	s2.send(3, &ownsandv1.AttachExecRequest{SandboxId: testSandbox, ExecId: req.GetExecId()})
	evs := s2.collectExec()
	if stdout, _ := outputs(evs); stdout != "readydone" {
		t.Fatalf("attach events %v", evs)
	}
	if err := requireExplicitSuccess(evs[len(evs)-1]); err != nil {
		t.Fatalf("attach events %v: %v", evs, err)
	}
}
