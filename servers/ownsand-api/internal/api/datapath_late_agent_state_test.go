// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// lateAnswerCheckpointSequence is the heartbeat sequence that proves that the
// server processed the answers before it.
const lateAnswerCheckpointSequence = 9101

func grantRevocationsOf(agent *testenv.FakeAgent, grantID string) int {
	n := 0
	for _, e := range agent.Received() {
		if e.GetSessionRevocation().GetRelayGrantId() == grantID {
			n++
		}
	}
	return n
}

// An agent can forget the revocation of a setup that it has not reserved yet,
// because its record of such revocations is bounded. Its late success answer
// then reports peer state that no one else ends, so the server revokes the
// session again.
func TestLateSignalingAnswerIsRevoked(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// revoke ends the setup by a revocation event; otherwise the
		// signaling wait times out.
		revoke bool
	}{
		{name: "revocation_event", revoke: true},
		{name: "signaling_timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var opts []testenv.Option
			if !tc.revoke {
				opts = append(opts, shortSignaling(500*time.Millisecond))
			}
			env := testenv.New(t, opts...)
			org, agent, sandboxID := runningSandbox(t, env)
			owner := org.OwnerClient.DataPath
			live, err := owner.OpenSession(context.Background(), openSessionRequest(org.ID, sandboxID))
			if err != nil {
				t.Fatal(err)
			}
			liveID := live.Msg.GetSessionId()

			silentAgent(agent)
			errs := make(chan error, 1)
			go func() {
				_, err := env.Clients(org.APIKey).DataPath.OpenSession(context.Background(), openSessionRequest(org.ID, sandboxID))
				errs <- err
			}()
			sessionID := agent.WaitFor("offer of the ended session", func(e *ownsandv1.AgentEnvelope) bool {
				id := e.GetSignaling().GetOffer().GetSessionId()
				return id != "" && id != liveID
			}).GetSignaling().GetOffer().GetSessionId()
			if tc.revoke {
				revokeKey(t, org)
			}
			agent.WaitFor("first revocation", func(e *ownsandv1.AgentEnvelope) bool {
				return e.GetSessionRevocation().GetSessionId() == sessionID
			})
			if !tc.revoke {
				if err := <-errs; testenv.Code(err) != connect.CodeUnavailable {
					t.Fatalf("OpenSession error: %v, want unavailable", err)
				}
			}

			// A duplicate answer of an open session reports state that stays,
			// each success answer for the ended session reports state that must
			// go and an error answer reports none. The channel is ordered, so
			// the third revocation shows that the error answer added none.
			sendSignalingAnswer(agent, liveID)
			sendSignalingAnswer(agent, sessionID)
			testenv.Eventually(t, "revocation of the late answer", func() bool { return len(revocationsOf(agent, sessionID)) == 2 })
			agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Signaling{Signaling: &ownsandv1.SignalingMessage{
				Message: &ownsandv1.SignalingMessage_Answer{Answer: &ownsandv1.SignalingAnswer{SessionId: sessionID, Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION}}},
			}}})
			sendSignalingAnswer(agent, sessionID)
			testenv.Eventually(t, "repeated cleanup", func() bool { return len(revocationsOf(agent, sessionID)) == 3 })
			syncAgentChannel(agent, lateAnswerCheckpointSequence)
			if n := len(revocationsOf(agent, sessionID)); n != 3 {
				t.Fatalf("revocations of the ended session = %d, want 3", n)
			}
			if tc.revoke {
				if err := <-errs; testenv.Code(err) != connect.CodeUnavailable {
					t.Fatalf("OpenSession error: %v, want unavailable", err)
				}
			}
			testenv.Eventually(t, "revocations acknowledged", func() bool { return env.App.Plane.PendingRevocations() == 0 })
			if n := len(revocationsOf(agent, liveID)); n != 0 {
				t.Fatalf("revocations of the live session = %d, want 0", n)
			}
			if n := env.App.Plane.OpenSessionCount(); n != 1 {
				t.Fatalf("tracked sessions = %d, want the live one", n)
			}
		})
	}
}

// An agent may echo the offered session ID in uppercase. That answer opens
// the pending session and is not reported state of an ended one.
func TestUppercaseSignalingAnswerOpensSession(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, agent, sandboxID := runningSandbox(t, env)
	agent.SetOnOffer(func(o *ownsandv1.SignalingOffer) *ownsandv1.SignalingAnswer {
		return &ownsandv1.SignalingAnswer{SessionId: strings.ToUpper(o.GetSessionId()), Sdp: "v=0 uppercase"}
	})
	opened, err := org.OwnerClient.DataPath.OpenSession(t.Context(), openSessionRequest(org.ID, sandboxID))
	if err != nil {
		t.Fatal(err)
	}
	sessionID := opened.Msg.GetSessionId()
	if sessionID != strings.ToLower(sessionID) || opened.Msg.GetSdpAnswer() != "v=0 uppercase" {
		t.Fatalf("OpenSession response = %q %q", sessionID, opened.Msg.GetSdpAnswer())
	}
	syncAgentChannel(agent, lateAnswerCheckpointSequence)
	if n := len(revocationsOf(agent, sessionID)); n != 0 || env.App.Plane.PendingRevocations() != 0 {
		t.Fatalf("revocations of the live session: sent %d, pending %d, want none", n, env.App.Plane.PendingRevocations())
	}
	if n := env.App.Plane.OpenSessionCount(); n != 1 {
		t.Fatalf("tracked sessions = %d, want 1", n)
	}
}

// The same holds for a relay grant: an agent that accepts a grant which the
// server already revoked holds a grant slot until the server revokes it again.
func TestLateRelayGrantAcceptanceIsRevoked(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, agent, sandboxID := runningSandbox(t, env)
	live, err := authorizeExec(t, org.OwnerClient, newExec(org.ID, sandboxID))
	if err != nil {
		t.Fatal(err)
	}
	liveID := live.GetGrantId()

	held := make(chan string, 1)
	agent.SetOnGrant(func(g *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck {
		held <- g.GetGrantId()
		return nil
	})
	errs := make(chan error, 1)
	go func() {
		_, err := authorizeExec(t, env.Clients(org.APIKey), newExec(org.ID, sandboxID))
		errs <- err
	}()
	grantID := <-held
	revokeKey(t, org)
	if err := <-errs; testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("AuthorizeRelay error: %v, want unavailable", err)
	}
	testenv.Eventually(t, "first revocation", func() bool { return grantRevocationsOf(agent, grantID) == 1 })

	ack := func(id string, result ownsandv1.RelayGrantResult) {
		agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrantAck{RelayGrantAck: &ownsandv1.RelayGrantAck{GrantId: id, Result: result}}})
	}
	// A rejection leaves no agent state and a duplicate acknowledgement of an
	// installed grant keeps it.
	ack(grantID, ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_REJECTED_GRANT_LIMIT)
	ack(liveID, ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED)
	ack(grantID, ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED)
	testenv.Eventually(t, "revocation of the late acceptance", func() bool { return grantRevocationsOf(agent, grantID) == 2 })
	ack(grantID, ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED)
	testenv.Eventually(t, "repeated cleanup", func() bool { return grantRevocationsOf(agent, grantID) == 3 })
	testenv.Eventually(t, "revocations acknowledged", func() bool { return env.App.Plane.PendingRevocations() == 0 })
	if n := grantRevocationsOf(agent, liveID); n != 0 {
		t.Fatalf("revocations of the live grant = %d, want 0", n)
	}
	if env.App.Plane.Grants.Admittable(liveID) == nil || env.App.Plane.Grants.Get(grantID) != nil {
		t.Fatal("the cleanup changed which grants are registered")
	}
}
