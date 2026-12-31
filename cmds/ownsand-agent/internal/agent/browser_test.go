// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

type browserServer struct {
	ownsandv1connect.AgentServiceClient
	polls   int
	key     []byte
	approve bool
	store   *store.Store
}

const testLink = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

func (s *browserServer) StartEnrollment(_ context.Context, r *connect.Request[pb.StartEnrollmentRequest]) (*connect.Response[pb.StartEnrollmentResponse], error) {
	s.key = r.Msg.PublicKey
	return connect.NewResponse(&pb.StartEnrollmentResponse{LinkCode: testLink, VerificationCode: "ABCD2345", EnrollmentToken: testcp.Token}), nil
}

func (s *browserServer) PollEnrollment(_ context.Context, r *connect.Request[pb.PollEnrollmentRequest]) (*connect.Response[pb.PollEnrollmentResponse], error) {
	if r.Msg.LinkCode != testLink || r.Msg.EnrollmentToken != testcp.Token {
		return nil, errors.New("wrong session")
	}
	s.polls++
	if s.polls == 1 {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("temporary"))
	}
	result := &pb.PollEnrollmentResponse{}
	if s.approve && s.polls == 3 {
		result.OrganizationId = testcp.OrganizationID
	}
	return connect.NewResponse(result), nil
}

func (s *browserServer) Enroll(_ context.Context, r *connect.Request[pb.EnrollRequest]) (*connect.Response[pb.EnrollResponse], error) {
	pending, err := s.store.LoadIdentity()
	if err != nil || pending.PendingOrganizationID != testcp.OrganizationID || r.Msg.ExpectedOrganizationId != testcp.OrganizationID || r.Msg.EnrollmentToken != testcp.Token || !bytes.Equal(r.Msg.PublicKey, s.key) {
		return nil, errors.New("approval is not bound to this key and organization")
	}
	return connect.NewResponse(&pb.EnrollResponse{OrganizationId: testcp.OrganizationID, DeviceId: "device"}), nil
}

func TestBrowserApproval(t *testing.T) {
	t.Parallel()
	for _, approve := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			st, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			server := &browserServer{approve: approve, store: st}
			cp := &cpclient.Client{Agent: server, APIURL: "https://example.com"}
			var output bytes.Buffer
			start := time.Now()
			id, err := EnrollInBrowser(t.Context(), st, cp, "runner", &output, quietLogger())
			if !strings.Contains(output.String(), "https://console.delino.io/ownsand/enroll/"+testLink) || !strings.Contains(output.String(), "ABCD-2345") || strings.Contains(output.String(), testcp.Token) {
				t.Fatal("incorrect enrollment instructions")
			}
			if approve {
				if err != nil || id.DeviceID != "device" || time.Since(start) != 18*time.Second {
					t.Fatalf("approval: %v, elapsed %v", err, time.Since(start))
				}
			} else {
				if !errors.Is(err, errLinkExpired) || time.Since(start) != 10*time.Minute {
					t.Fatalf("expiry: %v, elapsed %v", err, time.Since(start))
				}
				requirePendingKey(t, st)
			}
		})
	}
}
