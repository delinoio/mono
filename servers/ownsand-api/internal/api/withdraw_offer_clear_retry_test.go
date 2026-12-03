// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestWithdrawOfferClearRetriesTransientError checks that the clear of the
// update offer that a successful withdrawal covered survives a transient
// database error: the server removed the command record before it applied
// the result, so without a retry the stale offer would stay on the device
// while the channel stays live. The retry keeps the offer guard, so it never
// clears a newer offer.
func TestWithdrawOfferClearRetriesTransientError(t *testing.T) {
	t.Parallel()
	const hold = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD

	// The fault matches only the clear of a recorded offer, so the write of a
	// newer offer is never failed.
	const clearPredicate = "OLD.update_offer_id IS NOT NULL AND NEW.update_offer_id IS NULL"

	run := func(t *testing.T, name string) (env *testenv.Env, deviceID string, fault *updateFault) {
		t.Helper()
		ctx := context.Background()
		env = testenv.New(t)
		org := env.NewOrg("alice")
		if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.1.0', 1, 1, true, false), ('1.0.0', 1, 1, false, false)"); err != nil {
			t.Fatal(err)
		}
		dev, agent := setupAgent(t, env, org, nil)
		agent.WaitFor("update command", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetUpdateAgent() != nil })
		fault = newUpdateFault(t, env, name, "devices", clearPredicate)
		fault.on("40001", 1<<30) // serialization_failure until the test ends the fault
		if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{OrganizationId: org.ID, Mode: hold})); err != nil {
			t.Fatal(err)
		}
		agent.WaitFor("withdrawal", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetWithdrawAgentUpdate() != nil })
		// The clear failed at least twice, so the server retries it.
		testenv.Eventually(t, "the failed clear attempts", func() bool { return fault.calls() >= 2 })
		select {
		case <-agent.Closed():
			t.Fatal("the channel closed while the clear was retried")
		default:
		}
		return env, dev.ID, fault
	}
	offer := func(t *testing.T, env *testenv.Env, deviceID string) string {
		t.Helper()
		var id string
		if err := env.DB.Pool.QueryRow(context.Background(), "SELECT COALESCE(update_offer_id::text, '') FROM devices WHERE device_id = $1", deviceID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	recovered := func(env *testenv.Env) bool {
		return strings.Contains(env.Logs.String(), `"msg":"withdraw_offer_clear_recovered"`)
	}

	t.Run("clears the offer after the database recovers", func(t *testing.T) {
		t.Parallel()
		env, deviceID, fault := run(t, "withdraw_clear")
		if offer(t, env, deviceID) == "" {
			t.Fatal("the offer was cleared while the fault was active")
		}
		fault.off()
		testenv.Eventually(t, "the recovered clear", func() bool { return recovered(env) })
		if got := offer(t, env, deviceID); got != "" {
			t.Fatalf("update_offer_id = %q after recovery, want it cleared", got)
		}
		if env.App.Service.Hub.Live(deviceID) == nil {
			t.Fatal("the channel is no longer live")
		}
	})

	t.Run("leaves a newer offer written between attempts", func(t *testing.T) {
		t.Parallel()
		env, deviceID, fault := run(t, "withdraw_clear_newer")
		var newer string
		if err := env.DB.Pool.QueryRow(context.Background(),
			"UPDATE devices SET update_offer_id = gen_random_uuid() WHERE device_id = $1 RETURNING update_offer_id::text", deviceID).Scan(&newer); err != nil {
			t.Fatal(err)
		}
		fault.off()
		testenv.Eventually(t, "the recovered clear", func() bool { return recovered(env) })
		if got := offer(t, env, deviceID); got != newer {
			t.Fatalf("update_offer_id = %q after the retry, want the newer offer %q", got, newer)
		}
	})
}
