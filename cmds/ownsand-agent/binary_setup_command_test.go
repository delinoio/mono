// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	// A cold build cache compiles the whole dependency graph of both binaries.
	binaryBuildTimeout = 10 * time.Minute
	// Enrollment only talks to the in-process fake control plane.
	binaryEnrollTimeout = time.Minute
	// binaryEnrollCleanupAllowance is the part of the test deadline that stays
	// free for the test cleanups when enrollment fails.
	binaryEnrollCleanupAllowance = 10 * time.Second
	// binarySetupWaitDelay bounds how long Wait keeps draining the output pipe
	// after the child exits or is killed by the deadline. Without it, a
	// grandchild that inherited the pipe keeps the test blocked.
	binarySetupWaitDelay = 5 * time.Second
)

// runBinarySetupCommand runs one setup subprocess of the binary fixtures with
// an execution deadline and an output-drain bound, and returns its combined
// output. Every error names the stage, so a failure says which build target or
// enrollment step stopped.
func runBinarySetupCommand(ctx context.Context, stage string, timeout, waitDelay time.Duration, env []string, stdin io.Reader, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.WaitDelay = waitDelay
	out, err := cmd.CombinedOutput()
	switch {
	case err == nil:
		return out, nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return out, fmt.Errorf("%s: did not finish within %s: %w", stage, timeout, err)
	case errors.Is(err, exec.ErrWaitDelay):
		return out, fmt.Errorf("%s: output pipe stayed open %s after the command stopped: %w", stage, waitDelay, err)
	default:
		return out, fmt.Errorf("%s: %w", stage, err)
	}
}

const setupHelperModeEnv = "OWNSAND_AGENT_TEST_SETUP_HELPER"

const (
	setupHelperStall  = "stall"
	setupHelperOrphan = "orphan"
)

// TestSetupCommandHelperProcess is not a real test: the setup command tests
// re-execute the test binary to run it as a controlled subprocess.
func TestSetupCommandHelperProcess(t *testing.T) {
	switch os.Getenv(setupHelperModeEnv) {
	case setupHelperStall:
		// Outlives every deadline of the tests; the deadline or the cleanup
		// of the test kills it.
		time.Sleep(time.Minute)
	case setupHelperOrphan:
		// Start a grandchild that inherits stdout and stderr, report its PID
		// and exit without waiting, so the output pipe stays open.
		grandchild := exec.Command(os.Args[0], "-test.run=^TestSetupCommandHelperProcess$")
		grandchild.Env = append(os.Environ(), setupHelperModeEnv+"="+setupHelperStall)
		grandchild.Stdout = os.Stdout
		grandchild.Stderr = os.Stderr
		if err := grandchild.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "start grandchild:", err)
			os.Exit(2)
		}
		fmt.Println("grandchild pid", grandchild.Process.Pid)
	default:
		t.Skip("helper subprocess only")
	}
}

func setupHelperEnv(mode string) []string {
	return append(os.Environ(), setupHelperModeEnv+"="+mode)
}

func TestRunBinarySetupCommand(t *testing.T) {
	const (
		timeout   = 300 * time.Millisecond
		waitDelay = 300 * time.Millisecond
		// Generous: only proves that the call returned long before the
		// one-minute helper sleep, not that it was fast.
		bound = 20 * time.Second
	)
	helper := []string{"-test.run=^TestSetupCommandHelperProcess$"}

	t.Run("success returns the output", func(t *testing.T) {
		out, err := runBinarySetupCommand(t.Context(), "echo", bound, waitDelay, nil, strings.NewReader("in"), "cat")
		if err != nil || string(out) != "in" {
			t.Fatalf("output %q, error %v", out, err)
		}
	})

	t.Run("command failure names the stage", func(t *testing.T) {
		out, err := runBinarySetupCommand(t.Context(), "build ownsand-agent", bound, waitDelay, nil, nil, "sh", "-c", "echo broken >&2; exit 3")
		if err == nil || !strings.HasPrefix(err.Error(), "build ownsand-agent: ") || !strings.Contains(string(out), "broken") {
			t.Fatalf("output %q, error %v", out, err)
		}
	})

	t.Run("stalled child is killed at the deadline", func(t *testing.T) {
		start := time.Now()
		_, err := runBinarySetupCommand(t.Context(), "enroll", timeout, waitDelay, setupHelperEnv(setupHelperStall), nil, os.Args[0], helper...)
		elapsed := time.Since(start)
		if err == nil || !strings.HasPrefix(err.Error(), "enroll: did not finish within "+timeout.String()) {
			t.Fatalf("error %v, want a deadline error naming the stage", err)
		}
		if elapsed < timeout || elapsed > bound {
			t.Fatalf("returned after %s, want between %s and %s", elapsed, timeout, bound)
		}
	})

	t.Run("inherited output pipe cannot hold the call", func(t *testing.T) {
		start := time.Now()
		out, err := runBinarySetupCommand(t.Context(), "build ownsand-guest", bound, waitDelay, setupHelperEnv(setupHelperOrphan), nil, os.Args[0], helper...)
		elapsed := time.Since(start)
		// Stop the grandchild before any assertion can end the test.
		killSetupGrandchild(t, string(out))
		if !errors.Is(err, exec.ErrWaitDelay) || !strings.HasPrefix(err.Error(), "build ownsand-guest: output pipe stayed open "+waitDelay.String()) {
			t.Fatalf("error %v, want a WaitDelay error naming the stage\n%s", err, out)
		}
		if elapsed < waitDelay || elapsed > bound {
			t.Fatalf("returned after %s, want between %s and %s", elapsed, waitDelay, bound)
		}
	})

	t.Run("stalled enrollment names the stage", func(t *testing.T) {
		start := time.Now()
		err := runBinaryEnrollment(t.Context(), timeout, waitDelay, setupHelperEnv(setupHelperStall), "http://127.0.0.1:0", append([]string{os.Args[0]}, helper...)...)
		elapsed := time.Since(start)
		if err == nil || !strings.HasPrefix(err.Error(), "enroll: did not finish within "+timeout.String()) {
			t.Fatalf("error %v, want a deadline error naming the enrollment stage", err)
		}
		if elapsed < timeout || elapsed > bound {
			t.Fatalf("returned after %s, want between %s and %s", elapsed, timeout, bound)
		}
	})

	t.Run("inherited output pipe cannot hold enrollment", func(t *testing.T) {
		start := time.Now()
		err := runBinaryEnrollment(t.Context(), bound, waitDelay, setupHelperEnv(setupHelperOrphan), "http://127.0.0.1:0", append([]string{os.Args[0]}, helper...)...)
		elapsed := time.Since(start)
		// The error carries the captured output, so it holds the grandchild PID.
		if err != nil {
			killSetupGrandchild(t, err.Error())
		}
		if !errors.Is(err, exec.ErrWaitDelay) || !strings.HasPrefix(err.Error(), "enroll: output pipe stayed open "+waitDelay.String()) {
			t.Fatalf("error %v, want a WaitDelay error naming the enrollment stage", err)
		}
		if elapsed < waitDelay || elapsed > bound {
			t.Fatalf("returned after %s, want between %s and %s", elapsed, waitDelay, bound)
		}
	})
}

// killSetupGrandchild stops the grandchild that the orphan helper reported.
func killSetupGrandchild(t *testing.T, output string) {
	t.Helper()
	if _, pid, ok := strings.Cut(output, "grandchild pid "); ok {
		if n, err := strconv.Atoi(strings.Fields(pid)[0]); err == nil {
			t.Cleanup(func() { _ = syscall.Kill(n, syscall.SIGKILL) })
		}
	}
}

func TestBinaryEnrollBudget(t *testing.T) {
	if got := binaryEnrollBudget(time.Time{}, false); got != binaryEnrollTimeout {
		t.Errorf("without a deadline: %s, want %s", got, binaryEnrollTimeout)
	}
	if got := binaryEnrollBudget(time.Now().Add(time.Hour), true); got != binaryEnrollTimeout {
		t.Errorf("distant deadline: %s, want %s", got, binaryEnrollTimeout)
	}
	reserved := binaryEnrollCleanupAllowance + binarySetupWaitDelay
	if got := binaryEnrollBudget(time.Now().Add(reserved+20*time.Second), true); got <= 0 || got > 20*time.Second {
		t.Errorf("near deadline: %s, want at most 20s and more than 0", got)
	}
	if got := binaryEnrollBudget(time.Now().Add(reserved/2), true); got != 0 {
		t.Errorf("deadline inside the reserve: %s, want 0", got)
	}
}
