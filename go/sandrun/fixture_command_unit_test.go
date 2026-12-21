// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	fixtureHelperModeEnv = "SANDRUN_FIXTURE_HELPER_MODE"
	fixtureHelperTest    = "TestFixtureHelperProcess"
)

// TestFixtureHelperProcess is the child that the fixture runner tests start.
// It does nothing in a normal test run.
func TestFixtureHelperProcess(t *testing.T) { //nolint:paralleltest // Not parallel: it is a re-executed helper child, not a test.
	mode := os.Getenv(fixtureHelperModeEnv)
	if mode == "" {
		t.Skip("helper child of the fixture runner tests")
	}
	switch mode {
	case "exit":
		fmt.Fprint(os.Stdout, "out-text")
		fmt.Fprint(os.Stderr, "err-text")
		os.Exit(3)
	case "stall":
		// Signal readiness, then outlive any short test deadline.
		fmt.Fprint(os.Stdout, "ready")
		time.Sleep(time.Minute)
	case "orphan":
		// Leave a grandchild that inherits the output streams and outlives
		// the child. It stops by itself after a few seconds.
		grandchild := exec.Command(os.Args[0], "-test.run=^"+fixtureHelperTest+"$")
		grandchild.Env = append(os.Environ(), fixtureHelperModeEnv+"=sleep-briefly")
		grandchild.Stdout, grandchild.Stderr = os.Stdout, os.Stderr
		if err := grandchild.Start(); err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Fprint(os.Stdout, grandchild.Process.Pid)
		time.Sleep(time.Minute)
	case "sleep-briefly":
		time.Sleep(4 * time.Second)
	}
	os.Exit(0)
}

func fixtureHelper(mode string) func(context.Context) *exec.Cmd {
	return func(ctx context.Context) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+fixtureHelperTest+"$")
		cmd.Env = append(os.Environ(), fixtureHelperModeEnv+"="+mode)
		return cmd
	}
}

func TestRunFixtureCommandKeepsExitCodeAndStreams(t *testing.T) {
	t.Parallel()
	res := runFixtureCommand(t.Context(), time.Minute, time.Second, fixtureHelper("exit"))
	if res.TimedOut || res.ExitCode != 3 || res.Err == nil {
		t.Fatalf("result = %+v, want exit code 3 without a timeout", res)
	}
	if string(res.Stdout) != "out-text" {
		t.Errorf("stdout = %q, want only the standard output", res.Stdout)
	}
	if got := string(res.Output); !strings.Contains(got, "out-text") || !strings.Contains(got, "err-text") {
		t.Errorf("combined output = %q, want both streams", got)
	}
}

func TestRunFixtureCommandReportsSuccess(t *testing.T) {
	t.Parallel()
	res := runFixtureCommand(t.Context(), time.Minute, time.Second, fixtureHelper("none"))
	if res.TimedOut || res.ExitCode != 0 || res.Err != nil {
		t.Fatalf("result = %+v, want a clean exit", res)
	}
}

// TestRunFixtureCommandBoundsStalledChild covers a child that signals readiness
// and then outlives the deadline while the test holds a file open.
func TestRunFixtureCommandBoundsStalledChild(t *testing.T) {
	t.Parallel()
	held := filepath.Join(t.TempDir(), "held")
	if err := os.WriteFile(held, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(held)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })

	const timeout = 2 * time.Second
	start := time.Now()
	res := runFixtureCommand(t.Context(), timeout, time.Second, fixtureHelper("stall"))
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Fatalf("a stalled child blocked the runner for %s", elapsed)
	}
	if !res.TimedOut {
		t.Fatalf("result = %+v, want a timeout", res)
	}
	if !strings.Contains(string(res.Output), "ready") {
		t.Errorf("output = %q, want the output written before the stop", res.Output)
	}
	msg := fixtureTimeoutError("probe the stalled child", timeout, res).Error()
	for _, want := range []string{"probe the stalled child", timeout.String(), "ready"} {
		if !strings.Contains(msg, want) {
			t.Errorf("timeout message %q does not contain %q", msg, want)
		}
	}
	// The test can still release the held file and remove it afterwards.
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(held); err != nil {
		t.Fatalf("remove after cleanup: %v", err)
	}
}

// TestRunFixtureCommandBoundsInheritedStreams covers a descendant that keeps the
// output streams open after the child itself is stopped.
func TestRunFixtureCommandBoundsInheritedStreams(t *testing.T) {
	t.Parallel()
	start := time.Now()
	res := runFixtureCommand(t.Context(), time.Second, 500*time.Millisecond, fixtureHelper("orphan"))
	if elapsed := time.Since(start); elapsed > 3500*time.Millisecond {
		t.Errorf("the runner waited %s for streams that a descendant held open", elapsed)
	}
	if !res.TimedOut {
		t.Errorf("result = %+v, want a timeout", res)
	}
	pid, err := strconv.Atoi(string(res.Stdout))
	if err != nil || pid <= 0 {
		t.Fatalf("missing grandchild PID in fixture output %q", res.Output)
	}
	// Windows cannot delete the test executable while the grandchild runs
	// it. Wait after measuring the runner, which must return before the
	// grandchild exits. Unix can unlink a running executable and cannot
	// wait for a process that is not a direct child.
	if runtime.GOOS == "windows" {
		waitForFixtureGrandchild(t, pid)
	}
}

func waitForFixtureGrandchild(t *testing.T, pid int) {
	t.Helper()
	process, err := os.FindProcess(pid)
	if err != nil {
		t.Fatalf("open fixture grandchild %d: %v", pid, err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := process.Wait()
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("wait for fixture grandchild %d: %v", pid, err)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("fixture grandchild %d did not exit", pid)
	}
}
