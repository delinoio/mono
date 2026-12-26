// SPDX-License-Identifier: FSL-1.1-ALv2

// Package claude retires the Claude Code vendor. SandRun no longer runs
// Claude Code sessions: it receives no spawn requests, and no client can
// create a CLAUDE_CODE integration or a runner profile for one. The owning
// contract is the Claude Code section of
// docs/servers-sandrun-api-foundation.md.
//
// Organizations can still have integrations, profiles, requests and claims
// that an earlier release stored. The Hub looks up a vendor for each of them,
// so this package keeps a vendor that starts no new work and lets the old work
// end. Remove the package when no agent_claims row and no open request of a
// CLAUDE_CODE integration can remain.
package claude

import (
	"context"
	"errors"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// errRetired is the reason that no new Claude Code runner starts.
var errRetired = errors.New("SandRun no longer runs Claude Code sessions")

// Vendor is the retired Claude Code vendor.
type Vendor struct{}

var (
	_ agent.Vendor             = (*Vendor)(nil)
	_ agent.Pusher             = (*Vendor)(nil)
	_ agent.QueuedClaimChecker = (*Vendor)(nil)
)

// Register adds the retired vendor to the Hub.
func Register(hub *agent.Hub) *Vendor {
	v := &Vendor{}
	hub.AddVendor(v)
	return v
}

func (*Vendor) Vendor() sandrunv1.AgentVendor { return sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE }
func (*Vendor) Source() work.Source           { return work.SourceClaudeCode }

// PushesDemand keeps the Hub from running a watcher for an integration.
func (*Vendor) PushesDemand() {}

// Watch is never called for a Pusher; it waits for ctx.
func (*Vendor) Watch(ctx context.Context, _ *agent.Watch) { <-ctx.Done() }

// CheckQueuedClaim reports every queued claim as lost, so the dispatcher
// cancels the request and creates no sandbox for it.
func (*Vendor) CheckQueuedClaim(context.Context, integration.Integration, *agent.Claim) (agent.ClaimOwnership, error) {
	return agent.ClaimOwnershipLost, nil
}

// CheckStarted confirms every claim. The work order bound a runner to its
// one session, so a runner that started before the retirement serves it.
func (*Vendor) CheckStarted(_ context.Context, _ integration.Integration, claims []*agent.Claim, onStarted func(requestID string)) error {
	for _, c := range claims {
		onStarted(c.RequestID)
	}
	return nil
}

// Release confirms the release at once: Claude Code never had a claim to give
// back. An unreleased claim would block the deletion of its integration and of
// its organization.
func (*Vendor) Release(context.Context, integration.Integration, *agent.Claim, *work.Request) (bool, error) {
	return true, nil
}

func (*Vendor) Prepare(context.Context, *work.Guest, integration.Integration) error {
	return errRetired
}

func (*Vendor) Start(context.Context, *work.Guest, integration.Integration, *agent.Claim) (work.StartResult, error) {
	return work.StartResult{}, errRetired
}
