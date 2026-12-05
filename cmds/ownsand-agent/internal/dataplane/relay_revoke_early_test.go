// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"fmt"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// relayGrantState reports the installed grant count, the tombstone count and
// whether the relay loop runs.
func (e *relayEnv) relayGrantState() (grants, tombstones int, running bool) {
	e.dp.relay.mu.Lock()
	defer e.dp.relay.mu.Unlock()
	return len(e.dp.relay.grants), e.dp.relay.revoked.len(), e.dp.relay.running
}

// revokeID sends the revocation of a relay grant ID that the agent has not
// received a grant for.
func (e *relayEnv) revokeID(id string) {
	e.dp.Revoke(e.ch, &ownsandv1.SessionRevocation{RevocationId: newID(e.t), Target: &ownsandv1.SessionRevocation_RelayGrantId{RelayGrantId: id}})
}

// A revocation that reaches the agent before its grant message is remembered:
// the late grant gets no acknowledgement, installs no entry, uses no grant
// slot and starts no relay connection. A later grant of another ID still
// installs into the one slot.
func TestRelayRevokeBeforeGrantRefusesTheGrant(t *testing.T) {
	t.Parallel()
	e := newRelayEnv(t, Timing{}, RelayLimits{MaxGrants: 1})
	revoked := &ownsandv1.RelayGrant{GrantId: newID(t), SandboxId: e.sandbox,
		OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, OperationId: newID(t),
		ExpiresIn: durationpb.New(15 * time.Minute), StreamDeadlineIn: durationpb.New(30 * time.Minute)}
	e.revokeGrant(revoked)
	if ack := e.dp.Grant(e.ch, revoked); ack != nil {
		t.Fatalf("ack %v for a grant that was revoked first, want none", ack)
	}
	// A redelivered grant message is refused too: the tombstone stays.
	if ack := e.dp.Grant(e.ch, revoked); ack != nil {
		t.Fatalf("ack %v for a redelivered revoked grant, want none", ack)
	}
	grants, tombs, running := e.relayGrantState()
	if grants != 0 || running || tombs != 1 {
		t.Fatalf("grants=%d running=%v tombstones=%d, want 0 grants, no relay loop and 1 tombstone", grants, running, tombs)
	}
	// The refused grant holds no slot: a different grant fits the limit of one.
	req := e.execReq("/bin/sh", "-c", ":")
	e.execGrant(req)
	if grants, _, _ := e.relayGrantState(); grants != 1 {
		t.Fatalf("grants after a normal grant = %d, want 1", grants)
	}
	// The revocation of the refused ID leaves the installed grant alone.
	e.revokeGrant(revoked)
	if grants, _, _ := e.relayGrantState(); grants != 1 {
		t.Fatalf("grants after a repeated revocation = %d, want 1", grants)
	}
}

// A revocation that arrives after its grant ends the installed grant, and a
// redelivered grant message does not install it again.
func TestRelayRevokeAfterGrantStaysRevoked(t *testing.T) {
	t.Parallel()
	e := newRelayEnv(t, Timing{}, RelayLimits{MaxGrants: 1})
	g := e.execGrant(e.execReq("/bin/sh", "-c", ":"))
	e.revokeGrant(g)
	if grants, _, _ := e.relayGrantState(); grants != 0 {
		t.Fatalf("grants after the revocation = %d, want 0", grants)
	}
	if ack := e.dp.Grant(e.ch, g); ack != nil {
		t.Fatalf("ack %v for a redelivered grant after its revocation, want none", ack)
	}
	if grants, _, _ := e.relayGrantState(); grants != 0 {
		t.Fatalf("grants after a redelivered grant = %d, want 0", grants)
	}
}

// A revocation of an unrelated grant ID leaves normal installation and
// replacement unchanged.
func TestRelayUnrelatedRevocationKeepsReplacement(t *testing.T) {
	t.Parallel()
	e := newRelayEnv(t, Timing{}, RelayLimits{MaxGrants: 1})
	e.revokeID(newID(t))
	req := e.execReq("/bin/sh", "-c", "sleep 30")
	g1 := e.execGrant(req)
	_, ack := e.grant(ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, req.GetExecId(), nil, 15*time.Minute, 30*time.Minute, g1.GetGrantId())
	if ack.GetResult() != ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED || ack.GetReplacedGrantId() != g1.GetGrantId() {
		t.Fatalf("replacement ack %v", ack)
	}
	if grants, _, _ := e.relayGrantState(); grants != 1 {
		t.Fatalf("grants after replacement = %d, want 1", grants)
	}
}

// The relay tombstones are bounded like the session ones: the set never grows
// past its cap.
func TestRelayRevokedTombstonesAreBounded(t *testing.T) {
	t.Parallel()
	e := newRelayEnv(t, Timing{}, RelayLimits{})
	for i := 0; i < maxTombstones+100; i++ {
		e.revokeID(fmt.Sprintf("stale-%d", i))
	}
	if _, tombs, _ := e.relayGrantState(); tombs != maxTombstones {
		t.Fatalf("tombstones = %d, want the cap %d", tombs, maxTombstones)
	}
}

// An expired relay tombstone no longer refuses its grant.
func TestRelayRevokedTombstoneExpires(t *testing.T) {
	t.Parallel()
	e := newRelayEnv(t, Timing{}, RelayLimits{})
	// Back-date the only tombstone beyond its lifetime.
	expired := newID(t)
	e.dp.relay.mu.Lock()
	e.dp.relay.revoked.add(expired, time.Now().Add(-2*tombstoneTTL))
	e.dp.relay.mu.Unlock()
	g := &ownsandv1.RelayGrant{GrantId: expired, SandboxId: e.sandbox,
		OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, OperationId: newID(t),
		ExpiresIn: durationpb.New(15 * time.Minute), StreamDeadlineIn: durationpb.New(30 * time.Minute)}
	if ack := e.dp.Grant(e.ch, g); ack.GetResult() != ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED {
		t.Fatalf("ack %v for a grant whose tombstone expired, want accepted", ack)
	}
}
