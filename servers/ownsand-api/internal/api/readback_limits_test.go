// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"fmt"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// readbackLimitsProblem describes why a GetDevice readback does not show the
// wanted limits, or returns "" when it does. A failed unary call returns a nil
// response, so the error is checked before the response is touched; a test
// that formats got.Msg in its failure message would panic on a nil response
// and hide the original error.
func readbackLimitsProblem(got *connect.Response[ownsandv1.GetDeviceResponse], err error, want *ownsandv1.DeviceLimits) string {
	if err != nil {
		return fmt.Sprintf("GetDevice: %v", err)
	}
	if got == nil || got.Msg == nil {
		return "GetDevice: empty response"
	}
	if actual := got.Msg.GetDevice().GetLimits(); !proto.Equal(actual, want) {
		return fmt.Sprintf("stored limits = %v, want %v", actual, want)
	}
	return ""
}
