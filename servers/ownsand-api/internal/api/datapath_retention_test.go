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

// The retention deadline of an answered session starts when the channel reader
// receives the answer, also when the handler accepts it later, and every
// cleanup path ends the record at that deadline.
func TestOpenSessionRetentionStartsAtAnswerReceipt(t *testing.T) {
	t.Parallel()
	const handlerDelay = 10 * time.Second
	type cleanup string
	const (
		periodicSweep     cleanup = "periodic sweep"
		admissionSweep    cleanup = "admission sweep"
		pendingRevocation cleanup = "revocation"
	)
	for _, path := range []cleanup{periodicSweep, admissionSweep, pendingRevocation} {
		t.Run(string(path), func(t *testing.T) {
			t.Parallel()
			env := testenv.NewWithoutPeriodicRevocationSweep(t, shortSignaling(time.Minute))
			org, agent, sandboxID := runningSandbox(t, env)
			agent.SetAckRevocations(false)
			// The decision runs after the receipt and before the handler
			// accepts the answer.
			env.App.Plane.SetAfterSignalingDecision(func(answered, timely bool) {
				if answered && timely {
					env.Clock.Advance(handlerDelay)
				}
			})
			// Nothing moves the clock before the answer arrives.
			receipt := env.Clock.Now()
			resp, err := env.Clients(org.APIKey).DataPath.OpenSession(t.Context(), openSessionRequest(org.ID, sandboxID))
			if err != nil {
				t.Fatal(err)
			}
			env.App.Plane.SetAfterSignalingDecision(nil)
			offer := agent.WaitFor("offer", isOffer).GetSignaling().GetOffer()
			sessionID := resp.Msg.GetSessionId()
			deadline := receipt.Add(offer.GetExpiresIn().AsDuration())
			if got, ok := env.App.Plane.SessionRetention(sessionID); !ok || !got.Equal(deadline) {
				t.Fatalf("retention deadline = %v (tracked: %t), want %v", got, ok, deadline)
			}
			if got, want := resp.Msg.GetExpireTime().AsTime(), offer.GetExpireTime().AsTime(); !got.Equal(want) {
				t.Fatalf("response expire_time = %v, want the offered %v", got, want)
			}
			advanceTo := func(at time.Time) { env.Clock.Advance(at.Sub(env.Clock.Now())) }
			tracked := func() bool {
				_, ok := env.App.Plane.SessionRetention(sessionID)
				return ok
			}

			switch path {
			case periodicSweep:
				advanceTo(deadline.Add(-time.Nanosecond))
				env.App.Plane.SweepExpired(context.Background())
				if !tracked() {
					t.Fatal("the sweep removed the session before its retention deadline")
				}
				advanceTo(deadline)
				env.App.Plane.SweepExpired(context.Background())
				if tracked() {
					t.Fatal("the session is tracked at its retention deadline")
				}
			case admissionSweep:
				open := func() {
					t.Helper()
					if _, err := org.OwnerClient.DataPath.OpenSession(t.Context(), openSessionRequest(org.ID, sandboxID)); err != nil {
						t.Fatal(err)
					}
				}
				advanceTo(deadline.Add(-time.Nanosecond))
				open()
				if !tracked() {
					t.Fatal("OpenSession removed the session before its retention deadline")
				}
				advanceTo(deadline)
				open()
				if tracked() {
					t.Fatal("the session is tracked at its retention deadline")
				}
			case pendingRevocation:
				if _, err := org.OwnerClient.APIKey.RevokeApiKey(t.Context(), connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: org.APIKeyID})); err != nil {
					t.Fatal(err)
				}
				agent.WaitFor("session revocation", func(e *ownsandv1.AgentEnvelope) bool {
					return e.GetSessionRevocation().GetSessionId() == sessionID
				})
				advanceTo(deadline.Add(-time.Nanosecond))
				if n := sweepRevocationsNow(env); n != 1 {
					t.Fatalf("pending revocations before the retention deadline = %d, want 1", n)
				}
				advanceTo(deadline)
				if n := sweepRevocationsNow(env); n != 0 {
					t.Fatalf("pending revocations at the retention deadline = %d, want 0", n)
				}
			}
		})
	}
}
