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
	envRunInterruptFixture = "DELINO_TEST_RUN_INTERRUPT_FIXTURE"
	// envInterruptFixtureGate makes the fixture hold run between the first
	// interrupt and the next read of the interrupt channel until the parent
	// releases it.
	envInterruptFixtureGate = "DELINO_TEST_INTERRUPT_FIXTURE_GATE"
	// envInterruptFixtureEarlyGate makes the fixture hold run before its first
	// read of the interrupt channel until the parent releases it.
	envInterruptFixtureEarlyGate = "DELINO_TEST_INTERRUPT_FIXTURE_EARLY_GATE"
	fixtureReady                 = 'R'
	firstInterruptQueued         = 'Q'
	cancellationObserved         = 'X'
	firstInterruptHeld           = 'H'
	firstInterruptHandled        = 'I'
	gateRelease                  = 'G'
)

func init() {
	interruptFixture = func() bool {
		if os.Getenv(envRunInterruptFixture) != "1" {
			return false
		}
		// The parent passes the status pipe as the first ExtraFile and, in the
		// gated mode, the gate pipe as the second.
		status := os.NewFile(3, "interrupt fixture status")
		gated := os.Getenv(envInterruptFixtureGate) == "1"
		earlyGated := os.Getenv(envInterruptFixtureEarlyGate) == "1"
		var gate *os.File
		if gated || earlyGated {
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
		if earlyGated {
			hooks.beforeFirstReceive = func(queued <-chan os.Signal) {
				// Report when the first interrupt is on the channel, so that
				// the parent's second one is a separate dispatch.
				for len(queued) == 0 {
					time.Sleep(time.Millisecond)
				}
				_, _ = status.Write([]byte{firstInterruptQueued})
				var release [1]byte
				_, _ = gate.Read(release[:])
			}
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
		return true
	}
}

func TestSecondInterruptEndsACommandThatIgnoresTheFirst(t *testing.T) {
	t.Parallel()
	runSecondInterruptTest(t, false, gateNone)
}

// TestSecondInterruptAfterInheritedIgnore starts the fixture with SIGINT
// ignored, as `nohup` or a shell trap does. The second interrupt must still end
// the command, with exit status 130 because no default action applies.
func TestSecondInterruptAfterInheritedIgnore(t *testing.T) {
	t.Parallel()
	runSecondInterruptTest(t, true, gateNone)
}

// TestSecondInterruptBeforeRunReadsAgain sends the second interrupt while the
// command stays blocked and run has not read the interrupt channel again since
// the first interrupt. The signal must stay queued and end the process.
func TestSecondInterruptBeforeRunReadsAgain(t *testing.T) {
	t.Parallel()
	runSecondInterruptTest(t, false, gateAfterCancel)
}

// TestSecondInterruptBeforeRunReadsAgainAfterInheritedIgnore is the same case
// for a process that started with SIGINT ignored.
func TestSecondInterruptBeforeRunReadsAgainAfterInheritedIgnore(t *testing.T) {
	t.Parallel()
	runSecondInterruptTest(t, true, gateAfterCancel)
}

// TestSecondInterruptBeforeRunReadsTheFirst sends the second interrupt while
// the first one is still on the interrupt channel. Both signals must stay
// queued, so that the first cancels the command and the second ends the
// process.
func TestSecondInterruptBeforeRunReadsTheFirst(t *testing.T) {
	t.Parallel()
	runSecondInterruptTest(t, false, gateBeforeFirstReceive)
}

// TestSecondInterruptBeforeRunReadsTheFirstAfterInheritedIgnore is the same
// case for a process that started with SIGINT ignored.
func TestSecondInterruptBeforeRunReadsTheFirstAfterInheritedIgnore(t *testing.T) {
	t.Parallel()
	runSecondInterruptTest(t, true, gateBeforeFirstReceive)
}

// fixtureGate is the point where the fixture holds run until the parent sends
// the second interrupt.
type fixtureGate int

const (
	gateNone fixtureGate = iota
	gateAfterCancel
	gateBeforeFirstReceive
)

func runSecondInterruptTest(t *testing.T, inheritedIgnore bool, gate fixtureGate) {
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
	if gate != gateNone {
		gateReader, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("create the gate pipe: %v", err)
		}
		gateWriter = w
		defer gateWriter.Close()
		defer gateReader.Close()
		cmd.ExtraFiles = append(cmd.ExtraFiles, gateReader)
		gateEnv := envInterruptFixtureGate
		if gate == gateBeforeFirstReceive {
			gateEnv = envInterruptFixtureEarlyGate
		}
		cmd.Env = append(cmd.Env, gateEnv+"=1")
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("create the fixture gate: %v", err)
	}
	startErr := cmd.Start()
	// Close the parent's copy so a child exit produces EOF on the reader.
	_ = statusWriter.Close()
	if gate != gateNone {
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
	switch gate {
	case gateNone:
		waitForStatus(firstInterruptHandled, "first SIGINT acknowledgement")
	case gateAfterCancel:
		waitForStatus(cancellationObserved, "cancellation by the first SIGINT")
		waitForStatus(firstInterruptHeld, "hold after the first SIGINT")
	case gateBeforeFirstReceive:
		waitForStatus(firstInterruptQueued, "the queued first SIGINT")
	}
	select {
	case <-ended:
		t.Fatalf("the command ended after the first SIGINT: %v", waitErr)
	case <-time.After(observationInterval):
	}

	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatalf("send the second SIGINT: %v", err)
	}
	if gate != gateNone {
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
