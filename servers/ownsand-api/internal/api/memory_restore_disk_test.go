// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestMemoryRestoreNeedsSnapshotDiskSize checks memory-restore permission for
// snapshot and template sources. Equal resources permit an attempt, a larger
// disk denies permission, and a smaller disk is invalid. The default fake
// agent reports a cold boot for both accepted disk sizes.
func TestMemoryRestoreNeedsSnapshotDiskSize(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, &ownsandv1.DeviceLimits{VcpuCount: 16, MemoryMib: 32768, DiskGib: 1000, VcpuOvercommitPercent: 100})
	c := org.OwnerClient
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, c, org.ID, created.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	snap, err := c.Snapshot.CreateSnapshot(ctx, connect.NewRequest(&ownsandv1.CreateSnapshotRequest{OrganizationId: org.ID, SandboxId: created.Msg.GetSandbox().GetSandboxId()}))
	if err != nil {
		t.Fatal(err)
	}
	snapID := snap.Msg.GetSnapshot().GetSnapshotId()
	testenv.Eventually(t, "snapshot ready with memory state", func() bool {
		s, err := c.Snapshot.GetSnapshot(ctx, connect.NewRequest(&ownsandv1.GetSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID}))
		return err == nil && s.Msg.GetSnapshot().GetState() == ownsandv1.SnapshotState_SNAPSHOT_STATE_READY && s.Msg.GetSnapshot().GetHasMemoryState()
	})
	tmpl, err := c.Snapshot.CreateTemplate(ctx, connect.NewRequest(&ownsandv1.CreateTemplateRequest{OrganizationId: org.ID, SnapshotId: snapID, Name: "base"}))
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]*ownsandv1.SandboxSource{
		"snapshot": {Source: &ownsandv1.SandboxSource_SnapshotId{SnapshotId: snapID}},
		"template": {Source: &ownsandv1.SandboxSource_TemplateId{TemplateId: tmpl.Msg.GetTemplate().GetTemplateId()}},
	}
	checkCreate := func(name string, source *ownsandv1.SandboxSource, diskGiB int64, wantMemoryRestore bool) {
		t.Helper()
		req := createReq(org.ID)
		req.Source = source
		req.Resources.DiskGib = diskGiB
		resp, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
		if err != nil {
			t.Fatalf("%s: create with disk %d GiB: %v", name, diskGiB, err)
		}
		id := resp.Msg.GetSandbox().GetSandboxId()
		cmd := agent.WaitFor("create command", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetCommand().GetCreateSandbox().GetSandboxId() == id
		}).GetCommand().GetCreateSandbox()
		// The command carries the requested disk size, not the source's.
		if got := cmd.GetResources().GetDiskGib(); got != diskGiB {
			t.Errorf("%s: create command disk with request %d GiB = %d GiB, want %d GiB", name, diskGiB, got, diskGiB)
		}
		if got := cmd.GetMemoryRestoreAllowed(); got != wantMemoryRestore {
			t.Errorf("%s: memory restore allowed with disk %d GiB = %t, want %t", name, diskGiB, got, wantMemoryRestore)
		}
		sb := waitState(t, c, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		if got, want := sb.GetRestorePath(), ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT; got != want {
			t.Errorf("%s: restore path with disk %d GiB = %v, want %v", name, diskGiB, got, want)
		}
	}
	for name, source := range sources {
		checkCreate(name, source, 10, true)
		checkCreate(name, source, 20, false)
		req := createReq(org.ID)
		req.Source = source
		req.Resources.DiskGib = 5
		if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req)); testenv.Code(err) != connect.CodeInvalidArgument {
			t.Fatalf("%s: smaller disk: %v", name, err)
		}
	}
}
