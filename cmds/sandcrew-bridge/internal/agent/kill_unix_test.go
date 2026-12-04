// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package agent

import (
	"bufio"
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

func TestKillEndsAToolThatIgnoresSIGTERM(t *testing.T) {
	old := killGrace
	killGrace = 300 * time.Millisecond
	defer func() { killGrace = old }()

	for _, tc := range []struct {
		name, leader string
	}{
		{"adapter exits first", "exit 7"},
		{"explicit stop", "wait"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The tool inherits stdout as a liveness pipe. It signals
			// readiness after installing the trap. Ignored signals stay
			// ignored across exec.
			script := `(trap '' TERM; echo ready; exec sleep 60 2>/dev/null) & ` + tc.leader
			process, err := ExecProcess("sh", []string{"-c", script}, t.TempDir(), nil, io.Discard)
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
				<-process.Kill()
				<-reaped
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
			if tc.leader != "wait" {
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
			if tc.leader == "wait" {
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
