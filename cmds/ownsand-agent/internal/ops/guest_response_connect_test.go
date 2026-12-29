// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package ops_test

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// responseGuest answers Serve with test data and never executes a command
// or accesses a file.
type responseGuest struct {
	ownsandv1connect.UnimplementedGuestServiceHandler

	streams atomic.Int32
	reply   func(attempt int32, frame *ownsandv1.DataFrame) []*ownsandv1.ServeResponse
}

func (g *responseGuest) Serve(_ context.Context, s *connect.BidiStream[ownsandv1.ServeRequest, ownsandv1.ServeResponse]) error {
	req, err := s.Receive()
	if err != nil {
		return err
	}
	for _, resp := range g.reply(g.streams.Add(1), req.GetFrame()) {
		if err := s.Send(resp); err != nil {
			return err
		}
	}
	return nil
}

func newResponseGuestEnv(t *testing.T, guest *responseGuest, logger *slog.Logger) *env {
	t.Helper()
	dial := serveScriptedGuest(t, guest)
	return newEnvWith(t, envOptions{execLog: logger, wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		return &faultySandboxes{Manager: m, wrap: func(guestclient.Dialer) guestclient.Dialer {
			return dial
		}}
	}})
}

func TestGuestExecConnectReceiveLimitReplaysFailure(t *testing.T) {
	t.Parallel()

	guest := &responseGuest{reply: func(attempt int32, frame *ownsandv1.DataFrame) []*ownsandv1.ServeResponse {
		exited := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
			Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0},
		}}}
		final := &ownsandv1.ServeResponse{
			Frame: datapath.MustNewFrame(frame.GetStreamId(), frame.GetSandboxId(), exited),
		}
		if attempt > 1 {
			return []*ownsandv1.ServeResponse{final}
		}
		started := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{
			ExecId: frame.GetExecRequest().GetExecId(),
		}}}
		// Pad the RPC envelope so Connect enforces its receive limit. The
		// enclosed data path frame remains a normal exit event.
		const receiveLimit = datapath.MaxFrameSize + (64 << 10)
		padding := protowire.AppendBytes(protowire.AppendTag(nil, 100, protowire.BytesType), make([]byte, receiveLimit))
		final.ProtoReflect().SetUnknown(padding)
		return []*ownsandv1.ServeResponse{
			{Frame: datapath.MustNewFrame(frame.GetStreamId(), frame.GetSandboxId(), started)},
			final,
		}
	}}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	e := newResponseGuestEnv(t, guest, logger)
	req := e.execReq("unused")
	out, frames, _ := e.handle(req, nil)
	if !out.Finished || out.Error != nil || len(frames) != 2 || first(frames).GetExecEvent().GetStarted().GetExecId() != req.GetExecId() {
		t.Fatalf("exec: outcome=%+v, frames=%v, want Started and Failed", out, frames)
	}
	failed := last(frames).GetExecEvent().GetFailed()
	const wantMessage = "guest helper response exceeds the receive size limit"
	if failed.GetReason() != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER || failed.GetMessage() != wantMessage {
		t.Fatalf("exec failure = %v, want %q", failed, wantMessage)
	}
	out, replay, _ := e.handle(&ownsandv1.AttachExecRequest{
		OrganizationId: orgID, SandboxId: e.sandbox, ExecId: req.GetExecId(),
	}, nil)
	if !out.Finished || out.Error != nil || !slices.EqualFunc(frames, replay, func(a, b *ownsandv1.DataFrame) bool {
		return proto.Equal(a, b)
	}) {
		t.Fatalf("attach: outcome=%+v, replay=%v, want the original events", out, replay)
	}
	if count := guest.streams.Load(); count != 1 {
		t.Fatalf("guest saw %d Serve streams, want one", count)
	}
	if got := logs.String(); !strings.Contains(got, "sandbox_id="+e.sandbox) ||
		!strings.Contains(got, "operation_id="+req.GetExecId()) || strings.Contains(got, "configured max") {
		t.Errorf("receive limit log should contain IDs and omit the transport detail: %q", got)
	}
}

func TestGuestReadConnectRejectsRelayAcceptedEvent(t *testing.T) {
	t.Parallel()

	guest := &responseGuest{reply: func(_ int32, frame *ownsandv1.DataFrame) []*ownsandv1.ServeResponse {
		accepted := &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Accepted{
			Accepted: &ownsandv1.RequestAccepted{},
		}}
		return []*ownsandv1.ServeResponse{
			{Frame: datapath.MustNewFrame(frame.GetStreamId(), frame.GetSandboxId(), accepted)},
		}
	}}
	e := newResponseGuestEnv(t, guest, nil)
	out, frames, accepted := e.handle(&ownsandv1.ReadFileRequest{
		OrganizationId: orgID, SandboxId: e.sandbox, ReadId: newID(t), Path: "/unused", BindingSalt: salt(),
	}, nil)
	if !accepted || out.Finished || out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("read: accepted=%t, outcome=%+v, want acceptance by the agent and an INTERNAL error", accepted, out)
	}
	if len(frames) != 1 || !proto.Equal(first(frames).GetError(), out.Error) {
		t.Fatalf("read frames = %v, want only the error", frames)
	}
}
