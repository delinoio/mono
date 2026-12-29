// SPDX-License-Identifier: FSL-1.1-ALv2

package ops

import (
	"context"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const maxGuestMessageBytes = 1 << 10

func boundedGuestMessage(message string) string {
	if len(message) > maxGuestMessageBytes {
		// Drop any partial rune at the end and release the original string.
		return strings.Clone(strings.ToValidUTF8(message[:maxGuestMessageBytes], ""))
	}
	return strings.ToValidUTF8(message, "")
}

func guestErrorDetail(detail *ownsandv1.ErrorDetail) *ownsandv1.ErrorDetail {
	code := detail.GetCode()
	if _, defined := ownsandv1.ErrorCode_name[int32(code)]; !defined || code == ownsandv1.ErrorCode_ERROR_CODE_UNSPECIFIED {
		code = ownsandv1.ErrorCode_ERROR_CODE_INTERNAL
	}
	return &ownsandv1.ErrorDetail{Code: code, Message: boundedGuestMessage(detail.GetMessage())}
}

func guestExecFailed(message string) *ownsandv1.ExecEvent {
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Failed{Failed: &ownsandv1.ExecFailed{
		Reason:  ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER,
		Message: boundedGuestMessage(message),
	}}}
}

func (d *Dispatcher) checkGuestFrame(ctx context.Context, operationID string, frame *ownsandv1.DataFrame) error {
	var message string
	switch {
	case datapath.CheckFrameSize(frame) != nil:
		message = "guest helper response exceeds the frame size limit"
	case len(frame.GetFileReadEvent().GetChunk().GetData()) > datapath.MaxFileChunkSize:
		message = "guest helper file chunk exceeds the size limit"
	case frame.GetFileReadEvent().GetAccepted() != nil:
		message = "guest helper returned a relay-only acceptance event"
	default:
		return nil
	}
	d.logger.WarnContext(ctx, message, "sandbox_id", frame.GetSandboxId(),
		"operation_id", operationID, "frame_kind", frame.GetKind())
	return fail(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "%s", message)
}

func (d *Dispatcher) rejectGuestReceiveLimit(ctx context.Context, sandboxID, operationID string) *opErr {
	const message = "guest helper response exceeds the receive size limit"
	d.logger.WarnContext(ctx, message, "sandbox_id", sandboxID, "operation_id", operationID)
	return fail(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, message)
}

func (h *handler) guestFileReceiveError(ctx context.Context, operationID string, err error) error {
	if guestclient.IsResponseTooLarge(err) {
		return h.d.rejectGuestReceiveLimit(ctx, h.req.SandboxID, operationID)
	}
	return guestError(err)
}

func (h *handler) guestFrame(ctx context.Context, operationID string, payload proto.Message) (*ownsandv1.DataFrame, error) {
	frame := datapath.MustNewFrame(h.req.Frame.GetStreamId(), h.req.SandboxID, payload)
	return frame, h.d.checkGuestFrame(ctx, operationID, frame)
}

func (h *handler) guestFileError(ctx context.Context, operationID string, detail *ownsandv1.ErrorDetail) error {
	detail = guestErrorDetail(detail)
	if _, err := h.guestFrame(ctx, operationID, detail); err != nil {
		return err
	}
	return &opErr{detail: detail}
}
