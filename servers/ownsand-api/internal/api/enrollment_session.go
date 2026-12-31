// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"crypto/rand"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
)

const (
	enrollmentWindow        = 10 * time.Minute
	maxEnrollmentSessions   = 4096
	maxVerificationFailures = 5
)

// The single control plane replica holds only short-lived challenges. The
// existing enrollment token transaction owns the durable approval and audit.
type enrollmentSessions struct {
	mu    sync.Mutex
	links map[string]*enrollmentSession
}

type enrollmentSession struct {
	expires          time.Time
	host             *pb.StartEnrollmentRequest
	secret           auth.Secret // digest and display prefix only
	verificationHash []byte
	mu               sync.Mutex // serialize decisions for this link, never unrelated links
	failures         int
	approvedOrg      string
	tokenID          string
}

func (h AgentHandler) StartEnrollment(ctx context.Context, req *connect.Request[pb.StartEnrollmentRequest]) (*connect.Response[pb.StartEnrollmentResponse], error) {
	if err := h.limitAgentRPC(ctx, "start-enrollment:"+clientAddr(ctx)); err != nil {
		return nil, err
	}
	m := req.Msg
	if err := validateEnrollment(m); err != nil {
		return nil, err
	}
	expected := m.GetExpectedOrganizationId()
	if expected != "" {
		normalized, err := normalizeID("expected_organization_id", expected)
		if err != nil {
			return nil, err
		}
		expected = normalized
	}
	secret, err := auth.NewSecret(auth.SecretEnrollmentToken)
	if err != nil {
		return nil, h.internal(ctx, "start enrollment", err)
	}
	link, code := rand.Text(), rand.Text()[:8]
	response := &pb.StartEnrollmentResponse{LinkCode: link, VerificationCode: code, EnrollmentToken: secret.Value}
	secret.Value = ""
	// Copy only validated fields. Unknown protobuf fields can be large.
	session := &enrollmentSession{
		host:   &pb.StartEnrollmentRequest{PublicKey: append([]byte(nil), m.GetPublicKey()...), Name: m.GetName(), HostOs: m.GetHostOs(), Arch: m.GetArch(), ExpectedOrganizationId: expected},
		secret: secret, verificationHash: auth.HashSecret(code), expires: h.now().Add(enrollmentWindow),
	}
	store := &h.enrollments
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.links) >= maxEnrollmentSessions {
		return nil, errRateLimited(time.Minute)
	}
	if store.links == nil {
		store.links = make(map[string]*enrollmentSession)
	}
	store.links[link] = session
	time.AfterFunc(enrollmentWindow, func() {
		store.mu.Lock()
		delete(store.links, link)
		store.mu.Unlock()
	})
	return connect.NewResponse(response), nil
}

func (s *Service) enrollmentSession(link string) (*enrollmentSession, error) {
	s.enrollments.mu.Lock()
	defer s.enrollments.mu.Unlock()
	session := s.enrollments.links[link]
	if session == nil || !s.now().Before(session.expires) {
		return nil, errNotFound("enrollment session")
	}
	return session, nil
}

func (h AgentHandler) PollEnrollment(ctx context.Context, req *connect.Request[pb.PollEnrollmentRequest]) (*connect.Response[pb.PollEnrollmentResponse], error) {
	token := req.Msg.GetEnrollmentToken()
	if err := h.limitAgentRPC(ctx, "poll-enrollment:"+auth.DisplayPrefix(token)); err != nil {
		return nil, err
	}
	session, err := h.enrollmentSession(req.Msg.GetLinkCode())
	if err != nil || !auth.HashEqual(session.secret.Hash, auth.HashSecret(token)) {
		return nil, errNotFound("enrollment session")
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if !h.now().Before(session.expires) || session.failures >= maxVerificationFailures {
		return nil, errNotFound("enrollment session")
	}
	return connect.NewResponse(&pb.PollEnrollmentResponse{OrganizationId: session.approvedOrg}), nil
}

func (h DeviceHandler) browserSession(ctx context.Context, org, link string) (*enrollmentSession, string, error) {
	id, err := normalizeID("organization_id", org)
	if err != nil {
		return nil, "", err
	}
	p, _, err := h.authorize(ctx, h.DB.Pool, id, authz.ActionManageDevices)
	if err != nil {
		return nil, "", err
	}
	if !p.IsUser() {
		return nil, "", errPermission("sign in to enroll a device")
	}
	session, err := h.enrollmentSession(link)
	if err != nil {
		return nil, "", err
	}
	if expected := session.host.GetExpectedOrganizationId(); expected != "" && expected != id {
		return nil, "", errNotFound("enrollment session")
	}
	return session, id, nil
}

func (h DeviceHandler) GetEnrollmentSession(ctx context.Context, req *connect.Request[pb.GetEnrollmentSessionRequest]) (*connect.Response[pb.GetEnrollmentSessionResponse], error) {
	session, org, err := h.browserSession(ctx, req.Msg.GetOrganizationId(), req.Msg.GetLinkCode())
	if err != nil {
		return nil, err
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.failures >= maxVerificationFailures || !h.now().Before(session.expires) || (session.approvedOrg != "" && session.approvedOrg != org) {
		return nil, errNotFound("enrollment session")
	}
	host := session.host
	result := &pb.GetEnrollmentSessionResponse{Name: host.GetName(), HostOs: host.GetHostOs(), Arch: host.GetArch(), ExpireTime: prototime.Timestamp(session.expires), Approved: session.approvedOrg != ""}
	if result.Approved {
		token, err := h.scanEnrollmentToken(h.DB.Pool.QueryRow(ctx, "SELECT "+enrollmentTokenColumns+" FROM enrollment_tokens WHERE organization_id=$1 AND enrollment_token_id=$2", org, session.tokenID))
		if err != nil {
			return nil, h.internal(ctx, "read enrollment token", err)
		}
		switch token.GetState() {
		case pb.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_USED:
			result.DeviceId = token.GetDeviceId()
		case pb.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_PENDING:
		default:
			return nil, errNotFound("enrollment session")
		}
	}
	return connect.NewResponse(result), nil
}

func (h DeviceHandler) ApproveEnrollment(ctx context.Context, req *connect.Request[pb.ApproveEnrollmentRequest]) (*connect.Response[pb.ApproveEnrollmentResponse], error) {
	session, org, err := h.browserSession(ctx, req.Msg.GetOrganizationId(), req.Msg.GetLinkCode())
	if err != nil {
		return nil, err
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.failures >= maxVerificationFailures || !h.now().Before(session.expires) || session.approvedOrg != "" {
		return nil, errNotFound("enrollment session")
	}
	if !auth.HashEqual(session.verificationHash, auth.HashSecret(req.Msg.GetVerificationCode())) {
		session.failures++
		return nil, errInvalidf("incorrect verification code")
	}
	issued, err := h.issueEnrollmentToken(ctx, &pb.CreateEnrollmentTokenRequest{OrganizationId: org, Ttl: durationpb.New(enrollmentWindow)}, session)
	if err != nil {
		return nil, err
	}
	session.approvedOrg = org
	session.tokenID = issued.Msg.GetToken().GetEnrollmentTokenId()
	return connect.NewResponse(&pb.ApproveEnrollmentResponse{}), nil
}
