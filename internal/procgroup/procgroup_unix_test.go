// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package procgroup

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"
)

const (
	fixtureIOTimeout = 5 * time.Second
	pidRecordSize    = 32
	reportFixturePID = `printf '%s\n' "$!"`
)

type signalFixture struct {
	cmd       *exec.Cmd
	out       *os.File
	stdout    *bufio.Reader
	stopChild *os.File
	wait      func() error
	stdoutEOF bool
}

func startSignalFixture(t *testing.T) *signalFixture {
	t.Helper()
	out, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = out.Close() })
	defer writer.Close()

	control, stopChild, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stopChild.Close() })
	defer control.Close()

	// The child keeps stdout open while it reads the private control pipe.
	// Closing the write end also stops a child outside the shell's group.
	cmd := exec.Command("sh", "-c", "(IFS= read -r _ <&3) &\n"+reportFixturePID+"\nwait")
	cmd.ExtraFiles = []*os.File{control}
	cmd.Stdout = writer
	Set(cmd)
	f := &signalFixture{
		cmd:       cmd,
		out:       out,
		stdout:    bufio.NewReaderSize(out, pidRecordSize),
		stopChild: stopChild,
		wait:      sync.OnceValue(cmd.Wait),
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !f.stdoutEOF {
			f.stop(t)
		}
		f.wait()
	})
	return f
}

func (f *signalFixture) stop(t *testing.T) {
	t.Helper()
	defer f.out.Close()
	_ = f.stopChild.Close()

	// Verify ownership before Wait releases the shell's PID.
	// Use the owned Process if the shell does not lead a dedicated group.
	leader := f.cmd.Process
	stoppedGroup := false
	if pgid, err := syscall.Getpgid(leader.Pid); err == nil && pgid == leader.Pid {
		stoppedGroup = syscall.Kill(-pgid, syscall.SIGKILL) == nil
	}
	if !stoppedGroup {
		if err := leader.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Errorf("stop fixture shell: %v", err)
		}
	}
	if err := f.drain(fixtureIOTimeout); err != nil {
		t.Errorf("drain fixture stdout during teardown: %v", err)
	}
}

func (f *signalFixture) readPID(timeout time.Duration) (int, error) {
	if err := f.out.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return 0, err
	}
	return readFixturePID(f.stdout)
}

func readFixturePID(stdout *bufio.Reader) (int, error) {
	record, err := stdout.ReadSlice('\n')
	if err != nil {
		return 0, fmt.Errorf("read child PID record: %w", err)
	}
	digits := record[:len(record)-1]
	for _, digit := range digits {
		if digit < '0' || digit > '9' {
			return 0, fmt.Errorf("invalid child PID %q", digits)
		}
	}
	// Unix pid_t is a signed 32-bit integer.
	pid, err := strconv.ParseUint(string(digits), 10, 31)
	if err != nil || pid == 0 {
		return 0, fmt.Errorf("invalid child PID %q", digits)
	}
	return int(pid), nil
}

func (f *signalFixture) checkGroup(childPID int) error {
	leaderPID := f.cmd.Process.Pid
	if pgid, err := syscall.Getpgid(leaderPID); err != nil || pgid != leaderPID {
		return fmt.Errorf("leader process group = %d, %v; want %d", pgid, err, leaderPID)
	}
	if pgid, err := syscall.Getpgid(childPID); err != nil || pgid != leaderPID {
		return fmt.Errorf("child process group = %d, %v; want %d", pgid, err, leaderPID)
	}
	return nil
}

func (f *signalFixture) drain(timeout time.Duration) error {
	if err := f.out.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	_, err := io.Copy(io.Discard, f.stdout)
	f.stdoutEOF = err == nil
	return err
}

// TestSignalStopsTheGroup starts a shell that starts a child, checks that
// both are in the group that Set created, and checks that one Signal to the
// leader stops the group. The child inherits the write end of the leader's
// stdout pipe, so reading the pipe to EOF succeeds only after both the shell
// and the child have died. A killed child that no init process reaps stays a
// zombie, but a zombie holds no file descriptors, so the check does not depend
// on reaping.
func TestSignalStopsTheGroup(t *testing.T) {
	t.Parallel()
	f := startSignalFixture(t)
	childPID := fixturePID(t, f)
	if err := f.checkGroup(childPID); err != nil {
		t.Fatal(err)
	}
	if err := Signal(f.cmd.Process, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if err := f.drain(fixtureIOTimeout); err != nil {
		t.Fatalf("wait for shell and child %d to close stdout: %v", childPID, err)
	}
	err := f.wait()
	state := f.cmd.ProcessState
	if state == nil {
		t.Fatalf("missing shell exit status: %v", err)
	}
	if ws, ok := state.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("leader did not stop with SIGKILL: %v", err)
	}
}

func fixturePID(t *testing.T, f *signalFixture) int {
	t.Helper()
	pid, err := f.readPID(fixtureIOTimeout)
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func TestSignalNilProcess(t *testing.T) {
	t.Parallel()
	if err := Signal(nil, syscall.SIGTERM); err != nil {
		t.Fatalf("Signal(nil) = %v", err)
	}
}
