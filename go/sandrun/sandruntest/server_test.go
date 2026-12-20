// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"testing"

	"connectrpc.com/connect"
)

const (
	firstListProfile  = "018f0000-0000-7000-8000-00000000000a"
	secondListProfile = "018f0000-0000-7000-8000-00000000000b"
)

func listTestRequest[T any](msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+DefaultAccessToken)
	return req
}

func assertInvalidListFilter(t *testing.T, err error, message string) {
	t.Helper()
	if connect.CodeOf(err) != connect.CodeInvalidArgument || err.Error() != "invalid_argument: "+message {
		t.Errorf("got %v, want invalid_argument: %s", err, message)
	}
}
