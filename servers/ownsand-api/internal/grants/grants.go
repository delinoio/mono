// SPDX-License-Identifier: FSL-1.1-ALv2

// Package grants keeps the relay grants of the lease holder in memory:
// pending and installed grants, their authorization IDs, replacement,
// release, revocation matching and the per-device and per-principal limits.
// Grants are never persisted. The owning contract is the Data path
// signaling and relay section of docs/servers-ownsand-api-foundation.md.
package grants

import (
	"bytes"
	"errors"
	"sync"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
)

// Grant timing and limits of the contract.
const (
	Lifetime           = 15 * time.Minute
	StreamDeadline     = 30 * time.Minute
	AdmissionTolerance = 30 * time.Second
	DeliveryMargin     = 60 * time.Second
	MaxPerDevice       = 256
	MaxPerPrincipal    = 32
)

// State is the life cycle state of a grant.
type State int

const (
	// Pending: sent to the agent, no acknowledgement yet.
	Pending State = iota + 1
	// Installed: the agent accepted it.
	Installed
)

// Outcome is how a grant left the pending state. It is written under the
// registry mutex before the done channel closes.
type Outcome int

const (
	// OutcomeNone: the grant is still pending.
	OutcomeNone Outcome = iota
	// OutcomeAccepted: the agent accepted the grant.
	OutcomeAccepted
	// OutcomeRejectedLimit: the agent rejected the grant because of its
	// per-device grant limit (REJECTED_GRANT_LIMIT), or it accepted a
	// replacement without the swap while the device or the principal had no
	// free slot.
	OutcomeRejectedLimit
	// OutcomeRemoved: the registry removed the pending grant without an
	// accepting or limit-rejecting acknowledgement: the agent channel closed,
	// the agent released it, a revocation matched it, it stopped being
	// admittable, or the agent sent another non-accepting result.
	OutcomeRemoved
	// OutcomeDeliveryFailed: the lease holder could not queue the grant for
	// the agent (RemoveUndelivered), so the agent never saw it.
	OutcomeDeliveryFailed
)

// Request is an AuthorizeRelay after authorization.
type Request struct {
	AuthorizationID string
	OrgID           string
	SandboxID       string
	DeviceID        string
	ChannelGen      uint64
	Principal       auth.Principal
	Membership      auth.MembershipSnapshot
	Kind            ownsandv1.RelayOperationKind
	OperationID     string
	Digest          []byte
	// ReplacesID is the predecessor that the caller requested. It stays on
	// the stored request even when no predecessor was resolved, so a retry
	// of the same authorization ID can be compared with it. Grant.Replaces
	// is the resolved link, which the grant lifecycle changes.
	ReplacesID string
}

func (r Request) sameOperation(g *Grant) bool {
	return g.Principal == r.Principal && g.Membership.ID == r.Membership.ID && g.SandboxID == r.SandboxID &&
		g.OrgID == r.OrgID && g.Kind == r.Kind && g.OperationID == r.OperationID && bytes.Equal(g.Digest, r.Digest)
}

// sameRequest reports whether r repeats the request that created g: the same
// operation, the same device and the same requested predecessor. Reserve
// checks this while it knows the authorization ID. The predecessor check uses
// sameOperation, because the predecessor's own ReplacesID differs. The
// channel generation is not part of the request: Reserve compares it
// separately.
func (r Request) sameRequest(g *Grant) bool {
	return r.sameOperation(g) && g.DeviceID == r.DeviceID && g.Request.ReplacesID == r.ReplacesID
}

// Grant is one relay grant.
type Grant struct {
	Request
	ID             string
	State          State
	ExpireAt       time.Time
	StreamDeadline time.Time
	// ReservedAt is when the registry reserved the grant, which is when the
	// grant goes out to the agent; Ack measures the acknowledgement duration
	// from it. AckAt is when the acknowledgement arrived; StreamDeadlineIn is
	// the duration sent with the grant.
	ReservedAt       time.Time
	AckAt            time.Time
	StreamDeadlineIn time.Duration
	// Replaces is the predecessor that this grant replaces, until the
	// acknowledgement names the swap; Successor is the pending successor.
	Replaces  string
	Successor string
	// done closes after the registry records the outcome and its time.
	done      chan struct{}
	outcome   Outcome
	outcomeAt time.Time
}

// Done is closed when the grant is accepted, rejected or removed.
func (g *Grant) Done() <-chan struct{} { return g.done }

// Outcome reports how the grant left the pending state; it is OutcomeNone
// until Done is closed. Read it only after Done is closed.
func (g *Grant) Outcome() Outcome { return g.outcome }

// finish publishes the outcome under the registry mutex. Use the same
// monotonic clock as the RPC wait. The registry clock tracks grant lifetime.
func (g *Grant) finish(outcome Outcome) {
	g.outcomeAt = time.Now()
	g.outcome = outcome
	close(g.done)
}

// Errors of Reserve.
var (
	ErrLimit         = errors.New("relay grant limit reached")
	ErrReuse         = errors.New("authorization_id reused with another request")
	ErrReplaceActive = errors.New("the grant already has a pending replacement")
)

// Registry holds the grants.
type Registry struct {
	Now func() time.Time

	mu     sync.Mutex
	byID   map[string]*Grant
	byAuth map[string]*Grant
}

// New returns an empty registry.
func New(now func() time.Time) *Registry {
	if now == nil {
		now = time.Now
	}
	return &Registry{Now: now, byID: map[string]*Grant{}, byAuth: map[string]*Grant{}}
}

// OutcomeBefore returns the outcome recorded before the caller's deadline.
// The mutex keeps the timeout check in sync with outcome publication.
func (r *Registry) OutcomeBefore(g *Grant, deadline time.Time) Outcome {
	r.mu.Lock()
	defer r.mu.Unlock()
	if g.outcomeAt.Before(deadline) {
		return g.outcome
	}
	return OutcomeNone
}

// RevocableUntil returns the end of the time in which g still counts as
// revocable: the later of its stream deadline plus the delivery margin and its
// acknowledgement time plus the stream deadline duration that was sent. Read
// it on a copy that RemoveMatching returned, or under the registry mutex.
func (g *Grant) RevocableUntil() time.Time {
	end := g.StreamDeadline.Add(DeliveryMargin)
	if !g.AckAt.IsZero() {
		if alt := g.AckAt.Add(g.StreamDeadlineIn); alt.After(end) {
			end = alt
		}
	}
	return end
}

// revocableLocked reports whether g still counts: until RevocableUntil.
func (r *Registry) revocableLocked(g *Grant, now time.Time) bool {
	return now.Before(g.RevocableUntil())
}

// admittableLocked reports whether a new relay stream may start under g.
func admittable(g *Grant, now time.Time) bool {
	return g.State == Installed && now.Before(g.ExpireAt.Add(AdmissionTolerance))
}

func (r *Registry) sweepLocked(now time.Time) {
	for id, g := range r.byID {
		if !r.revocableLocked(g, now) || (g.State == Pending && !now.Before(g.ExpireAt.Add(AdmissionTolerance))) {
			r.removeLocked(id, OutcomeRemoved)
		}
	}
}

// removeLocked removes a grant. A grant that is still pending ends with
// outcome: OutcomeRejectedLimit only for a limit rejection of Ack,
// OutcomeRemoved or OutcomeDeliveryFailed for every other removal.
func (r *Registry) removeLocked(id string, outcome Outcome) {
	g := r.byID[id]
	if g == nil {
		return
	}
	delete(r.byID, id)
	if r.byAuth[g.AuthorizationID] == g {
		delete(r.byAuth, g.AuthorizationID)
	}
	if g.Replaces != "" {
		if p := r.byID[g.Replaces]; p != nil && p.Successor == id {
			p.Successor = ""
		}
	}
	if g.Successor != "" {
		if s := r.byID[g.Successor]; s != nil {
			s.Replaces = ""
		}
	}
	select {
	case <-g.done:
	default:
		g.finish(outcome)
	}
}

// countsLocked counts the slots in use per device and principal. A pending
// successor shares the slot of its predecessor. A non-nil without counts as
// already removed.
func (r *Registry) countsLocked(deviceID string, p auth.Principal, without *Grant) (int, int) {
	var device, principal int
	for _, g := range r.byID {
		if g == without {
			continue
		}
		if pred := r.byID[g.Replaces]; pred != nil && pred != without {
			continue
		}
		if g.DeviceID == deviceID {
			device++
		}
		// All services acting for one user share that user's quota.
		if g.Principal == p || (p.IsUser() && g.Principal.IsUser() && g.Principal.ID == p.ID) {
			principal++
		}
	}
	return device, principal
}

// Reserve creates a pending grant for req, or returns the existing grant of
// a known authorization ID (existing is true). A grant that was sent on an
// older channel generation than req.ChannelGen is replaced with a new pending
// grant; when that reservation fails, the old grant and its request binding
// stay. newID creates grant IDs.
func (r *Registry) Reserve(req Request, newID func() string) (g *Grant, existing bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.Now()
	r.sweepLocked(now)
	// stale is the grant of a replaced channel that the new grant takes over.
	var stale *Grant
	if old := r.byAuth[req.AuthorizationID]; old != nil {
		if !req.sameRequest(old) {
			return nil, false, ErrReuse
		}
		switch {
		case old.ChannelGen < req.ChannelGen:
			// Only the agent of the replaced channel got this grant, and relay
			// admission rejects it. The replaced channel removes its grants
			// only when it unregisters, so send a new one and remove this one.
			stale = old
		case old.State != Installed || admittable(old, now):
			return old, true, nil
		}
		// Keep the binding until the matching retry reserves a new grant.
	}
	var predecessor *Grant
	if req.ReplacesID != "" {
		// A grant with Replaces set is a pending successor: it shares the slot
		// of its predecessor and holds none to hand on. A chain in one slot
		// would free several grants at once when its middle ends.
		if p := r.byID[req.ReplacesID]; p != nil && p.Replaces == "" && req.sameOperation(p) && p.ChannelGen == req.ChannelGen && r.revocableLocked(p, now) {
			if p.Successor != "" {
				return nil, false, ErrReplaceActive
			}
			predecessor = p
		}
	}
	if predecessor == nil {
		device, principal := r.countsLocked(req.DeviceID, req.Principal, stale)
		if device >= MaxPerDevice || principal >= MaxPerPrincipal {
			return nil, false, ErrLimit
		}
	}
	// Remove the stale grant only now: a failed reservation must keep the
	// request binding of the authorization ID.
	if stale != nil {
		r.removeLocked(stale.ID, OutcomeRemoved)
	}
	g = &Grant{
		Request: req, ID: newID(), State: Pending,
		ReservedAt: now, ExpireAt: now.Add(Lifetime), StreamDeadline: now.Add(StreamDeadline), StreamDeadlineIn: StreamDeadline,
		done: make(chan struct{}),
	}
	if predecessor != nil {
		g.Replaces = predecessor.ID
		predecessor.Successor = g.ID
	}
	r.byID[g.ID] = g
	r.byAuth[req.AuthorizationID] = g
	return g, false, nil
}

// Ack applies the agent's acknowledgement of grantID. An accepted
// replacement removes the predecessor that the agent named; a rejection
// removes the grant. An accepted replacement that leaves its predecessor
// installed needs a slot of its own, so at the device or principal limit it is
// removed as a limit rejection. It returns the time from the reservation of the grant to
// the acknowledgement and true when grantID names a pending grant, so the
// caller can log the acknowledgement duration; it returns false for an unknown
// grant or one that already left the pending state.
func (r *Registry) Ack(grantID string, result ownsandv1.RelayGrantResult, replacedID string) (time.Duration, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g := r.byID[grantID]
	if g == nil || g.State != Pending {
		return 0, false
	}
	// One reading decides the deadline, the sweep and the acknowledgement
	// time. The mutex serializes the mutations but does not freeze the clock,
	// so a second reading could pass the deadline inside this call.
	now := r.Now()
	elapsed := now.Sub(g.ReservedAt)
	// A pending grant is admittable only inside its admission window
	// (ExpireAt + AdmissionTolerance), the same deadline sweepLocked applies.
	// An acknowledgement at or after it must not install a grant that
	// Admittable would reject at once: remove it through the ordinary removal
	// path, so waiters see OutcomeRemoved, and the authorization ID and any
	// predecessor link are released.
	if !now.Before(g.ExpireAt.Add(AdmissionTolerance)) {
		r.removeLocked(grantID, OutcomeRemoved)
		return elapsed, true
	}
	switch result {
	case ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED:
	case ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_REJECTED_GRANT_LIMIT:
		r.removeLocked(grantID, OutcomeRejectedLimit)
		return elapsed, true
	default:
		// Any other non-accepting result is a protocol oddity; the caller
		// sees the grant as removed, not as a capacity rejection.
		r.removeLocked(grantID, OutcomeRemoved)
		return elapsed, true
	}
	// The pending successor shared the slot of its predecessor. A predecessor
	// that the agent did not name stays revocable, so keeping both takes
	// another slot. The predecessor must stay eligible for revocation, so the
	// successor goes when the device or the principal has no free slot. Sweep
	// first: a
	// predecessor that stopped being revocable frees the slot.
	if g.Replaces != "" && replacedID != g.Replaces {
		r.sweepLocked(now)
		// The sweep completes a grant that it removes, so stop here instead of
		// installing and completing it again.
		if r.byID[grantID] != g {
			return elapsed, true
		}
		if r.byID[g.Replaces] != nil {
			// The count leaves out g, which still shares the slot.
			if device, principal := r.countsLocked(g.DeviceID, g.Principal, nil); device >= MaxPerDevice || principal >= MaxPerPrincipal {
				r.removeLocked(grantID, OutcomeRejectedLimit)
				return elapsed, true
			}
		}
	}
	g.State = Installed
	g.AckAt = now
	if replacedID != "" && replacedID == g.Replaces {
		r.removeLocked(replacedID, OutcomeRemoved)
	} else if g.Replaces != "" {
		// The agent did not name the predecessor, so it stays installed. Clear
		// its forward link too, or it could never be replaced again: Reserve
		// rejects a replacement while Successor is set.
		if p := r.byID[g.Replaces]; p != nil && p.Successor == grantID {
			p.Successor = ""
		}
	}
	g.Replaces = ""
	g.finish(OutcomeAccepted)
	return elapsed, true
}

// RemoveUndelivered removes the pending grant grantID after the lease holder
// failed to queue it for the agent, so a retry with the same authorization ID
// reserves and sends again. It records OutcomeDeliveryFailed before it wakes
// the waiters of the grant. A replacement leaves its predecessor installed and
// frees the predecessor's pending-successor link. It reports false and changes
// nothing when the grant is gone or no longer pending: a grant that the agent
// acknowledged stays installed.
func (r *Registry) RemoveUndelivered(grantID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	g := r.byID[grantID]
	if g == nil || g.State != Pending {
		return false
	}
	select {
	case <-g.done:
		return false
	default:
	}
	r.removeLocked(grantID, OutcomeDeliveryFailed)
	return true
}

// Release removes a grant that the agent released.
func (r *Registry) Release(grantID, deviceID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if g := r.byID[grantID]; g != nil && g.DeviceID == deviceID {
		r.removeLocked(grantID, OutcomeRemoved)
	}
}

// Admittable returns the grant when a new relay stream may start under it.
func (r *Registry) Admittable(grantID string) *Grant {
	r.mu.Lock()
	defer r.mu.Unlock()
	g := r.byID[grantID]
	if g == nil || !admittable(g, r.Now()) {
		return nil
	}
	return g
}

// AcceptedAdmittable reports whether g is still the registered grant and a
// new relay stream may start under it now. AuthorizeRelay uses it at its
// success decision: an accepted grant that a release, a revocation, a channel
// close or the expiry ended after its outcome was published must not be
// returned to the caller, because relay admission would reject it. The
// registry mutex keeps the check in sync with every state change.
func (r *Registry) AcceptedAdmittable(g *Grant) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byID[g.ID] == g && admittable(g, r.Now())
}

// ReplacesOf returns the predecessor ID that g currently replaces, or "" when
// g replaces no grant or the predecessor is already gone. The registry changes
// the field under its mutex (Ack, Release and every removal), so callers must
// use this snapshot instead of reading Grant.Replaces of a registry-owned grant.
func (r *Registry) ReplacesOf(g *Grant) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return g.Replaces
}

// Get returns a grant in any state, or nil.
func (r *Registry) Get(grantID string) *Grant {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byID[grantID]
}

// RemoveChannel removes every grant bound to an agent channel generation of
// the device: the agent ends their streams when the channel closes.
func (r *Registry) RemoveChannel(deviceID string, gen uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, g := range r.byID {
		if g.DeviceID == deviceID && g.ChannelGen == gen {
			r.removeLocked(id, OutcomeRemoved)
		}
	}
}

// RemoveMatching removes and returns the revocable grants that match.
func (r *Registry) RemoveMatching(match func(*Grant) bool) []*Grant {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.Now()
	var out []*Grant
	for id, g := range r.byID {
		if r.revocableLocked(g, now) && match(g) {
			cp := *g
			out = append(out, &cp)
			r.removeLocked(id, OutcomeRemoved)
		}
	}
	return out
}

// Len returns the number of grants (tests).
func (r *Registry) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.byID)
}

// Requests snapshots the immutable authorization fields for a directory
// check. No network I/O occurs under the registry lock.
func (r *Registry) Requests() []Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Request, 0, len(r.byID))
	for _, g := range r.byID {
		out = append(out, g.Request)
	}
	return out
}
