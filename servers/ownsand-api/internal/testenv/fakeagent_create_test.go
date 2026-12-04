// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

func TestFakeAgentCreateRestorePath(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		snapshotID  string
		restorePath ownsandv1.SandboxRestorePath
	}{
		{name: "base image", restorePath: ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE},
		{name: "snapshot", snapshotID: "test-snapshot", restorePath: ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reports := make(chan *ownsandv1.StateReport, 1)
			handler := connect.NewBidiStreamHandler(ownsandv1connect.AgentServiceChannelProcedure,
				func(_ context.Context, stream *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
					req, err := stream.Receive()
					if err != nil {
						return err
					}
					reports <- req.GetEnvelope().GetStateReport()
					return nil
				})
			server := httptest.NewUnstartedServer(handler)
			server.EnableHTTP2 = true
			server.StartTLS()
			t.Cleanup(server.Close)

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
			a.stream = ownsandv1connect.NewAgentServiceClient(server.Client(), server.URL).Channel(ctx)
			defer a.stream.CloseResponse()

			create := &ownsandv1.CreateSandboxCommand{
				SandboxId: "test-sandbox",
				Source:    &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX},
			}
			if tc.snapshotID != "" {
				create.Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: tc.snapshotID}
			}
			result := a.DefaultAnswer(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSandbox{
				CreateSandbox: create,
			}}).GetCreateSandbox().GetSandbox()
			if got := result.GetRestorePath(); got != tc.restorePath {
				t.Fatalf("create restore path = %v, want %v", got, tc.restorePath)
			}
			want := proto.Clone(result).(*ownsandv1.SandboxStateEntry)
			result.RestorePath = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_UNSPECIFIED
			result.Revision.Counter++

			stored := a.Sandbox(create.GetSandboxId())
			if !proto.Equal(stored, want) {
				t.Errorf("stored sandbox after create result mutation = %v, want %v", stored, want)
			}
			// The report sequence is independent of the sandbox revision
			// counter, so only the report content is checked here.
			a.SendStateReport()
			if err := a.stream.CloseRequest(); err != nil {
				t.Fatal(err)
			}
			if _, err := a.stream.Receive(); !errors.Is(err, io.EOF) {
				t.Fatalf("ending state report stream: %v", err)
			}
			report := <-reports
			if got := report.GetSandboxes(); len(got) != 1 || !proto.Equal(got[0], want) {
				t.Errorf("reported sandboxes after create result mutation = %v, want [%v]", got, want)
			}
		})
	}
}

func TestFakeAgentReportSequenceIncreasesOnEveryReport(t *testing.T) {
	t.Parallel()

	const reportCount = 4
	reports := make(chan *ownsandv1.StateReport, reportCount)
	handler := connect.NewBidiStreamHandler(ownsandv1connect.AgentServiceChannelProcedure,
		func(_ context.Context, stream *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
			for range reportCount {
				req, err := stream.Receive()
				if err != nil {
					return err
				}
				reports <- req.GetEnvelope().GetStateReport()
			}
			return nil
		})
	server := httptest.NewUnstartedServer(handler)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	a.stream = ownsandv1connect.NewAgentServiceClient(server.Client(), server.URL).Channel(ctx)
	defer a.stream.CloseResponse()

	// Two reports with no change, then one after a snapshot-only change, then
	// one after a sandbox change: none of them may share a sequence.
	sent := []uint64{a.SendStateReport(), a.SendStateReport()}
	a.mu.Lock()
	a.snapshots["test-snapshot"] = &ownsandv1.SnapshotStateEntry{}
	a.mu.Unlock()
	sent = append(sent, a.SendStateReport())
	a.setSandbox("test-sandbox", ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED, ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_UNSPECIFIED)
	sent = append(sent, a.SendStateReport())

	for i := 1; i < len(sent); i++ {
		if sent[i] <= sent[i-1] {
			t.Errorf("report sequences = %v, want strictly increasing", sent)
			break
		}
	}
	for i, want := range sent {
		if got := (<-reports).GetReportSequence(); got != want {
			t.Errorf("report %d carried sequence %d, want %d", i, got, want)
		}
	}
}

// captureSnapshot runs create and snapshot commands on a fresh fake agent
// and returns the snapshot result together with the agent.
func captureSnapshot(t *testing.T, create *ownsandv1.CreateSandboxCommand, configure func(*FakeAgent)) (*ownsandv1.SnapshotStateEntry, *FakeAgent) {
	t.Helper()

	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	if configure != nil {
		configure(a)
	}
	if create != nil {
		a.DefaultAnswer(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSandbox{CreateSandbox: create}})
	}
	res := a.DefaultAnswer(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{
		SandboxId: "test-sandbox", SnapshotId: "test-snapshot",
	}}})
	snap := res.GetCreateSnapshot().GetSnapshot()
	if snap == nil {
		t.Fatalf("snapshot result = %v, want a snapshot", res)
	}
	return snap, a
}

func TestFakeAgentSnapshotCapturesGuestOS(t *testing.T) {
	t.Parallel()

	model := []byte("hardware-model")
	for _, tc := range []struct {
		name      string
		create    *ownsandv1.CreateSandboxCommand
		configure func(*FakeAgent)
		wantOS    ownsandv1.GuestOs
		wantModel []byte
		wantMem   bool
	}{
		{name: "seeded without create defaults to linux", wantOS: ownsandv1.GuestOs_GUEST_OS_LINUX, wantMem: true},
		{
			name:   "linux create",
			create: &ownsandv1.CreateSandboxCommand{SandboxId: "test-sandbox", GuestOs: ownsandv1.GuestOs_GUEST_OS_LINUX},
			wantOS: ownsandv1.GuestOs_GUEST_OS_LINUX, wantMem: true,
		},
		{
			name:   "macos create",
			create: &ownsandv1.CreateSandboxCommand{SandboxId: "test-sandbox", GuestOs: ownsandv1.GuestOs_GUEST_OS_MACOS},
			wantOS: ownsandv1.GuestOs_GUEST_OS_MACOS, wantMem: true,
		},
		{
			name:      "configured macos metadata",
			create:    &ownsandv1.CreateSandboxCommand{SandboxId: "test-sandbox", GuestOs: ownsandv1.GuestOs_GUEST_OS_MACOS},
			configure: func(a *FakeAgent) { a.SetSnapshotMetadata(model, false) },
			wantOS:    ownsandv1.GuestOs_GUEST_OS_MACOS, wantModel: model, wantMem: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			snap, a := captureSnapshot(t, tc.create, tc.configure)
			for name, got := range map[string]*ownsandv1.SnapshotStateEntry{"result": snap, "stored": a.snapshots["test-snapshot"]} {
				if got.GetGuestOs() != tc.wantOS || got.GetHasMemoryState() != tc.wantMem || !bytes.Equal(got.GetMacosHardwareModel(), tc.wantModel) {
					t.Errorf("%s snapshot = (%v, %q, memory %v), want (%v, %q, memory %v)", name,
						got.GetGuestOs(), got.GetMacosHardwareModel(), got.GetHasMemoryState(), tc.wantOS, tc.wantModel, tc.wantMem)
				}
			}
		})
	}
}

func TestFakeAgentSnapshotsOfOneHostKeepTheirOwnGuestOS(t *testing.T) {
	t.Parallel()

	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	for id, os := range map[string]ownsandv1.GuestOs{"linux-sandbox": ownsandv1.GuestOs_GUEST_OS_LINUX, "macos-sandbox": ownsandv1.GuestOs_GUEST_OS_MACOS} {
		a.DefaultAnswer(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSandbox{CreateSandbox: &ownsandv1.CreateSandboxCommand{SandboxId: id, GuestOs: os}}})
		res := a.DefaultAnswer(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{
			SandboxId: id, SnapshotId: id + "-snapshot",
		}}})
		if got := res.GetCreateSnapshot().GetSnapshot().GetGuestOs(); got != os {
			t.Errorf("snapshot of %s has guest OS %v, want %v", id, got, os)
		}
	}
}

func TestFakeAgentSnapshotResultIsAClone(t *testing.T) {
	t.Parallel()

	snap, a := captureSnapshot(t, nil, func(a *FakeAgent) { a.SetSnapshotMetadata([]byte("model"), true) })
	snap.GuestOs, snap.HasMemoryState, snap.SizeBytes = ownsandv1.GuestOs_GUEST_OS_MACOS, false, 1
	snap.MacosHardwareModel[0] = 'X'

	stored := a.snapshots["test-snapshot"]
	if stored.GetGuestOs() != ownsandv1.GuestOs_GUEST_OS_LINUX || !stored.GetHasMemoryState() || stored.GetSizeBytes() != 3<<20 || string(stored.GetMacosHardwareModel()) != "model" {
		t.Errorf("stored snapshot changed with the result: %v", stored)
	}
}
