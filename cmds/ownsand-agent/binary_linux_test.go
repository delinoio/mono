// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestBinaryProcessRuntimeLinuxAgentExit runs the built agent with the process
// runtime and an exec worker. After SIGKILL of the agent, the supervisor must
// end the worker and its child, while an unrelated process survives. A normal
// shutdown must end them as before.
func TestBinaryProcessRuntimeLinuxAgentExit(t *testing.T) {
	t.Parallel()
	bin := buildProcessRuntimeBinaries(t)
	for _, stop := range []string{"sigkill", "sigterm"} {
		t.Run(stop, func(t *testing.T) {
			cp := testcp.New(t)
			stateDir := t.TempDir()
			fixtureDir := t.TempDir()
			env := processRuntimeEnv(stateDir, filepath.Join(bin, "ownsand-guest"))
			enrollProcessRuntimeAgent(t, bin, cp, env)
			agent := startProcessRuntimeAgent(t, bin, env)
			agent.waitForReport(t, cp, 0)

			// An unrelated process in its own group must survive the cleanup.
			bystander := exec.Command("sleep", "300")
			bystander.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := bystander.Start(); err != nil {
				t.Fatal(err)
			}
			bystanderDone := make(chan struct{})
			go func() { _ = bystander.Wait(); close(bystanderDone) }()
			t.Cleanup(func() { _ = bystander.Process.Kill() })

			id, _ := uuidv7.NewString()
			createID := sendProcessRuntimeCreate(t, cp, id)
			res := cp.CommandResult(30*time.Second, createID)
			if res.GetError() != nil || res.GetCreateSandbox().GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
				t.Fatalf("create result %v\n%s", res, agent.logs.String())
			}
			worker, child := startExecFixture(t, id, "@ownsand-guest-"+id, fixtureDir)
			helper := parentPID(t, worker)
			supervisor := parentPID(t, helper)
			if supervisor == agent.cmd.Process.Pid {
				t.Fatal("the guest helper did not have a separate supervisor")
			}
			if pgid, err := syscall.Getpgid(supervisor); err != nil || pgid == helper || pgid == agent.cmd.Process.Pid {
				t.Fatalf("supervisor group %d, error %v; want a group of its own", pgid, err)
			}
			pids := []int{worker, child, helper, supervisor}

			deadline := time.Now().Add(binaryAgentTimeout)
			if stop == "sigkill" {
				if err := agent.cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				var exitErr *exec.ExitError
				if err := agent.wait(t, deadline); !errors.As(err, &exitErr) || exitErr.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
					t.Fatalf("agent exit after SIGKILL: %v", err)
				}
			} else {
				stopBinaryAgent(t, agent)
			}
			waitProcessesGone(t, deadline, pids...)
			select {
			case <-bystanderDone:
				t.Fatal("cleanup killed an unrelated process")
			default:
			}
			if err := syscall.Kill(bystander.Process.Pid, 0); err != nil {
				t.Fatalf("unrelated process: %v", err)
			}
		})
	}
}

func parentPID(t *testing.T, pid int) int {
	t.Helper()
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(data[strings.LastIndexByte(string(data), ')')+1:]))
	ppid, err := strconv.Atoi(fields[1])
	if err != nil || ppid <= 1 {
		t.Fatalf("parent of PID %d = %q, error %v", pid, fields[1], err)
	}
	return ppid
}

// waitProcessesGone waits until each process no longer exists or is a zombie
// that its parent has not reaped yet. A zombie runs no code.
func waitProcessesGone(t *testing.T, deadline time.Time, pids ...int) {
	t.Helper()
	for _, pid := range pids {
		for {
			data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
			if errors.Is(err, os.ErrNotExist) || (err == nil && strings.HasPrefix(strings.TrimSpace(string(data[strings.LastIndexByte(string(data), ')')+1:])), "Z")) {
				break
			}
			if !time.Now().Before(deadline) {
				t.Fatalf("process %d is still running: %s, error %v", pid, data, err)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}
