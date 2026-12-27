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
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/clientaddr"
	"github.com/delinoio/mono/servers/internal/connectcode"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

// RelayGrantHeader carries the grant ID of a RelayService request.
const RelayGrantHeader = "Ownsand-Relay-Grant-Id"

// MaxRequestBytes is the largest request message that any handler reads, in
// bytes after decompression. connect-go reads a request message before the
// interceptor chain runs and, without a limit, buffers and inflates it
// without bound, so the server sets the limit on every handler. It applies to
// each message of a stream, not to the stream as a whole.
//
// The value is 2 MiB. The largest legitimate message is a relay WriteFile
// request that carries 1 MiB of file data: protojson encodes the bytes field
// as base64, which is about 1.4 MB, and the binary codec needs 1 MiB plus the
// identifiers. The largest relay frame, datapath.MaxFrameSize (1 MiB plus
// 64 KiB, 1,179,648 bytes), travels inside a RelayAgentService.Connect
// message, and a full agent state report is far smaller than both. 2 MiB
// leaves headroom above all of them.
const MaxRequestBytes = 2 << 20

// Compile-time check that the limit holds the largest relay frame with room
// to spare; it fails to build when MaxFrameSize grows past the limit.
const _ = uint(MaxRequestBytes - datapath.MaxFrameSize - 1)

// relayAgentTerminalWriteTimeout bounds Connect's final status write when
// the relay writer stopped but the peer still has no receive window.
const relayAgentTerminalWriteTimeout = 5 * time.Second

// RelayAgentHandler serves RelayAgentService.
type RelayAgentHandler struct {
	*DataPlane
	Clock relay.Clock
}

var _ ownsandv1connect.RelayAgentServiceHandler = RelayAgentHandler{}

// Connect registers the agent relay connection of the credential's device,
// bound to its current agent channel generation, and serves it until it
// closes, a newer connection replaces it or that agent channel closes.
func (h RelayAgentHandler) Connect(ctx context.Context, stream *connect.BidiStream[ownsandv1.ConnectRequest, ownsandv1.ConnectResponse]) error {
	p, err := principal(ctx)
	if err != nil {
		return err
	}
	hc := h.S.Hub.Get(p.ID)
	if hc == nil {
		return errUnavailable("the device has no agent channel on this instance")
	}
	conn := relay.NewConnWithClock(ctx, p.ID, hc.Generation, h.Limits, h.Clock)
	log := h.S.Logger.With(slog.String("device_id", p.ID), slog.Uint64("generation", hc.Generation))
	// The channel lookup above and the registration are separate steps; a
	// reconnect can install a newer channel and its relay connection between
	// them, so the registry rechecks that hc is still current under its lock.
	err = h.Relays.Register(conn, func() bool {
		cur := h.S.Hub.Get(p.ID)
		return cur != nil && cur.Generation == hc.Generation
	})
	if err != nil {
		conn.Close(err)
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			// The request ended before registration; the registry kept the
			// existing connection.
			log.InfoContext(context.WithoutCancel(ctx), "relay_connection_canceled_before_registration", slog.String("cause", fmt.Sprint(err)))
			// An expired request deadline is not a cancellation by the peer;
			// the other handlers report it as deadline exceeded as well.
			if errors.Is(ctxErr, context.DeadlineExceeded) {
				return connect.NewError(connect.CodeDeadlineExceeded, err)
			}
			return connect.NewError(connect.CodeCanceled, err)
		}
		log.WarnContext(ctx, "relay_connection_rejected_stale_channel")
		return errUnavailable("the agent channel of this device is no longer current")
	}
	defer h.Relays.Unregister(conn)
	log.InfoContext(ctx, "relay_connection_opened")
	go func() {
		select {
		case <-hc.Done():
			conn.Close(errors.New("the agent channel closed"))
		case <-conn.Done():
		}
	}()
	err = serveRelayConn(ctx, conn, stream, h.S.now)
	log.InfoContext(context.WithoutCancel(ctx), "relay_connection_closed", slog.String("cause", fmt.Sprint(err)), slog.Int("open_streams", conn.CloseStreamCount()))
	if rc, _ := ctx.Value(relayAgentControllerKey{}).(*http.ResponseController); rc != nil && ctx.Err() == nil {
		// Connect writes and flushes the terminal envelope after this
		// handler returns. That write can also wait for flow control.
		_ = rc.SetWriteDeadline(time.Now().Add(relayAgentTerminalWriteTimeout))
	}
	return streamReadLimitError(err)
}

// relayAgentControllerKey carries the response controller of an agent relay
// request.
type relayAgentControllerKey struct{}

// RelayAgentWriteInterrupt makes the response controller of each request
// available to RelayAgentHandler.Connect. A Connect handler sees no response
// writer, but only the controller can make a blocked response write fail:
// returning from the handler does not cancel a write that waits for the
// peer's flow control, and the HTTP/2 server would finish the response while
// that write still uses it. Wrap the RelayAgentService handler with it. It
// also counts the bytes written to the response, which the relay egress of
// WriteFile request frames is measured with.
func RelayAgentWriteInterrupt(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), relayAgentControllerKey{}, http.NewResponseController(w))
		writer := &agentWireWriter{ResponseWriter: w}
		ctx = context.WithValue(ctx, agentWireWriterKey{}, writer)
		next.ServeHTTP(writer, r.WithContext(ctx))
	})
}

// relaySendInterrupt returns the function that makes a blocked response write
// of the request fail, or nil when the handler was not wrapped with
// RelayAgentWriteInterrupt (the relay then bounds its wait for the writer).
func relaySendInterrupt(ctx context.Context) func() error {
	rc, _ := ctx.Value(relayAgentControllerKey{}).(*http.ResponseController)
	if rc == nil {
		return nil
	}
	// A deadline in the past fails the pending and every later write.
	return func() error { return rc.SetWriteDeadline(time.Unix(1, 0)) }
}

// serveRelayConn runs conn over the Connect stream until it closes. It
// returns only after the last stream.Send ended, so the handler never returns
// while a send still writes to the response.
func serveRelayConn(ctx context.Context, conn *relay.Conn, stream *connect.BidiStream[ownsandv1.ConnectRequest, ownsandv1.ConnectResponse], now func() time.Time) error {
	return serveRelayConnWith(ctx, conn, now, func() (*ownsandv1.DataFrame, error) {
		req, err := stream.Receive()
		if err != nil {
			return nil, err
		}
		return req.GetFrame(), nil
	}, func(f *ownsandv1.DataFrame) error {
		return stream.Send(&ownsandv1.ConnectResponse{Frame: f})
	})
}

// serveRelayConnWith is serveRelayConn over explicit transport receive and
// send functions. Production passes the Connect stream's; a test wraps them to
// observe when each transport send starts and ends relative to Run returning.
func serveRelayConnWith(ctx context.Context, conn *relay.Conn, now func() time.Time,
	recv func() (*ownsandv1.DataFrame, error), send func(*ownsandv1.DataFrame) error) error {
	conn.SetSendInterrupt(relaySendInterrupt(ctx))
	if writer, ok := ctx.Value(agentWireWriterKey{}).(*agentWireWriter); ok {
		writer.now = now
		conn.SetWireWriteMeter(writer.meterWrites)
	}
	return conn.Run(recv, send)
}

// RelayHandler serves RelayService.
type RelayHandler struct{ *DataPlane }

var _ ownsandv1connect.RelayServiceHandler = RelayHandler{}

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
	auths := &authInterceptor{authn: authn}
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
	// membership that ended or a suspension that became effective in the
	// meantime rejects the stream. A stream that is already open is not ended
	// here.
	s, err := conn.Open(ctx, g.ID, g.SandboxID, relay.WithAdmission(func(ctx context.Context) error {
		if hook := p.beforeRelayAdmission.Load(); hook != nil {
			(*hook)(ctx)
		}
		if err := p.authorizeGrantMembership(ctx, pr, g); err != nil {
			return err
		}
		return p.S.checkBilling(ctx, p.S.DB.Pool, g.OrgID, restrictWhenSuspended)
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
	return &relayCall{procedure: procedure, grant: g, stream: s, start: time.Now()}, nil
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

func (p *DataPlane) logCall(ctx context.Context, c *relayCall, err error) {
	p.S.Logger.LogAttrs(ctx, slog.LevelInfo, "relay_rpc",
		slog.String("procedure", c.procedure), slog.String("grant_id", c.grant.ID),
		slog.String("principal_kind", c.grant.Principal.Kind.String()), slog.String("principal_id", c.grant.Principal.ID),
		slog.String("organization_id", c.grant.OrgID), slog.String("sandbox_id", c.grant.SandboxID), slog.String("device_id", c.grant.DeviceID),
		slog.Uint64("stream_id", c.stream.ID), slog.String("code", connectcode.Name(err)), slog.Int("frames", c.frames), slog.Int64("bytes", c.bytes),
		slog.Int64("duration_ms", time.Since(c.start).Milliseconds()))
}

// fileRequestFrame builds the request frame of a ReadFile or WriteFile call as
// the stream forwards it and rejects one above datapath.MaxFrameSize. The path
// has no length limit of its own, and an agent only has to grant a window of
// one maximum frame, so a larger frame would wait for credit until the request
// deadline.
func (c *relayCall) fileRequestFrame(m proto.Message) (*ownsandv1.DataFrame, error) {
	// The size includes the stream_id and sandbox_id of the stream.
	f := datapath.MustNewFrame(c.stream.ID, c.stream.SandboxID, m)
	if datapath.CheckFrameSize(f) != nil {
		return nil, errInvalidf("the request does not fit in one relay frame of at most %d bytes; use a shorter path", datapath.MaxFrameSize)
	}
	return f, nil
}

// streamEvents is how a server-streaming relay RPC turns frames into
// responses.
type streamEvents struct {
	// payload converts an agent payload frame into a response and reports
	// whether it ends the RPC; ok is false for a frame of another kind.
	payload   func(f *ownsandv1.DataFrame) (resp any, terminal bool, ok bool)
	accepted  func() error
	keepalive func() error
	send      func(resp any) error
}

// sendRequest forwards the request frame within the agent's credit and the
// request deadline, which the request gate counted from the stream_id
// allocation, so the upload of the request body already used part of it.
// onWritten, when set, receives the bytes and time of each write of the
// frame on the agent connection. A positive acceptance window makes
// sendRequest wait for the connection writer. The request deadline then
// covers the wait behind a blocked writer. The writer starts the acceptance
// window if the transport send succeeds before that deadline. For a unary
// write, sendRequest also returns when the agent ends the stream so the
// handler can read the terminal frame.
func (p *DataPlane) sendRequest(ctx context.Context, c *relayCall, f *ownsandv1.DataFrame, deadline time.Time, onWritten func([]relay.WireWrite), acceptance time.Duration) error {
	rctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var err error
	if acceptance > 0 {
		err = c.stream.SendConfirmed(rctx, f, onWritten, acceptance)
	} else {
		var onDone func()
		// The relay writer can account for a queued WriteFile after the RPC
		// ends. Give the frame its own registration before queue admission.
		if onWritten != nil {
			onDone = p.S.enterUsage()
		}
		err = c.stream.SendWriteRequest(rctx, f, onWritten, onDone)
	}
	if err != nil {
		// The caller leaving first takes precedence over a connection
		// failure that is ready when the confirmation wait resumes. A
		// connection failure with a live caller is still unavailable.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, relay.ErrConnClosed) {
			return errUnavailable("the relay connection closed")
		}
		if errors.Is(err, relay.ErrStreamClosed) {
			// The stream ended (the agent ended it, or the RPC closed it)
			// before the request frame was queued; this is not a deadline.
			return connect.NewError(connect.CodeUnavailable, errRelayStreamClosed)
		}
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("the request was not forwarded within the request deadline"))
	}
	return nil
}

// errRelayStreamClosed is the cause of the unavailable status that sendRequest
// returns when the stream closed before the request was forwarded.
var errRelayStreamClosed = errors.New("the relay stream closed")

// uploadStreamClosed reports whether err is the stream-closed result of
// sendRequest. serveStream then reads the stream's own failure with Next (the
// queue limit or an unknown frame kind) instead of the generic status, so those
// failures keep their mapping.
func uploadStreamClosed(err error) bool {
	return errors.Is(err, errRelayStreamClosed)
}

// errRelayRevoked is the status of a call whose stream the control plane
// closed for a revoked grant. It has the code and the session-end reason of an
// agent REVOKED session end, which cannot reach the caller any more because
// the closed stream drops the agent's frames.
func errRelayRevoked() error {
	return errorFromDetail(&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "the relay grant was revoked",
		SessionEndReason: ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED})
}

// endFromAgent maps an agent session-end or error frame to the RPC error.
func endFromAgent(f *ownsandv1.DataFrame) (error, bool) {
	switch pl := f.GetPayload().(type) {
	case *ownsandv1.DataFrame_SessionEnd:
		return errorFromDetail(&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "the agent ended the relay stream",
			SessionEndReason: pl.SessionEnd.GetReason()}), true
	case *ownsandv1.DataFrame_Error:
		return errorFromDetail(pl.Error), true
	}
	return nil, false
}

// serveStream runs a server-streaming relay RPC after begin: it forwards the
// request within the deadline of the call, sends keepalives at least every keepalive interval (also before
// the accepted event), ends a stream without the agent's accepted notice
// after the acceptance timeout (restarted when the connection receives a
// large frame, because a notice cannot overtake a large frame in transit), and
// rotates an accepted stream with an OK status before 14 minutes or when
// its queue reaches the frame limit.
func (p *DataPlane) serveStream(ctx context.Context, c *relayCall, deadline time.Time, request *ownsandv1.DataFrame, ev streamEvents) (err error) {
	sendClose := true
	// rotated is set when the handler ends the call with an OK status
	// without a final event: at the rotation time, at the queue limit, or
	// at the credit deadline. No terminal event reached the caller then, so
	// a caller that canceled while the handler closed the stream must not
	// see an OK call, which the billing meter would count.
	rotated := false
	defer func() {
		c.stream.Close(sendClose)
		if rotated && err == nil {
			err = ctx.Err()
		}
		// Replacement can occur after Next, during a send or credit return.
		if c.stream.Replaced() {
			err = c.responseError(ctx, err)
		}
		if rotated && err == nil {
			// The caller can still leave before the meter counts the call,
			// so the meter interceptor takes the final result and writes the
			// relay_rpc record with it.
			if rotation := relayRotationFrom(ctx); rotation != nil {
				rotation.logCall = func(err error) { p.logCall(ctx, c, err) }
				return
			}
		}
		p.logCall(ctx, c, err)
	}()
	// Keepalives also cover the request upload and the wait for credit. The
	// request counts as forwarded only when the connection writer sent it, so
	// the acceptance timeout below never runs while the frame still waits
	// behind a blocked writer; that wait stays under the request deadline.
	//
	// Stream.Next waits on one wake channel. The wake channel carries the
	// periodic tick and the completion of the upload, so a forwarding
	// deadline (or any other upload result) ends the RPC when it occurs and
	// not at the next tick, which can be several seconds later on an idle
	// stream. The channel holds one pending wake; a coalesced wake is
	// harmless because the loop polls uploadDone after every wake.
	wake := make(chan time.Time, 1)
	notify := func(at time.Time) {
		select {
		case wake <- at:
		default:
		}
	}
	uploadDone := make(chan error, 1)
	go func(done chan<- error) {
		done <- p.sendRequest(ctx, c, request, deadline, nil, p.Timing.Acceptance)
		notify(time.Now())
	}(uploadDone)
	tick := min(p.Timing.Keepalive, p.Timing.Acceptance) / 4
	ticker := time.NewTicker(tick)
	stopTicks := make(chan struct{})
	defer func() {
		ticker.Stop()
		close(stopTicks)
	}()
	go func() {
		for {
			select {
			case at := <-ticker.C:
				notify(at)
			case <-stopTicks:
				return
			}
		}
	}()
	lastEmit := time.Now()
	accepted := false
	rotateAt := c.stream.Started.Add(p.Timing.Rotation)
	creditCtx := ctx
	for {
		if uploadDone != nil {
			select {
			case err := <-uploadDone:
				if err != nil && !uploadStreamClosed(err) {
					return c.responseError(ctx, err)
				}
				// A closed stream: Next reports the reason below.
				uploadDone = nil
			default:
			}
		}
		f, nerr := c.stream.Next(ctx, wake)
		queueLimit := errors.Is(nerr, relay.ErrQueueLimit)
		if queueLimit {
			// The relay sends the stream close itself.
			sendClose = false
		}
		if err := c.responseError(ctx, nil); err != nil {
			return err
		}
		if nerr != nil {
			if queueLimit {
				if accepted {
					rotated = true
					return nil // the caller can resume from its last delivered offsets
				}
				return errUnavailable(relayQueueLimitMessage)
			}
			if errors.Is(nerr, relay.ErrUnknownKind) {
				// The relay already ended the stream with an error frame.
				sendClose = false
				return connect.NewError(connect.CodeUnimplemented, nerr)
			}
			if errors.Is(nerr, relay.ErrRevoked) {
				return errRelayRevoked()
			}
			return errUnavailable("the relay connection closed")
		}
		now := time.Now()
		// The deadline holds on every successful receive, not only on an empty
		// wake: Next returns queued frames before it looks at the wake channel,
		// so a continuously populated queue would otherwise never rotate. The
		// frame received at or after the deadline is not forwarded; the caller
		// resumes from its last delivered offsets.
		if accepted && !now.Before(rotateAt) {
			rotated = true
			return nil // rotation: OK status without a final event
		}
		if !accepted && c.stream.AcceptanceExpired() {
			return errUnavailable("the agent did not accept the request")
		}
		if f == nil {
			if now.Sub(lastEmit) >= p.Timing.Keepalive {
				if err := c.responseError(ctx, ev.keepalive()); err != nil {
					return err
				}
				lastEmit = now
			}
			continue
		}
		if e, ok := endFromAgent(f); ok {
			sendClose = false
			return e
		}
		if f.GetKind() == ownsandv1.DataFrameKind_DATA_FRAME_KIND_REQUEST_ACCEPTED {
			if !accepted {
				// The agent can reply before the writer reports the send.
				// Publish acceptance only after forwarding succeeded.
				if uploadDone != nil {
					// Test-only observation point; a no-op without a probe.
					c.stream.NoteConfirmationWait()
					if err := <-uploadDone; err != nil {
						if uploadStreamClosed(err) {
							// The stream closed before forwarding was
							// confirmed, so acceptance is not published. Next
							// reports the reason, as unavailable.
							uploadDone = nil
							continue
						}
						return c.responseError(ctx, err)
					}
					uploadDone = nil
				}
				accepted = true
				var cancelCredit context.CancelFunc
				creditCtx, cancelCredit = context.WithDeadline(ctx, rotateAt)
				defer cancelCredit()
				if err := c.responseError(ctx, ev.accepted()); err != nil {
					return err
				}
				lastEmit = now
			}
			continue
		}
		resp, terminal, ok := ev.payload(f)
		if !ok {
			return connect.NewError(connect.CodeInternal, errors.New("unexpected frame from the agent"))
		}
		if err := c.responseError(ctx, ev.send(resp)); err != nil {
			return err
		}
		c.frames++
		c.bytes += datapath.FrameCost(f)
		lastEmit = now
		// Returning credit can wait for room on the agent connection. Use
		// the rotation deadline once the agent has accepted the request.
		c.stream.Consumed(creditCtx, f)
		if terminal {
			return nil // the caller already received the final event
		}
		if creditCtx.Err() != nil {
			rotated = true
			return ctx.Err() // preserve caller cancellation or return OK at rotation
		}
	}
}

// responseError checks for caller cancellation or relay replacement before
// accepting a received frame or the outcome of a send. Connect can return nil
// from Send after a failed flush.
func (c *relayCall) responseError(ctx context.Context, err error) error {
	if callerErr := ctx.Err(); callerErr != nil {
		return callerErr
	}
	if c.stream.Replaced() {
		return connect.NewError(connect.CodeUnavailable, relay.ErrReplaced)
	}
	return err
}

func isTerminalExecEvent(e *ownsandv1.ExecEvent) bool {
	switch e.GetEvent().(type) {
	case *ownsandv1.ExecEvent_Exited, *ownsandv1.ExecEvent_Failed, *ownsandv1.ExecEvent_SandboxEnded, *ownsandv1.ExecEvent_Paused:
		return true
	}
	return false
}

func execEvents(send func(*ownsandv1.ExecEvent) error) streamEvents {
	return streamEvents{
		payload: func(f *ownsandv1.DataFrame) (any, bool, bool) {
			e := f.GetExecEvent()
			if e == nil {
				return nil, false, false
			}
			return e, isTerminalExecEvent(e), true
		},
		accepted: func() error {
			return send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}})
		},
		keepalive: func() error {
			return send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Keepalive{Keepalive: &ownsandv1.Keepalive{}}})
		},
		send: func(r any) error { return send(r.(*ownsandv1.ExecEvent)) },
	}
}

// canonicalizeIDs rewrites validated UUID fields of a relay request to their
// lowercase text form in place. The grant check and the agent compare the
// organization, sandbox and operation identifiers as text, and the request
// frame that is forwarded to the agent must spell them like the grant does.
// exec_id is not listed: it is lowercase-only and validation rejects any other
// spelling before this runs.
func canonicalizeIDs(ids ...*string) {
	for _, id := range ids {
		*id = canonicalID(*id)
	}
}

func (h RelayHandler) Exec(ctx context.Context, req *connect.Request[ownsandv1.ExecRequest], stream *connect.ServerStream[ownsandv1.ExecResponse]) error {
	m := req.Msg
	verr := validate.ExecRequest(m)
	if verr == nil {
		canonicalizeIDs(&m.OrganizationId, &m.SandboxId)
	}
	c, deadline, err := h.begin(ctx, ownsandv1connect.RelayServiceExecProcedure, req.Header(), verr, m.GetOrganizationId(), m.GetSandboxId(), ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, m.GetExecId())
	if err != nil {
		return err
	}
	startRelayEgress(ctx, c.grant.OrgID)
	return h.serveStream(ctx, c, deadline, datapath.MustNewFrame(0, "", m), execEvents(func(e *ownsandv1.ExecEvent) error {
		return stream.Send(&ownsandv1.ExecResponse{Event: e})
	}))
}

func (h RelayHandler) AttachExec(ctx context.Context, req *connect.Request[ownsandv1.AttachExecRequest], stream *connect.ServerStream[ownsandv1.AttachExecResponse]) error {
	m := req.Msg
	verr := validate.AttachExecRequest(m)
	if verr == nil {
		canonicalizeIDs(&m.OrganizationId, &m.SandboxId)
	}
	c, deadline, err := h.begin(ctx, ownsandv1connect.RelayServiceAttachExecProcedure, req.Header(), verr, m.GetOrganizationId(), m.GetSandboxId(), ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC, m.GetExecId())
	if err != nil {
		return err
	}
	startRelayEgress(ctx, c.grant.OrgID)
	return h.serveStream(ctx, c, deadline, datapath.MustNewFrame(0, "", m), execEvents(func(e *ownsandv1.ExecEvent) error {
		return stream.Send(&ownsandv1.AttachExecResponse{Event: e})
	}))
}

func (h RelayHandler) ReadFile(ctx context.Context, req *connect.Request[ownsandv1.ReadFileRequest], stream *connect.ServerStream[ownsandv1.ReadFileResponse]) error {
	m := req.Msg
	verr := validate.ReadFileRequest(m)
	if verr == nil {
		canonicalizeIDs(&m.OrganizationId, &m.SandboxId, &m.ReadId)
	}
	c, deadline, err := h.begin(ctx, ownsandv1connect.RelayServiceReadFileProcedure, req.Header(), verr, m.GetOrganizationId(), m.GetSandboxId(), ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, m.GetReadId())
	if err != nil {
		return err
	}
	frame, err := c.fileRequestFrame(m)
	if err != nil {
		c.stream.Close(true)
		h.logCall(ctx, c, err)
		return err
	}
	startRelayEgress(ctx, c.grant.OrgID)
	send := func(e *ownsandv1.FileReadEvent) error { return stream.Send(&ownsandv1.ReadFileResponse{Event: e}) }
	return h.serveStream(ctx, c, deadline, frame, streamEvents{
		payload: func(f *ownsandv1.DataFrame) (any, bool, bool) {
			e := f.GetFileReadEvent()
			if e == nil {
				return nil, false, false
			}
			return e, e.GetEnd() != nil, true
		},
		accepted: func() error {
			return send(&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}})
		},
		keepalive: func() error {
			return send(&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Keepalive{Keepalive: &ownsandv1.Keepalive{}}})
		},
		send: func(r any) error { return send(r.(*ownsandv1.FileReadEvent)) },
	})
}

const ()

const relayQueueLimitMessage = "the relay stream queue limit was reached"

func (h RelayHandler) WriteFile(ctx context.Context, req *connect.Request[ownsandv1.WriteFileRequest]) (resp *connect.Response[ownsandv1.WriteFileResponse], err error) {
	m := req.Msg
	verr := validate.WriteFileRequest(m, false)
	if verr == nil {
		canonicalizeIDs(&m.OrganizationId, &m.SandboxId, &m.WriteId)
	}
	c, deadline, err := h.begin(ctx, ownsandv1connect.RelayServiceWriteFileProcedure, req.Header(), verr, m.GetOrganizationId(), m.GetSandboxId(), ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, m.GetWriteId())
	if err != nil {
		return nil, err
	}
	// The whole call, including the upload and the agent's result, must
	// finish within the request deadline of the call.
	cctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	sendClose := true
	defer func() {
		c.stream.Close(sendClose)
		if c.stream.Replaced() {
			resp, err = nil, c.writeResponseError(ctx, cctx)
		}
		h.logCall(ctx, c, err)
	}()
	frame, err := c.fileRequestFrame(m)
	if err != nil {
		return nil, err
	}
	// Relay egress toward the agent: the WriteFile request frame leaves the
	// VPS on the agent's relay connection.
	orgID := c.grant.OrgID
	var egress func([]relay.WireWrite)
	if usage := h.S.Usage; usage != nil {
		egress = func(writes []relay.WireWrite) {
			byWindow := make(map[time.Time]int64)
			for _, write := range writes {
				byWindow[billing.WindowStart(write.At)] += write.Bytes
			}
			for window, n := range byWindow {
				usage.Add(orgID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, window, n)
			}
		}
	}
	if err := h.sendRequest(cctx, c, frame, deadline, egress, 0); err != nil {
		return nil, err
	}
	for {
		f, nerr := c.stream.Next(cctx, nil)
		if nerr != nil {
			queueLimit := errors.Is(nerr, relay.ErrQueueLimit)
			if queueLimit {
				sendClose = false
			}
			if err := c.writeResponseError(ctx, cctx); err != nil {
				return nil, err
			}
			if queueLimit {
				return nil, errUnavailable(relayQueueLimitMessage)
			}
			if errors.Is(nerr, relay.ErrUnknownKind) {
				// The relay already ended the stream with an error frame.
				sendClose = false
				return nil, connect.NewError(connect.CodeUnimplemented, nerr)
			}
			if errors.Is(nerr, relay.ErrRevoked) {
				return nil, errRelayRevoked()
			}
			return nil, errUnavailable("the relay connection closed")
		}
		agentErr, ended := endFromAgent(f)
		result := f.GetFileWriteResult()
		if hook := h.afterWriteResponseDequeued.Load(); hook != nil && (ended || result != nil) {
			(*hook)(ctx, cctx)
		}
		// Recheck the call deadline and connection after dequeuing the result.
		if err := c.writeResponseError(ctx, cctx); err != nil {
			return nil, err
		}
		if ended {
			sendClose = false
			return nil, agentErr
		}
		if result == nil {
			continue
		}
		c.frames++
		c.bytes += datapath.FrameCost(f)
		// Returning credit can wait for room in the agent connection's
		// outbound queue. Bound that wait by the call deadline too.
		c.stream.Consumed(cctx, f)
		if err := c.writeResponseError(ctx, cctx); err != nil {
			return nil, err
		}
		return connect.NewResponse(result), nil
	}
}

// writeResponseError reports why a WriteFile call can no longer accept the
// agent's result or return its credit: the caller left, the call deadline
// passed or a newer connection replaced the relay connection, in that order.
//
// The call deadline is compared with the wall clock as well as through
// call.Err. A context deadline ends the context from a timer, so the timer can
// fire after the handler dequeued a result that arrived at or after the
// deadline and call.Err is still nil at that moment. Without the clock check
// the handler would count and consume that late result and answer with
// success after the absolute cutoff. The comparison uses time.Now like the
// request gate, which derives the deadline from the same clock.
func (c *relayCall) writeResponseError(caller, call context.Context) error {
	if err := caller.Err(); err != nil {
		return err
	}
	if deadline, ok := call.Deadline(); call.Err() != nil || (ok && !time.Now().Before(deadline)) {
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("the write did not finish within the call deadline"))
	}
	if c.stream.Replaced() {
		return connect.NewError(connect.CodeUnavailable, relay.ErrReplaced)
	}
	return nil
}
