// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package guest

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// processIsZombie checks the fixture's state independently of processExited.
func processIsZombie(pid int) bool {
	if runtime.GOOS == "darwin" {
		out, err := exec.Command("/bin/ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
		return err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
	}
	// The command name in /proc/<pid>/stat may hold spaces and parentheses.
	// The state field follows the last closing parenthesis.
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	return i >= 0 && i+2 < len(s) && s[i+2] == 'Z'
}

// TestProcessExitedSeesUnreapedChild pins the three states of a direct child
// that processExited reads: running, exited but not reaped, and reaped.
func TestProcessExitedSeesUnreapedChild(t *testing.T) {
	t.Parallel()
	release := filepath.Join(t.TempDir(), "release")
	// The shell waits for the release file, so the child runs until the test
	// creates it.
	cmd := exec.Command("/bin/sh", "-c", `while [ ! -e "$1" ]; do sleep 0.01; done; exit 3`, "sh", release)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	if processExited(cmd.Process) {
		t.Fatal("a running child was reported as exited")
	}
	releaseFixtureChild(t, release)
	waitFor(t, "the child to become a zombie", func() bool { return processIsZombie(cmd.Process.Pid) })
	if !processExited(cmd.Process) {
		t.Fatal("a child that exited and is not reaped yet was reported as running")
	}
	// The check must leave the exit status to cmd.Wait.
	_ = cmd.Wait()
	waited = true
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 3 {
		t.Fatalf("exit state after the exit check = %v, want exit code 3", cmd.ProcessState)
	}
	if !processExited(cmd.Process) {
		t.Fatal("a reaped child was reported as running")
	}
}

// TestExecNoTimeoutWhenChildExitedButIsNotReaped delivers the timeout in the
// window that follows the exit of the direct child and precedes the reap by
// cmd.Wait. The result must keep the real exit status, and the descendant of
// the command must stay alone.
func TestExecNoTimeoutWhenChildExitedButIsNotReaped(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	h.srv.execs.mu.Lock()
	h.srv.execs.killGrace = 100 * time.Millisecond
	h.srv.execs.mu.Unlock()
	descendantFile, stopFile := execSurvivorFiles(t)
	leaderFile := filepath.Join(filepath.Dir(descendantFile), "leader.pid")
	// The descendant inherits both output pipes and keeps them open until cleanup.
	req := execReq(t, append([]string{"/bin/sh", "-c", `printf '%s\n' "$$" > "$LEADER_FILE"
"$@" &
exit 3`, "sh"}, helperCommand()...)...)
	req.Env = map[string]string{
		"LEADER_FILE":     leaderFile,
		helperModeEnv:     "sleep",
		helperPidFileEnv:  descendantFile,
		helperLifetimeEnv: helperLifetime.String(),
		helperStopFileEnv: stopFile,
	}
	req.Timeout = durationpb.New(300 * time.Millisecond)
	// Pause at timer setup so the test can deliver the timeout after the shell
	// exits and before the exec calls cmd.Wait.
	armed := controlExecTimeout(h)
	resume := make(chan struct{})
	resumeWait := sync.OnceFunc(func() { close(resume) })
	defer resumeWait()
	h.srv.execs.mu.Lock()
	afterTimeout := h.srv.execs.timeoutAfterFunc
	h.srv.execs.timeoutAfterFunc = func(delay time.Duration, fire func()) func() bool {
		stop := afterTimeout(delay, fire)
		<-resume
		return stop
	}
	h.srv.execs.mu.Unlock()
	collect := h.startExecWithin(req)
	leaderPID := readPidFile(t, leaderFile)
	descendantPID := readPidFile(t, descendantFile)
	waitFor(t, "the shell to exit without a reap", func() bool { return processIsZombie(leaderPID) })
	deliverExecTimeout(t, armed)
	resumeWait()
	evs := collect()
	exit, ok := evs[len(evs)-1].GetEvent().(*ownsandv1.ExecEvent_Exited)
	if !ok || exit.Exited == nil {
		t.Fatalf("terminal event is not an exit: %v", evs[len(evs)-1])
	}
	if exit.Exited.GetTimedOut() {
		t.Fatalf("a command whose child exited before the timeout was timed out: %v", exit.Exited)
	}
	code, ok := exit.Exited.GetStatus().(*ownsandv1.ExecExited_ExitCode)
	if !ok || code.ExitCode != 3 {
		t.Fatalf("exit status = %v, want exit code 3", exit.Exited)
	}
	if !pidRunning(descendantPID) {
		t.Fatal("a command whose child exited before the timeout had its process group signaled")
	}
}
