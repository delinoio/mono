// SPDX-License-Identifier: FSL-1.1-ALv2

package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/cmds/ownsand-guest/execlog"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestGuestFileErrorDetail(t *testing.T) {
	t.Parallel()

	h := &handler{req: Request{Frame: &ownsandv1.DataFrame{StreamId: math.MaxUint64}, SandboxID: "sandbox"}}
	message := strings.Repeat("a", 1023)
	for _, test := range []struct {
		name string
		code ownsandv1.ErrorCode
		want ownsandv1.ErrorCode
	}{
		{"defined", ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED},
		{"undefined", ownsandv1.ErrorCode(12345), ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{"unspecified", ownsandv1.ErrorCode_ERROR_CODE_UNSPECIFIED, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			input := &ownsandv1.ErrorDetail{
				Code:                   test.code,
				Message:                message + strings.Repeat("é", 1024),
				RetryAfter:             durationpb.New(time.Second),
				SessionEndReason:       ownsandv1.SessionEndReason_SESSION_END_REASON_GRANT_INVALID,
				BillingReason:          ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED,
				PlacementFailureReason: ownsandv1.PlacementFailureReason_PLACEMENT_FAILURE_REASON_NO_DEVICE_AVAILABLE,
			}
			input.ProtoReflect().SetUnknown(protowire.AppendVarint(protowire.AppendTag(nil, 100, protowire.VarintType), 1))
			got := asDetail(h.guestFileError(t.Context(), "file-op", input))
			want := &ownsandv1.ErrorDetail{Code: test.want, Message: message}
			if !proto.Equal(got, want) {
				t.Fatalf("error detail has code %s and %d message bytes, want %s and %d bytes with only those fields set",
					got.GetCode(), len(got.GetMessage()), want.GetCode(), len(want.GetMessage()))
			}
		})
	}
}

func TestGuestFileFrameSize(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	h := &handler{
		d:   &Dispatcher{logger: slog.New(slog.NewTextHandler(&logs, nil))},
		req: Request{Frame: &ownsandv1.DataFrame{StreamId: math.MaxUint64}, SandboxID: "sandbox"},
	}
	chunk := &ownsandv1.FileChunk{Data: bytes.Repeat([]byte{0xa5}, datapath.MaxFileChunkSize)}
	read := &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{Chunk: chunk}}
	frame, err := h.guestFrame(t.Context(), "read-op", read)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(frame.GetFileReadEvent().GetChunk().GetData(), chunk.GetData()) {
		t.Fatal("maximum file chunk changed")
	}
	chunk.Data = append(chunk.Data, 0)
	_, err = h.guestFrame(t.Context(), "read-op", read)
	if err == nil || asDetail(err).GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("over-limit file chunk: got %v, want INTERNAL", err)
	}

	write := &ownsandv1.WriteFileResponse{WriteId: "write-id"}
	write.ProtoReflect().SetUnknown(guestTestPadding(datapath.MaxFrameSize))
	_, err = h.guestFrame(t.Context(), "write-op", write)
	if err == nil || asDetail(err).GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("over-limit write frame: got %v, want INTERNAL", err)
	}
	gotLogs := logs.String()
	for _, field := range []string{"sandbox_id=sandbox", "operation_id=read-op", "operation_id=write-op"} {
		if !strings.Contains(gotLogs, field) {
			t.Errorf("rejection log lacks %q", field)
		}
	}
}

func TestGuestFileRejectsRelayAcceptedEvent(t *testing.T) {
	t.Parallel()

	h := &handler{
		d:   &Dispatcher{logger: slog.New(slog.DiscardHandler)},
		req: Request{Frame: &ownsandv1.DataFrame{StreamId: 1}, SandboxID: "sandbox"},
	}
	event := &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Accepted{
		Accepted: &ownsandv1.RequestAccepted{},
	}}
	_, err := h.guestFrame(t.Context(), "read-op", event)
	if err == nil || asDetail(err).GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("guest accepted event: got %v, want INTERNAL", err)
	}
}

func TestGuestExecReceiveLimitAndRetries(t *testing.T) {
	t.Parallel()

	limit := datapath.MaxFrameSize + (64 << 10)
	sizeError := fmt.Errorf("message size %d is larger than configured max %d", limit+1, limit)
	for _, test := range []struct {
		name string
		err  error
		done bool
	}{
		{"local read limit", connect.NewError(connect.CodeResourceExhausted, sizeError), true},
		{"local read limit with interrupted read", connect.NewError(connect.CodeResourceExhausted,
			fmt.Errorf("message is larger than configured max %d - unable to determine message size: %w", limit, context.Canceled)), true},
		{"guest status", connect.NewWireError(connect.CodeResourceExhausted, sizeError), false},
		{"transient transport limit", connect.NewError(connect.CodeResourceExhausted, errors.New("bandwidth exhausted")), false},
		{"transient unavailable", connect.NewError(connect.CodeUnavailable, errors.New("connection closed")), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			d := &Dispatcher{sb: guestResponseSandboxes{}, logger: slog.New(slog.NewTextHandler(&logs, nil)), now: time.Now}
			op := &execOp{sandboxID: "sandbox", log: execlog.New("exec-id", execlog.KeptOutputBytes)}
			op.guestRegistered.Store(true)
			stream := &execAttemptStream{
				receive:       func() error { return test.err },
				closeResponse: func() {},
			}
			done, err := d.runGuestExec(t.Context(), func(context.Context) guestStream { return stream }, nil, op)
			if !test.done {
				if done || err != test.err || op.log.Final() != nil {
					t.Fatalf("retryable attempt: done=%t err=%v final=%v", done, err, op.log.Final())
				}
				return
			}
			if !done || err != nil {
				t.Fatalf("receive limit: done=%t err=%v", done, err)
			}
			cursor := op.log.Cursor(0, 0)
			if start, _ := cursor.TryNext(); start.GetStarted() == nil {
				t.Fatal("replay lacks the start event")
			}
			final, _ := cursor.TryNext()
			if got := final.GetFailed().GetMessage(); got != "guest helper response exceeds the receive size limit" {
				t.Fatalf("replay failure message = %q", got)
			}
			if extra, changed := cursor.TryNext(); extra != nil || changed != nil {
				t.Fatal("replay continued after the final event")
			}
			if got := logs.String(); !strings.Contains(got, "sandbox_id=sandbox") ||
				!strings.Contains(got, "operation_id=exec-id") || strings.Contains(got, test.err.Error()) {
				t.Errorf("receive limit log should contain IDs and omit the transport detail: %q", got)
			}
		})
	}
}

func guestTestPadding(size int) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, 100, protowire.BytesType), make([]byte, size))
}

type guestResponseSandboxes struct{ Sandboxes }

func (guestResponseSandboxes) Touch(string) {}

func TestGuestExecRetainsValidatedFinalEvent(t *testing.T) {
	t.Parallel()

	message := strings.Repeat("a", 1023)
	normal := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
		Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 42},
	}}}
	long := guestExecFailed("")
	long.GetFailed().Message = message + "é"
	overLimit := proto.CloneOf(normal)
	overLimit.ProtoReflect().SetUnknown(guestTestPadding(datapath.MaxFrameSize))
	guestError := &ownsandv1.ErrorDetail{Message: strings.Repeat("é", 1024)}
	for _, test := range []struct {
		name    string
		payload proto.Message
		want    *ownsandv1.ExecEvent
	}{
		{"normal exit", normal, normal},
		{"long failure message", long, guestExecFailed(message)},
		{"oversized final frame", overLimit, guestExecFailed("guest helper response exceeds the frame size limit")},
		{"guest error", guestError, guestExecFailed("guest helper: " + strings.Repeat("é", 505))},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			d := &Dispatcher{sb: guestResponseSandboxes{}, logger: slog.New(slog.DiscardHandler), now: time.Now}
			op := &execOp{sandboxID: "sandbox", log: execlog.New("exec-id", execlog.KeptOutputBytes)}
			stream := &execAttemptStream{
				receive:       func() error { return nil },
				closeResponse: func() {},
				response: &ownsandv1.ServeResponse{
					Frame: datapath.MustNewFrame(guestStreamID, op.sandboxID, test.payload),
				},
			}
			done, err := d.runGuestExec(t.Context(), func(context.Context) guestStream { return stream }, nil, op)
			if !done || err != nil {
				t.Fatalf("guest attempt: done=%t err=%v", done, err)
			}
			for range 2 {
				cursor := op.log.Cursor(0, 0)
				start, _ := cursor.TryNext()
				if start.GetStarted() == nil {
					t.Fatal("replay lacks the start event")
				}
				final, _ := cursor.TryNext()
				if !proto.Equal(final, test.want) {
					t.Fatalf("replay final event differs: got %T, want %T", final.GetEvent(), test.want.GetEvent())
				}
				frame := datapath.MustNewFrame(math.MaxUint64, op.sandboxID, final)
				if err := datapath.CheckFrameSize(frame); err != nil {
					t.Fatal(err)
				}
				if message := final.GetFailed().GetMessage(); len(message) > 1024 || !utf8.ValidString(message) {
					t.Fatal("replay failure message exceeds the UTF-8 bound")
				}
				if extra, changed := cursor.TryNext(); extra != nil || changed != nil {
					t.Fatal("replay continued after the final event")
				}
			}
		})
	}
}
