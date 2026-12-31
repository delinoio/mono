// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package agent

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestKillEndsAToolThatIgnoresSIGTERM(t *testing.T) { //nolint:paralleltest // Not parallel: replaces killGrace.
	old := killGrace
	killGrace = 300 * time.Millisecond
	defer func() { killGrace = old }()

	for _, tc := range []struct {
		name string
		// leader is the script of the adapter after it started the tool.
		// ready is the part of the tool script that tells the adapter that
		// the trap is installed, if the adapter acts on it.
		leader, ready string
		exits         bool
	}{
		{"adapter exits first", `read _ < "$1"; exit 7`, `echo > "$1"; `, true},
		{"explicit stop", "wait", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The tool inherits stdout as a liveness pipe. It signals
			// readiness after installing the trap, on stdout for this test
			// and, when the adapter exits on its own, through a FIFO for the
			// adapter. That adapter waits for the FIFO before it exits: its
			// exit starts the group cleanup, and a SIGTERM that arrives
			// before the trap would end the tool instead of being ignored.
			// The explicit stop gets no FIFO: a reader killed by that stop
			// would turn the write into a SIGPIPE for the tool. Ignored
			// signals stay ignored across exec.
			dir := t.TempDir()
			fifo := filepath.Join(dir, "trapped")
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
			script := `(trap '' TERM; echo ready; ` + tc.ready + `exec sleep 60 2>/dev/null) & ` + tc.leader
			process, err := ExecProcess("sh", []string{"-c", script, "sh", fifo}, dir, nil, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			waited := make(chan Exit, 1)
			reaped := make(chan struct{})
			go func() {
				defer close(reaped)
				waited <- process.Wait()
			}()
			output := process.Stdout().(*os.File)
			t.Cleanup(func() {
				_ = output.Close()
				// Bound the waits: a stalled shutdown or a missing reap
				// must fail the test instead of hanging until the package
				// timeout after an earlier t.Fatal.
				select {
				case <-process.Kill():
				case <-time.After(5 * time.Second):
					t.Error("process group shutdown did not complete during cleanup")
				}
				select {
				case <-reaped:
				case <-time.After(5 * time.Second):
					t.Error("process was not reaped during cleanup")
				}
			})
			if err := output.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(output)
			if line, err := reader.ReadString('\n'); err != nil || line != "ready\n" {
				t.Fatalf("tool readiness = %q, %v", line, err)
			}

			// The cleanup of a leader that exits on its own starts at the
			// exit, so the grace period counts from there; an explicit stop
			// starts it at Kill. The exit reaches this test after the
			// cleanup started, so the check allows half of the grace for
			// that delay.
			started := time.Now()
			if tc.exits {
				select {
				case exit := <-waited:
					started = time.Now()
					if exit != (Exit{Code: 7}) {
						t.Fatalf("adapter exit = %+v, want code 7", exit)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("adapter did not exit")
				}
			}
			stopped := process.Kill()
			select {
			case <-stopped:
				if elapsed := time.Since(started); elapsed < killGrace/2 {
					t.Fatalf("shutdown took %s, want about the SIGTERM grace period", elapsed)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("process group shutdown did not complete")
			}
			if !tc.exits {
				select {
				case exit := <-waited:
					if exit.Signal != "terminated" {
						t.Fatalf("adapter exit = %+v, want SIGTERM", exit)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("adapter did not exit after explicit stop")
				}
			}
			// A zombie has no file descriptors. EOF also works on hosts
			// where init does not promptly reap orphaned tools.
			if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
				t.Fatalf("tool liveness pipe still open after escalation: %v", err)
			}
		})
	}
}

// TestReapExitDoesNotWaitForInheritedStderr checks that the exit of the
// adapter is reported without the stderr copy delay when a surviving child
// keeps the stderr of the adapter.
func TestReapExitDoesNotWaitForInheritedStderr(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	cmd := newCommand("sh", []string{"-c", "sleep 30 & exit 3"}, t.TempDir(), nil, io.Discard)
	cmd.WaitDelay = waitDelay
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }()
	start := time.Now()
	exit := reapExit(cmd)
	if elapsed := time.Since(start); elapsed >= waitDelay/2 {
		t.Fatalf("reapExit took %v, want well under waitDelay %v", elapsed, waitDelay)
	}
	if exit.Code != 3 {
		t.Fatalf("exit %+v, want code 3", exit)
	}
}
