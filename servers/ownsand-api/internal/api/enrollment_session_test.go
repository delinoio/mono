// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestBrowserEnrollment(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := testenv.New(t)
	org, other := env.NewOrg("alice"), env.NewOrg("bob")
	client := env.Clients("").Agent
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	host := &pb.StartEnrollmentRequest{PublicKey: pub, Name: "runner", HostOs: pb.HostOs_HOST_OS_LINUX, Arch: pb.Arch_ARCH_AMD64, AgentVersion: "1.0.0"}
	start := func() *pb.StartEnrollmentResponse {
		t.Helper()
		response, err := client.StartEnrollment(ctx, connect.NewRequest(host))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg
	}
	link := start()
	get := func(o *testenv.Org) (*connect.Response[pb.GetEnrollmentSessionResponse], error) {
		return o.OwnerClient.Device.GetEnrollmentSession(ctx, connect.NewRequest(&pb.GetEnrollmentSessionRequest{OrganizationId: o.ID, LinkCode: link.LinkCode}))
	}
	approve := func(o *testenv.Org, code string) error {
		_, err := o.OwnerClient.Device.ApproveEnrollment(ctx, connect.NewRequest(&pb.ApproveEnrollmentRequest{OrganizationId: o.ID, LinkCode: link.LinkCode, VerificationCode: code}))
		return err
	}
	poll := func(token string) (*connect.Response[pb.PollEnrollmentResponse], error) {
		return client.PollEnrollment(ctx, connect.NewRequest(&pb.PollEnrollmentRequest{LinkCode: link.LinkCode, EnrollmentToken: token}))
	}
	enroll := func(key []byte, expected string) (*connect.Response[pb.EnrollResponse], error) {
		return client.Enroll(ctx, connect.NewRequest(&pb.EnrollRequest{PublicKey: key, Name: host.Name, HostOs: host.HostOs, Arch: host.Arch, AgentVersion: host.AgentVersion, EnrollmentToken: link.EnrollmentToken, ExpectedOrganizationId: expected}))
	}
	if r, err := get(org); err != nil || r.Msg.Name != "runner" || r.Msg.Approved || !r.Msg.ExpireTime.AsTime().Equal(env.Clock.Now().Add(10*time.Minute)) {
		t.Fatalf("preview: %v %v", r, err)
	}
	if _, err := poll("wrong"); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("poll without secret: %v", err)
	}
	if _, err := enroll(pub, org.ID); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("premature: %v", err)
	}
	if err := approve(org, "bad"); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("wrong code: %v", err)
	}
	if r, err := poll(link.EnrollmentToken); err != nil || r.Msg.OrganizationId != "" {
		t.Fatalf("pending: %v %v", r, err)
	}
	if err := approve(env.NewUnlinkedOrg("blocked"), link.VerificationCode); testenv.Code(err) != connect.CodeResourceExhausted {
		t.Fatalf("billing: %v", err)
	}
	if err := approve(org, link.VerificationCode); err != nil {
		t.Fatal(err)
	}
	if err := approve(other, link.VerificationCode); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("second approval: %v", err)
	}
	if _, err := get(other); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("other organization: %v", err)
	}
	if r, err := poll(link.EnrollmentToken); err != nil || r.Msg.OrganizationId != org.ID {
		t.Fatalf("approved: %v %v", r, err)
	}
	if _, err := enroll(make([]byte, len(pub)), org.ID); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("wrong key: %v", err)
	}
	if _, err := enroll(pub, ""); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("missing organization: %v", err)
	}
	result, err := enroll(pub, org.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := get(org); err != nil || !r.Msg.Approved || r.Msg.DeviceId == "" || r.Msg.DeviceId != result.Msg.DeviceId {
		t.Fatalf("completed: %v %v", r, err)
	}
	host.ExpectedOrganizationId = org.ID
	link = start()
	if err := approve(other, link.VerificationCode); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("pending organization: %v", err)
	}
	for range 5 {
		if err := approve(org, "wrong"); testenv.Code(err) != connect.CodeInvalidArgument {
			t.Fatalf("incorrect code: %v", err)
		}
	}
	if err := approve(org, link.VerificationCode); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("too many attempts: %v", err)
	}
	link = start()
	env.Clock.Advance(10 * time.Minute)
	if err := approve(org, link.VerificationCode); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("expired: %v", err)
	}
	if _, err := poll(link.EnrollmentToken); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("expired poll: %v", err)
	}
}
