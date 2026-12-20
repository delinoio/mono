// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestLifecycleHyperV runs the Go SDK and CLI lifecycles with the agent's
// Hyper-V runtime on a Windows host when the opt-in variables of the
// agent's Hyper-V integration test name the amd64 guest kernel and root
// file system (from cmds/ownsand-agent/images/linux/build-image.sh). The
// test process must run elevated, because the agent calls the Host Compute
// Service. It also checks the reconnect after a control plane restart, the
// reconciliation after an agent crash and the clean-up of a device removal:
// no compute system is left, and the removal leaves the state directory
// empty.
func TestLifecycleHyperV(t *testing.T) {
	t.Parallel()
	requireE2E(t)
	kernel, rootfs := os.Getenv("OWNSAND_HV_TEST_KERNEL"), os.Getenv("OWNSAND_HV_TEST_ROOTFS")
	if runtime.GOOS != "windows" || kernel == "" || rootfs == "" {
		t.Skip("needs an elevated Windows host with Hyper-V and OWNSAND_HV_TEST_KERNEL and OWNSAND_HV_TEST_ROOTFS; skipping the Hyper-V lifecycle")
	}
	s := newStack(t, stackOptions{agentEnv: []string{
		"OWNSAND_AGENT_RUNTIME=hyperv",
		"OWNSAND_AGENT_LINUX_KERNEL=" + kernel,
		"OWNSAND_AGENT_LINUX_ROOTFS=" + rootfs,
	}})
	for _, tr := range transports {
		// The Hyper-V runtime has no memory-state restore: it boots the
		// snapshot disk cold.
		t.Run("sdk-"+tr.String(), func(t *testing.T) {
			sdkLifecycle(t, s, tr, ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT)
		})
		t.Run("cli-"+tr.String(), func(t *testing.T) { cliLifecycle(t, s, tr) })
	}
	runHyperVRecoveryCases(t,
		func(t *testing.T) { hyperVControlPlaneRestart(t, s) },
		func(t *testing.T) { hyperVAgentCrash(t, s) },
		func(t *testing.T) { hyperVDeviceRemoval(t, s) },
	)
}

func runHyperVRecoveryCases(t *testing.T, controlPlaneRestart, agentCrash, deviceRemoval func(*testing.T)) {
	// Run returns true for a filtered case, so a directly selected case can
	// use the initial stack.
	apiAvailable := t.Run("control-plane-restart", controlPlaneRestart)
	agentAvailable := t.Run("agent-crash", func(t *testing.T) {
		if !apiAvailable {
			t.Skip("control-plane-restart failed and the shared control plane may be unavailable")
		}
		agentCrash(t)
	})
	t.Run("device-removal", func(t *testing.T) {
		if !apiAvailable {
			t.Skip("control-plane-restart failed and the shared control plane may be unavailable")
		}
		if !agentAvailable {
			t.Skip("agent-crash failed and the shared agent may be unavailable")
		}
		deviceRemoval(t)
	})
}

// createHyperVSandbox creates a running sandbox and writes a marker file.
func createHyperVSandbox(ctx context.Context, t *testing.T, c *ownsand.Client) *ownsand.Sandbox {
	t.Helper()
	sb, err := c.CreateSandbox(ctx, createParams())
	if err != nil {
		t.Fatalf("CreateSandbox: %v", err)
	}
	t.Cleanup(func() { sb.Close() })
	if info, err := sb.WaitStable(ctx); err != nil || info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("WaitStable = %v, %v", info, err)
	}
	if _, _, res := execCollect(ctx, t, sb, "/bin/sh", "-c", "echo marker > /root/marker"); exitCode(res) != 0 {
		t.Fatalf("write marker exit %d", exitCode(res))
	}
	return sb
}

// waitSandboxState polls the sandbox until cond holds for its state.
func waitSandboxState(ctx context.Context, t *testing.T, sb *ownsand.Sandbox, what string, cond func(*ownsandv1.Sandbox) bool) *ownsandv1.Sandbox {
	t.Helper()
	info, err := waitForSandboxState(ctx, what, sb.Get, cond)
	if err != nil {
		t.Fatalf("sandbox %s: %v", sb.ID(), err)
	}
	return info
}

// waitForSandboxState polls read every 500 ms until cond holds for the
// sandbox. It starts no read after the deadline of ctx and rejects a match
// that returns at or after the deadline. A failed read is retried; the error
// names the last sandbox and the last read error.
func waitForSandboxState(ctx context.Context, what string, read func(context.Context) (*ownsandv1.Sandbox, error), cond func(*ownsandv1.Sandbox) bool) (*ownsandv1.Sandbox, error) {
	var last, matched *ownsandv1.Sandbox
	var lastReadErr error
	err := pollPhase(ctx, 500*time.Millisecond, func(ctx context.Context) (bool, error) {
		info, err := read(ctx)
		if err != nil {
			lastReadErr = err
			return false, nil
		}
		lastReadErr = nil
		last = info
		if cond(info) {
			matched = info
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return nil, fmt.Errorf("sandbox is not %s: last %v, last read error %v: %w", what, last, lastReadErr, err)
	}
	return matched, nil
}

func hcsListOutput(ctx context.Context, executable string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, executable, args...)
	// Bound output collection if an inherited pipe stays open after the command exits.
	cmd.WaitDelay = 100 * time.Millisecond
	return cmd.CombinedOutput()
}

// requireNoComputeSystem checks that hcsdiag no longer lists the sandbox.
func requireNoComputeSystem(t *testing.T, sandboxID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := waitForNoComputeSystem(ctx, sandboxID, func(ctx context.Context) ([]byte, error) {
		return hcsListOutput(ctx, "hcsdiag", "list")
	}); err != nil {
		t.Fatal(err)
	}
}

func waitForNoComputeSystem(ctx context.Context, sandboxID string, list func(context.Context) ([]byte, error)) error {
	matchID := strings.ToLower(sandboxID)
	var lastOutput []byte
	ctxErr := pollPhaseContextErr(ctx)
	for ctxErr == nil {
		out, err := list(ctx)
		if len(out) > 0 {
			lastOutput = out
		}
		if ctxErr = pollPhaseContextErr(ctx); ctxErr != nil {
			break
		}
		if err != nil {
			return fmt.Errorf("hcsdiag list for sandbox %s: %w\n%s", sandboxID, err, out)
		}
		if !strings.Contains(strings.ToLower(string(out)), matchID) {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
		ctxErr = pollPhaseContextErr(ctx)
	}
	return fmt.Errorf("wait for hcsdiag list to omit sandbox %s: %w\n%s", sandboxID, ctxErr, lastOutput)
}

func TestRequireNoComputeSystemCancelsCommand(t *testing.T) {
	const readinessTimeout = 10 * time.Second
	const cancellationTimeout = 10 * time.Second
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	t.Setenv(envHelperMode, string(helperHoldOutput))
	t.Setenv(envHelperOutputHoldAddr, listener.Addr().String())
	bin, args := helperArgs()
	if err := listener.SetDeadline(time.Now().Add(readinessTimeout)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- waitForNoComputeSystem(ctx, "sandbox-id", func(ctx context.Context) ([]byte, error) {
			return hcsListOutput(ctx, bin, args...)
		})
	}()

	conn, readinessErr := listener.Accept()
	if readinessErr != nil {
		t.Errorf("helper did not signal readiness: %v", readinessErr)
	} else {
		// Keep the helper blocked on this connection until the poller returns.
		defer conn.Close()
	}
	cancel()

	select {
	case err := <-done:
		if readinessErr != nil {
			return
		}
		if !errors.Is(err, context.Canceled) ||
			!strings.Contains(err.Error(), "sandbox-id") ||
			!strings.Contains(err.Error(), "out-final") ||
			!strings.Contains(err.Error(), "err-final") {
			t.Fatalf("waitForNoComputeSystem = %v, want cancellation, sandbox ID, and both output streams", err)
		}
	case <-time.After(cancellationTimeout):
		t.Fatal("the helper process did not return after cancellation")
	}
}

func TestRequireNoComputeSystemStopsPollingAtDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const budget = 1500 * time.Millisecond
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), budget)
		defer cancel()
		const output = "running SANDBOX-ID"
		polls := 0
		err := waitForNoComputeSystem(ctx, "sandbox-id", func(ctx context.Context) ([]byte, error) {
			polls++
			if ctx.Err() != nil {
				t.Error("poll started after the deadline")
			}
			return []byte(output), nil
		})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), output) {
			t.Fatalf("waitForNoComputeSystem = %v, want deadline and %q", err, output)
		}
		if elapsed := time.Since(start); elapsed != budget || polls != 2 {
			t.Errorf("polls = %d, elapsed = %s, want 2 polls in %s", polls, elapsed, budget)
		}
	})
}

func TestRequireNoComputeSystemRejectsAbsentResultAtDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const budget = time.Millisecond
		const sandboxID = "sandbox-id"
		const output = "other compute system"
		ctx := deadlineWithoutTimer{t.Context(), time.Now().Add(budget)}
		err := waitForNoComputeSystem(ctx, sandboxID, func(context.Context) ([]byte, error) {
			time.Sleep(budget)
			return []byte(output), nil
		})
		if !errors.Is(err, context.DeadlineExceeded) ||
			!strings.Contains(err.Error(), sandboxID) ||
			!strings.Contains(err.Error(), output) {
			t.Fatalf("waitForNoComputeSystem = %v, want deadline, sandbox ID, and probe output", err)
		}
	})
}

func TestRequireNoComputeSystemReturnsWhenAbsent(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		for _, outputs := range [][]string{{"other compute system"}, {"running SANDBOX-ID", "other compute system"}} {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			polls := 0
			err := waitForNoComputeSystem(ctx, "sandbox-id", func(context.Context) ([]byte, error) {
				if polls == len(outputs) {
					t.Fatal("poll continued after the sandbox ID disappeared")
				}
				output := outputs[polls]
				polls++
				return []byte(output), nil
			})
			cancel()
			if err != nil || polls != len(outputs) {
				t.Errorf("output sequence %q: got %d polls, error %v", outputs, polls, err)
			}
		}
	})
}

func TestRequireNoComputeSystemReportsCommandFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	t.Setenv(envHelperMode, string(helperFail))
	bin, args := helperArgs()
	err := waitForNoComputeSystem(ctx, "sandbox-id", func(ctx context.Context) ([]byte, error) {
		return hcsListOutput(ctx, bin, args...)
	})
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 ||
		!strings.Contains(err.Error(), "out-final") ||
		!strings.Contains(err.Error(), "err-final") {
		t.Fatalf("waitForNoComputeSystem = %v, want exit code 1 and both output streams", err)
	}
}

// bootPhase names the point of a hyperVControlPlaneRestart run at which the
// guest boot ID is read, so a failed probe says which read failed.
type bootPhase string

const (
	bootPhaseBeforeRestart  bootPhase = "before the control plane restart"
	bootPhaseAfterReconnect bootPhase = "after the reconnect"
)

// guestBootIDPath is the kernel's boot ID of the guest: a random UUID that
// stays the same until the guest boots again.
const guestBootIDPath = "/proc/sys/kernel/random/boot_id"

// guestBootID reads the boot ID of the guest of sb in the phase. A failed or
// empty read fails the test with an error that names the phase.
func guestBootID(ctx context.Context, t *testing.T, sb *ownsand.Sandbox, phase bootPhase) string {
	t.Helper()
	out, stderr, res := execCollect(ctx, t, sb, "/bin/cat", guestBootIDPath)
	id, err := parseBootID(phase, out, stderr, exitCode(res))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// parseBootID returns the boot ID that a probe printed. A probe that did not
// exit with code 0, or that printed no ID, is an error that names the phase.
func parseBootID(phase bootPhase, stdout, stderr string, exit int64) (string, error) {
	if exit != 0 {
		return "", fmt.Errorf("guest boot ID probe %s: exit %d, stdout %q, stderr %q", phase, exit, stdout, stderr)
	}
	id := strings.TrimSpace(stdout)
	if id == "" {
		return "", fmt.Errorf("guest boot ID probe %s: empty output, stderr %q", phase, stderr)
	}
	return id, nil
}

// requireSameBootID reports an error when the boot IDs read before the
// restart and after the reconnect differ: the guest booted again, so the
// control plane restart did not leave the same VM running.
func requireSameBootID(before, after string) error {
	if before != after {
		return fmt.Errorf("guest boot ID changed across the control plane restart: %s %q, %s %q; the sandbox booted again instead of keeping its VM",
			bootPhaseBeforeRestart, before, bootPhaseAfterReconnect, after)
	}
	return nil
}

// hyperVControlPlaneRestart restarts the control plane while a sandbox
// runs: the agent reconnects, and the same VM serves exec again.
func hyperVControlPlaneRestart(t *testing.T, s *stack) {
	ctx := s.ctx(5 * time.Minute)
	c := s.apiKeyClient(ownsand.TransportRelay)
	sb := createHyperVSandbox(ctx, t, c)
	// The marker file and the sandbox ID survive a replacement of the guest on
	// the same disk, so the boot ID tells the surviving VM from a new boot.
	before := guestBootID(ctx, t, sb, bootPhaseBeforeRestart)
	s.killAPI(t)
	s.restartAPI(t)
	// After a crash the device stays ONLINE in the database until the
	// offline sweep of the new process, so a RUNNING sandbox does not show
	// that the agent reconnected: wait until the new process reconciled the
	// agent's connection, which it logs as agent_state_report.
	for !s.logs.hasStateReport(s.api.name, s.deviceID) {
		select {
		case <-ctx.Done():
			t.Fatalf("the agent did not reconnect to the restarted control plane")
		case <-time.After(200 * time.Millisecond):
		}
	}
	waitSandboxState(ctx, t, sb, "RUNNING after the reconnect", func(info *ownsandv1.Sandbox) bool {
		return info.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
	})
	c = s.apiKeyClient(ownsand.TransportRelay)
	again, err := c.Sandbox(s.orgID, sb.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	out, _, res := execCollect(ctx, t, again, "/bin/cat", "/root/marker")
	if out != "marker\n" || exitCode(res) != 0 {
		t.Fatalf("exec after the reconnect = %q exit %d", out, exitCode(res))
	}
	if err := requireSameBootID(before, guestBootID(ctx, t, again, bootPhaseAfterReconnect)); err != nil {
		t.Fatal(err)
	}
	if _, err := again.Delete(ctx); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	requireNoComputeSystem(t, sb.ID())
}

// hyperVAgentCrash kills the agent while a sandbox runs: the sandbox shows
// as UNREACHABLE, and the restarted agent stops the VM of the earlier
// process and reports the sandbox as FAILED with LOST_ON_DEVICE.
func hyperVAgentCrash(t *testing.T, s *stack) {
	ctx := s.ctx(5 * time.Minute)
	c := s.apiKeyClient(ownsand.TransportRelay)
	sb := createHyperVSandbox(ctx, t, c)
	s.killAgent(t, 0)
	// The compute system is bound to the agent process
	// (ShouldTerminateOnLastHandleClosed), so the VM ends with the agent
	// even before a restarted agent stops leftover VMs.
	requireNoComputeSystem(t, sb.ID())
	waitSandboxState(ctx, t, sb, "UNREACHABLE", func(info *ownsandv1.Sandbox) bool {
		return info.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE
	})
	s.restartAgent(t, 0)
	// The reconciliation may report the end reason a moment after the state,
	// so the wait covers both and a different end reason fails at the
	// deadline with the last observed sandbox in the message.
	info := waitSandboxState(ctx, t, sb, "FAILED with LOST_ON_DEVICE", func(info *ownsandv1.Sandbox) bool {
		return info.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_FAILED &&
			info.GetEndReason() == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
	})
	t.Logf("sandbox after the agent restart: %v", info)
	if got := info.GetEndReason(); got != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("end reason of the sandbox after the agent restart = %v, want %v", got, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE)
	}
	requireNoComputeSystem(t, sb.ID())
}

// hyperVDeviceRemoval removes the device while a sandbox runs: the agent
// deletes every VM and its local data, confirms the removal and exits.
func hyperVDeviceRemoval(t *testing.T, s *stack) {
	ctx := s.ctx(5 * time.Minute)
	c := s.apiKeyClient(ownsand.TransportRelay)
	sb := createHyperVSandbox(ctx, t, c)
	user := s.userClient(ownsand.TransportAuto)
	if _, err := user.Devices().Remove(ctx, &ownsandv1.RemoveDeviceRequest{OrganizationId: s.orgID, DeviceId: s.deviceID}); err != nil {
		t.Fatalf("RemoveDevice: %v", err)
	}
	select {
	case <-s.agents[0].proc.done:
	case <-ctx.Done():
		t.Fatal("the agent did not exit after the device removal")
	}
	if code := s.agents[0].proc.cmd.ProcessState.ExitCode(); code != 3 {
		t.Fatalf("agent exit code after the removal = %d, want 3", code)
	}
	requireNoComputeSystem(t, sb.ID())
	// A finished removal leaves the state directory empty: no VM disk,
	// snapshot, image, record or device key.
	left, err := remainingStatePaths(s.agents[0].stateDir)
	if err != nil {
		t.Fatalf("inspect the state directory %s: %v", s.agents[0].stateDir, err)
	}
	if len(left) != 0 {
		t.Fatalf("the state directory is not empty after the removal: %v", left)
	}
}

// remainingStatePaths lists the paths below a directory. It excludes the root
// and returns an error if the root is invalid or the walk fails.
func remainingStatePaths(root string) ([]string, error) {
	var left []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			if !d.IsDir() {
				return fmt.Errorf("state path %q is not a directory", root)
			}
			return nil
		}
		left = append(left, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return left, nil
}
