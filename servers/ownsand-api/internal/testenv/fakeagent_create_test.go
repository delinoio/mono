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

// newReportingAgent returns a fake agent whose stream ends at a server that
// forwards every state report it receives, and a function that sends one state
// report and returns what the server received.
func newReportingAgent(t *testing.T) (*FakeAgent, func() *ownsandv1.StateReport) {
	t.Helper()

	reports := make(chan *ownsandv1.StateReport, 8)
	handler := connect.NewBidiStreamHandler(ownsandv1connect.AgentServiceChannelProcedure,
		func(_ context.Context, stream *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
			for {
				req, err := stream.Receive()
				if err != nil {
					return err
				}
				reports <- req.GetEnvelope().GetStateReport()
			}
		})
	server := httptest.NewUnstartedServer(handler)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	a.stream = ownsandv1connect.NewAgentServiceClient(server.Client(), server.URL).Channel(ctx)
	t.Cleanup(func() { _ = a.stream.CloseResponse() })
	return a, func() *ownsandv1.StateReport {
		t.Helper()
		a.SendStateReport()
		select {
		case report := <-reports:
			return report
		case <-ctx.Done():
			t.Fatal("the server received no state report")
			return nil
		}
	}
}

// TestFakeAgentPauseResumeKeepsRestorePath checks that a pause and a resume
// keep the restore path that the sandbox booted with, as the real agent does,
// in the command result, in the stored record and in the next state report,
// and that every command stores the next revision.
func TestFakeAgentPauseResumeKeepsRestorePath(t *testing.T) {
	t.Parallel()

	const sandboxID = "test-sandbox"
	for _, tc := range []struct {
		name string
		// seed creates the sandbox record on the fake agent.
		seed        func(a *FakeAgent)
		restorePath ownsandv1.SandboxRestorePath
		// resumeOnly skips the pause, so that the first command resumes the
		// seeded record.
		resumeOnly bool
	}{
		{
			name: "created from a base image",
			seed: func(a *FakeAgent) {
				a.DefaultAnswer(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSandbox{CreateSandbox: &ownsandv1.CreateSandboxCommand{
					SandboxId: sandboxID, Source: &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX},
				}}})
			},
			restorePath: ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE,
		},
		{
			name: "created from a snapshot",
			seed: func(a *FakeAgent) {
				a.DefaultAnswer(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSandbox{CreateSandbox: &ownsandv1.CreateSandboxCommand{
					SandboxId: sandboxID, Source: &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: "test-snapshot"},
				}}})
			},
			restorePath: ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT,
		},
		{
			name: "seeded paused record",
			seed: func(a *FakeAgent) {
				a.SetSandboxRestorePath(sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0, ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE)
			},
			restorePath: ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE,
			resumeOnly:  true,
		},
		{
			name: "seeded record without a restore path",
			seed: func(a *FakeAgent) {
				a.SetSandbox(sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0)
			},
			restorePath: ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_UNSPECIFIED,
			resumeOnly:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a, report := newReportingAgent(t)
			tc.seed(a)
			if got := a.Sandbox(sandboxID).GetRestorePath(); got != tc.restorePath {
				t.Fatalf("seeded restore path = %v, want %v", got, tc.restorePath)
			}

			type step struct {
				name    string
				command *ownsandv1.AgentCommand
				state   ownsandv1.SandboxState
			}
			var steps []step
			if !tc.resumeOnly {
				steps = append(steps, step{"pause", &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_PauseSandbox{
					PauseSandbox: &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID},
				}}, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED})
			}
			steps = append(steps, step{"resume", &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ResumeSandbox{
				ResumeSandbox: &ownsandv1.ResumeSandboxCommand{SandboxId: sandboxID},
			}}, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING})

			previous := a.Sandbox(sandboxID).GetRevision().GetCounter()
			for _, st := range steps {
				result := a.DefaultAnswer(st.command).GetSandbox().GetSandbox()
				if result.GetState() != st.state {
					t.Fatalf("%s result state = %v, want %v", st.name, result.GetState(), st.state)
				}
				if result.GetRevision().GetCounter() <= previous {
					t.Errorf("%s revision counter = %d, want more than %d", st.name, result.GetRevision().GetCounter(), previous)
				}
				previous = result.GetRevision().GetCounter()

				if got := result.GetRestorePath(); got != tc.restorePath {
					t.Errorf("%s result restore path = %v, want %v", st.name, got, tc.restorePath)
				}
				stored := a.Sandbox(sandboxID)
				if !proto.Equal(stored, result) {
					t.Errorf("stored sandbox after %s = %v, want the result %v", st.name, stored, result)
				}
				if got := report().GetSandboxes(); len(got) != 1 || !proto.Equal(got[0], result) {
					t.Errorf("reported sandboxes after %s = %v, want [%v]", st.name, got, result)
				}
			}
		})
	}
}

// TestFakeAgentPauseResumeOfUnknownSandboxHasNoRestorePath checks that a
// command for a sandbox that the fake agent never recorded stores a record
// with no restore path, as before.
func TestFakeAgentPauseResumeOfUnknownSandboxHasNoRestorePath(t *testing.T) {
	t.Parallel()

	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	got := a.DefaultAnswer(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_PauseSandbox{
		PauseSandbox: &ownsandv1.PauseSandboxCommand{SandboxId: "unknown-sandbox"},
	}}).GetSandbox().GetSandbox()
	if got.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || got.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_UNSPECIFIED {
		t.Fatalf("pause of an unknown sandbox = %v, want a paused record without a restore path", got)
	}
}

func TestFakeAgentReportSequenceIncreasesOnEveryReport(t *testing.T) {
	t.Parallel()

	const reportCount = 4
	reports := make(chan *ownsandv1.StateReport, reportCount)
	handler := connect.NewBidiStreamHandler(ownsandv1connect.AgentServiceChannelProcedure,
		func(_ context.Context, stream *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
			// Closing the channel when the handler exits lets the test stop
			// waiting if the stream ends before every report arrives.
			defer close(reports)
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
		select {
		case report, ok := <-reports:
			if !ok {
				t.Fatalf("the server received %d state reports, want %d", i, len(sent))
			}
			if got := report.GetReportSequence(); got != want {
				t.Errorf("report %d carried sequence %d, want %d", i, got, want)
			}
		case <-ctx.Done():
			t.Fatalf("the server received %d state reports before the timeout, want %d", i, len(sent))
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

// TestFakeAgentSnapshotsOfOneHostKeepTheirOwnGuestOS creates every sandbox
// before the first snapshot, so a single device-wide "latest guest OS" slot
// would hold the last create's OS and fail the snapshot of the earlier one.
func TestFakeAgentSnapshotsOfOneHostKeepTheirOwnGuestOS(t *testing.T) {
	t.Parallel()

	// A slice, not a map, so that the create and snapshot order is fixed:
	// the macOS sandbox is created last, which is what a latest-slot
	// mutation would leave behind for the Linux sandbox's snapshot.
	sandboxes := []struct {
		id string
		os ownsandv1.GuestOs
	}{
		{id: "linux-sandbox", os: ownsandv1.GuestOs_GUEST_OS_LINUX},
		{id: "macos-sandbox", os: ownsandv1.GuestOs_GUEST_OS_MACOS},
	}

	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	for _, sb := range sandboxes {
		a.DefaultAnswer(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSandbox{CreateSandbox: &ownsandv1.CreateSandboxCommand{SandboxId: sb.id, GuestOs: sb.os}}})
	}
	for _, sb := range sandboxes {
		res := a.DefaultAnswer(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{
			SandboxId: sb.id, SnapshotId: sb.id + "-snapshot",
		}}})
		if got := res.GetCreateSnapshot().GetSnapshot().GetGuestOs(); got != sb.os {
			t.Errorf("snapshot of %s has guest OS %v, want %v", sb.id, got, sb.os)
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

// TestFakeAgentImportSnapshotResultIsAClone checks that an edit of the import
// result changes neither the command that the agent received, nor the stored
// inventory, nor the next state report.
func TestFakeAgentImportSnapshotResultIsAClone(t *testing.T) {
	t.Parallel()

	const snapshotID = "test-snapshot"
	a, report := newReportingAgent(t)
	command := &ownsandv1.ImportSnapshotCommand{Snapshot: &ownsandv1.SnapshotStateEntry{
		SnapshotId: snapshotID,
		SizeBytes:  123,
		Resources:  &ownsandv1.Resources{VcpuCount: 2},
	}}
	want := proto.Clone(command.GetSnapshot()).(*ownsandv1.SnapshotStateEntry)

	result := a.DefaultAnswer(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ImportSnapshot{
		ImportSnapshot: command,
	}}).GetImportSnapshot().GetSnapshot()
	if !proto.Equal(result, want) {
		t.Fatalf("import result = %v, want %v", result, want)
	}
	result.SizeBytes = 1
	result.Resources.VcpuCount = 99

	if !proto.Equal(command.GetSnapshot(), want) {
		t.Errorf("import command after result mutation = %v, want %v", command.GetSnapshot(), want)
	}
	a.mu.Lock()
	stored := a.snapshots[snapshotID]
	a.mu.Unlock()
	if !proto.Equal(stored, want) {
		t.Errorf("stored snapshot after result mutation = %v, want %v", stored, want)
	}
	if got := report().GetSnapshots(); len(got) != 1 || !proto.Equal(got[0], want) {
		t.Errorf("reported snapshots after result mutation = %v, want [%v]", got, want)
	}
}
