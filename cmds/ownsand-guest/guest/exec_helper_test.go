// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const (
	helperModeEnv     = "OWNSAND_GUEST_TEST_HELPER_MODE"
	helperPidFileEnv  = "OWNSAND_GUEST_TEST_HELPER_PID_FILE"
	helperStopFileEnv = "OWNSAND_GUEST_TEST_HELPER_STOP_FILE"
	helperLifetimeEnv = "OWNSAND_GUEST_TEST_HELPER_LIFETIME"
	// helperLeaderPidFileEnv optionally names a file where the "spawn" mode
	// records its own pid, so that a test can observe when the direct child
	// ends.
	helperLeaderPidFileEnv = "OWNSAND_GUEST_TEST_HELPER_LEADER_PID_FILE"
	helperLifetime         = 60 * time.Second
	// helperChildMarker is a positional test-binary argument, placed after
	// "--", that only helper children receive. The environment is not a safe
	// switch because a runner can export the helper variables to every test
	// process, which would make an ordinary run execute the dispatcher and exit.
	helperChildMarker = "ownsand-guest-test-helper-child"
)

// isHelperChild reports whether this test process was started as a helper
// child, as opposed to inheriting helper variables from its runner.
func isHelperChild() bool {
	args := flag.Args()
	return len(args) == 1 && args[0] == helperChildMarker
}

// TestHelperProcess runs in a separate test process. The "exit" mode exits
// immediately. The "sleep" mode waits for a stop request or its deadline.
// The "spawn" mode starts a "sleep" child that inherits both output pipes
// and exits after recording the child's PID for liveness checks. When
// helperLeaderPidFileEnv is set, it first records its own PID there.
func TestHelperProcess(t *testing.T) {
	t.Parallel()
	if !isHelperChild() {
		return
	}
	mode := os.Getenv(helperModeEnv)
	if mode == "" {
		return
	}
	pidFile := os.Getenv(helperPidFileEnv)
	switch mode {
	case "exit":
		os.Exit(0)
	case "sleep":
		if pidFile != "" {
			_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o600)
		}
		lifetime := helperLifetime
		if value := os.Getenv(helperLifetimeEnv); value != "" {
			var err error
			lifetime, err = time.ParseDuration(value)
			if err != nil || lifetime <= 0 {
				os.Exit(5)
			}
		}
		if err := waitForExecHelperStop(os.Getenv(helperStopFileEnv), lifetime); err != nil {
			os.Exit(6)
		}
		os.Exit(0)
	case "spawn":
		if leaderFile := os.Getenv(helperLeaderPidFileEnv); leaderFile != "" {
			if err := os.WriteFile(leaderFile, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
				os.Exit(7)
			}
		}
		child := exec.Command(helperCommand()[0], helperCommand()[1:]...)
		child.Env = append(os.Environ(), helperModeEnv+"=sleep", helperPidFileEnv+"=")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		if err := os.WriteFile(pidFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
			os.Exit(3)
		}
		os.Exit(0)
	}
	os.Exit(4)
}

// helperExecReq returns an exec request that runs the test binary as a helper
// in the given mode. The request supplies its own lifetime and stop file
// defaults because exec also inherits the test runner's environment.
func helperExecReq(t *testing.T, mode, pidFile string, timeout time.Duration) *ownsandv1.ExecRequest {
	t.Helper()
	return &ownsandv1.ExecRequest{
		SandboxId: testSandbox,
		ExecId:    newID(t),
		Command:   helperCommand(),
		Env: map[string]string{
			helperModeEnv:     mode,
			helperPidFileEnv:  pidFile,
			helperLifetimeEnv: helperLifetime.String(),
			helperStopFileEnv: "",
		},
		Timeout: durationpb.New(timeout),
	}
}

func helperCommand() []string {
	return helperCommandFor(os.Args[0], "TestHelperProcess")
}

// helperCommandFor returns the command line that starts program as a helper
// child that runs the named test.
func helperCommandFor(program, test string) []string {
	return []string{program, "-test.run=^" + test + "$", "--", helperChildMarker}
}

func waitForExecHelperStop(stopFile string, lifetime time.Duration) error {
	if stopFile == "" {
		time.Sleep(lifetime)
		return nil
	}
	deadline := time.NewTimer(lifetime)
	defer deadline.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-deadline.C:
			return nil
		case <-poll.C:
			if _, err := os.Stat(stopFile); err == nil {
				return os.Mkdir(stopFile+".ack", 0o700)
			}
		}
	}
}

// execSurvivorFiles gives the descendant a private stop file. Cleanup keeps
// the directory available until the descendant acknowledges the request or
// the wait expires. The descendant's own deadline bounds a failed stop.
func execSurvivorFiles(t *testing.T) (pidFile, stopFile string) {
	t.Helper()
	dir := t.TempDir()
	stopFile = filepath.Join(dir, "stop")
	t.Cleanup(func() {
		if err := os.WriteFile(stopFile, nil, 0o600); err != nil {
			t.Errorf("request fixture stop: %v", err)
			return
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(stopFile + ".ack"); err == nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Error("fixture did not acknowledge the stop request")
	})
	return filepath.Join(dir, "descendant.pid"), stopFile
}
