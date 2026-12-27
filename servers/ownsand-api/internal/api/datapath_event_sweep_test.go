// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestRevocationEventSweepsExpiredRevocations checks that sending a revocation
// for a control event first deletes and logs the pending revocations whose end
// time has passed, without waiting for the periodic sweep or an OpenSession.
func TestRevocationEventSweepsExpiredRevocations(t *testing.T) {
	t.Parallel()
	env := testenv.NewWithoutPeriodicRevocationSweep(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	agent.SetAckRevocations(false)

	secondKey, err := org.OwnerClient.APIKey.CreateApiKey(ctx, connect.NewRequest(&ownsandv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: "second"}))
	if err != nil {
		t.Fatal(err)
	}
	session, err := env.Clients(secondKey.Msg.GetApiKeySecret()).DataPath.OpenSession(ctx, connect.NewRequest(&ownsandv1.OpenSessionRequest{OrganizationId: org.ID, SandboxId: sandboxID, SdpOffer: "v=0"}))
	if err != nil {
		t.Fatal(err)
	}
	req := newExec(org.ID, sandboxID)
	grant, err := authorizeExec(t, env.Clients(org.APIKey), req)
	if err != nil {
		t.Fatal(err)
	}

	// The first event revokes the grant of the first key. The agent never
	// acknowledges, so the revocation stays pending until the grant stops
	// being revocable.
	if _, err := org.OwnerClient.APIKey.RevokeApiKey(ctx, connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: org.APIKeyID})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("grant revocation", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSessionRevocation().GetRelayGrantId() == grant.GetGrantId()
	})
	if n := env.App.Plane.PendingRevocations(); n != 1 {
		t.Fatalf("pending revocations = %d, want 1", n)
	}
	env.Clock.Advance(grants.StreamDeadline + grants.DeliveryMargin)
	if n := env.App.Plane.PendingRevocations(); n != 1 {
		t.Fatalf("pending revocations before the next event = %d, want 1 (no sweep has run)", n)
	}
	if strings.Contains(env.Logs.String(), "session_revocation_expired") {
		t.Fatal("the expiry was logged before any sweep")
	}

	// The second event sends another revocation, which sweeps the expired
	// record first. The session of the second key is still pending.
	if _, err := org.OwnerClient.APIKey.RevokeApiKey(ctx, connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: secondKey.Msg.GetApiKey().GetApiKeyId()})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("session revocation", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSessionRevocation().GetSessionId() == session.Msg.GetSessionId()
	})
	if n := env.App.Plane.PendingRevocations(); n != 1 {
		t.Fatalf("pending revocations after the second event = %d, want 1 (only the new session revocation)", n)
	}
	if !strings.Contains(env.Logs.String(), "session_revocation_expired") {
		t.Fatal("the expiry of the first revocation is not logged")
	}
}
