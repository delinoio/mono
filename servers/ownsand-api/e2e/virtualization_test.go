// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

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

// codesignBudget bounds the shared signing operation so a stalled codesign
// does not block every Virtualization.framework fixture until the package
// deadline. An ad hoc signature takes seconds.
var codesignBudget = buildBudget{timeout: 2 * time.Minute, waitDelay: 10 * time.Second}

// codesignAgent signs the agent ad hoc with the virtualization entitlement,
// which needs no developer identity. --force replaces any earlier signature.
func codesignAgent(binary, entitlements string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), codesignBudget.timeout)
	defer cancel()
	return runSignerContext(ctx, codesignBudget, nil, "codesign", "--sign", "-", "--force", "--entitlements", entitlements, binary)
}

// runSignerContext runs the signing command and returns its combined output,
// also when it fails. The command is killed when ctx ends, and the error then
// reports budget.timeout. A descendant that keeps the output pipe open is
// waited for at most budget.waitDelay, which is a failure also when the command
// itself succeeded. A nil env inherits the environment of the test binary.
// Tests pass another command, and a context that they end themselves, to check
// the failure handling without codesign.
func runSignerContext(ctx context.Context, budget buildBudget, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	cmd.WaitDelay = budget.waitDelay
	out, err := cmd.CombinedOutput()
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("timed out after %s (%w): %w", budget.timeout, ctx.Err(), err)
	}
	return out, err
}

// virtualizationAgentCache prepares one signed executable per test process.
// The process-runtime fixtures can launch the original even during signing.
type virtualizationAgentCache struct {
	once   sync.Once
	binary string
	err    error
}

func (c *virtualizationAgentCache) runtime(signer agentSigner, bins, entitlements, kernel, rootfs string) (agentRuntime, error) {
	c.once.Do(func() {
		c.binary, c.err = prepareSignedAgent(signer, bins, entitlements)
	})
	if c.err != nil {
		return agentRuntime{}, c.err
	}
	return agentRuntime{
		binary: c.binary,
		env: []string{
			"OWNSAND_AGENT_RUNTIME=virtualization",
			"OWNSAND_AGENT_LINUX_KERNEL=" + kernel,
			"OWNSAND_AGENT_LINUX_ROOTFS=" + rootfs,
		},
	}, nil
}

// prepareSignedAgent stores the copy under the build directory so TestMain
// removes it after all fixtures finish, including their agent restarts. The
// cache publishes its path only after signing succeeds.
func prepareSignedAgent(signer agentSigner, bins, entitlements string) (string, error) {
	dir, err := os.MkdirTemp(bins, "virtualization-")
	if err != nil {
		return "", fmt.Errorf("create signed agent directory: %w", err)
	}
	original := agentRuntime{}.executable(bins)
	binary := filepath.Join(dir, filepath.Base(original))
	if err := copyAndSignAgent(signer, original, binary, entitlements); err != nil {
		return "", errors.Join(err, os.RemoveAll(dir))
	}
	return binary, nil
}

func copyAndSignAgent(signer agentSigner, original, binary, entitlements string) error {
	src, err := os.Open(original)
	if err != nil {
		return fmt.Errorf("open built agent: %w", err)
	}
	defer src.Close()
	dst, err := os.OpenFile(binary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return fmt.Errorf("create agent copy: %w", err)
	}
	_, err = io.Copy(dst, src)
	if err := errors.Join(err, dst.Close()); err != nil {
		return fmt.Errorf("write agent copy: %w", err)
	}
	if out, err := signer(binary, entitlements); err != nil {
		return fmt.Errorf("codesign: %w\n%s", err, out)
	}
	return nil
}

var sharedVirtualizationAgent virtualizationAgentCache

// virtualizationAgent selects the shared signed copy and the fixture's base image.
func virtualizationAgent(t *testing.T, kernel, rootfs string) agentRuntime {
	t.Helper()
	bins := buildBinaries(t)
	entitlements := filepath.Join(moduleRoot(t), "cmds", "ownsand-agent", "entitlements.plist")
	agent, err := sharedVirtualizationAgent.runtime(codesignAgent, bins, entitlements, kernel, rootfs)
	if err != nil {
		t.Fatal(err)
	}
	return agent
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
	s := newStack(t, stackOptions{agent: virtualizationAgent(t, kernel, rootfs)})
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
