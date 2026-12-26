// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// lateAnswerCheckpointSequence is the heartbeat sequence that proves that the
// server processed the answers before it.
const lateAnswerCheckpointSequence = 9101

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
