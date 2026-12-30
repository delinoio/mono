// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"os"
	"runtime"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// firecrackerRuntimeSkip returns the skip reason of a Firecracker lifecycle
// run, or "" when the host can run it. Firecracker needs Linux and KVM: on
// another host the agent rejects the Firecracker runtime at startup, after the
// binaries are built and the test database is created, so the test must skip
// before it creates a stack even when every opt-in variable is set.
func firecrackerRuntimeSkip(goos string) string {
	if goos != "linux" {
		return "the Firecracker runtime needs a Linux host with KVM (" + goos + " host)"
	}
	return ""
}

// TestLifecycleFirecracker runs the Go SDK lifecycle with the agent's
// Firecracker runtime and network NONE when the opt-in variables of the
// agent's Firecracker integration test name the Firecracker binary, the
// guest kernel and a root file system built with
// cmds/ownsand-agent/images/linux/build-rootfs.sh. It needs /dev/kvm
// access and a root agent with the Firecracker jail capabilities.
func TestLifecycleFirecracker(t *testing.T) {
	t.Parallel()
	requireE2E(t)
	if reason := firecrackerRuntimeSkip(runtime.GOOS); reason != "" {
		t.Skip(reason)
	}
	s := newStack(t, stackOptions{agent: agentRuntime{env: firecrackerAgentEnv(t)}})
	for _, tr := range transports {
		// The restored sandbox has the vCPU count, memory, disk and network
		// mode of the snapshot, so the runtime must restore the memory state;
		// a cold boot of the snapshot disk fails the test.
		t.Run(tr.String(), func(t *testing.T) {
			sdkLifecycle(t, s, tr, ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE)
		})
	}
}

func firecrackerAgentEnv(t *testing.T) []string {
	t.Helper()
	binary, kernel, rootfs := os.Getenv("OWNSAND_FC_TEST_BINARY"), os.Getenv("OWNSAND_FC_TEST_KERNEL"), os.Getenv("OWNSAND_FC_TEST_ROOTFS")
	if binary == "" || kernel == "" || rootfs == "" {
		t.Skip("Firecracker needs OWNSAND_FC_TEST_BINARY, OWNSAND_FC_TEST_KERNEL and OWNSAND_FC_TEST_ROOTFS")
	}
	return []string{
		"OWNSAND_AGENT_RUNTIME=firecracker",
		"OWNSAND_AGENT_FIRECRACKER_BINARY=" + binary,
		"OWNSAND_AGENT_LINUX_KERNEL=" + kernel,
		"OWNSAND_AGENT_LINUX_ROOTFS=" + rootfs,
	}
}
