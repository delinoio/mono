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
	// envInterruptFixtureGate makes the fixture hold run between the first
	// interrupt and the next read of the interrupt channel until the parent
	// releases it.
	envInterruptFixtureGate = "OWNSAND_TEST_INTERRUPT_FIXTURE_GATE"
	fixtureReady            = 'R'
	cancellationObserved    = 'X'
	firstInterruptHeld      = 'H'
	firstInterruptHandled   = 'I'
	gateRelease             = 'G'
)

func TestMain(m *testing.M) {
	if os.Getenv(envRunInterruptFixture) == "1" {
		// The parent passes the status pipe as the first ExtraFile and, in the
		// gated mode, the gate pipe as the second.
		status := os.NewFile(3, "interrupt fixture status")
		gated := os.Getenv(envInterruptFixtureGate) == "1"
		var gate *os.File
		if gated {
			gate = os.NewFile(4, "interrupt fixture gate")
		}
		observed := make(chan struct{})
		hooks := interruptHooks{
			afterFirstInterrupt: func() {
				_, _ = status.Write([]byte{firstInterruptHandled})
			},
		}
		if gated {
			hooks.afterCancel = func() {
				// Hold run here until the command has observed the
				// cancellation, so that the parent's second interrupt arrives
				// while run does not read the interrupt channel.
				<-observed
				_, _ = status.Write([]byte{firstInterruptHeld})
				var release [1]byte
				_, _ = gate.Read(release[:])
			}
			// The gated mode reports the hold, and the release ends it; the
			// plain acknowledgement is not part of this mode.
			hooks.afterFirstInterrupt = nil
		}
		os.Exit(run(func(ctx context.Context, _ []string) int {
			if gated {
				go func() {
					<-ctx.Done()
					_, _ = status.Write([]byte{cancellationObserved})
					close(observed)
				}()
			}
			if _, err := status.Write([]byte{fixtureReady}); err != nil {
				return 1
			}
			// The parent holds stdin open without writing to it. This read
			// stays blocked even after the first interrupt cancels the context.
			var release [1]byte
			_, _ = os.Stdin.Read(release[:])
			return 0
		}, hooks))
	}
	os.Exit(m.Run())
}

func TestSecondInterruptEndsACommandThatIgnoresTheFirst(t *testing.T) {
	runSecondInterruptTest(t, false, false)
}

// TestSecondInterruptAfterInheritedIgnore starts the fixture with SIGINT
// ignored, as `nohup` or a shell trap does. The second interrupt must still end
// the command, with exit status 130 because no default action applies.
func TestSecondInterruptAfterInheritedIgnore(t *testing.T) {
	runSecondInterruptTest(t, true, false)
}

// TestSecondInterruptBeforeRunReadsAgain sends the second interrupt while the
// command stays blocked and run has not read the interrupt channel again since
// the first interrupt. The signal must stay queued and end the process.
func TestSecondInterruptBeforeRunReadsAgain(t *testing.T) {
	runSecondInterruptTest(t, false, true)
}

// TestSecondInterruptBeforeRunReadsAgainAfterInheritedIgnore is the same case
// for a process that started with SIGINT ignored.
func TestSecondInterruptBeforeRunReadsAgainAfterInheritedIgnore(t *testing.T) {
	runSecondInterruptTest(t, true, true)
}

func runSecondInterruptTest(t *testing.T, inheritedIgnore, gated bool) {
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
	var gateWriter *os.File
	if gated {
		gateReader, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("create the gate pipe: %v", err)
		}
		gateWriter = w
		defer gateWriter.Close()
		defer gateReader.Close()
		cmd.ExtraFiles = append(cmd.ExtraFiles, gateReader)
		cmd.Env = append(cmd.Env, envInterruptFixtureGate+"=1")
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("create the fixture gate: %v", err)
	}
	startErr := cmd.Start()
	// Close the parent's copy so a child exit produces EOF on the reader.
	_ = statusWriter.Close()
	if gated {
		// The child holds the only read end of the gate.
		_ = cmd.ExtraFiles[1].Close()
	}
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
	if gated {
		waitForStatus(cancellationObserved, "cancellation by the first SIGINT")
		waitForStatus(firstInterruptHeld, "hold after the first SIGINT")
	} else {
		waitForStatus(firstInterruptHandled, "first SIGINT acknowledgement")
	}
	select {
	case <-ended:
		t.Fatalf("the command ended after the first SIGINT: %v", waitErr)
	case <-time.After(observationInterval):
	}

	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatalf("send the second SIGINT: %v", err)
	}
	if gated {
		// Give the runtime time to queue the signal, then release run. The
		// process must not end before the release, because run holds the only
		// registration and does not read from it.
		select {
		case <-ended:
			t.Fatalf("the command ended before run read the second SIGINT: %v", waitErr)
		case <-time.After(observationInterval):
		}
		if _, err := gateWriter.Write([]byte{gateRelease}); err != nil {
			t.Fatalf("release the hold: %v", err)
		}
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
