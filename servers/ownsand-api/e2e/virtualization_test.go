// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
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

// agentSigner signs the agent binary at a path with the entitlements file.
type agentSigner func(binary, entitlements string) ([]byte, error)

// codesignAgent signs the agent ad hoc with the virtualization entitlement,
// which needs no developer identity. --force replaces any earlier signature.
func codesignAgent(binary, entitlements string) ([]byte, error) {
	return exec.Command("codesign", "--sign", "-", "--force", "--entitlements", entitlements, binary).CombinedOutput()
}

// signOnce signs one binary once per process and gives every caller the same
// result. All tests of a process share one built agent, so parallel tests
// that each ran codesign --force would rewrite the same file at the same
// time and could execute a half-written binary.
type signOnce struct {
	once sync.Once
	err  error
	out  []byte
}

// sign runs the signer on the first call only. Later calls get the recorded
// error and output, so every test that needs the agent reports the failure.
func (s *signOnce) sign(signer agentSigner, binary, entitlements string) ([]byte, error) {
	s.once.Do(func() {
		s.out, s.err = signer(binary, entitlements)
	})
	return s.out, s.err
}

// sharedAgentSignature guards the signing of the shared built agent.
var sharedAgentSignature signOnce

// virtualizationAgentEnv signs the shared built agent once per test process
// and returns the agent environment of the Virtualization.framework runtime
// with the base image.
func virtualizationAgentEnv(t *testing.T, kernel, rootfs string) []string {
	t.Helper()
	bins := buildBinaries(t)
	entitlements := filepath.Join(moduleRoot(t), "cmds", "ownsand-agent", "entitlements.plist")
	if out, err := sharedAgentSignature.sign(codesignAgent, filepath.Join(bins, "ownsand-agent"), entitlements); err != nil {
		t.Fatalf("codesign: %v\n%s", err, out)
	}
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
	s := newStack(t, stackOptions{agentEnv: virtualizationAgentEnv(t, kernel, rootfs)})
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
