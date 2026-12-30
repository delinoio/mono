// SPDX-License-Identifier: FSL-1.1-ALv2

package testcp

import (
	"net/http"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// The token-only fixture models a control plane before browser enrollment.
// It must not implicitly approve a browser request.
func TestTokenOnlyEnrollment(t *testing.T) {
	t.Parallel()
	server := New(t)
	client := ownsandv1connect.NewAgentServiceClient(http.DefaultClient, server.URL)
	if _, err := client.StartEnrollment(t.Context(), connect.NewRequest(&pb.StartEnrollmentRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("start on token-only server: %v", err)
	}
	if _, err := client.PollEnrollment(t.Context(), connect.NewRequest(&pb.PollEnrollmentRequest{EnrollmentToken: Token})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("poll on token-only server: %v", err)
	}
}
