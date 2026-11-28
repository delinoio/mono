// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	ownsand "github.com/delinoio/mono/go/ownsand"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestLifecycleFirecracker runs the Go SDK lifecycle with the agent's
// Firecracker runtime and network NONE when the opt-in variables of the
// agent's Firecracker integration test name the Firecracker binary, the
// guest kernel and a root file system built with
// cmds/ownsand-agent/images/linux/build-rootfs.sh. It needs /dev/kvm
// access but no root.
func TestLifecycleFirecracker(t *testing.T) {
	t.Parallel()
	requireE2E(t)
	binary, kernel, rootfs := os.Getenv("OWNSAND_FC_TEST_BINARY"), os.Getenv("OWNSAND_FC_TEST_KERNEL"), os.Getenv("OWNSAND_FC_TEST_ROOTFS")
	if binary == "" || kernel == "" || rootfs == "" {
		t.Skip("OWNSAND_FC_TEST_BINARY, OWNSAND_FC_TEST_KERNEL and OWNSAND_FC_TEST_ROOTFS are not set; skipping the Firecracker lifecycle")
	}
	s := newStack(t, stackOptions{agentEnv: []string{
		"OWNSAND_AGENT_RUNTIME=firecracker",
		"OWNSAND_AGENT_FIRECRACKER_BINARY=" + binary,
		"OWNSAND_AGENT_LINUX_KERNEL=" + kernel,
		"OWNSAND_AGENT_LINUX_ROOTFS=" + rootfs,
	}})
	for _, tr := range transports {
		// The restored sandbox has the vCPU count, memory, disk and network
		// mode of the snapshot, so the runtime must restore the memory state;
		// a cold boot of the snapshot disk fails the test.
		t.Run(tr.String(), func(t *testing.T) {
			sdkLifecycle(t, s, tr, ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE)
		})
	}
}

func TestLegacySnapshotCapacityFirecracker(t *testing.T) {
	t.Parallel()
	requireE2E(t)
	binary, kernel, rootfs := os.Getenv("OWNSAND_FC_TEST_BINARY"), os.Getenv("OWNSAND_FC_TEST_KERNEL"), os.Getenv("OWNSAND_FC_TEST_ROOTFS")
	if binary == "" || kernel == "" || rootfs == "" {
		t.Skip("set the Firecracker integration test variables")
	}
	s := newStack(t, stackOptions{agents: 2, objects: true, agentEnv: []string{
		"OWNSAND_AGENT_RUNTIME=firecracker",
		"OWNSAND_AGENT_FIRECRACKER_BINARY=" + binary,
		"OWNSAND_AGENT_LINUX_KERNEL=" + kernel,
		"OWNSAND_AGENT_LINUX_ROOTFS=" + rootfs,
	}})
	ctx := s.ctx(10 * time.Minute)
	c := s.userClient(ownsand.TransportRelay)
	origin, target := s.agents[0], s.agents[1]
	p := createParams()
	p.DeviceID = origin.deviceID
	src, err := c.CreateSandbox(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if info, err := src.WaitStable(ctx); err != nil || info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("source = %v, %v", info, err)
	}
	if _, stderr, res := execCollect(ctx, t, src, "/bin/sh", "-c", "echo state > /root/marker"); exitCode(res) != 0 {
		t.Fatalf("write marker: %s (%v)", stderr, res)
	}
	snap, err := src.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	snapID := snap.GetSnapshotId()
	waitSnapshotReady(ctx, t, c, snapID)
	if _, err := src.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	// Simulate a legacy record of 1 GiB for a 2 GiB raw snapshot disk.
	if err := os.Truncate(filepath.Join(origin.stateDir, "snapshots", snapID, "content", "disk.ext4"), 2<<30); err != nil {
		t.Fatal(err)
	}
	position := s.logs.position()
	s.killAgent(t, 0)
	position = s.waitForAgentChannelEvent(ctx, origin.deviceID, agentChannelDisconnected, position)
	s.restartAgent(t, 0)
	origin = s.agents[0]
	s.waitForAgentChannelEvent(ctx, origin.deviceID, agentStateReport, position)

	template, err := c.Snapshots().CreateTemplate(ctx, &ownsandv1.CreateTemplateRequest{
		OrganizationId: s.orgID, SnapshotId: snapID, Name: "legacy snapshot",
	})
	if err != nil {
		t.Fatal(err)
	}

	checkFailure := func(p ownsand.CreateSandboxParams, agent agentProc) {
		t.Helper()
		sb, err := c.CreateSandbox(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		defer sb.Close()
		info, err := sb.WaitStable(ctx)
		if err != nil || info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED ||
			info.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
			t.Fatalf("undersized restore = %v, %v", info, err)
		}
		if _, err := os.Stat(filepath.Join(agent.stateDir, "vms", info.GetSandboxId())); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("undersized restore left a VM directory: %v", err)
		}
		t.Logf("undersized restore on %s reached FAILED with CREATE_FAILED", agent.proc.name)
	}
	p.BaseImage, p.SnapshotID = ownsandv1.BaseImage_BASE_IMAGE_UNSPECIFIED, snapID
	checkFailure(p, origin)
	p.SnapshotID, p.TemplateID = "", template.GetTemplate().GetTemplateId()
	checkFailure(p, origin)

	if _, err := c.Snapshots().Export(ctx, &ownsandv1.ExportSnapshotRequest{SnapshotId: snapID}); err != nil {
		t.Fatal(err)
	}
	waitExported(ctx, t, c, snapID)
	limits := &ownsandv1.DeviceLimitsInput{
		VcpuCount: proto.Int32(8), MemoryMib: proto.Int64(16384), DiskGib: proto.Int64(2), VcpuOvercommitPercent: proto.Int32(100),
	}
	if _, err := c.Devices().ReplaceLimits(ctx, &ownsandv1.ReplaceDeviceLimitsRequest{
		OrganizationId: s.orgID, DeviceId: target.deviceID, Limits: limits,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.logs.waitForAgentLimits(ctx, target.proc, target.deviceID, limits); err != nil {
		t.Fatal(err)
	}
	p.DeviceID = target.deviceID
	checkFailure(p, target)
	if info, err := os.Stat(filepath.Join(target.stateDir, "snapshots", snapID, "content", "disk.ext4")); err != nil || info.Size() != 2<<30 {
		t.Fatalf("imported snapshot disk = %v, %v", info, err)
	}
	// The retry uses the whole device disk allocation. It would fail
	// scheduling if the failed 1 GiB reservation remained.
	p.Resources.DiskGiB = 2
	retry, err := c.CreateSandbox(ctx, p)
	if err != nil {
		t.Fatalf("retry using the full disk limit: %v", err)
	}
	defer retry.Close()
	info, err := retry.WaitStable(ctx)
	if err != nil || info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING ||
		info.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT {
		t.Fatalf("retry = %v, %v", info, err)
	}
	if out, stderr, res := execCollect(ctx, t, retry, "/bin/cat", "/root/marker"); out != "state\n" || exitCode(res) != 0 {
		t.Fatalf("restored marker = %q, %s (%v)", out, stderr, res)
	}
	if _, err := retry.Delete(ctx); err != nil {
		t.Fatal(err)
	}
}
