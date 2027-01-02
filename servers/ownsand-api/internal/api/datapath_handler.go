// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

// DataPathHandler serves DataPathService.
type DataPathHandler struct{ *DataPlane }

var _ ownsandv1connect.DataPathServiceHandler = DataPathHandler{}

func (h DataPathHandler) GetIceServers(ctx context.Context, req *connect.Request[ownsandv1.GetIceServersRequest]) (*connect.Response[ownsandv1.GetIceServersResponse], error) {
	if _, _, err := h.S.authorize(ctx, h.S.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	resp := &ownsandv1.GetIceServersResponse{}
	if len(h.S.STUNURLs) > 0 {
		resp.IceServers = []*ownsandv1.IceServer{{Urls: h.S.STUNURLs}}
	}
	return connect.NewResponse(resp), nil
}

// liveSandbox loads a sandbox for a data path request and applies the state
// rule: UNREACHABLE is unavailable, a state outside allowed is
// failed_precondition, and a device without a live channel is unavailable.
func (p *DataPlane) liveSandbox(ctx context.Context, orgID, sandboxID string, allowed ...ownsandv1.SandboxState) (*sandboxRow, *hub.Conn, error) {
	sandboxID, err := normalizeID("sandbox_id", sandboxID)
	if err != nil {
		return nil, nil, err
	}
	sb, err := loadSandbox(ctx, p.S.DB.Pool, orgID, sandboxID, false)
	if err != nil {
		return nil, nil, err
	}
	state, _ := sb.shownState()
	ok := false
	for _, a := range allowed {
		ok = ok || state == a
	}
	if !ok {
		return nil, nil, stateErr(state, "the data path")
	}
	conn := p.S.Hub.Live(sb.DeviceID)
	if conn == nil {
		return nil, nil, errUnavailable("the sandbox's device has no live agent channel on this instance")
	}
	return sb, conn, nil
}

func (h DataPathHandler) OpenSession(ctx context.Context, req *connect.Request[ownsandv1.OpenSessionRequest]) (*connect.Response[ownsandv1.OpenSessionResponse], error) {
	m := req.Msg
	orgID, err := normalizeID("organization_id", m.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	pr, membership, err := h.S.authorizeDataPath(ctx, h.S.DB.Pool, orgID)
	if err != nil {
		return nil, err
	}
	if err := h.S.checkBilling(ctx, h.S.DB.Pool, orgID, restrictWhenSuspended); err != nil {
		return nil, err
	}
	if m.GetSdpOffer() == "" || len(m.GetSdpOffer()) > 64<<10 {
		return nil, errInvalidf("invalid sdp_offer: must be 1 byte to 64 KiB")
	}
	sb, conn, err := h.liveSandbox(ctx, orgID, m.GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if err != nil {
		return nil, h.S.internal(ctx, "open session", err)
	}
	now := h.S.Now()
	h.sweepSessions(now)
	h.sweepRevocations(ctx, now, false)
	sess := &session{id: newID(), orgID: sb.OrgID, sandboxID: sb.ID, deviceID: sb.DeviceID, gen: conn.Generation, principal: pr, membership: membership, expireAt: now.UTC().Add(sessionLifetime)}
	// Register the session as pending first, so a revocation processed
	// before the answer ends it as well.
	h.mu.Lock()
	h.sessions[sess.id] = sess
	h.mu.Unlock()
	if hook := h.afterOpenSession.Load(); hook != nil {
		defer (*hook)(sess.id)
	}
	fail := func(err error) (*connect.Response[ownsandv1.OpenSessionResponse], error) {
		h.mu.Lock()
		delete(h.sessions, sess.id)
		h.mu.Unlock()
		return nil, err
	}
	// abandon ends a session whose offer the agent has received (the send
	// succeeded) but whose caller stopped waiting: the request was canceled
	// or the agent did not answer in time. The agent may still set the
	// session up, or may have set it up already, so the server revokes it on
	// the channel generation that signaled it. The revocation does not use
	// the request context, which is canceled in the first case, and has a
	// short bound of its own, because the pending revocation record, not the
	// enqueue, owns the delivery. When a revocation event removed the session
	// first, HandleEvent already sent its revocation.
	abandon := func(cause string, err error) (*connect.Response[ownsandv1.OpenSessionResponse], error) {
		h.mu.Lock()
		_, pending := h.sessions[sess.id]
		delete(h.sessions, sess.id)
		h.mu.Unlock()
		if pending {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abandonRevocationTimeout)
			defer cancel()
			h.S.Logger.WarnContext(rctx, "data_path_session_abandoned", slog.String("session_id", sess.id), slog.String("sandbox_id", sb.ID),
				slog.String("device_id", sess.deviceID), slog.String("cause", cause))
			if hook := h.duringAbandon.Load(); hook != nil {
				(*hook)(rctx, sess)
			}
			h.sweepRevocations(rctx, h.S.Now(), false)
			h.sendRevocation(rctx, sess.deviceID, sess.gen, revocationTargetSession, sess.expireAt, &ownsandv1.SessionRevocation{Target: &ownsandv1.SessionRevocation_SessionId{SessionId: sess.id}}, revocationWaitForQueue)
		}
		return nil, err
	}
	// Authorize again after registering, as the contract requires.
	if err := h.S.reauthorizeDataPath(ctx, h.S.DB.Pool, orgID, sess.membership.ID); err != nil {
		return fail(err)
	}
	key := signalingKey{sessionID: sess.id, generation: conn.Generation}
	wait := h.signals.Register(key)
	defer h.signals.Cancel(key)
	remaining := sess.expireAt.Sub(h.S.now())
	if remaining <= 0 {
		return fail(errPrecondition("the session expired before its offer could be sent"))
	}
	if err := h.sendDataPathMessage(ctx, conn, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Signaling{Signaling: &ownsandv1.SignalingMessage{
		Message: &ownsandv1.SignalingMessage_Offer{Offer: &ownsandv1.SignalingOffer{
			SessionId: sess.id, SandboxId: sb.ID, Principal: pr.Proto(), ExpireTime: prototime.Timestamp(sess.expireAt), ExpiresIn: durationpb.New(remaining), Sdp: m.GetSdpOffer(),
		}},
	}}}); err != nil {
		return fail(dataPathEnqueueError(err))
	}
	deadline := time.Now().Add(h.Timing.Signaling)
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	if hook := h.beforeSignalingWait.Load(); hook != nil {
		(*hook)(ctx, deadline)
	}

	var result signalingResult
	select {
	case result = <-wait:
	case <-timer.C:
		// An answer received on time may already be buffered. Take the
		// same lock as delivery so its timestamp and publication agree.
		h.signalingMu.Lock()
		select {
		case result = <-wait:
		default:
		}
		h.signalingMu.Unlock()
	case <-conn.Done():
		return fail(errUnavailable("the agent channel closed"))
	case <-ctx.Done():
		return abandon("request_canceled", ctx.Err())
	}
	// A buffered answer can win the select after its channel was replaced.
	if h.S.Hub.Get(conn.DeviceID) != conn {
		return fail(errUnavailable("the agent channel closed"))
	}

	timely := result.answer != nil && result.receivedAt.Before(deadline)
	if hook := h.afterSignalingDecision.Load(); hook != nil {
		(*hook)(result.answer != nil, timely)
	}
	if timely {
		if e := result.answer.GetError(); e != nil {
			return fail(errorFromDetail(e))
		}
	}
	// The select can receive an answer even when the request has ended.
	if err := ctx.Err(); err != nil {
		return abandon("request_canceled", err)
	}
	if !timely {
		return abandon("signaling_timeout", errUnavailable("the agent did not answer the offer"))
	}
	// The final decision also requires the agent channel to be live and
	// current. The channel closes before the hub unregisters it, so a
	// disconnect after the earlier checks leaves the hub entry and the
	// session entry in place until the writer drain ends.
	h.mu.Lock()
	_, alive := h.sessions[sess.id]
	channelLive := conn.Context().Err() == nil && h.S.Hub.Get(conn.DeviceID) == conn
	if alive && channelLive {
		// The agent starts the advertised duration before it answers, so
		// count it from the receipt, not from this later decision.
		// Keep the monotonic reading for this local deadline.
		sess.retainUntil = result.observedAt.Add(remaining)
	}
	h.mu.Unlock()
	// Report a closed channel before a missing session: channelClosed removes
	// the sessions of a closed channel, and it can run before the lock above.
	if !channelLive {
		return fail(errUnavailable("the agent channel closed"))
	}
	if !alive {
		return fail(errUnavailable("the session ended before it opened"))
	}
	h.metrics.recordSignaling(ctx, dataPathRPCOpenSession, ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER)
	h.S.Logger.InfoContext(ctx, "data_path_session_opened", slog.String("session_id", sess.id), slog.String("sandbox_id", sb.ID),
		slog.String("transport", ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER.String()))
	return connect.NewResponse(&ownsandv1.OpenSessionResponse{SessionId: sess.id, SdpAnswer: result.answer.GetSdp(), ExpireTime: prototime.Timestamp(sess.expireAt),
		ExpiresIn: durationpb.New(sess.expireAt.Sub(h.S.now()))}), nil
}

// errorFromDetail turns an ErrorDetail into a Connect error with the same
// code and the session end reason and retry delay in its detail.
func errorFromDetail(d *ownsandv1.ErrorDetail) error {
	code := connect.Code(d.GetCode())
	if code < connect.CodeCanceled || code > connect.CodeUnauthenticated {
		code = connect.CodeInternal
	}
	e := connect.NewError(code, errors.New(d.GetMessage()))
	if detail, err := connect.NewErrorDetail(d); err == nil {
		e.AddDetail(detail)
	}
	return e
}

func dataPathEnqueueError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return errUnavailable("the agent channel closed")
}

// enqueueErrorCategory names why queueing a message for the agent failed, for
// logs: the channel closed, or the caller's context ended before the queue
// accepted it.
func enqueueErrorCategory(err error) string {
	switch {
	case errors.Is(err, hub.ErrChannelClosed):
		return "channel_closed"
	case errors.Is(err, context.Canceled):
		return "context_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "context_deadline_exceeded"
	default:
		return "other"
	}
}

func (h DataPathHandler) AuthorizeRelay(ctx context.Context, req *connect.Request[ownsandv1.AuthorizeRelayRequest]) (*connect.Response[ownsandv1.AuthorizeRelayResponse], error) {
	m := req.Msg
	orgID, err := normalizeID("organization_id", m.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	pr, membership, err := h.S.authorizeDataPath(ctx, h.S.DB.Pool, orgID)
	if err != nil {
		return nil, err
	}
	if err := h.S.checkBilling(ctx, h.S.DB.Pool, orgID, restrictWhenSuspended); err != nil {
		return nil, err
	}
	if _, err := h.S.checkRelayEgressQuota(ctx, h.S.DB.Pool, orgID); err != nil {
		return nil, err
	}
	if ok, retry := h.limiter.Allow(fmt.Sprintf("%d/%s", pr.Kind, pr.ID), 1); !ok {
		return nil, errRateLimited(retry)
	}
	// The grant registry and the agent compare identifiers as text, so the
	// grant carries the lowercase spelling of every identifier.
	authorizationID, err := normalizeID("authorization_id", m.GetAuthorizationId())
	if err != nil {
		return nil, err
	}
	operationID, err := normalizeID("operation_id", m.GetOperationId())
	if err != nil {
		return nil, err
	}
	// The agent compares exec IDs as raw text and the request is required to
	// use the lowercase spelling, so an exec grant accepts only that
	// spelling; the other operation IDs accept either hex case and are
	// normalized above.
	switch m.GetOperationKind() {
	case ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC:
		if err := validate.ExecID("operation_id", m.GetOperationId()); err != nil {
			return nil, errInvalid(err)
		}
	}
	allowed := []ownsandv1.SandboxState{ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}
	switch m.GetOperationKind() {
	case ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC:
		if len(m.GetRequestDigest()) != 0 {
			return nil, errInvalidf("invalid request_digest: must be absent for ATTACH_EXEC")
		}
		allowed = append(allowed, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	case ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC:
		allowed = append(allowed, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		fallthrough
	case ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE:
		if len(m.GetRequestDigest()) != relaybinding.DigestSize {
			return nil, errInvalidf("invalid request_digest: must be %d bytes", relaybinding.DigestSize)
		}
	default:
		return nil, errInvalidf("invalid operation_kind")
	}
	replacesID := ""
	if m.ReplacesGrantId != nil {
		if !uuidv7.Valid(m.GetReplacesGrantId()) {
			return nil, errInvalidf("invalid replaces_grant_id")
		}
		replacesID = canonicalID(m.GetReplacesGrantId())
	}
	sb, conn, err := h.liveSandbox(ctx, orgID, m.GetSandboxId(), allowed...)
	if err != nil {
		return nil, h.S.internal(ctx, "authorize relay", err)
	}
	g, existing, err := h.Grants.Reserve(grants.Request{
		AuthorizationID: authorizationID, OrgID: sb.OrgID, SandboxID: sb.ID, DeviceID: sb.DeviceID, ChannelGen: conn.Generation,
		Principal: pr, Membership: membership, Kind: m.GetOperationKind(), OperationID: operationID, Digest: m.GetRequestDigest(), ReplacesID: replacesID,
	}, newID)
	switch {
	case errors.Is(err, grants.ErrLimit):
		return nil, errRateLimited(time.Second)
	case errors.Is(err, grants.ErrReuse):
		return nil, errInvalidf("invalid authorization_id: it was used with another request")
	case errors.Is(err, grants.ErrReplaceActive):
		return nil, connect.NewError(connect.CodeAborted, errors.New("the grant already has a pending replacement"))
	case err != nil:
		return nil, h.S.internal(ctx, "authorize relay", err)
	}
	// The caller's authorization is checked again after the grant is
	// registered, so a revocation in between reaches the pending grant.
	if err := h.S.reauthorizeDataPath(ctx, h.S.DB.Pool, orgID, g.Membership.ID); err != nil {
		if !existing {
			h.Grants.RemoveMatching(func(x *grants.Grant) bool { return x.ID == g.ID })
		}
		return nil, err
	}
	if !existing {
		now := h.S.now()
		// Snapshot the predecessor once under the registry mutex: the registry
		// clears the field on release or ack while the writer still serializes
		// the queued message.
		replaces := h.Grants.ReplacesOf(g)
		msg := &ownsandv1.RelayGrant{
			GrantId: g.ID, SandboxId: g.SandboxID, OperationKind: g.Kind, OperationId: g.OperationID, RequestDigest: g.Digest,
			Principal: pr.Proto(), ExpireTime: prototime.Timestamp(g.ExpireAt), StreamDeadline: prototime.Timestamp(g.StreamDeadline),
			ExpiresIn: durationpb.New(g.ExpireAt.Sub(now)), StreamDeadlineIn: durationpb.New(g.StreamDeadlineIn),
		}
		if replaces != "" {
			msg.ReplacesGrantId = &replaces
		}
		if err := h.sendDataPathMessage(ctx, conn, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrant{RelayGrant: msg}}); err != nil {
			// The grant never entered the outbound queue, so the agent cannot
			// acknowledge it. Release the exact reservation (and the
			// predecessor's pending-successor link) before the caller sees the
			// failure; a grant that was queued is never removed here.
			removed := h.Grants.RemoveUndelivered(g.ID)
			h.S.Logger.WarnContext(ctx, "relay_grant_enqueue_failed", slog.String("grant_id", g.ID), slog.String("sandbox_id", g.SandboxID),
				slog.String("operation_kind", g.Kind.String()), slog.Bool("replacement", replaces != ""),
				slog.String("error_category", enqueueErrorCategory(err)), slog.Bool("reservation_removed", removed))
			return nil, dataPathEnqueueError(err)
		}
	}
	if existing {
		h.observeGrantWait(g.ID)
	}
	deadline := time.Now().Add(h.Timing.GrantAck)
	if err := h.waitForRelayGrant(ctx, g, deadline); err != nil {
		return nil, err
	}
	// Relay admission accepts only a grant of the device's current channel.
	// The hub makes a replacement current before the replaced channel removes
	// its grants, so the registry can still hold a grant of that channel.
	if current := h.S.Hub.Get(g.DeviceID); current == nil || current.Generation != g.ChannelGen {
		h.S.Logger.InfoContext(ctx, "relay_grant_channel_replaced", slog.String("grant_id", g.ID), slog.String("sandbox_id", g.SandboxID),
			slog.String("device_id", g.DeviceID), slog.Uint64("channel_generation", g.ChannelGen), slog.Bool("retry", existing))
		return nil, errUnavailable("the agent channel of the relay grant was closed or replaced")
	}
	now := h.S.now()
	h.metrics.recordSignaling(ctx, dataPathRPCAuthorizeRelay, ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY)
	h.S.Logger.InfoContext(ctx, "relay_grant_issued", slog.String("grant_id", g.ID), slog.String("sandbox_id", g.SandboxID),
		slog.String("operation_kind", g.Kind.String()), slog.Bool("retry", existing), slog.Bool("replacement", m.ReplacesGrantId != nil),
		slog.String("transport", ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY.String()))
	return connect.NewResponse(&ownsandv1.AuthorizeRelayResponse{GrantId: g.ID, ExpireTime: prototime.Timestamp(g.ExpireAt), ExpiresIn: durationpb.New(g.ExpireAt.Sub(now)), RelayOrigin: h.S.RelayOrigin}), nil
}

func (h DataPathHandler) waitForRelayGrant(ctx context.Context, g *grants.Grant, deadline time.Time) error {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-g.Done():
	case <-timer.C:
	case <-ctx.Done():
		return ctx.Err()
	}
	// Both the timer and grant can be ready. Use the published outcome time
	// for either wakeup, then check whether the caller is still waiting.
	outcome := h.Grants.OutcomeBefore(g, deadline)
	if err := ctx.Err(); err != nil {
		return err
	}
	switch outcome {
	case grants.OutcomeAccepted:
		// The outcome stays Accepted after the grant ends. Check the registry
		// again, so the caller never receives a grant that relay admission
		// rejects. The caller retries with the same authorization_id.
		if !h.Grants.AcceptedAdmittable(g) {
			return errUnavailable("the relay grant ended before the response was sent")
		}
		return nil
	case grants.OutcomeNone:
		// The pending grant stays until it stops being admittable: a late
		// acknowledgement installs it and a retry returns it.
		return errUnavailable("the agent did not acknowledge the relay grant")
	case grants.OutcomeRejectedLimit:
		return errRateLimited(time.Second)
	case grants.OutcomeDeliveryFailed:
		// Another call of the same authorization_id failed to queue the grant;
		// the reservation is gone, so a retry sends it again.
		return errUnavailable("the relay grant could not be delivered to the agent")
	default:
		// The pending grant was removed without an acknowledgement (the agent
		// channel closed, a revocation, a release or the expiry): not a
		// capacity rejection, so the caller retries without the grant-limit delay.
		return errUnavailable("the agent channel closed before it acknowledged the relay grant")
	}
}
