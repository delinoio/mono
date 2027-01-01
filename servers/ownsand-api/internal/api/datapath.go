// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/ratelimit"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

// Data path timing of the contract.
const (
	sessionLifetime = time.Hour
	authorizeRate   = 10 // AuthorizeRelay calls per second per principal
)

// session is a pending or answered peer-to-peer session on the lease holder.
type session struct {
	id, orgID, sandboxID, deviceID string
	gen                            uint64
	principal                      auth.Principal
	membership                     auth.MembershipSnapshot
	expireAt                       time.Time
	// retainUntil is set under DataPlane.mu when OpenSession accepts an answer.
	// A zero value marks a pending offer.
	retainUntil time.Time
}

type signalingResult struct {
	answer *ownsandv1.SignalingAnswer
	// receivedAt is the process clock reading of the receipt. It decides
	// whether the answer met the signaling deadline.
	receivedAt time.Time
	// observedAt is the service clock reading of the same receipt. The
	// retention of the session record starts there.
	observedAt time.Time
}

type signalingKey struct {
	sessionID  string
	generation uint64
}

// revocationTarget is what a pending revocation ends, for logs.
type revocationTarget string

const (
	revocationTargetSession    revocationTarget = "session"
	revocationTargetRelayGrant revocationTarget = "relay_grant"
)

// abandonRevocationTimeout bounds the enqueue of the revocation that
// OpenSession sends for a session whose caller canceled or whose signaling
// wait timed out after the offer was sent.
const abandonRevocationTimeout = 2 * time.Second

// maxChannelRevocations bounds the pending revocation records that late agent
// responses can add for one agent channel, so that the input of an agent
// cannot grow the server memory without limit.
const maxChannelRevocations = 1024

type revocationDelivery uint8

const (
	revocationSending revocationDelivery = iota
	revocationDeferred
	revocationQueued
)

type revocationQueueMode uint8

const (
	revocationWaitForQueue revocationQueueMode = iota
	revocationTryQueue
)

// revocation tracks delivery and acknowledgement on the original channel.
type revocation struct {
	deviceID string
	gen      uint64
	target   revocationTarget
	envelope *ownsandv1.AgentEnvelope
	delivery revocationDelivery
	// expireAt is the revoked session's retention deadline (nominal expiry
	// for a pending offer) or the end of the grant's revocable period.
	// The sweep deletes the record at that deadline even without an acknowledgement.
	expireAt time.Time
}

func (r revocation) logQueued(ctx context.Context, logger *slog.Logger) {
	message := r.envelope.GetSessionRevocation()
	logger.InfoContext(ctx, "session_revocation_sent", slog.String("device_id", r.deviceID),
		slog.String("revocation_id", message.GetRevocationId()), slog.String("session_id", message.GetSessionId()),
		slog.String("grant_id", message.GetRelayGrantId()))
}

func (r revocation) logExpired(ctx context.Context, logger *slog.Logger) {
	logger.InfoContext(ctx, "session_revocation_expired",
		slog.String("revocation_id", r.envelope.GetSessionRevocation().GetRevocationId()),
		slog.String("device_id", r.deviceID), slog.String("target", string(r.target)), slog.Time("expire_time", r.expireAt))
}

// removedDeviceKey marks a channel that is waiting for device clean-up.
type removedDeviceKey struct{}

// DataPlane holds the in-memory data path state of the lease holder:
// sessions, relay grants, pending revocations and agent relay connections.
type DataPlane struct {
	S       *Service
	Grants  *grants.Registry
	Relays  *relay.Registry
	Limits  relay.Limits
	Timing  RelayTiming
	limiter *ratelimit.Limiter
	// failures limits relay RPCs that fail the grant check.
	failures *ratelimit.Limiter
	// metrics records the data path metrics; nil records nothing.
	metrics *dataPathMetrics

	// signalingMu keeps recording receipt and delivering an answer atomic
	// with respect to the timeout's check for a buffered answer.
	signalingMu sync.Mutex
	signals     *hub.Waiters[signalingKey, signalingResult]
	// beforeSignalingWait lets tests pause the consumer after the timer starts.
	beforeSignalingWait atomic.Pointer[func(ctx context.Context, deadline time.Time)]
	// afterSignalingDecision lets tests observe the outcome of the signaling
	// select before OpenSession checks the request context.
	afterSignalingDecision atomic.Pointer[func(answered, timely bool)]
	// afterSignalingReceipt is a test hook that ReceiveSignalingAnswer calls
	// with the session ID and the recorded receipt time of each answer it
	// accepts. It is nil in production.
	afterSignalingReceipt atomic.Pointer[func(sessionID string, receivedAt time.Time)]
	// beforeRelayAdmission is a test hook that open calls inside the final
	// admission check of a relay stream, before the check reads the billing
	// status: after the first billing check and after the wait for the
	// stream's turn and for outbound queue room. It is nil in production.
	beforeRelayAdmission atomic.Pointer[func(ctx context.Context)]
	// duringRelayGateRelease is a test hook that releaseGate calls with the
	// gate after it claimed the gate and before it closes the stream. It is
	// nil in production.
	duringRelayGateRelease atomic.Pointer[func(g *relayGate)]
	// afterOpenSession is a test hook that OpenSession calls with the session
	// ID as its last step, after every cleanup of an abandoned session. It is
	// nil in production.
	afterOpenSession atomic.Pointer[func(sessionID string)]
	// duringAbandon is a test hook that the abandon cleanup of OpenSession
	// calls before it sends the revocation, with the cleanup context and the
	// session. It is nil in production.
	duringAbandon atomic.Pointer[func(ctx context.Context, s *session)]

	mu          sync.Mutex
	sessions    map[string]*session
	revocations map[string]revocation
	// dataPathSender lets tests control enqueue for session offers and relay
	// grants. Nil uses hub.Conn.Send.
	dataPathSender atomic.Pointer[func(context.Context, *hub.Conn, *ownsandv1.AgentEnvelope) error]
	// grantWaitObserver is called with the grant ID when a retried call finds
	// an existing reservation and is about to wait for its outcome; nil does
	// nothing. Tests use it to know that a concurrent call is waiting.
	grantWaitObserver func(grantID string)
	// afterWriteResponseDequeued is a test hook that WriteFile calls with the
	// caller and call contexts after dequeuing an agent result or terminal
	// frame and before checking cancellation. It is nil in production.
	afterWriteResponseDequeued atomic.Pointer[func(caller, call context.Context)]
}

// SetGrantWaitObserver sets a callback that AuthorizeRelay calls just before
// a call for an already reserved grant waits for the outcome (tests only); nil
// removes it. It never changes how the call behaves.
func (p *DataPlane) SetGrantWaitObserver(fn func(grantID string)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.grantWaitObserver = fn
}

func (p *DataPlane) observeGrantWait(grantID string) {
	p.mu.Lock()
	fn := p.grantWaitObserver
	p.mu.Unlock()
	if fn != nil {
		fn(grantID)
	}
}

// SetBeforeRelayAdmission sets a test callback that runs inside the final
// admission check of every relay stream, before the check reads the billing
// status. Nil removes the callback.
func (p *DataPlane) SetBeforeRelayAdmission(fn func(ctx context.Context)) {
	if fn == nil {
		p.beforeRelayAdmission.Store(nil)
		return
	}
	p.beforeRelayAdmission.Store(&fn)
}

// SetBeforeSignalingWait sets a test callback that runs before OpenSession
// waits for the answer. Nil removes the callback.
func (p *DataPlane) SetBeforeSignalingWait(fn func(ctx context.Context, deadline time.Time)) {
	if fn == nil {
		p.beforeSignalingWait.Store(nil)
		return
	}
	p.beforeSignalingWait.Store(&fn)
}

// SetAfterSignalingDecision sets a test callback that runs once OpenSession
// has chosen between an answer and the signaling timeout, before it checks the
// request context. It receives whether the select produced an answer and
// whether that answer arrived before the deadline. Nil removes the callback.
// It never changes how the request is handled.
func (p *DataPlane) SetAfterSignalingDecision(fn func(answered, timely bool)) {
	if fn == nil {
		p.afterSignalingDecision.Store(nil)
		return
	}
	p.afterSignalingDecision.Store(&fn)
}

// SetAfterSignalingReceipt sets a test callback that ReceiveSignalingAnswer
// calls with the session ID and receipt time of every accepted answer, so a
// test can judge timeliness by the same clock reading as the server. Nil
// removes the callback. It never changes how an answer is handled.
func (p *DataPlane) SetAfterSignalingReceipt(fn func(sessionID string, receivedAt time.Time)) {
	if fn == nil {
		p.afterSignalingReceipt.Store(nil)
		return
	}
	p.afterSignalingReceipt.Store(&fn)
}

func (p *DataPlane) sendDataPathMessage(ctx context.Context, conn *hub.Conn, env *ownsandv1.AgentEnvelope) error {
	if send := p.dataPathSender.Load(); send != nil {
		return (*send)(ctx, conn, env)
	}
	return conn.Send(ctx, env)
}

// RelayTiming holds the relay stream durations; tests shorten them.
type RelayTiming struct {
	// Rotation ends a writable server stream with OK after 13 min 50 s.
	Rotation time.Duration
	// ResponseWriteDeadline bounds server-streaming response writes from
	// stream_id allocation. Zero uses the production limit of 13 min 59 s.
	ResponseWriteDeadline time.Duration
	// UnaryResponseWriteAllowance is the time after the call deadline
	// (RequestDeadline) in which Connect can still write the reply or the
	// terminal status of a unary relay call (5 s). Zero uses the default.
	UnaryResponseWriteAllowance time.Duration
	// Keepalive is the caller-side keepalive interval (at most 60 s).
	Keepalive time.Duration
	// Acceptance is the wait for the agent's accepted notice (30 s).
	Acceptance time.Duration
	// RequestDeadline bounds the request upload and forwarding the request
	// frame (5 min), and the whole WriteFile call; the response write of
	// WriteFile ends at most UnaryResponseWriteAllowance later. It counts from the
	// stream_id allocation at the relay request gate, before Connect reads
	// the request body.
	RequestDeadline time.Duration
	// GrantAck bounds the wait for a relay grant acknowledgement (10 s) and
	// Signaling the wait for an SDP answer (30 s).
	GrantAck  time.Duration
	Signaling time.Duration
	// ConnWait bounds the wait for the agent relay connection of the grant's
	// device at relay admission (10 s). Zero means the default.
	ConnWait time.Duration
}

// defaultRelayConnWait is the contract wait for the agent relay connection.
const defaultRelayConnWait = 10 * time.Second

const defaultRelayResponseWriteDeadline = 14*time.Minute - time.Second

// defaultUnaryResponseWriteAllowance is the contract allowance for the
// response write of a unary relay call after its call deadline.
const defaultUnaryResponseWriteAllowance = 5 * time.Second

// unaryResponseWriteAllowance returns the allowance for the response write of
// a unary relay call after its call deadline; a zero value keeps the
// contract value.
func (t RelayTiming) unaryResponseWriteAllowance() time.Duration {
	if t.UnaryResponseWriteAllowance <= 0 {
		return defaultUnaryResponseWriteAllowance
	}
	return t.UnaryResponseWriteAllowance
}

// connWait returns the wait for the agent relay connection; a zero ConnWait
// keeps the contract value.
func (t RelayTiming) connWait() time.Duration {
	if t.ConnWait <= 0 {
		return defaultRelayConnWait
	}
	return t.ConnWait
}

// DefaultRelayTiming returns the contract values.
func DefaultRelayTiming() RelayTiming {
	return RelayTiming{Rotation: 14*time.Minute - 10*time.Second, ResponseWriteDeadline: defaultRelayResponseWriteDeadline,
		Keepalive: 50 * time.Second, Acceptance: 30 * time.Second, RequestDeadline: 5 * time.Minute,
		GrantAck: 10 * time.Second, Signaling: 30 * time.Second, ConnWait: defaultRelayConnWait}
}

// NewDataPlane wires the data path into s.
func NewDataPlane(s *Service, limits relay.Limits, timing RelayTiming) *DataPlane {
	if timing.ResponseWriteDeadline <= 0 {
		timing.ResponseWriteDeadline = defaultRelayResponseWriteDeadline
	}
	p := &DataPlane{
		S: s, Grants: grants.New(s.Now), Relays: relay.NewRegistry(), Limits: limits, Timing: timing,
		limiter:     ratelimit.New(authorizeRate, authorizeRate, s.Now),
		failures:    ratelimit.New(10.0/60, 10, s.Now),
		signals:     hub.NewWaiters[signalingKey, signalingResult](),
		sessions:    map[string]*session{},
		revocations: map[string]revocation{},
	}
	s.DataPath = p
	s.Hub.OnClose(p.channelClosed)
	return p
}

// channelClosed ends everything bound to an agent channel: its sessions,
// its relay grants, its pending revocations and its relay connection.
func (p *DataPlane) channelClosed(c *hub.Conn) {
	p.Grants.RemoveChannel(c.DeviceID, c.Generation)
	p.Relays.CloseChannel(c.DeviceID, c.Generation)
	p.mu.Lock()
	for id, s := range p.sessions {
		if s.deviceID == c.DeviceID && s.gen == c.Generation {
			delete(p.sessions, id)
		}
	}
	for id, r := range p.revocations {
		if r.deviceID == c.DeviceID && r.gen == c.Generation {
			delete(p.revocations, id)
		}
	}
	p.mu.Unlock()
}

// ReceiveSignalingAnswer implements DataPathHooks.
func (p *DataPlane) ReceiveSignalingAnswer(conn *hub.Conn, answer *ownsandv1.SignalingAnswer) {
	// An agent may spell the offered session ID in either hex case. The
	// waiters and the session records use the lowercase text, so both steps
	// below must compare by value. Comparing the raw text in only one of
	// them would revoke the session that the answer opens.
	sessionID := canonicalUUID(answer.GetSessionId())
	p.deliverSignalingAnswer(conn, sessionID, answer)
	p.revokeEndedSession(conn, sessionID, answer)
}

func (p *DataPlane) deliverSignalingAnswer(conn *hub.Conn, sessionID string, answer *ownsandv1.SignalingAnswer) {
	p.signalingMu.Lock()
	defer p.signalingMu.Unlock()
	receivedAt, observedAt := time.Now(), p.S.Now()
	if conn.Context().Err() != nil {
		return
	}
	key := signalingKey{sessionID: sessionID, generation: conn.Generation}
	p.signals.Deliver(key, signalingResult{answer: answer, receivedAt: receivedAt, observedAt: observedAt})
	if hook := p.afterSignalingReceipt.Load(); hook != nil {
		(*hook)(sessionID, receivedAt)
	}
}

// revokeEndedSession revokes a session that the agent reports as set up
// after the server removed its record. The revocation that ended the setup
// can reach the agent before the agent reserves the session, and the agent
// keeps only a bounded record of such revocations. The answer proves that the
// agent holds the session now, so this revocation ends it. A session that is
// still registered here gets its revocation after this answer, if it ends.
func (p *DataPlane) revokeEndedSession(conn *hub.Conn, id string, answer *ownsandv1.SignalingAnswer) {
	if !uuidv7.Valid(id) || answer.GetError() != nil || conn.Context().Err() != nil {
		return
	}
	p.mu.Lock()
	s := p.sessions[id]
	p.mu.Unlock()
	if s != nil && s.deviceID == conn.DeviceID && s.gen == conn.Generation {
		return
	}
	// The agent bounds the session by the offered lifetime.
	p.revokeWithoutWait(conn.Context(), conn, revocationTargetSession, p.S.Now().Add(sessionLifetime),
		&ownsandv1.SessionRevocation{Target: &ownsandv1.SessionRevocation_SessionId{SessionId: id}})
}

// revokeEndedGrant is revokeEndedSession for a relay grant that the agent
// accepted and the registry no longer holds, also when this acknowledgement
// removed it.
func (p *DataPlane) revokeEndedGrant(ctx context.Context, conn *hub.Conn, ack *ownsandv1.RelayGrantAck) {
	id := ack.GetGrantId()
	if !uuidv7.Valid(id) || ack.GetResult() != ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED {
		return
	}
	if g := p.Grants.Get(id); g != nil && g.DeviceID == conn.DeviceID && g.ChannelGen == conn.Generation {
		return
	}
	// No grant stays revocable longer than this after its acknowledgement.
	p.revokeWithoutWait(ctx, conn, revocationTargetRelayGrant, p.S.Now().Add(grants.StreamDeadline+grants.DeliveryMargin),
		&ownsandv1.SessionRevocation{Target: &ownsandv1.SessionRevocation_RelayGrantId{RelayGrantId: id}})
}

// revokeWithoutWait is sendRevocation for the receive paths of an agent
// channel, which must not wait for room in its outbound queue. The periodic
// sweep retries an enqueue that found the queue full.
func (p *DataPlane) revokeWithoutWait(ctx context.Context, conn *hub.Conn, target revocationTarget, expireAt time.Time, message *ownsandv1.SessionRevocation) {
	id := newID()
	message.RevocationId = id
	r := revocation{
		deviceID: conn.DeviceID, gen: conn.Generation, target: target, expireAt: expireAt, delivery: revocationDeferred,
		envelope: &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SessionRevocation{SessionRevocation: message}},
	}
	p.mu.Lock()
	if p.S.Hub.Get(conn.DeviceID) != conn || conn.Value(removedDeviceKey{}) != nil {
		p.mu.Unlock()
		return
	}
	sent, err := p.S.Hub.TrySend(r.deviceID, r.gen, r.envelope)
	if err != nil {
		p.mu.Unlock()
		return
	}
	if sent {
		r.delivery = revocationQueued
	}
	pending := 0
	for _, other := range p.revocations {
		if other.deviceID == r.deviceID && other.gen == r.gen {
			pending++
		}
	}
	recorded := pending < maxChannelRevocations
	if recorded {
		p.revocations[id] = r
	}
	p.mu.Unlock()

	p.S.Logger.InfoContext(ctx, "data_path_ended_state_reported", slog.String("device_id", r.deviceID),
		slog.String("revocation_id", id), slog.String("target", string(target)), slog.String("session_id", message.GetSessionId()),
		slog.String("grant_id", message.GetRelayGrantId()), slog.Bool("queued", sent), slog.Bool("recorded", recorded))
	if sent {
		r.logQueued(ctx, p.S.Logger)
	}
}

// HandleEnvelope implements DataPathHooks.
func (p *DataPlane) HandleEnvelope(ctx context.Context, conn *hub.Conn, env *ownsandv1.AgentEnvelope) bool {
	switch m := env.GetMessage().(type) {
	case *ownsandv1.AgentEnvelope_RelayGrantAck:
		a := m.RelayGrantAck
		id := a.GetGrantId()
		attrs := []any{slog.String("device_id", conn.DeviceID), slog.String("grant_id", relayGrantIDForLog(id)), slog.String("result", a.GetResult().String())}
		if g := p.Grants.Get(id); g != nil && g.DeviceID == conn.DeviceID && g.ChannelGen == conn.Generation {
			// Only an acknowledgement that matches a pending grant of this
			// channel has a duration: from the reservation of the grant to the
			// acknowledgement. An unknown, duplicate or foreign acknowledgement
			// logs the result alone.
			if elapsed, ok := p.Grants.Ack(id, a.GetResult(), a.GetReplacedGrantId()); ok {
				attrs = append(attrs, slog.Int64("duration_ms", elapsed.Milliseconds()))
				// Ack settles the grant, so its outcome is published. An
				// accepted grant that ends as a limit rejection found no slot
				// of the device or the principal for itself beside its
				// predecessor.
				if a.GetResult() == ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED && g.Outcome() == grants.OutcomeRejectedLimit {
					attrs = append(attrs, slog.Bool("grant_limit_reached", true))
				}
			}
		}
		p.S.Logger.InfoContext(ctx, "relay_grant_ack", attrs...)
		p.revokeEndedGrant(ctx, conn, a)
	case *ownsandv1.AgentEnvelope_RelayGrantRelease:
		id := m.RelayGrantRelease.GetGrantId()
		p.Grants.Release(id, conn.DeviceID)
		p.S.Logger.InfoContext(ctx, "relay_grant_released", slog.String("device_id", conn.DeviceID), slog.String("grant_id", relayGrantIDForLog(id)))
	case *ownsandv1.AgentEnvelope_RevocationAck:
		p.mu.Lock()
		id := m.RevocationAck.GetRevocationId()
		if r, ok := p.revocations[id]; ok && r.deviceID == conn.DeviceID && r.gen == conn.Generation {
			delete(p.revocations, id)
		}
		p.mu.Unlock()
	default:
		return false
	}
	return true
}

func relayGrantIDForLog(id string) string {
	if !uuidv7.Valid(id) {
		return ""
	}
	return id
}

// HandleEvent implements DataPathHooks: it revokes the sessions and relay
// grants that a revocation event matches.
func (p *DataPlane) HandleEvent(ctx context.Context, e events.Event, channels channelGenerations) {
	matchPrincipal := func(orgID string, pr auth.Principal, membership auth.MembershipSnapshot) bool {
		switch e.Kind {
		case events.KindAPIKeyRevoked:
			return pr.IsAPIKey() && pr.ID == e.APIKeyID
		case events.KindMembershipEnded:
			return pr.IsUser() && pr.ID == e.UserID && orgID == e.OrganizationID && e.ID > membership.DeliveryID
		case events.KindOrganizationDeleted:
			return orgID == e.OrganizationID
		}
		return false
	}
	matchSandbox := func(sandboxID, deviceID string) bool {
		return (e.Kind == events.KindSandboxDeleted && sandboxID == e.SandboxID) || (e.Kind == events.KindDeviceRemoved && deviceID == e.DeviceID)
	}
	revoked := p.Grants.RemoveMatching(func(g *grants.Grant) bool {
		return channels.contains(g.ChannelGen) && (matchPrincipal(g.OrgID, g.Principal, g.Membership) || matchSandbox(g.SandboxID, g.DeviceID))
	})
	p.mu.Lock()
	if e.Kind == events.KindDeviceRemoved {
		if conn := p.S.Hub.Get(e.DeviceID); channels.includes(conn) {
			conn.SetValue(removedDeviceKey{}, true)
		}
		for id, r := range p.revocations {
			if r.deviceID == e.DeviceID && channels.contains(r.gen) {
				delete(p.revocations, id)
			}
		}
	}
	var sessions []*session
	for id, s := range p.sessions {
		if channels.contains(s.gen) && (matchPrincipal(s.orgID, s.principal, s.membership) || matchSandbox(s.sandboxID, s.deviceID)) {
			sessions = append(sessions, s)
			delete(p.sessions, id)
		}
	}
	p.mu.Unlock()
	// Device clean-up ends the sessions and streams of the removed device.
	if e.Kind == events.KindDeviceRemoved {
		return
	}
	p.revokeAccess(ctx, revoked, sessions, revocationWaitForQueue)
}

func (p *DataPlane) revokeAccess(ctx context.Context, revoked []*grants.Grant, sessions []*session, mode revocationQueueMode) {
	if len(revoked) == 0 && len(sessions) == 0 {
		return
	}
	// End every local relay stream before notifying any of the agents.
	for _, g := range revoked {
		if conn := p.Relays.Get(g.DeviceID, g.ChannelGen); conn != nil {
			conn.RevokeGrant(g.ID)
		}
	}
	// Expire old revocations before sending new ones. Only the periodic
	// sweep retries deferred enqueues.
	p.sweepRevocations(ctx, p.S.Now(), false)
	for _, g := range revoked {
		// Keep the wall-clock comparison used for relay-grant revocations.
		p.sendRevocation(ctx, g.DeviceID, g.ChannelGen, revocationTargetRelayGrant, g.RevocableUntil().Round(0), &ownsandv1.SessionRevocation{Target: &ownsandv1.SessionRevocation_RelayGrantId{RelayGrantId: g.ID}}, mode)
	}
	for _, s := range sessions {
		deadline := s.retainUntil
		if deadline.IsZero() {
			deadline = s.expireAt
		}
		p.sendRevocation(ctx, s.deviceID, s.gen, revocationTargetSession, deadline, &ownsandv1.SessionRevocation{Target: &ownsandv1.SessionRevocation_SessionId{SessionId: s.id}}, mode)
	}
}

// sendRevocation makes the initial enqueue. The pending record owns
// delivery after a failed enqueue on a channel that stays live.
func (p *DataPlane) sendRevocation(ctx context.Context, deviceID string, gen uint64, target revocationTarget, expireAt time.Time, message *ownsandv1.SessionRevocation, mode revocationQueueMode) {
	p.mu.Lock()
	conn := p.S.Hub.Get(deviceID)
	if conn == nil || conn.Generation != gen || conn.Value(removedDeviceKey{}) != nil {
		p.mu.Unlock()
		return
	}
	id := newID()
	message.RevocationId = id
	r := revocation{
		deviceID: deviceID, gen: gen, target: target, expireAt: expireAt, delivery: revocationSending,
		envelope: &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SessionRevocation{SessionRevocation: message}},
	}
	if p.S.Now().Before(expireAt) {
		p.revocations[id] = r
	}
	var sent bool
	if mode == revocationTryQueue {
		// As with the retry sweep, keep the lock through the immediate enqueue
		// so it cannot race acknowledgement or terminal cleanup.
		sent, _ = p.S.Hub.TrySend(deviceID, gen, r.envelope)
	} else {
		p.mu.Unlock()
		sent = conn.Send(ctx, r.envelope) == nil
		p.mu.Lock()
	}
	_, pending := p.revocations[id]
	deferred, expired := false, false
	if pending {
		switch {
		case sent:
			r.delivery = revocationQueued
			p.revocations[id] = r
		case p.S.Hub.Get(deviceID) != conn:
			delete(p.revocations, id)
		case !p.S.Now().Before(expireAt):
			delete(p.revocations, id)
			expired = true
		default:
			r.delivery = revocationDeferred
			p.revocations[id] = r
			deferred = true
		}
	}
	p.mu.Unlock()

	if sent {
		r.logQueued(ctx, p.S.Logger)
	} else if expired {
		r.logExpired(ctx, p.S.Logger)
	} else if deferred {
		p.S.Logger.InfoContext(ctx, "session_revocation_enqueue_deferred", slog.String("device_id", deviceID),
			slog.String("revocation_id", id), slog.String("target", string(target)))
	}
}

// PendingRevocations returns the number of unacknowledged revocations.
func (p *DataPlane) PendingRevocations() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.revocations)
}

// SweepExpired reclaims expired sessions and revocations and retries deferred
// enqueues. It runs periodically, including on idle channels.
func (p *DataPlane) SweepExpired(ctx context.Context) {
	now := p.S.Now()
	p.sweepSessions(now)
	p.sweepRevocations(ctx, now, true)
}

// RPC paths only need expiry. The periodic sweep also tries each deferred
// enqueue while holding mu, so acknowledgement and terminal cleanup cannot
// race the retry. TrySend does not wait for space in the queue.
func (p *DataPlane) sweepRevocations(ctx context.Context, now time.Time, retry bool) {
	var expired, queued []revocation
	p.mu.Lock()
	for id, r := range p.revocations {
		if !now.Before(r.expireAt) {
			expired = append(expired, r)
			delete(p.revocations, id)
			continue
		}
		if !retry || r.delivery != revocationDeferred {
			continue
		}
		sent, err := p.S.Hub.TrySend(r.deviceID, r.gen, r.envelope)
		if err != nil {
			delete(p.revocations, id)
		} else if sent {
			r.delivery = revocationQueued
			p.revocations[id] = r
			queued = append(queued, r)
		}
	}
	p.mu.Unlock()
	for _, r := range expired {
		r.logExpired(ctx, p.S.Logger)
	}
	for _, r := range queued {
		r.logQueued(ctx, p.S.Logger)
	}
}

// sweepSessions forgets answered sessions at or after their retention deadline.
func (p *DataPlane) sweepSessions(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, s := range p.sessions {
		if !s.retainUntil.IsZero() && !now.Before(s.retainUntil) {
			delete(p.sessions, id)
		}
	}
}
