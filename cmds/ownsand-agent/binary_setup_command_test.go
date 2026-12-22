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
	// binarySetupReserve is the part of the package deadline that setup
	// commands never use. It covers the output drain after a killed command
	// (binarySetupWaitDelay), the failure report and the cleanup of the
	// fixture, so that the fixture fails before Go aborts the test process.
	binarySetupReserve = 30 * time.Second
)

// binarySetupBudgetAt returns the deadline for one setup command: nominal, or
// the time left before deadline minus reserve when that is shorter. It returns
// an error when the reserve leaves no time. hasDeadline false means that the
// package has no deadline.
func binarySetupBudgetAt(now, deadline time.Time, hasDeadline bool, nominal, reserve time.Duration) (time.Duration, error) {
	if !hasDeadline {
		return nominal, nil
	}
	left := deadline.Sub(now) - reserve
	if left <= 0 {
		return 0, fmt.Errorf("package deadline leaves no time for the command: %s remain, %s are reserved for reporting and cleanup", deadline.Sub(now).Round(time.Millisecond), reserve)
	}
	return min(nominal, left), nil
}

// binarySetupBudget applies binarySetupBudgetAt to the deadline of t.
func binarySetupBudget(t *testing.T, nominal time.Duration) (time.Duration, error) {
	deadline, ok := t.Deadline()
	return binarySetupBudgetAt(time.Now(), deadline, ok, nominal, binarySetupReserve)
}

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

func TestBinarySetupBudgetAt(t *testing.T) {
	now := time.Now()
	const nominal = 10 * time.Minute
	const reserve = 30 * time.Second

	t.Run("no package deadline keeps the nominal budget", func(t *testing.T) {
		got, err := binarySetupBudgetAt(now, time.Time{}, false, nominal, reserve)
		if err != nil || got != nominal {
			t.Fatalf("budget %s, error %v, want %s", got, err, nominal)
		}
	})
	t.Run("a far deadline keeps the nominal budget", func(t *testing.T) {
		got, err := binarySetupBudgetAt(now, now.Add(time.Hour), true, nominal, reserve)
		if err != nil || got != nominal {
			t.Fatalf("budget %s, error %v, want %s", got, err, nominal)
		}
	})
	t.Run("a deadline shorter than the nominal budget leaves the reserve", func(t *testing.T) {
		got, err := binarySetupBudgetAt(now, now.Add(4*time.Minute), true, nominal, reserve)
		if want := 4*time.Minute - reserve; err != nil || got != want {
			t.Fatalf("budget %s, error %v, want %s", got, err, want)
		}
	})
	t.Run("a deadline inside the reserve is an error", func(t *testing.T) {
		for _, left := range []time.Duration{reserve, reserve / 2, -time.Second} {
			if got, err := binarySetupBudgetAt(now, now.Add(left), true, nominal, reserve); err == nil {
				t.Fatalf("%s left: budget %s, want an error", left, got)
			}
		}
	})
	t.Run("the reserve covers the output drain", func(t *testing.T) {
		if binarySetupReserve <= binarySetupWaitDelay {
			t.Fatalf("reserve %s must exceed the drain bound %s", binarySetupReserve, binarySetupWaitDelay)
		}
	})
}

// TestBuildBinaryTargets drives the builder of TestBinaryWithProcessRuntime
// with the helper subprocess modes. buildProcessRuntimeBinaries reports a
// returned error with t.Fatalf, which runs the cleanup of the test.
func TestBuildBinaryTargets(t *testing.T) {
	const (
		timeout   = 300 * time.Millisecond
		waitDelay = 300 * time.Millisecond
		bound     = 20 * time.Second
	)
	targets := []string{"ownsand-agent", "ownsand-guest"}
	fixed := func() (time.Duration, error) { return timeout, nil }
	helper := func(string) (string, []string) {
		return os.Args[0], []string{"-test.run=^TestSetupCommandHelperProcess$"}
	}
	// withMode runs the builder with the helper in the given mode and the
	// given command deadline.
	withMode := func(t *testing.T, mode string, timeout time.Duration, command func(string) (string, []string)) ([]byte, error, time.Duration) {
		start := time.Now()
		budget := func() (time.Duration, error) { return timeout, nil }
		out, err := buildBinaryTargets(t.Context(), targets, budget, waitDelay, setupHelperEnv(mode), command)
		return out, err, time.Since(start)
	}

	t.Run("success builds every target in order", func(t *testing.T) {
		var built []string
		out, err := buildBinaryTargets(t.Context(), targets, fixed, waitDelay, nil, func(target string) (string, []string) {
			built = append(built, target)
			return "true", nil
		})
		if err != nil || out != nil || strings.Join(built, ",") != strings.Join(targets, ",") {
			t.Fatalf("built %v, output %q, error %v", built, out, err)
		}
	})

	t.Run("failed build returns the stage and the output", func(t *testing.T) {
		out, err := buildBinaryTargets(t.Context(), targets, fixed, waitDelay, nil, func(target string) (string, []string) {
			return "sh", []string{"-c", "echo compile error >&2; exit 1"}
		})
		if err == nil || !strings.HasPrefix(err.Error(), "build ownsand-agent: ") || !strings.Contains(string(out), "compile error") {
			t.Fatalf("output %q, error %v", out, err)
		}
	})

	t.Run("stalled compiler fails at the deadline", func(t *testing.T) {
		_, err, elapsed := withMode(t, setupHelperStall, timeout, helper)
		if err == nil || !strings.HasPrefix(err.Error(), "build ownsand-agent: did not finish within "+timeout.String()) {
			t.Fatalf("error %v, want a deadline error naming the first target", err)
		}
		if elapsed < timeout || elapsed > bound {
			t.Fatalf("returned after %s, want between %s and %s", elapsed, timeout, bound)
		}
	})

	t.Run("output pipe held by an orphan fails after the drain bound", func(t *testing.T) {
		out, err, elapsed := withMode(t, setupHelperOrphan, bound, helper)
		// Stop the grandchild before any assertion can end the test.
		if _, pid, ok := strings.Cut(strings.TrimSpace(string(out)), "grandchild pid "); ok {
			if n, convErr := strconv.Atoi(strings.Fields(pid)[0]); convErr == nil {
				t.Cleanup(func() { _ = syscall.Kill(n, syscall.SIGKILL) })
			}
		}
		if !errors.Is(err, exec.ErrWaitDelay) || !strings.HasPrefix(err.Error(), "build ownsand-agent: output pipe stayed open "+waitDelay.String()) {
			t.Fatalf("error %v, want a WaitDelay error naming the first target\n%s", err, out)
		}
		if elapsed > bound {
			t.Fatalf("returned after %s, want at most %s", elapsed, bound)
		}
	})

	t.Run("a package deadline without time stops before any build", func(t *testing.T) {
		ran := false
		out, err := buildBinaryTargets(t.Context(), targets, func() (time.Duration, error) {
			return binarySetupBudgetAt(time.Now(), time.Now().Add(binarySetupReserve/2), true, binaryBuildTimeout, binarySetupReserve)
		}, waitDelay, nil, func(string) (string, []string) {
			ran = true
			return "true", nil
		})
		if err == nil || !strings.HasPrefix(err.Error(), "build ownsand-agent: ") || ran || out != nil {
			t.Fatalf("ran %v, output %q, error %v", ran, out, err)
		}
	})
}
