// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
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
