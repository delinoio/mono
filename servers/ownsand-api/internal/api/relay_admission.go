// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/clientaddr"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

// errGrantInvalid is unavailable with GRANT_INVALID in the detail.
func errGrantInvalid() error {
	return errorFromDetail(&ownsandv1.ErrorDetail{
		Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "the relay grant is unknown, expired or revoked",
		SessionEndReason: ownsandv1.SessionEndReason_SESSION_END_REASON_GRANT_INVALID,
	})
}

// relayCall is one relay RPC.
type relayCall struct {
	procedure string
	grant     *grants.Grant
	stream    *relay.Stream
	start     time.Time
	frames    int
	bytes     int64
	// egressAllowance is the positive remaining UTC-day relay egress byte
	// allowance for a new organization sampled at stream admission. Values <= 0
	// mean unlimited (-1 for established organizations or disabled quotas; 0
	// for zero-value calls constructed directly in internal unit tests).
	egressAllowance int64
}

// relayGate is the state that the relay request gate hands to the handler of
// the same RPC: the call that the gate opened before Connect read the request
// body and the absolute deadline of the whole call.
type relayGate struct {
	call *relayCall
	// deadline is the request deadline counted from the stream_id allocation.
	// It bounds the request upload, the forwarding and, for WriteFile, the
	// agent's result.
	deadline time.Time
	// clearRead lifts the body read deadline once Connect has decoded the
	// request, so that it does not end a stream that outlives the upload.
	clearRead func()
	// response follows the response that Connect writes, and is nil for a
	// handler that RelayGate serves without WithRelayResponseController.
	response *relayResponse
	// claimed is set by the handler, which then owns the call, or by the
	// release of a call whose handler never ran.
	claimed atomic.Bool
	// cancelMu guards cancelErr.
	cancelMu sync.Mutex
	// cancelErr is the context error that the release of the gate decided for
	// the call (context.Canceled or context.DeadlineExceeded), or nil while no
	// release has decided. The release stores it before it claims the gate, so
	// a handler that loses the claim to the release reads it under cancelMu
	// and returns the status that the release logs.
	cancelErr error
}

// decideCancellation records the context error that the release of the gate
// logs for the call, and returns it. It evaluates the RPC context and the
// call deadline once, so that the response and the log record cannot differ
// when the deadline passes while the release closes the stream.
func (g *relayGate) decideCancellation(ctx context.Context, now time.Time) error {
	err := ctx.Err()
	if !now.Before(g.deadline) {
		err = context.DeadlineExceeded
	}
	g.cancelMu.Lock()
	g.cancelErr = err
	g.cancelMu.Unlock()
	return err
}

// decidedCancellation returns the context error that decideCancellation
// stored, or nil if the release has not decided.
func (g *relayGate) decidedCancellation() error {
	g.cancelMu.Lock()
	defer g.cancelMu.Unlock()
	return g.cancelErr
}

type (
	relayGateKey       struct{}
	relayControllerKey struct{}
)

func relayGateFrom(ctx context.Context) *relayGate {
	g, _ := ctx.Value(relayGateKey{}).(*relayGate)
	return g
}

// WithRelayResponseController gives the RelayService request gate access to
// the transport deadlines for the request body and streaming response, and to
// the start of the response status, which the gate logs for a request that
// Connect rejects before the handler runs.
func WithRelayResponseController(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := &relayResponse{wire: relayWireOf(r.Header.Get("Content-Type"))}
		ctx := context.WithValue(r.Context(), relayControllerKey{}, http.NewResponseController(w))
		ctx = context.WithValue(ctx, relayResponseKey{}, resp)
		next.ServeHTTP(&relayResponseWriter{ResponseWriter: w, resp: resp}, r.WithContext(ctx))
	})
}

// RelayGate returns the request gate of the RelayService handler. Before
// Connect reads the request body, it authenticates the caller, checks the
// grant in the request headers, waits for the agent relay connection and
// opens the relay stream, so that the request deadline starts at the stream
// allocation and covers the upload of the body: it arms a read deadline on
// the request body at that deadline, and an upload that exceeds it ends with
// deadline_exceeded. Every call also gets an absolute response write deadline
// from that same allocation time (see responseWriteDeadline). If the body cannot be read
// or decoded, the gate closes the stream when the RPC ends. Otherwise the
// handler takes the call with begin.
//
// The checks that need request fields (organization, sandbox, kind and
// operation ID against the grant) stay in begin, after Connect decoded the
// request.
func (p *DataPlane) RelayGate(authn *Authenticator, mode clientaddr.Mode) connect.RequestGateFunc {
	logs := &logInterceptor{logger: p.S.Logger, now: p.S.Now, addressMode: mode}
	auths := &authInterceptor{authn: authn, logger: p.S.Logger}
	return func(ctx context.Context, spec connect.Spec, peer connect.Peer, header http.Header) (context.Context, error) {
		start := p.S.Now()
		ctx, info := logs.start(ctx, peer, header)
		ctx, err := auths.authenticate(ctx, spec.Procedure, header)
		rc, _ := ctx.Value(relayControllerKey{}).(*http.ResponseController)
		var c *relayCall
		if err == nil {
			c, err = p.open(ctx, spec.Procedure, header)
		}
		if err == nil {
			if writeDeadline, ok := p.responseWriteDeadline(spec.StreamType, c.stream.Started); ok {
				// Keep the deadline armed so it also covers the final status
				// Connect writes and flushes after the service method returns.
				var deadlineErr error = http.ErrNotSupported
				if rc != nil {
					deadlineErr = rc.SetWriteDeadline(writeDeadline)
				}
				if deadlineErr != nil {
					err = connect.NewError(connect.CodeInternal, fmt.Errorf("set relay response write deadline: %w", deadlineErr))
					c.stream.Close(true)
					p.logCall(ctx, c, err)
				}
			}
		}
		if err != nil {
			// A rejected RPC never reaches the interceptor chain, so the gate
			// writes its RPC log record.
			logs.log(ctx, spec.Procedure, info, start, err)
			return nil, err
		}
		g := &relayGate{call: c, deadline: c.stream.Started.Add(p.Timing.RequestDeadline), clearRead: func() {}, response: relayResponseFrom(ctx)}
		if rc != nil {
			if err := rc.SetReadDeadline(g.deadline); err != nil {
				// Without the controller the request body read is unbounded,
				// as before the gate existed; the forwarding deadline still holds.
				p.S.Logger.WarnContext(ctx, "relay_body_deadline_unsupported", slog.String("procedure", spec.Procedure), slog.String("error", err.Error()))
			} else {
				g.clearRead = func() { _ = rc.SetReadDeadline(time.Time{}) }
			}
		}
		// The context of the RPC ends when its handler returns, or when the
		// request ends before the handler ran.
		context.AfterFunc(ctx, func() { p.releaseGate(ctx, g, spec.Procedure, info, logs, start) })
		return context.WithValue(ctx, relayGateKey{}, g), nil
	}
}

// responseWriteDeadline returns the absolute response write deadline of a
// relay call from its stream allocation time, and false for a stream type
// without one. A server stream is bound by ResponseWriteDeadline. A unary
// call is bound by its call deadline (RequestDeadline) plus
// UnaryResponseWriteAllowance: the handler stops at the call deadline, and
// the allowance leaves room for Connect to write the reply, or the
// deadline_exceeded status, after the handler returns.
func (p *DataPlane) responseWriteDeadline(streamType connect.StreamType, started time.Time) (time.Time, bool) {
	switch streamType {
	case connect.StreamTypeServer:
		return started.Add(p.Timing.ResponseWriteDeadline), true
	case connect.StreamTypeUnary:
		return started.Add(p.Timing.RequestDeadline + p.Timing.unaryResponseWriteAllowance()), true
	default:
		return time.Time{}, false
	}
}

// releaseGate closes the stream of a call whose handler never took it
// (begin): the request body did not arrive within the deadline, the client
// went away or the body did not decode. The agent sees a stream close and no
// request payload.
func (p *DataPlane) releaseGate(ctx context.Context, g *relayGate, procedure string, info *rpcInfo, logs *logInterceptor, start time.Time) {
	// Connect does not pass body read or decode errors to the gate. Decide
	// the RPC context error unless the upload deadline has expired, and store
	// it before the claim: a handler that loses the claim to this release
	// sees the claim only after the store, and returns the same status that
	// this release logs, even if the deadline passes while the stream closes.
	err := g.decideCancellation(ctx, time.Now())
	if g.claimed.Swap(true) {
		return
	}
	// Connect closes a request that it rejected before the handler ran
	// (a body that cannot be read or decoded) with the status of that
	// failure, and ends the RPC context only afterwards, which is the cleanup
	// cancellation that the decision above sees. Log the status that the
	// client received. A response that is not written yet, or has no error
	// status, leaves the context decision: a caller that left, or an upload
	// that outran the deadline before Connect wrote a status.
	if code, ok := g.response.rejection(); ok {
		err = connect.NewError(code, errors.New("the relay request was rejected before the handler ran"))
	}
	if hook := p.duringRelayGateRelease.Load(); hook != nil {
		(*hook)(g)
	}
	// The RPC has ended, so its response writer must not be used any more
	// (net/http reuses it); the read deadline ends with the request.
	g.call.stream.Close(true)
	ctx = context.WithoutCancel(ctx)
	p.logCall(ctx, g.call, err)
	info.mu.Lock()
	entered := info.entered
	info.mu.Unlock()
	if !entered {
		logs.log(ctx, procedure, info, start, err)
	}
}

// rejectGrant charges one token of the caller's failed grant check bucket for
// a relay RPC that the grant check rejected with rejection (a missing or
// non-admittable grant, a grant of another principal or a request that does
// not match the grant). It returns rejection while the bucket has tokens and
// a resource_exhausted error with the retry delay when it is empty. A valid
// grant never charges the bucket.
func (p *DataPlane) rejectGrant(pr auth.Principal, rejection error) error {
	key := fmt.Sprintf("relay:%d/%s", pr.Kind, pr.ID)
	if ok, retry := p.failures.Allow(key, 1); !ok {
		return errRateLimited(retry)
	}
	return rejection
}

// authorizeGrantMembership applies the authorization matrix to the caller
// again and, for a user, requires the current membership to be the one of the
// grant.
func (p *DataPlane) authorizeGrantMembership(ctx context.Context, pr auth.Principal, g *grants.Grant) error {
	_, membership, err := p.S.authorizeDataPath(ctx, p.S.DB.Pool, g.OrgID)
	if err != nil {
		return err
	}
	if membership.ID != g.Membership.ID {
		return p.rejectGrant(pr, errGrantInvalid())
	}
	return nil
}

// open checks the relay grant in the request headers for the authenticated
// caller, waits up to 10 seconds for the agent relay connection and opens a
// relay stream.
func (p *DataPlane) open(ctx context.Context, procedure string, header http.Header) (*relayCall, error) {
	pr, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	g := p.Grants.Admittable(header.Get(RelayGrantHeader))
	if g == nil {
		return nil, p.rejectGrant(pr, errGrantInvalid())
	}
	if g.Principal != pr {
		return nil, p.rejectGrant(pr, errPermission("the relay grant belongs to another principal"))
	}
	// The organization of the request is not known yet; begin compares it
	// with the grant's after Connect decoded the request.
	if err := p.authorizeGrantMembership(ctx, pr, g); err != nil {
		return nil, err
	}
	// Exec, AttachExec, ReadFile and WriteFile are rejected while the
	// grant's organization is suspended; a stream that is already open is
	// not ended.
	if err := p.S.checkBilling(ctx, p.S.DB.Pool, g.OrgID, restrictWhenSuspended); err != nil {
		return nil, err
	}
	allowance, err := p.S.checkRelayEgressQuota(ctx, p.S.DB.Pool, g.OrgID)
	if err != nil {
		return nil, err
	}
	hc := p.S.Hub.Get(g.DeviceID)
	if hc == nil || hc.Generation != g.ChannelGen {
		return nil, errGrantInvalid()
	}
	conn := p.Relays.Wait(ctx, g.DeviceID, g.ChannelGen, p.Timing.connWait())
	if conn == nil {
		// Wait returns nil when the connection wait expired and when the RPC
		// context ended first. Only the second case is the caller's deadline
		// or cancellation; an expired connection wait stays unavailable.
		if err := admissionContextError(ctx); err != nil {
			return nil, err
		}
		return nil, errUnavailable("the device has no relay connection")
	}
	// The membership and billing checks above can be many seconds old when the
	// stream open frame is published: Open waits for the relay connection, for
	// its turn and for room in the outbound queue. The final admission check
	// applies the same gates again at the last moment before publication, so a
	// membership that ended, a suspension that became effective or a daily
	// relay egress quota exhausted in the meantime rejects the stream. A stream
	// that is already open is not ended here by billing phase changes.
	s, err := conn.Open(ctx, g.ID, g.SandboxID, relay.WithAdmission(func(ctx context.Context) error {
		if hook := p.beforeRelayAdmission.Load(); hook != nil {
			(*hook)(ctx)
		}
		if err := p.authorizeGrantMembership(ctx, pr, g); err != nil {
			return err
		}
		if err := p.S.checkBilling(ctx, p.S.DB.Pool, g.OrgID, restrictWhenSuspended); err != nil {
			return err
		}
		var qerr error
		allowance, qerr = p.S.checkRelayEgressQuota(ctx, p.S.DB.Pool, g.OrgID)
		return qerr
	}))
	if errors.Is(err, relay.ErrTooManyStreams) {
		return nil, errRateLimited(time.Second)
	}
	if errors.Is(err, relay.ErrRevoked) {
		return nil, errRelayRevoked()
	}
	if ae := new(relay.AdmissionError); errors.As(err, &ae) {
		// The check's error is already a Connect error (billing, not found,
		// internal, or the RPC context ending).
		return nil, ae.Err
	}
	if err != nil {
		// Open returns the context error while it waits for its turn or for
		// room in the outbound queue; a closed connection stays unavailable.
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			if cerr := admissionContextError(ctx); cerr != nil {
				return nil, cerr
			}
		}
		return nil, errUnavailable("the relay connection closed")
	}
	return &relayCall{procedure: procedure, grant: g, stream: s, start: time.Now(), egressAllowance: allowance}, nil
}

// admissionContextError maps the end of the RPC context during relay
// admission: deadline_exceeded for a deadline and canceled for a
// cancellation. It returns nil while the context is active.
func admissionContextError(ctx context.Context) error {
	switch ctx.Err() {
	case nil:
		return nil
	case context.DeadlineExceeded:
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("the request deadline passed before the relay stream opened"))
	default:
		return connect.NewError(connect.CodeCanceled, errors.New("the request was canceled before the relay stream opened"))
	}
}

// lostGateError maps the failure of the handler to claim the request gate.
// The release of the gate (releaseGate) claims it when the RPC context ends
// before the handler runs; it closes the stream, without a request frame,
// and logs the call with the context error, or deadline_exceeded once the
// call deadline passed. The release decides that error once, before it
// claims the gate, and the handler returns the stored decision, so that the
// response and the RPC log record agree even if the call deadline passes
// while the release closes the stream. A claim that fails while no release
// decided and the context is live is a second claim by the handler, which is
// a bug: it returns internal. A second claim after the context ended, before
// its release decided, evaluates the context and the deadline itself.
func lostGateError(ctx context.Context, g *relayGate) error {
	cerr := g.decidedCancellation()
	if cerr == nil {
		cerr = ctx.Err()
		if cerr == nil {
			return connect.NewError(connect.CodeInternal, errors.New("the relay call is already taken"))
		}
		if !time.Now().Before(g.deadline) {
			cerr = context.DeadlineExceeded
		}
	}
	if errors.Is(cerr, context.DeadlineExceeded) {
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("the request deadline passed before the relay handler took the call"))
	}
	return connect.NewError(connect.CodeCanceled, errors.New("the request was canceled before the relay handler took the call"))
}

// begin takes over the call that the request gate opened for a relay RPC,
// lifts the body read deadline, and checks the decoded request: validation
// (verr) and its organization, sandbox, kind and operation ID against the
// grant. It returns the call and the absolute deadline of the whole call. A
// request that fails a check closes the stream with a stream close frame.
//
// A handler that runs without the gate (a handler served directly) opens the
// call here and gets the same deadline from the stream allocation.
func (p *DataPlane) begin(ctx context.Context, procedure string, header http.Header, verr error, orgID, sandboxID string, kind ownsandv1.RelayOperationKind, opID string) (*relayCall, time.Time, error) {
	g := relayGateFrom(ctx)
	if g == nil {
		c, err := p.open(ctx, procedure, header)
		if err != nil {
			return nil, time.Time{}, err
		}
		g = &relayGate{call: c, deadline: c.stream.Started.Add(p.Timing.RequestDeadline), clearRead: func() {}}
		g.claimed.Store(true)
	} else if !g.claimed.CompareAndSwap(false, true) {
		return nil, time.Time{}, lostGateError(ctx, g)
	}
	g.clearRead()
	c := g.call
	err := verr
	if err != nil {
		err = errInvalid(err)
	} else {
		err = p.matchGrant(ctx, c.grant, orgID, sandboxID, kind, opID)
	}
	if err != nil {
		c.stream.Close(true)
		p.logCall(ctx, c, err)
		return nil, time.Time{}, err
	}
	return c, g.deadline, nil
}

// matchGrant checks the fields of the decoded request against the grant.
func (p *DataPlane) matchGrant(ctx context.Context, g *grants.Grant, orgID, sandboxID string, kind ownsandv1.RelayOperationKind, opID string) error {
	if g.OrgID != orgID {
		// The gate authorized the grant's organization. Authorize the
		// requested one too, so that a caller who is no member of it gets the
		// authorization error and not the grant mismatch.
		if _, _, err := p.S.authorize(ctx, p.S.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
			return err
		}
	}
	kindOK := g.Kind == kind || (kind == ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC && g.Kind == ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC)
	if g.OrgID != orgID || g.SandboxID != sandboxID || !kindOK || g.OperationID != opID {
		return p.rejectGrant(g.Principal, errPermission("the request does not match the relay grant"))
	}
	return nil
}
