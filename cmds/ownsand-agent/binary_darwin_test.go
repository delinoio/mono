// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestBinaryWithProcessRuntimeDarwin(t *testing.T) {
	t.Parallel()
	bin := buildProcessRuntimeBinaries(t)
	for _, stage := range []string{"startup", "running", "paused", "delete"} {
		t.Run(stage, func(t *testing.T) {
			cp := testcp.New(t)
			stateDir := t.TempDir()
			fixtureDir := t.TempDir()
			guest := filepath.Join(fixtureDir, "fixture guest")
			marker := filepath.Join(fixtureDir, "helper")
			// Capture the selected executable's launch settings before exec
			// replaces it with the real guest in the same process. The
			// startup case stops before opening a readiness socket.
			const wrapper = `#!/bin/sh
set -eu
printf '%s\n' "$$" "$PPID" "$(pwd -P)" "$HOME" "$OWNSAND_TEST_GUEST_PROBE" "$@" > "$OWNSAND_TEST_HELPER_MARKER.tmp"
/bin/mv "$OWNSAND_TEST_HELPER_MARKER.tmp" "$OWNSAND_TEST_HELPER_MARKER"
if [ "$OWNSAND_TEST_GUEST_PROBE" = startup ]; then
  kill -STOP "$$"
fi
exec "$OWNSAND_TEST_REAL_GUEST" "$@"
`
			if err := os.WriteFile(guest, []byte(wrapper), 0o700); err != nil {
				t.Fatal(err)
			}
			env := append(processRuntimeEnv(stateDir, guest),
				"OWNSAND_TEST_HELPER_MARKER="+marker,
				"OWNSAND_TEST_REAL_GUEST="+filepath.Join(bin, "ownsand-guest"),
				"OWNSAND_TEST_GUEST_PROBE="+stage,
			)
			enrollProcessRuntimeAgent(t, bin, cp, env)
			// Register before the agent and guest cleanups so that it runs
			// after they have stopped the processes.
			socketDirCleanup := registerProcessRuntimeSocketDirCleanup(t, stateDir)
			agent := startProcessRuntimeAgent(t, bin, env)
			agent.waitForReport(t, cp, 0)
			id, _ := uuidv7.NewString()
			sandbox := filepath.Join(stateDir, "vms", id)
			guestState := filepath.Join(sandbox, "guest-state")
			t.Cleanup(func() {
				// The pre-fix binary leaves the helper alive. Kill only
				// the fixture whose command line still has our state path.
				info, _ := os.ReadFile(marker)
				pid, err := strconv.Atoi(strings.SplitN(string(info), "\n", 2)[0])
				if err == nil {
					osFixtureEnv.killFixtureIfMatches(pid, guestState)
				}
			})
			createID := sendProcessRuntimeCreate(t, cp, id)
			deadline := time.Now().Add(binaryAgentTimeout)
			var info []byte
			for time.Now().Before(deadline) {
				var err error
				info, err = os.ReadFile(marker)
				if err == nil {
					break
				}
				if !os.IsNotExist(err) {
					t.Fatal(err)
				}
				time.Sleep(20 * time.Millisecond)
			}
			if len(info) == 0 {
				t.Fatalf("fixture guest did not record its launch\n%s", agent.logs.String())
			}
			socketDir := socketDirCleanup.track(t, sandbox)
			cwd, err := filepath.EvalSymlinks(filepath.Join(sandbox, "root"))
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(strings.TrimSuffix(string(info), "\n"), "\n")
			// The agent hands the guest the physical sandbox and state paths, so
			// resolve the temporary directory's symbolic link (/var -> /private/var).
			physicalParent, err := filepath.EvalSymlinks(filepath.Dir(guestState))
			if err != nil {
				t.Fatal(err)
			}
			physicalState := filepath.Join(physicalParent, filepath.Base(guestState))
			want := []string{cwd, cwd, stage,
				"--listen", "unix://" + filepath.Join(socketDir, "g.sock"),
				"--state-dir", physicalState, "--clock", "ignore"}
			if len(args) < 2 || !slices.Equal(args[2:], want) {
				t.Fatalf("fixture launch = %q; want PID, PPID, %q", args, want)
			}
			pid, pidErr := strconv.Atoi(args[0])
			parent, parentErr := strconv.Atoi(args[1])
			if pidErr != nil || parentErr != nil || pid <= 1 || parent <= 1 {
				t.Fatalf("fixture PID and PPID = %q", args[:2])
			}
			if pgid, err := syscall.Getpgid(pid); err != nil || pgid != pid {
				t.Fatalf("fixture PID %d, PGID %d, error %v", pid, pgid, err)
			}
			t.Logf("agent PID %d, guest PID %d, guest parent PID %d", agent.cmd.Process.Pid, pid, parent)

			if stage == "startup" {
				waitFixtureState(t, pid, true)
				if _, err := os.Stat(filepath.Join(socketDir, "g.sock")); !os.IsNotExist(err) {
					t.Fatalf("startup fixture opened a readiness socket: %v", err)
				}
				if res := cp.CommandResult(100*time.Millisecond, createID); res != nil {
					t.Fatalf("create finished before the guest became ready: %v", res)
				}
			} else {
				res := cp.CommandResult(30*time.Second, createID)
				if res.GetError() != nil || res.GetCreateSandbox().GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
					t.Fatalf("create result %v\n%s", res, agent.logs.String())
				}
				if err := waitForProcessSandboxStarted(agent.logs, id, pid, binaryAgentTimeout); err != nil {
					t.Fatal(err)
				}
				t.Logf("sandbox %s launch log reports guest PID %d", id, pid)
			}

			if stage == "paused" || stage == "delete" {
				runBinarySandboxCommand(t, cp, &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_PauseSandbox{
					PauseSandbox: &ownsandv1.PauseSandboxCommand{SandboxId: id},
				}}, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
				waitFixtureState(t, pid, true)
			}
			if stage == "delete" {
				runBinarySandboxCommand(t, cp, &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ResumeSandbox{
					ResumeSandbox: &ownsandv1.ResumeSandboxCommand{SandboxId: id},
				}}, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
				waitFixtureState(t, pid, false)
				runBinarySandboxCommand(t, cp, &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSandbox{
					DeleteSandbox: &ownsandv1.DeleteSandboxCommand{SandboxId: id},
				}}, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
				waitFixtureReaped(t, time.Now().Add(binaryAgentTimeout), pid, parent)
				requireProcessRuntimePathsRemoved(t, sandbox, socketDir)
				stopBinaryAgent(t, agent)
				return
			}

			pids := []int{pid, parent}
			if stage == "running" {
				worker, child := startExecFixture(t, id, filepath.Join(socketDir, "g.sock"), fixtureDir)
				if got := processField(worker, "ppid"); got != strconv.Itoa(pid) {
					t.Fatalf("exec worker PID %d parent %q; want helper PID %d", worker, got, pid)
				}
				if got := processField(child, "ppid"); got != strconv.Itoa(worker) {
					t.Fatalf("exec child PID %d parent %q; want worker PID %d", child, got, worker)
				}
				for _, execPID := range []int{worker, child} {
					if pgid, err := syscall.Getpgid(execPID); err != nil || pgid != worker {
						t.Fatalf("exec PID %d group %d, error %v; want group %d", execPID, pgid, err, worker)
					}
					waitFixtureState(t, execPID, false)
				}
				t.Logf("exec worker PID %d and child PID %d are live in group %d", worker, child, worker)
				pids = append(pids, worker, child)
			}
			if err := agent.cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			deadline = time.Now().Add(binaryAgentTimeout)
			var exitErr *exec.ExitError
			if err := agent.wait(t, deadline); !errors.As(err, &exitErr) || exitErr.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Fatalf("agent exit after SIGKILL: %v", err)
			}
			waitFixtureReaped(t, deadline, pids...)
			if parent == agent.cmd.Process.Pid {
				t.Fatal("the guest did not have a separate supervisor")
			}
			t.Logf("fixture processes %v reaped and agent stderr drained before restart", pids)
			for _, path := range []string{sandbox, socketDir} {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("expected lost sandbox path %s before restart: %v", path, err)
				}
			}
			from := cp.Received()
			restarted := startProcessRuntimeAgent(t, bin, env)
			report := restarted.waitForReport(t, cp, from)
			if stage == "paused" {
				// The saved memory state outlives the agent process.
				if !slices.ContainsFunc(report.GetSandboxes(), func(s *ownsandv1.SandboxStateEntry) bool {
					return s.GetSandboxId() == id && s.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED && s.GetMemoryStateSaved()
				}) {
					t.Fatalf("restart did not report sandbox %s as paused: %v", id, report)
				}
				runBinarySandboxCommand(t, cp, &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ResumeSandbox{
					ResumeSandbox: &ownsandv1.ResumeSandboxCommand{SandboxId: id},
				}}, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
				restoredSocketDir := socketDirCleanup.track(t, sandbox)
				runBinarySandboxCommand(t, cp, &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSandbox{
					DeleteSandbox: &ownsandv1.DeleteSandboxCommand{SandboxId: id},
				}}, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
				requireProcessRuntimePathsRemoved(t, sandbox, socketDir)
				requireProcessRuntimePathsRemoved(t, sandbox, restoredSocketDir)
				stopBinaryAgent(t, restarted)
				return
			}
			requireProcessRuntimePathsRemoved(t, sandbox, socketDir)
			if !slices.ContainsFunc(report.GetSandboxes(), func(s *ownsandv1.SandboxStateEntry) bool {
				return s.GetSandboxId() == id && s.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_FAILED &&
					s.GetEndReason() == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
			}) {
				t.Fatalf("restart did not report sandbox %s as lost: %v", id, report)
			}
			stopBinaryAgent(t, restarted)
		})
	}
}
