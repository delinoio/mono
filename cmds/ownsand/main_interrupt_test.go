// SPDX-License-Identifier: Apache-2.0

//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

const (
	envRunInterruptFixture = "OWNSAND_TEST_RUN_INTERRUPT_FIXTURE"
	fixtureReady           = 'R'
	firstInterruptHandled  = 'I'
)

func TestMain(m *testing.M) {
	if os.Getenv(envRunInterruptFixture) == "1" {
		// The parent passes the status pipe as the first ExtraFile.
		status := os.NewFile(3, "interrupt fixture status")
		os.Exit(run(func(context.Context, []string) int {
			if _, err := status.Write([]byte{fixtureReady}); err != nil {
				return 1
			}
			// The parent holds stdin open without writing to it. This read
			// stays blocked even after the first interrupt cancels the context.
			var release [1]byte
			_, _ = os.Stdin.Read(release[:])
			return 0
		}, func() {
			_, _ = status.Write([]byte{firstInterruptHandled})
		}))
	}
	os.Exit(m.Run())
}

func TestSecondInterruptEndsACommandThatIgnoresTheFirst(t *testing.T) {
	runSecondInterruptTest(t, false)
}

// TestSecondInterruptAfterInheritedIgnore starts the fixture with SIGINT
// ignored, as `nohup` or a shell trap does. The second interrupt must still end
// the command, with exit status 130 because no default action applies.
func TestSecondInterruptAfterInheritedIgnore(t *testing.T) {
	runSecondInterruptTest(t, true)
}

func runSecondInterruptTest(t *testing.T, inheritedIgnore bool) {
	const phaseTimeout = 30 * time.Second
	const observationInterval = 200 * time.Millisecond

	statusReader, statusWriter, err := os.Pipe()
	if err != nil {
		t.Fatalf("create the status pipe: %v", err)
	}
	defer statusReader.Close()
	defer statusWriter.Close()

	cmd := exec.Command(os.Args[0])
	if inheritedIgnore {
		// The shell ignores SIGINT and then execs the fixture, which inherits it.
		cmd = exec.Command("sh", "-c", `trap "" INT; exec "$0"`, os.Args[0])
	}
	cmd.ExtraFiles = []*os.File{statusWriter}
	cmd.Env = append(os.Environ(), envRunInterruptFixture+"=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("create the fixture gate: %v", err)
	}
	startErr := cmd.Start()
	// Close the parent's copy so a child exit produces EOF on the reader.
	_ = statusWriter.Close()
	if startErr != nil {
		t.Fatalf("start the command: %v", startErr)
	}

	var waitErr error
	ended := make(chan struct{})
	go func() { waitErr = cmd.Wait(); close(ended) }()
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		select {
		case <-ended:
		case <-time.After(phaseTimeout):
			t.Error("the command did not end during cleanup")
		}
	})

	waitForStatus := func(want byte, phase string) {
		t.Helper()
		if err := statusReader.SetReadDeadline(time.Now().Add(phaseTimeout)); err != nil {
			t.Fatalf("set the deadline for %s: %v", phase, err)
		}
		var status [1]byte
		if _, err := io.ReadFull(statusReader, status[:]); err != nil {
			t.Fatalf("wait for %s: %v", phase, err)
		}
		if status[0] != want {
			t.Fatalf("wait for %s: got status %q, want %q", phase, status[0], want)
		}
	}

	waitForStatus(fixtureReady, "fixture readiness")
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatalf("send the first SIGINT: %v", err)
	}
	waitForStatus(firstInterruptHandled, "first SIGINT acknowledgement")
	select {
	case <-ended:
		t.Fatalf("the command ended after the first SIGINT: %v", waitErr)
	case <-time.After(observationInterval):
	}

	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatalf("send the second SIGINT: %v", err)
	}
	select {
	case <-ended:
		var exitErr *exec.ExitError
		if !errors.As(waitErr, &exitErr) {
			t.Fatalf("the command ended without a signal: %v", waitErr)
		}
		if inheritedIgnore {
			if code := exitErr.ExitCode(); code != exitInterrupted {
				t.Fatalf("the command exited with %d, want %d", code, exitInterrupted)
			}
			return
		}
		status, ok := exitErr.Sys().(syscall.WaitStatus)
		if !ok || !status.Signaled() || status.Signal() != syscall.SIGINT {
			t.Fatalf("the command ended with %v, want termination by SIGINT", exitErr)
		}
	case <-time.After(phaseTimeout):
		t.Fatal("the command did not end after the second SIGINT")
	}
}
