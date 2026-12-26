// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestAgentReleaseEventRefreshesConnectedDevices(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := t.Context()
	follow, hold, pin := env.NewOrg("alice"), env.NewOrg("bob"), env.NewOrg("carol")
	setPolicy := func(org *testenv.Org, mode ownsandv1.AgentVersionPolicyMode, version string) {
		t.Helper()
		if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{
			OrganizationId: org.ID, Mode: mode, PinnedVersion: version,
		})); err != nil {
			t.Fatal(err)
		}
	}
	setPolicy(hold, ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD, "")
	setPolicy(pin, ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN, "1.0.0")

	_, auto := setupAgent(t, env, follow, nil)
	_, held := setupAgent(t, env, hold, nil)
	_, pinned := setupAgent(t, env, pin, nil)
	held.WaitFor("hold", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetWithdrawAgentUpdate() != nil })
	pinned.WaitFor("pin", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetUpdateAgent().GetTargetVersion() == "1.0.0"
	})

	change := func(sql string) {
		t.Helper()
		if err := env.DB.InTx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, sql); err != nil {
				return err
			}
			return events.Write(ctx, tx, events.Event{Kind: events.KindAgentReleasesChanged})
		}); err != nil {
			t.Fatal(err)
		}
	}
	change("INSERT INTO agent_releases (version, host_os, arch, is_default) VALUES ('1.1.0', 1, 1, true), ('1.0.0', 1, 1, false)")
	auto.WaitFor("new default", func(e *ownsandv1.AgentEnvelope) bool {
		u := e.GetCommand().GetUpdateAgent()
		return u.GetTargetVersion() == "1.1.0" && !u.GetRevocationRecovery()
	})
	change("UPDATE agent_releases SET revoked = true WHERE version='1.0.0'")
	for _, agent := range []*testenv.FakeAgent{auto, held, pinned} {
		agent.WaitFor("revocation recovery", func(e *ownsandv1.AgentEnvelope) bool {
			u := e.GetCommand().GetUpdateAgent()
			return u.GetTargetVersion() == "1.1.0" && u.GetRevocationRecovery()
		})
		if agent == auto {
			continue
		}
		for _, cmd := range agent.Commands() {
			if u := cmd.GetUpdateAgent(); u.GetTargetVersion() == "1.1.0" && !u.GetRevocationRecovery() {
				t.Errorf("ordinary default overrode policy on %s", agent.Device.ID)
			}
		}
	}
}
