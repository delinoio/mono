// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// pipeHolderCleanupTimeout bounds how long a test waits for a killed pipe
// holder to disappear.
const pipeHolderCleanupTimeout = 5 * time.Second

// pipeHolder is a synthetic child process that keeps the stdout pipe of a fake
// command open until the test ends. The fake command starts it as a background
// job, so it is a distinct process that survives when the shell of the fake
// command exits or is killed. The holder blocks in a shell builtin that reads
// from a FIFO nobody writes to, so it starts no child process of its own.
//
// The fake command records the holder PID in a file right after it starts the
// holder. The cleanup that newPipeHolder registers kills that process and
// waits until it is gone, so no fixture child outlives its test. Only a kill
// that lands between the fork of the holder and the write of the PID file can
// leave a holder behind. That window is a few microseconds of the shell.
type pipeHolder struct {
	pidFile  string
	holdFifo string
}

// newPipeHolder returns a holder whose files live in a test temporary
// directory and registers the cleanup that kills it. Call it before the fake
// command runs, so that a failure at any later point still removes the holder.
func newPipeHolder(t *testing.T) *pipeHolder {
	t.Helper()
	dir := t.TempDir()
	h := &pipeHolder{
		pidFile:  filepath.Join(dir, "holder.pid"),
		holdFifo: filepath.Join(dir, "holder.fifo"),
	}
	if err := syscall.Mkfifo(h.holdFifo, 0o600); err != nil {
		t.Fatalf("create the pipe holder FIFO: %v", err)
	}
	t.Cleanup(func() {
		if err := h.stop(pipeHolderCleanupTimeout); err != nil {
			t.Errorf("stop the pipe holder: %v", err)
		}
	})
	return h
}

// startScript returns shell commands for a fake command. They start the holder
// as a background job and record its PID. The paths come from t.TempDir and
// contain no single quote.
func (h *pipeHolder) startScript() string {
	return "sh -c 'read _ < \"$1\"' holder '" + h.holdFifo + "' &\n" +
		"echo $! > '" + h.pidFile + "'\n"
}

// stop kills the holder and waits up to wait until it is gone. It is safe to
// call more than once, and before the fake command started the holder.
func (h *pipeHolder) stop(wait time.Duration) error {
	raw, err := os.ReadFile(h.pidFile)
	if err != nil {
		// The fake command never reached the point where it started the holder.
		return nil
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return errors.New("the pipe holder PID file does not hold a PID: " + strings.TrimSpace(string(raw)))
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	deadline := time.Now().Add(wait)
	for !holderGone(pid) {
		if time.Now().After(deadline) {
			return errors.New("the pipe holder " + strconv.Itoa(pid) + " is still alive after " + wait.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// holderGone reports whether the killed holder no longer runs. A zombie counts
// as gone: when the shell that started the holder has already exited and the
// init process of a container does not reap orphans, the killed holder stays a
// zombie, and kill(pid, 0) keeps succeeding for it although it holds no pipe
// or other resource. The process state comes from ps, which exists on Linux
// and macOS; a failing ps (no such process) also counts as gone.
func holderGone(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return true
	}
	state := strings.TrimSpace(string(out))
	return state == "" || strings.HasPrefix(state, "Z")
}
