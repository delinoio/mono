// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package agent

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
)

// startObservedLeader starts script as a group leader. The returned reader
// ends when every process that holds the stdout of the script ended.
func startObservedLeader(t *testing.T, script string) (*exec.Cmd, groupBackend, *bufio.Reader) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	procgroup.Set(cmd)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = writer
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	t.Cleanup(func() {
		// Signal the group only while the leader is an unreaped child: the
		// reap under test leaves cmd.ProcessState nil in some cases.
		var status syscall.WaitStatus
		if pid, err := syscall.Wait4(cmd.Process.Pid, &status, syscall.WNOHANG, nil); err == nil && pid == 0 {
			_ = procgroup.Signal(cmd.Process, syscall.SIGKILL)
			_ = cmd.Wait()
		}
		reader.Close()
	})
	if err := reader.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return cmd, newBackend(cmd), bufio.NewReader(reader)
}

// TestObserveReportsALeaderThatSomethingElseReaped drives the real observer
// into its failure: the test takes the reap, so the leader is not observable.
func TestObserveReportsALeaderThatSomethingElseReaped(t *testing.T) {
	t.Parallel()
	cmd, backend, _ := startObservedLeader(t, "exit 0")
	var status syscall.WaitStatus
	if _, err := syscall.Wait4(cmd.Process.Pid, &status, 0, nil); err != nil {
		t.Fatal(err)
	}
	exit, observed, err := backend.observe()
	if observed != observationLost || err == nil || exit != (Exit{}) {
		t.Fatalf("observe() = %+v, %d, %v, want a lost observation", exit, observed, err)
	}
	if exit := backend.reapLost(); exit.Code != -1 || exit.Signal == "" {
		t.Fatalf("reapLost() = %+v, want the wait error", exit)
	}
}

func TestReapLostEndsTheGroupOfALeaderThatStillRuns(t *testing.T) {
	t.Parallel()
	// The leader execs a second sleep: a shell that waits for the tool could
	// exit on its own between the two deliveries of the group signal.
	_, backend, stdout := startObservedLeader(t, "sleep 60 & echo ready; exec sleep 60")
	if line, err := stdout.ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("readiness = %q, %v", line, err)
	}
	if exit := backend.reapLost(); exit != (Exit{Code: -1, Signal: "killed"}) {
		t.Fatalf("reapLost() = %+v, want SIGKILL", exit)
	}
	if _, err := stdout.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("the group of the leader still holds stdout: %v", err)
	}
}

func TestReapLostKeepsTheStatusOfAnExitedLeader(t *testing.T) {
	t.Parallel()
	_, backend, _ := startObservedLeader(t, "exit 3")
	// Observe without reaping first, so that the leader has exited.
	if _, observed, err := backend.observe(); observed != observationRetained {
		t.Fatalf("observe() = %d, %v, want the retained leader", observed, err)
	}
	if exit := backend.reapLost(); exit != (Exit{Code: 3}) {
		t.Fatalf("reapLost() = %+v, want code 3", exit)
	}
}
