// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	ownsand "github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// memoryStateAgentEnv selects the requested Firecracker runtime or the default Linux guest runtime with the
// memory-state pause switched on.
func memoryStateAgentEnv(t *testing.T) (env []string, processRuntime bool) {
	t.Helper()
	requireE2E(t)
	if runtime.GOOS == "linux" && os.Getenv("OWNSAND_FC_TEST_BINARY") != "" {
		return append(firecrackerAgentEnv(t), "OWNSAND_AGENT_MEMORY_STATE_PAUSE=true"), false
	}
	kernel, rootfs := os.Getenv(envVZKernel), os.Getenv(envVZRootfs)
	kind, reason := defaultLinuxGuestRuntime(runtime.GOOS, kernel, rootfs)
	switch kind {
	case linuxGuestRuntimeUnavailable:
		t.Skip(reason)
	case linuxGuestRuntimeVirtualization:
		env = virtualizationAgentEnv(t, kernel, rootfs)
	default:
		env, processRuntime = processRuntimeEnv(buildBinaries(t)), true
	}
	return append(env, "OWNSAND_AGENT_MEMORY_STATE_PAUSE=true"), processRuntime
}

// TestMemoryStatePause runs the memory-state pause through the control plane,
// the agent and the Go SDK: a paused sandbox frees its vCPUs and memory, its
// processes continue after the resume, it survives an agent crash, and a
// damaged state ends it with RESTORE_FAILED.
func TestMemoryStatePause(t *testing.T) {
	t.Parallel()
	agentEnv, processRuntime := memoryStateAgentEnv(t)
	s := newStack(t, stackOptions{agentEnv: agentEnv})
	ctx := s.ctx(5 * time.Minute)
	c, user := s.apiKeyClient(ownsand.TransportAuto), s.userClient(ownsand.TransportAuto)

	sb, err := c.CreateSandbox(ctx, createParams())
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()
	if info, err := sb.WaitStable(ctx); err != nil || info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("sandbox = %v, %v", info, err)
	}
	allocation := func(when string, vcpus, memoryMiB, diskGiB int64) {
		t.Helper()
		res, err := user.Devices().Get(ctx, &ownsandv1.GetDeviceRequest{OrganizationId: s.orgID, DeviceId: s.deviceID})
		if err != nil {
			t.Fatal(err)
		}
		if a := res.GetDevice().GetAllocation(); a.GetVcpuTotalCount() != vcpus || a.GetMemoryMib() != memoryMiB || a.GetDiskGib() != diskGiB {
			t.Fatalf("allocation %s = %v, want %d vCPUs, %d MiB, %d GiB", when, a, vcpus, memoryMiB, diskGiB)
		}
	}
	pause := func() {
		t.Helper()
		if p, err := sb.Pause(ctx); err != nil || p.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
			t.Fatalf("Pause = (%v, %v)", p.GetState(), err)
		}
		allocation("while paused", 0, 0, 2)
	}
	resume := func() {
		t.Helper()
		if r, err := sb.Resume(ctx); err != nil || r.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatalf("Resume = (%v, %v)", r.GetState(), err)
		}
		if info, err := sb.Get(ctx); err != nil || info.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE {
			t.Fatalf("restore path after resume = %v, %v", info.GetRestorePath(), err)
		}
		allocation("after the resume", 1, 512, 1)
	}
	allocation("while running", 1, 512, 1)

	// An exec runs across the pause: its process continues and its stream
	// delivers the rest of the output.
	started, result := make(chan struct{}), make(chan error, 1)
	var output strings.Builder
	go func() {
		first := true
		res, err := sb.Exec(ctx, ownsand.ExecParams{
			Command: []string{"/bin/sh", "-c", "echo $$ > long.pid; echo before; while [ ! -e continue ]; do sleep 0.1; done; echo after"},
			OnEvent: func(e ownsand.ExecEvent) error {
				if e.Kind == ownsand.ExecEventStdout {
					output.Write(e.Data)
					if first {
						first = false
						close(started)
					}
				}
				return nil
			},
		})
		if err == nil && exitCode(res) != 0 {
			t.Errorf("exec across the pause = %+v", res)
		}
		result <- err
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("exec ended before the pause: %v", err)
	}
	pause()
	resume()
	if _, _, res := execCollect(ctx, t, sb, "/bin/sh", "-c", `kill -0 "$(cat long.pid)" && touch continue`); exitCode(res) != 0 {
		t.Fatalf("the exec did not survive the pause: %+v", res)
	}
	if err := <-result; err != nil || output.String() != "before\nafter\n" {
		t.Fatalf("exec across the pause = %q, %v", output.String(), err)
	}

	// The paused sandbox survives a crash of the agent.
	if _, _, res := execCollect(ctx, t, sb, "/bin/sh", "-c", "echo kept > kept.txt; (sleep 1000 </dev/null >/dev/null 2>&1 & echo $! > sleeper.pid)"); exitCode(res) != 0 {
		t.Fatalf("prepare the guest: %+v", res)
	}
	pause()
	s.killAgent(t, 0)
	position := s.logs.position()
	s.restartAgent(t, 0)
	s.waitForAgentChannelEvent(ctx, s.deviceID, agentStateReport, position)
	if info, err := sb.Get(ctx); err != nil || info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("sandbox after the agent restart = %v, %v", info, err)
	}
	allocation("after the agent restart", 0, 0, 2)
	other, err := c.CreateSandbox(ctx, createParams())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if info, err := other.WaitStable(ctx); err != nil || info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("second sandbox = %v, %v", info, err)
	}
	allocation("with a new sandbox", 1, 512, 3)
	if p, err := other.Pause(ctx); err != nil || p.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("second pause = %v, %v", p, err)
	}
	allocation("with both paused", 0, 0, 4)
	if r, err := other.Resume(ctx); err != nil || r.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE {
		t.Fatalf("second resume = %v, %v", r, err)
	}
	allocation("with one restored", 1, 512, 3)
	if _, err := other.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	requireSandboxDeleted(ctx, t, c, other.ID())
	resume()
	if out, _, res := execCollect(ctx, t, sb, "/bin/cat", "kept.txt"); out != "kept\n" || exitCode(res) != 0 {
		t.Fatalf("file after the agent restart = %q, %+v", out, res)
	}
	if !processRuntime {
		// The process runtime keeps only the files over an agent restart.
		if _, _, res := execCollect(ctx, t, sb, "/bin/sh", "-c", `kill -0 "$(cat sleeper.pid)"`); exitCode(res) != 0 {
			t.Fatalf("the process did not survive the agent restart: %+v", res)
		}
	}

	pause()
	damageMemoryState(t, filepath.Join(s.agents[0].stateDir, "sandboxes", sb.ID(), "memory-state"))
	if _, err := sb.Resume(ctx); err == nil {
		t.Fatal("a sandbox with a damaged memory state resumed")
	}
	waitRestoreFailed(ctx, t, sb)
	allocation("after the failed restore", 0, 0, 0)
	if _, err := os.Stat(filepath.Join(s.agents[0].stateDir, "vms", sb.ID())); !os.IsNotExist(err) {
		t.Fatalf("files of the failed sandbox: %v", err)
	}
}

// damageMemoryState truncates the largest file of a saved memory state.
func damageMemoryState(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	largest, size := "", int64(-1)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Size() > size && e.Name() != "state.json" {
			largest, size = e.Name(), info.Size()
		}
	}
	if err := os.Truncate(filepath.Join(dir, largest), size/2); err != nil {
		t.Fatal(err)
	}
}

func waitRestoreFailed(ctx context.Context, t *testing.T, sb *ownsand.Sandbox) {
	t.Helper()
	for {
		info, err := sb.Get(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if info.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
			if info.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED {
				t.Fatalf("end reason = %v", info.GetEndReason())
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("sandbox = %v, want FAILED", info)
		case <-time.After(100 * time.Millisecond):
		}
	}
}
