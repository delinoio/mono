// SPDX-License-Identifier: FSL-1.1-ALv2

package devsession

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

func TestOwnSandError(t *testing.T) {
	t.Parallel()
	sdk, err := (ownsandclient.SDKFactory{BaseURL: "http://127.0.0.1:1"}).New(api.NewID(), "test-key")
	if err != nil {
		t.Fatal(err)
	}
	_, openErr := sdk.OpenFileWrite(api.NewID(), ownsand.FileWriteParams{WriteID: api.NewID(), Path: "relative.txt"})
	validationErr := &validate.Error{Field: "command", Rule: "is required"}
	for _, tc := range []struct {
		name    string
		err     error
		code    connect.Code
		message string
	}{
		{"validation", validationErr, connect.CodeInvalidArgument, "invalid command: is required"},
		{"wrapped validation", fmt.Errorf("wrapper detail: %w", validationErr), connect.CodeInvalidArgument, "invalid command: is required"},
		{"relative SDK write path", openErr, connect.CodeInvalidArgument, "invalid path: must be an absolute guest path"},
		{"wire invalid argument", connect.NewWireError(connect.CodeInvalidArgument, errors.New("missing command")), connect.CodeInvalidArgument, "OwnSand: missing command"},
		{"bare canceled", context.Canceled, connect.CodeCanceled, "request canceled"},
		{"bare deadline", context.DeadlineExceeded, connect.CodeDeadlineExceeded, "request deadline exceeded"},
		{"wrapped deadline", fmt.Errorf("wrapper detail: %w", context.DeadlineExceeded), connect.CodeDeadlineExceeded, "request deadline exceeded"},
		{"unknown", errors.New("unknown failure"), connect.CodeUnavailable, "the OwnSand data path failed; try again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ownsandError(tc.err)
			var ce *connect.Error
			if !errors.As(got, &ce) || ce.Code() != tc.code || ce.Message() != tc.message {
				t.Fatalf("got %v, want %s: %s", got, tc.code, tc.message)
			}
		})
	}
}

func guestDetailError(t *testing.T, code connect.Code, message string, detailCode ownsandv1.ErrorCode) error {
	t.Helper()
	ce := connect.NewError(code, errors.New(message))
	detail, err := connect.NewErrorDetail(&ownsandv1.ErrorDetail{Code: detailCode, Message: message})
	if err != nil {
		t.Fatal(err)
	}
	ce.AddDetail(detail)
	return ce
}

func TestFileTransferError(t *testing.T) {
	t.Parallel()
	const mismatch = "request does not match the recorded operation"
	const restart = "Restart the file transfer from the beginning with a new operation ID."
	const guestDenied = "the guest denied access to the file or directory; check its permissions"
	const keyRejected = "OwnSand rejected the organization's OwnSand API key"
	denied := ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED
	for _, tc := range []struct {
		name    string
		err     error
		code    connect.Code
		message string
	}{
		{"guest permission denial", guestDetailError(t, connect.CodePermissionDenied, "write file: permission denied", denied),
			connect.CodePermissionDenied, guestDenied},
		{"wrapped guest permission denial", fmt.Errorf("wrapper: %w", guestDetailError(t, connect.CodePermissionDenied, "read file: permission denied", denied)),
			connect.CodePermissionDenied, guestDenied},
		{"key rejection without detail", connect.NewWireError(connect.CodePermissionDenied, errors.New("permission denied")),
			connect.CodeFailedPrecondition, keyRejected},
		{"unauthenticated key", connect.NewWireError(connect.CodeUnauthenticated, errors.New("invalid API key")),
			connect.CodeFailedPrecondition, keyRejected},
		{"permission_denied with another detail code", guestDetailError(t, connect.CodePermissionDenied, "boom", ownsandv1.ErrorCode_ERROR_CODE_INTERNAL),
			connect.CodeFailedPrecondition, keyRejected},
		{"mismatch without detail", connect.NewWireError(connect.CodePermissionDenied, errors.New(mismatch)),
			connect.CodeFailedPrecondition, restart},
		{"mismatch with guest detail", guestDetailError(t, connect.CodePermissionDenied, mismatch, denied),
			connect.CodeFailedPrecondition, restart},
		{"other guest error", guestDetailError(t, connect.CodeNotFound, "read file: no such file or directory", ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND),
			connect.CodeNotFound, "OwnSand: read file: no such file or directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := fileTransferError(tc.err)
			var ce *connect.Error
			if !errors.As(got, &ce) || ce.Code() != tc.code || ce.Message() != tc.message {
				t.Fatalf("got %v, want %s: %s", got, tc.code, tc.message)
			}
		})
	}
}
