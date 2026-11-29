// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package agent

import (
	"errors"
	"io"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
)

// TestKillEndsAToolThatIgnoresSIGTERM starts a leader that exits on SIGTERM
// and a child in its process group that ignores SIGTERM. Kill must still
// send SIGKILL to the group, and Wait must return only after that.
func TestKillEndsAToolThatIgnoresSIGTERM(t *testing.T) {
	old := killGrace
	killGrace = 300 * time.Millisecond
	defer func() { killGrace = old }()

	// The tool signals readiness after it ignores SIGTERM. The ignore
	// survives exec. The leader closes its stdout writer before waiting,
	// so only the tool holds the pipe open after the leader exits.
	script := `(trap '' TERM; printf .; exec sleep 60 2>/dev/null) & exec 1>&-; wait`
	process, err := ExecProcess("sh", []string{"-c", script}, t.TempDir(), nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	leader := process.(*execProcess)
	stdout := leader.stdout
	defer stdout.Close()
	defer func() {
		if t.Failed() {
			_ = procgroup.Signal(leader.cmd.Process, syscall.SIGKILL)
		}
	}()

	waited := make(chan Exit, 1)
	go func() { waited <- process.Wait() }()
	if err := stdout.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var ready [1]byte
	if _, err := io.ReadFull(stdout, ready[:]); err != nil {
		t.Fatalf("tool did not signal readiness: %v", err)
	}

	process.Kill()
	select {
	case <-waited:
	case <-time.After(10 * time.Second):
		t.Fatal("Wait did not return after Kill")
	}
	// Exit closes the tool's stdout writer even if the tool remains
	// unreaped. A running tool keeps the pipe open until the deadline.
	if err := stdout.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := stdout.Read(ready[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF from tool stdout after Kill, got %v", err)
	}
}
