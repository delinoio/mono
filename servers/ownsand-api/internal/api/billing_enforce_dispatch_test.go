// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestBillingEnforcementDispatchesAcrossPasses(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name  string
		phase ownsandv1.BillingPhase
		state ownsandv1.SandboxState
	}{
		{"new suspension", billing.PhaseSuspended, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED},
		{"recovery", billing.PhaseAllowed, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			f := newStaleFixtureWith(t, 10, func(o *app.Options) {
				// The shared pool leaves two sandbox ordering slots.
				pool := newSandboxOrderTestPool(t, o.DB.Pool.Config(), 4)
				t.Cleanup(pool.Close)
				o.DB = &db.DB{Pool: pool}
			})
			if scenario.phase == billing.PhaseAllowed {
				f.setPhase(t, f.other, billing.PhaseSuspended)
				enforceBilling(t, f.env)
				for _, id := range f.otherSandboxes {
					waitState(t, f.other.OwnerClient, f.other.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
				}
			}

			hold := holdSlots(f.victimAgent, len(f.victimSandboxes), func(cmd *ownsandv1.AgentCommand) bool {
				return cmd.GetPauseSandbox() != nil
			})
			f.setPhase(t, f.victim, billing.PhaseSuspended)
			enforcer := api.NewBillingEnforcer(f.env.App.Service, time.Hour)
			startFixtureLockWorker(t, "billing enforcement", func(ctx context.Context) struct{} {
				enforcer.Run(ctx)
				return struct{}{}
			})
			enforcer.Kick()
			testenv.Eventually(t, "the first organization receives a pause", func() bool {
				return hold.heldCount() > 0
			})

			// The other organization only becomes eligible after the first
			// pass selects its targets and sends a pause.
			f.setPhase(t, f.other, scenario.phase)
			enforcer.Kick()
			for _, id := range f.otherSandboxes {
				waitState(t, f.other.OwnerClient, f.other.ID, id, scenario.state)
			}

			for range 5 {
				enforcer.Kick()
				testenv.Eventually(t, "the worker takes the kick", func() bool {
					return !enforcer.HasPendingKickForTest()
				})
			}
			if got := hold.heldCount(); got != 1 {
				t.Fatalf("unanswered pauses of the first organization = %d, want 1", got)
			}
		})
	}
}
