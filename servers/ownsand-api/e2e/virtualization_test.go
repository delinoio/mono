// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// The opt-in variables of the agent's Virtualization.framework integration
// test: the guest kernel and the root file system of the host architecture
// (from cmds/ownsand-agent/images/linux/build-image.sh).
const (
	envVZKernel = "OWNSAND_VZ_TEST_KERNEL"
	envVZRootfs = "OWNSAND_VZ_TEST_ROOTFS"
)

// newVirtualizationAgentBuilder publishes the copy only after signing succeeds.
// Other runtimes can launch the original agent while the copy is being signed.
func newVirtualizationAgentBuilder(build func() (string, error), sign func(string) error) func() (string, error) {
	return sync.OnceValues(func() (string, error) {
		bins, err := build()
		if err != nil {
			return "", err
		}
		binary, err := os.ReadFile(filepath.Join(bins, "ownsand-agent"))
		if err != nil {
			return "", err
		}
		path := filepath.Join(bins, "ownsand-agent-virtualization")
		if err := os.WriteFile(path, binary, 0o700); err != nil {
			return "", err
		}
		if err := sign(path); err != nil {
			return "", err
		}
		return path, nil
	})
}

var virtualizationAgentCached = newVirtualizationAgentBuilder(buildCached, signVirtualizationAgent)

func signVirtualizationAgent(path string) error {
	root, err := findModuleRoot()
	if err != nil {
		return err
	}
	entitlements := filepath.Join(root, "cmds", "ownsand-agent", "entitlements.plist")
	if out, err := exec.Command("codesign", "--sign", "-", "--force", "--entitlements", entitlements, path).CombinedOutput(); err != nil {
		return fmt.Errorf("codesign: %w\n%s", err, out)
	}
	return nil
}

func virtualizationAgentEnv(kernel, rootfs string) []string {
	return []string{
		"OWNSAND_AGENT_RUNTIME=virtualization",
		"OWNSAND_AGENT_LINUX_KERNEL=" + kernel,
		"OWNSAND_AGENT_LINUX_ROOTFS=" + rootfs,
	}
}

// TestLifecycleVirtualization runs the Go SDK lifecycle with the agent's
// Virtualization.framework runtime on a macOS host when the opt-in
// variables of the agent's integration test name the base image.
func TestLifecycleVirtualization(t *testing.T) {
	t.Parallel()
	requireE2E(t)
	kernel, rootfs := os.Getenv(envVZKernel), os.Getenv(envVZRootfs)
	if runtime.GOOS != "darwin" || kernel == "" || rootfs == "" {
		t.Skip("needs a macOS host and OWNSAND_VZ_TEST_KERNEL and OWNSAND_VZ_TEST_ROOTFS; skipping the Virtualization.framework lifecycle")
	}
	s := newStack(t)
	for _, tr := range transports {
		// Memory-state restore depends on the host architecture (it needs
		// Apple silicon), so the test accepts either restore path of a
		// snapshot and rejects only BASE_IMAGE, which means that the sandbox
		// ignored the snapshot.
		t.Run(tr.String(), func(t *testing.T) {
			sdkLifecycle(t, s, tr,
				ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE,
				ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT)
		})
	}
}
