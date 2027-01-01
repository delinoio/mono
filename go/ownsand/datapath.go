// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// errHandleClosed is returned by a peer-to-peer operation on a handle that
// was closed, and by one whose session setup was still running at Close.
var errHandleClosed = errors.New("ownsand: sandbox handle closed")

// closedHandleError preserves the caller's context error if it has also ended.
func closedHandleError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errHandleClosed
}

// dataPath selects the transport of one sandbox handle: one peer-to-peer
// session shared by all operations, or the relay after an ICE failure or a
// session that could not open.
type dataPath struct {
	s *Sandbox

	// openSlot (capacity 1) serializes session setup. It is a channel and
	// not a mutex, so an operation that waits for the setup of another
	// operation can stop waiting when its own context ends.
	openSlot chan struct{}
	// done is closed by close. It wakes setup waiters and peer exec
	// receivers, and cancels in-flight setup and peer exec resume polling.
	done chan struct{}

	mu     sync.Mutex
	sess   *p2pSession
	relay  bool
	inUse  ownsandv1.DataPathTransport
	closed bool
}

func newDataPath(s *Sandbox) *dataPath {
	return &dataPath{s: s, openSlot: make(chan struct{}, 1), done: make(chan struct{})}
}

// acquireOpen waits for the setup slot. It returns the context error of the
// waiting operation as soon as ctx ends, and errHandleClosed when the handle
// closes first, without waiting for the setup that holds the slot.
func (d *dataPath) acquireOpen(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case d.openSlot <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-d.done:
		return closedHandleError(ctx)
	}
}

func (d *dataPath) releaseOpen() { <-d.openSlot }

// route returns the session to use, or nil for the relay. It opens a new
// session only when an operation needs one, so an idle handle never keeps
// the sandbox active. A closed handle rejects a peer-to-peer operation with
// errHandleClosed before it calls the control plane; the relay-only
// transport never reaches this check.
//
// One setup at a time runs for the handle. An operation that needs a session
// while another operation sets it up waits for that setup, and stops waiting
// (with its own context error) when its context ends; the setup continues
// for the other operations. When the operation that runs the setup ends
// first (its context ended, or the handle closed), the waiting operations
// run the setup again, one at a time.
func (d *dataPath) route(ctx context.Context) (*p2pSession, error) {
	c := d.s.c
	if c.transport == TransportRelay {
		d.setInUse(ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY)
		return nil, nil
	}
	if sess, relay, err := d.lookup(); sess != nil || relay || err != nil {
		return sess, err
	}

	if err := d.acquireOpen(ctx); err != nil {
		return nil, err
	}
	defer d.releaseOpen()
	if sess, relay, err := d.lookup(); sess != nil || relay || err != nil {
		return sess, err
	}

	// Close cancels the setup that is in flight, so a closed handle does not
	// wait for a setup that nobody can use.
	sctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-d.done:
			cancel(errHandleClosed)
		case <-stop:
		}
	}()

	start := time.Now()
	sess, err := openP2PSession(sctx, c, d.s.org, d.s.id)
	if c.p2p.setupDone != nil {
		c.p2p.setupDone(sess, err)
	}
	// Check the handle and the caller before publishing a successful setup.
	d.mu.Lock()
	closed := d.closed
	if err == nil && !closed {
		if callerErr := ctx.Err(); callerErr != nil {
			d.mu.Unlock()
			sess.close()
			return nil, callerErr
		}
		d.sess = sess
		d.inUse = ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER
	}
	d.mu.Unlock()
	if closed {
		if err == nil {
			sess.close()
		}
		return nil, closedHandleError(ctx)
	}
	if err == nil {
		c.logger.DebugContext(ctx, "ownsand data path session opened", "sandbox_id", d.s.id, "session_id", sess.sessionID, "transport", "peer-to-peer", "duration", time.Since(start))
		return sess, nil
	}
	if ctx.Err() == nil && isLocalCredentialError(err) {
		// The token source failed on this machine, before any request left
		// the process. The relay needs the same credential, so the error ends
		// the operation: no AuthorizeRelay call and no change of the handle's
		// transport, and a later operation sets the session up again once
		// the token source recovers. A caller context that ended keeps
		// priority below, as for every other setup step.
		c.logger.DebugContext(ctx, "ownsand data path setup ended by a local credential failure", "sandbox_id", d.s.id)
		return nil, err
	}
	if cerr := callerDeadlineEnded(ctx, err, c.timing.callerDeadlineSkew, d.done); cerr != nil {
		// The caller's context ended first; it stays authoritative and
		// starts no relay recovery.
		return nil, cerr
	}
	if isCleartextProxyError(err) {
		// Relay authorization uses the same default transport and API origin.
		return nil, err
	}
	// Only OpenSession reports the state of the sandbox, so the marker of
	// an OpenSession failure decides the failed_precondition case below. The
	// router returns and logs the original error.
	var openSessionErr *errOpenSessionFailed
	fromOpenSession := errors.As(err, &openSessionErr)
	if fromOpenSession {
		err = openSessionErr.cause
	}
	if IsBillingError(err) {
		// Billing enforcement rejected GetIceServers or OpenSession. The
		// relay is rejected for the same reason, so the error ends the
		// operation instead of a fall back to the relay.
		c.logger.DebugContext(ctx, "ownsand data path rejected by billing", "sandbox_id", d.s.id, "billing_reason", BillingReasonOf(err).String())
		return nil, err
	}
	var openErr *errP2POpen
	if !errors.As(err, &openErr) {
		// OpenSession or GetIceServers failed. An authorization error ends
		// the operations; other errors mean the session cannot open. A
		// canceled status is not an authorization error: a cancellation by
		// the caller was returned above (callerDeadlineEnded), so a canceled
		// status that is left was sent by the control plane and is a setup
		// failure like any other.
		switch connect.CodeOf(err) {
		case connect.CodeUnauthenticated, connect.CodePermissionDenied, connect.CodeNotFound, connect.CodeInvalidArgument:
			return nil, err
		case connect.CodeFailedPrecondition:
			if !fromOpenSession {
				// GetIceServers has no sandbox state, so this is a
				// control plane failure like any other: the handle moves
				// to the relay below.
				break
			}
			// The sandbox is not RUNNING (for example PAUSED, where an
			// AttachExec still works on the relay). Use the relay for this
			// attempt without moving the handle.
			if c.transport == TransportPeerToPeer {
				return nil, err
			}
			select {
			case <-d.done:
				return nil, closedHandleError(ctx)
			default:
			}
			c.logger.DebugContext(ctx, "ownsand data path session not open for this sandbox state; using the relay once", "sandbox_id", d.s.id)
			return nil, nil
		}
	}
	if c.transport == TransportPeerToPeer {
		return nil, err
	}
	// Close can run while the setup error is being classified. Check again
	// under the lock that commits persistent relay fallback.
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, closedHandleError(ctx)
	}
	d.relay = true
	d.inUse = ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY
	d.mu.Unlock()
	c.logger.DebugContext(ctx, "ownsand data path falls back to the relay", "sandbox_id", d.s.id, "code", connect.CodeOf(err).String())
	return nil, nil
}

// callerDeadlineEnded returns the error of the caller's context when the
// caller's deadline ended a setup step, and nil otherwise. Besides the context
// error itself it covers a transport-level failure of the control plane that
// arrives within skew of the caller's deadline while the context still
// reports no error. Connect sends the time left to the caller's deadline as a
// timeout header, so the server can answer deadline_exceeded before the
// caller's own timer fires (more often under CPU load), and a connection that
// is cut at that moment fails the same way. Such a failure is the caller's
// deadline and not a setup failure, so it must not start relay recovery. The
// call then waits for the context to end (at most skew) so that the context
// error is authoritative. Authorization and argument errors keep their own
// handling, and so does a recovery window that ended first while the
// context still reported no error.
//
// closed is an optional signal that the sandbox handle closed (nil never
// fires). When it fires during the wait while the context is still live, the
// call returns errHandleClosed at once instead of waiting for the caller's
// deadline, because nobody can use the result of the operation any more. A
// context that has ended keeps priority and its own error is returned.
func callerDeadlineEnded(ctx context.Context, err error, skew time.Duration, closed <-chan struct{}) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if isLocalCredentialError(err) {
		// Only a request sent to the control plane can carry the caller's deadline.
		return nil
	}
	switch connect.CodeOf(err) {
	case connect.CodeDeadlineExceeded, connect.CodeCanceled, connect.CodeUnavailable, connect.CodeUnknown:
	default:
		return nil
	}
	var openErr *errP2POpen
	if errors.As(err, &openErr) {
		// The setup window, not the caller, ended or failed the setup.
		return nil
	}
	if errors.Is(err, errRecoveryDeadline) {
		// The recovery window ended while the caller's context was still
		// live. The error wraps the last failure of the window, whose
		// status code would otherwise look like a failure that the
		// caller's deadline caused, so a deadline within skew would
		// replace the recovery error.
		return nil
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > skew {
		return nil
	}
	timer := time.NewTimer(skew)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	case <-closed:
		return closedHandleError(ctx)
	}
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	return context.DeadlineExceeded
}

// sessionFailed handles a session that failed during an operation: the
// handle moves to the relay unless the transport is forced.
func (d *dataPath) sessionFailed(sess *p2pSession) {
	sess.close()
	d.mu.Lock()
	fellBack := d.sessionFailedLocked(sess)
	d.mu.Unlock()
	if fellBack {
		d.logSessionFallback()
	}
}

// sessionFailedLocked forgets sess and moves the handle to the relay unless
// the transport is forced. It changes the route only when sess is still the
// installed session: a session that another operation or a lookup already
// replaced or forgot has no say over the route of its replacement. It reports
// whether it moved to the relay. The caller holds d.mu.
func (d *dataPath) sessionFailedLocked(sess *p2pSession) bool {
	if d.sess != sess {
		return false
	}
	d.sess = nil
	if d.s.c.transport == TransportPeerToPeer || d.relay {
		return false
	}
	d.relay = true
	d.inUse = ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY
	return true
}

func (d *dataPath) logSessionFallback() {
	d.s.c.logger.Debug("ownsand data path falls back to the relay after a session failure", "sandbox_id", d.s.id)
}

// sessionEnded forgets a session that the agent ended; the next operation
// opens a new one.
func (d *dataPath) sessionEnded(sess *p2pSession) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sess == sess {
		d.sess = nil
	}
}

// settleDoneSessionLocked applies the terminal cause of the installed
// session sess, which an idle handle observes in lookup because no operation
// passes the error to handleSessionError: a channel failure moves the handle
// to the relay (unless the transport is forced), and a session end, a
// retirement or a close by the caller only forgets the session. The caller
// holds d.mu and has seen sess.done closed, so sess.endErr is final (end
// writes it before it closes done).
func (d *dataPath) settleDoneSessionLocked(sess *p2pSession) (message string, fellBack bool) {
	var failed *errP2PFailed
	if errors.As(sess.endErr, &failed) {
		return "ownsand data path session failed while idle", d.sessionFailedLocked(sess)
	}
	if d.sess == sess {
		d.sess = nil
	}
	return "ownsand data path session ended while idle", false
}

// setInUse records the transport of the operation that is running. A
// transient relay attempt (an operation that used the relay once without
// moving the handle) must not hide a peer session that another operation
// installed meanwhile, so the call is ignored while a live session is
// installed and the handle has not fallen back to the relay for good.
func (d *dataPath) setInUse(t ownsandv1.DataPathTransport) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t == ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY && !d.relay && d.sess != nil && !d.sess.isDone() {
		return
	}
	d.inUse = t
}

// current reports the transport of the handle: the relay after a persistent
// relay fallback, the peer-to-peer transport while a live session is
// installed, and otherwise the transport that the last operation used.
func (d *dataPath) current() ownsandv1.DataPathTransport {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.relay:
		return ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY
	case d.sess != nil && !d.sess.isDone():
		return ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER
	}
	return d.inUse
}

// lookup returns the installed session, or reports that the handle uses the
// relay, or that it is closed. It returns all zero values when a session must
// open.
func (d *dataPath) lookup() (*p2pSession, bool, error) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, false, errHandleClosed
	}
	// A session that ended while no operation used it still carries its
	// terminal cause. Apply it here, under the handle lock and only to the
	// session that is installed now, so that an idle failure moves an
	// automatic handle to the relay exactly as a failure during an operation
	// does, and a routine end leaves direct setup available.
	var idleMessage, idleSessionID string
	var fellBack bool
	if idle := d.sess; idle != nil && idle.isDone() {
		idleSessionID = idle.sessionID
		idleMessage, fellBack = d.settleDoneSessionLocked(idle)
	}
	sess, relay := d.sess, d.relay
	if relay {
		sess = nil
	} else if sess != nil {
		// An installed session carries the next operations, so the handle
		// reports the peer even after a transient relay attempt.
		d.inUse = ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER
	}
	d.mu.Unlock()

	// The caller's logger may read the transport on this handle.
	if idleMessage != "" {
		d.s.c.logger.Debug(idleMessage, "sandbox_id", d.s.id, "session_id", idleSessionID)
	}
	if fellBack {
		d.logSessionFallback()
	}
	return sess, relay, nil
}

// close marks the handle closed, closes the installed session and cancels a
// setup in flight, whose session (if it still opens) is closed instead of
// installed. It is idempotent.
func (d *dataPath) close() {
	d.mu.Lock()
	if !d.closed {
		d.closed = true
		close(d.done)
	}
	sess := d.sess
	d.sess = nil
	d.mu.Unlock()
	if sess != nil {
		sess.close()
	}
}

// handleSessionError reports whether err ended the session (true) and
// updates the handle: a session end, retirement or caller close only forgets
// the session, a failure moves the handle to the relay.
func (d *dataPath) handleSessionError(sess *p2pSession, err error) bool {
	var ended *errSessionEnded
	if errors.As(err, &ended) {
		d.s.c.logger.Debug("ownsand data path session ended", "sandbox_id", d.s.id, "reason", ended.reason.String())
		d.sessionEnded(sess)
		return true
	}
	var retired *errSessionRetired
	if errors.As(err, &retired) {
		d.s.c.logger.Debug("ownsand data path session retired after an interrupted frame", "sandbox_id", d.s.id)
		d.sessionEnded(sess)
		return true
	}
	var closedByCaller *errSessionClosedByCaller
	if errors.As(err, &closedByCaller) {
		// The caller closed the handle, which is not a channel failure: the
		// handle keeps its transport and the operation continues to
		// errHandleClosed at its next route call.
		d.sessionEnded(sess)
		return true
	}
	var failed *errP2PFailed
	if errors.As(err, &failed) {
		d.sessionFailed(sess)
		return true
	}
	return false
}

// isRoutineSessionEnd reports whether err is a session end or a retirement.
// Neither is a transport failure: the agent ended the session (idle, expiry,
// revocation) or the SDK retired it after an interrupted send, and the next
// attempt opens a new session on the same transport.
func isRoutineSessionEnd(err error) bool {
	var ended *errSessionEnded
	var retired *errSessionRetired
	return errors.As(err, &ended) || errors.As(err, &retired)
}

// relayGrant is the relay grant of one operation. The SDK uses a grant only
// for its operation and renews it only between streams, with
// replaces_grant_id, never while a stream of the old grant is open.
type relayGrant struct {
	s      *Sandbox
	kind   ownsandv1.RelayOperationKind
	opID   string
	digest []byte

	grantID string
	// relayOrigin is the canonical relay origin of the grant; empty sends
	// the relay requests to the API origin.
	relayOrigin string
	expiresAt   time.Time // on the monotonic clock, from expires_in at receipt
	idleSince   time.Time // receipt, or the end of the last stream
	stale       bool      // discarded after a failure
}

func newRelayGrant(s *Sandbox, kind ownsandv1.RelayOperationKind, opID string, digest []byte) *relayGrant {
	return &relayGrant{s: s, kind: kind, opID: opID, digest: digest}
}

// ensure makes sure the grant lives at least need longer and that the agent
// cannot have released it as idle. rec is the operation's recovery window
// when the call is part of recovery.
func (g *relayGrant) ensure(ctx context.Context, need time.Duration, rec *recovery) error {
	t := g.s.c.timing
	if g.grantID != "" && !g.stale && time.Until(g.expiresAt) > need && time.Since(g.idleSince) < t.grantIdle {
		return nil
	}
	return g.authorize(ctx, rec)
}

// discard marks the grant for renewal after a failure.
func (g *relayGrant) discard() { g.stale = true }

// streamEnded records the end of a stream of the grant.
func (g *relayGrant) streamEnded() { g.idleSince = time.Now() }

// authorize calls AuthorizeRelay with one authorization_id and retries it
// on unavailable, resource_exhausted (after the retry delay) and transport
// interruptions within the recovery window (or a fresh 60-second window).
// A renewal passes the grant that it replaces.
func (g *relayGrant) authorize(ctx context.Context, rec *recovery) error {
	c := g.s.c
	authID, err := uuidv7.NewString()
	if err != nil {
		return err
	}
	req := &ownsandv1.AuthorizeRelayRequest{
		OrganizationId:  g.s.org,
		SandboxId:       g.s.id,
		OperationKind:   g.kind,
		OperationId:     g.opID,
		RequestDigest:   g.digest,
		AuthorizationId: authID,
	}
	if g.grantID != "" {
		replaces := g.grantID
		req.ReplacesGrantId = &replaces
	}
	// Inside relay recovery the retries share the operation's window;
	// otherwise (startup or a renewal before the next stream) they get their
	// own 60-second window, which starts with the first attempt.
	var window *recovery
	if rec != nil && rec.inRecovery() {
		window = rec
	} else {
		window = newRecovery(c.timing.recoveryWindow)
		window.begin()
	}
	for {
		// Bound each attempt by the time left in the window: a response
		// that stalls on an open connection must not outlive the window,
		// because the default HTTP client has no overall timeout and the
		// stall detector covers only relay server streams. A timer cancels
		// the attempt instead of a context deadline, so Connect does not
		// send the bound as a request timeout and the server cannot answer
		// it first with a deadline_exceeded status, which is terminal.
		left := window.remaining()
		if left <= 0 {
			if err := window.err(); err != nil {
				// Wrap the last failure in the recovery deadline error. The
				// raw failure can be a local transport timeout that wraps
				// context.DeadlineExceeded, which dataPathOperationError
				// would take for a cancellation by the caller.
				return recoveryDeadlineError(err)
			}
			return errAuthorizeDeadline
		}
		actx, cancel := context.WithCancelCause(ctx)
		timer := time.AfterFunc(left, func() { cancel(errAuthorizeDeadline) })
		res, err := c.dataPath.AuthorizeRelay(actx, connect.NewRequest(proto.Clone(req).(*ownsandv1.AuthorizeRelayRequest)))
		timer.Stop()
		// Keep a local credential or proxy policy failure after the timer fires.
		if err != nil && ctx.Err() == nil && errors.Is(context.Cause(actx), errAuthorizeDeadline) &&
			!isLocalCredentialError(err) && !isCleartextProxyError(err) {
			err = errAuthorizeDeadline
		}
		cancel(context.Canceled)
		if err == nil {
			// The RPC can return a decoded success after its attempt timer has
			// canceled the request context, for example while the unary logger
			// handles the response. Do not accept a grant after the caller or
			// authorization window has ended.
			if err := ctx.Err(); err != nil {
				return err
			}
			if window.remaining() <= 0 {
				if err := window.err(); err != nil {
					return recoveryDeadlineError(err)
				}
				return errAuthorizeDeadline
			}
			grantID := res.Msg.GetGrantId()
			if grantID == "" {
				return errMissingRelayGrantID
			}
			relayOrigin, ok := canonicalRelayOrigin(c.origin, res.Msg.GetRelayOrigin())
			if !ok {
				return errInvalidRelayOrigin
			}
			now := time.Now()
			g.grantID = grantID
			g.relayOrigin = relayOrigin
			g.expiresAt = now.Add(res.Msg.GetExpiresIn().AsDuration())
			g.idleSince = now
			g.stale = false
			c.logger.DebugContext(ctx, "ownsand relay grant", "sandbox_id", g.s.id, "operation_id", g.opID, "grant_id", g.grantID, "relay_origin", g.relayOrigin, "renewal", req.ReplacesGrantId != nil)
			return nil
		}
		kind, delay := classify(ctx, err)
		if kind == failTerminal || kind == failDeadline {
			return err
		}
		window.fail(err)
		if berr := window.backoff(ctx, c.timing, delay); berr != nil {
			return berr
		}
	}
}

// canonicalRelayOrigin returns the canonical form of the relay_origin of an
// AuthorizeRelay response, or "" when the value is empty or names the API
// origin itself, which keeps the relay requests on the API client. A
// nonempty value must be an origin with a host and the scheme of api (so
// that an https client never sends its credential over plain HTTP), an
// optional port from 1 to 65535 and at most a single "/" path, without user
// information, query or fragment.
func canonicalRelayOrigin(api *url.URL, v string) (string, bool) {
	if v == "" {
		return "", true
	}
	u, err := url.Parse(v)
	// url.Parse drops an empty fragment and records a bare "?" only as
	// ForceQuery, so check the raw string.
	if err != nil || u.Scheme != api.Scheme || u.User != nil || u.Opaque != "" ||
		strings.ContainsAny(v, "?#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return "", false
	}
	origin, ok := canonicalOrigin(u)
	if !ok {
		return "", false
	}
	if apiOrigin, _ := canonicalOrigin(api); origin == apiOrigin {
		return "", true
	}
	return origin, true
}

// canonicalOrigin returns scheme://host[:port] of u with a lowercase host
// and without the default port of the scheme. The zone of a scoped IPv6
// host keeps its original spelling, because interface names are case
// sensitive, and is escaped as "%25" so that the result parses as a URL.
func canonicalOrigin(u *url.URL) (string, bool) {
	host := u.Hostname()
	if host == "" {
		return "", false
	}
	if strings.Contains(host, ":") {
		addr, zone, scoped := strings.Cut(host, "%")
		host = strings.ToLower(addr)
		if scoped {
			host += "%25" + url.PathEscape(zone)
		}
		host = "[" + host + "]"
	} else {
		host = strings.ToLower(host)
	}
	switch port := u.Port(); {
	case port != "":
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return "", false
		}
		if (u.Scheme != "https" || n != 443) && (u.Scheme != "http" || n != 80) {
			host += ":" + strconv.FormatUint(n, 10)
		}
	case strings.HasSuffix(u.Host, ":"):
		// An empty port ("host:") is not an origin.
		return "", false
	}
	return u.Scheme + "://" + host, true
}

// relayFor returns the RelayService client of the grant's relay origin.
func (c *Client) relayFor(g *relayGrant) ownsandv1connect.RelayServiceClient {
	if g.relayOrigin == "" {
		return c.relay
	}
	c.relayMu.Lock()
	defer c.relayMu.Unlock()
	if rc, ok := c.relayClients[g.relayOrigin]; ok {
		return rc
	}
	if c.relayClients == nil {
		c.relayClients = map[string]ownsandv1connect.RelayServiceClient{}
	}
	rc := ownsandv1connect.NewRelayServiceClient(c.httpClient, g.relayOrigin, c.interceptors)
	c.relayClients[g.relayOrigin] = rc
	return rc
}

// relayRequest wraps msg with the grant header.
func relayRequest[T any](g *relayGrant, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set(RelayGrantHeader, g.grantID)
	return req
}

// stallContext returns a context for one relay server stream that is
// cancelled with errStall when the response body receives no byte for the
// stall timeout. A non-zero cutoff also cancels it with errRecoveryDeadline
// when the cutoff passes before the caller calls disarm, which the operation
// does when the agent accepts the stream or its progress ends the recovery
// window. The timer is armed for the time left until the absolute cutoff at
// the moment of arming, so time spent before this call shortens the wait, and
// a cutoff that has already passed cancels the stream at once. A zero cutoff
// arms no such timer. The timer, not a context
// deadline, cancels the stream, so a blocked Receive and keepalive-only
// traffic obey the budget and Connect sends no request timeout.
func (c *Client) stallContext(ctx context.Context, rec *recovery, cutoff time.Time) (actx context.Context, disarm func(), stop func()) {
	actx, cancel := context.WithCancelCause(ctx)
	a := newActivity()
	a.stall = c.timing.streamStall
	a.onExpire = func() { cancel(errStall) }
	actx = withActivity(actx, a)
	disarm = func() {}
	if !cutoff.IsZero() {
		armed := true // guarded by rec.mu
		timer := time.AfterFunc(max(time.Until(cutoff), 0), func() {
			rec.mu.Lock()
			defer rec.mu.Unlock()
			// Acceptance can pause the clock before this callback runs.
			// Disarm also prevents a stale callback after a later attempt
			// resumes the clock.
			if armed && rec.active && !rec.paused {
				cancel(errRecoveryDeadline)
			}
		})
		disarm = func() {
			if timer == nil {
				return
			}
			rec.mu.Lock()
			armed = false
			rec.mu.Unlock()
			timer.Stop()
			timer = nil
		}
	}
	quit := make(chan struct{})
	go func() {
		tick := max(c.timing.streamStall/20, time.Millisecond)
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-actx.Done():
				return
			case <-t.C:
				if a.idle() >= c.timing.streamStall {
					cancel(errStall)
					return
				}
			}
		}
	}()
	return actx, disarm, func() {
		disarm()
		close(quit)
		cancel(context.Canceled)
	}
}

// lateStallErr reports errStall for a frame that Receive returned after the
// idle timer cancelled the attempt context actx. A response body read that
// was already in progress can still succeed after that cancellation, and the
// SDK must not accept its frame: the attempt counts as a stalled stream, so
// recovery resumes from the last frame the caller accepted. A canceled
// caller context takes precedence and is left to checkStreamFrame.
func lateStallErr(ctx, actx context.Context) error {
	if ctx.Err() == nil && errors.Is(context.Cause(actx), errStall) {
		return errStall
	}
	return nil
}

// relayStreamEndErr returns the error of a relay read attempt whose stream
// stopped delivering events. err is the stream's error and accepted tells
// whether the agent accepted the continuation. A clean end returns io.EOF.
func relayStreamEndErr(ctx, actx context.Context, err error, rec *recovery, accepted bool) error {
	if err != nil {
		return streamErr(actx, err, rec)
	}
	// The idle timer can cancel actx while the body still ends cleanly (the
	// transport can finish a read that was already in progress). Such an end
	// is a stalled stream, not a routine rotation: it must not reset the
	// recovery state or reuse the grant. A canceled caller keeps precedence.
	if err := lateStallErr(ctx, actx); err != nil {
		return err
	}
	if !accepted {
		// A clean end of a continuation that the agent never accepted is a
		// frame like any other: when the recovery window ended before the
		// local timer cancelled the attempt, the end belongs to the window
		// and must not become a new failure. run would turn the EOF into
		// errNotAccepted, and rec.fail would replace the failure that
		// started the recovery with it. The deadline error wraps that first
		// failure. A caller's cancellation also wins here.
		if err := rec.checkStreamFrame(ctx, false); err != nil {
			return err
		}
	}
	return io.EOF
}

// streamErr turns the error of a stream that the SDK cancelled into the
// cause: errStall for a stalled stream, and for a continuation that passed
// its recovery budget before acceptance the deadline error of rec. A status
// decoded at or after the recovery cutoff also maps to the deadline error when
// the timer callback has not cancelled actx yet, so a late status never
// replaces the earlier timely failure with its own code.
func streamErr(actx context.Context, err error, rec *recovery) error {
	if err == nil || isLocalCredentialError(err) {
		return err
	}
	switch cause := context.Cause(actx); {
	case errors.Is(cause, errStall):
		return errStall
	case errors.Is(cause, errRecoveryDeadline):
		return rec.deadlineErr()
	case cause == nil && rec.expired():
		// The attempt was not cancelled, so the caller is still live; only
		// the timer callback is late.
		return rec.deadlineErr()
	}
	return err
}
