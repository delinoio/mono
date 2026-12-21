// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package ops_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const (
	// guestBuildTimeout bounds the nested go build of the guest helper. The
	// bootstrap runs before m.Run, so the test alarm and the outer go test
	// timeout do not cover it.
	guestBuildTimeout = 10 * time.Minute
	// guestBuildWaitDelay bounds how long a killed build may keep its output
	// pipes open through a surviving child process.
	guestBuildWaitDelay = 5 * time.Second
	// guestBuildTimeoutEnv overrides guestBuildTimeout with a Go duration, so
	// that the stalled-build path can be exercised in a standalone test binary
	// with a PATH-shimmed go command.
	guestBuildTimeoutEnv = "OWNSAND_TEST_GUEST_BUILD_TIMEOUT"
)

// run builds the guest helper into a scratch directory, runs the tests and
// returns the process exit code. The scratch directory is removed on every
// path, including a failed or timed-out build, because the deferred cleanup
// runs before TestMain calls os.Exit.
func run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "ownsand-ops-test-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create guest helper scratch directory: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)
	guestBinary = filepath.Join(dir, "ownsand-guest")
	timeout := guestBuildTimeout
	if v := os.Getenv(guestBuildTimeoutEnv); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			fmt.Fprintf(os.Stderr, "invalid %s %q\n", guestBuildTimeoutEnv, v)
			return 1
		}
		timeout = d
	}
	if err := buildGuestHelper("go", guestBinary, timeout, guestBuildWaitDelay); err != nil {
		fmt.Fprintf(os.Stderr, "build guest helper: %v\n", err)
		return 1
	}
	// The process runtime starts the helper with the environment of this test
	// binary, and the helper exits before it listens when its inherited
	// OWNSAND_GUEST_LOG_LEVEL is invalid. Pin a known level, before any test
	// runs, so a log level in the caller's shell cannot stop the fixtures
	// before their assertions. The helper still validates its level.
	if err := os.Setenv("OWNSAND_GUEST_LOG_LEVEL", "info"); err != nil {
		fmt.Fprintf(os.Stderr, "pin guest log level: %v\n", err)
		return 1
	}
	return m.Run()
}

// buildGuestHelper runs goCommand build to produce the guest helper at output.
// The build is killed when timeout passes, and waitDelay bounds the wait for
// output pipes that a surviving child process keeps open. A failure returns
// the error followed by the combined output; a timeout reports "timed out
// after" with the output collected so far.
func buildGuestHelper(goCommand, output string, timeout, waitDelay time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, goCommand, "build", "-o", output, "github.com/delinoio/mono/cmds/ownsand-guest")
	cmd.WaitDelay = waitDelay
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("timed out after %s (%v)\n%s", timeout, err, out)
	}
	return fmt.Errorf("%w\n%s", err, out)
}
