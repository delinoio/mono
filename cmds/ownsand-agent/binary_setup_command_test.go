// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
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
