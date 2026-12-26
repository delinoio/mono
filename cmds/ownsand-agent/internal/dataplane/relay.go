// SPDX-License-Identifier: FSL-1.1-ALv2

package dataplane

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/agent"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/internal/backoff"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// RelayLimits bound what one relay connection and one grant can hold, so a
// faulty or compromised control plane cannot exhaust device memory with
// one live grant.
type RelayLimits struct {
	// MaxGrants is the per-device grant limit (the control plane's limit).
	MaxGrants int
	// MaxStreamsPerGrant and MaxStreamsPerConnection cap open streams.
	MaxStreamsPerGrant      int
	MaxStreamsPerConnection int
	// StreamReceiveWindow is the receive buffer of each stream. It must lie
	// in [datapath.MinWindowSize, datapath.MaxWindowSize], the range that
	// datapath.NewReceiveWindow accepts; a value outside it (including
	// zero) resolves to the default.
	StreamReceiveWindow int64
	// MaxConnectionCredit caps the receive credit of all streams of a
	// connection.
	MaxConnectionCredit int64
}

// DefaultRelayLimits are the recorded limits.
func DefaultRelayLimits() RelayLimits {
	return RelayLimits{
		MaxGrants:               256,
		MaxStreamsPerGrant:      8,
		MaxStreamsPerConnection: 64,
		StreamReceiveWindow:     datapath.MinWindowSize,
		MaxConnectionCredit:     64 * datapath.MinWindowSize,
	}
}

func (l RelayLimits) withDefaults() RelayLimits {
	d := DefaultRelayLimits()
	if l.MaxGrants <= 0 {
		l.MaxGrants = d.MaxGrants
	}
	if l.MaxStreamsPerGrant <= 0 {
		l.MaxStreamsPerGrant = d.MaxStreamsPerGrant
	}
	if l.MaxStreamsPerConnection <= 0 {
		l.MaxStreamsPerConnection = d.MaxStreamsPerConnection
	}
	if l.StreamReceiveWindow < datapath.MinWindowSize || l.StreamReceiveWindow > datapath.MaxWindowSize {
		l.StreamReceiveWindow = d.StreamReceiveWindow
	}
	if l.MaxConnectionCredit <= 0 {
		l.MaxConnectionCredit = d.MaxConnectionCredit
	}
	return l
}

type grant struct {
	id         string
	sandboxID  string
	kind       ownsandv1.RelayOperationKind
	opID       string
	digest     []byte
	ch         agent.Channel
	received   time.Time
	expiresIn  time.Duration
	deadlineIn time.Duration
	streams    map[*rstream]bool
	idleSince  time.Time
	done       bool
	// opened is true once the dispatcher accepted an exec or attach request
	// (or a file read) under the grant. A stream that was admitted but
	// closed before it carried a request does not set it, so a grant that
	// no request used keeps its idle time.
	opened bool
	// deadline ends the open streams at the stream deadline (see
	// armDeadlineTimerLocked). relay.mu guards it.
	deadline stopper
}

// execGrant reports whether the grant's operation is an exec.
func (g *grant) execGrant() bool {
	return g.kind == ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC || g.kind == ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC
}

// admittable: a new first request frame may be accepted.
func (g *grant) admittable(now time.Time, tolerance time.Duration) bool {
	return now.Before(g.received.Add(g.expiresIn+tolerance)) && now.Before(g.received.Add(g.deadlineIn))
}

// streamDeadline is the instant at which the grant's streams end. It is
// computed from received, which carries a monotonic reading, so a wall-clock
// step never moves it.
func (g *grant) streamDeadline() time.Time { return g.received.Add(g.deadlineIn) }

// deadlineReached reports whether now is at or after the stream deadline.
// Work is refused at the deadline itself, without tolerance.
func (g *grant) deadlineReached(now time.Time) bool { return !now.Before(g.streamDeadline()) }

type rstream struct {
	id      uint64
	g       *grant
	conn    *rconn
	send    *datapath.SendWindow
	recv    *datapath.ReceiveWindow
	ctx     context.Context
	cancel  context.CancelFunc
	started bool
	ended   bool
	// terminalQueued seals admission while the dispatcher returns its outcome.
	terminalQueued bool
}

type rconn struct {
	gen uint64
	out chan *ownsandv1.DataFrame
	// outSpace is closed when the writer frees a slot. relay.mu guards it.
	outSpace chan struct{}
	// pendingEcho holds one connection-level reply while the writer is busy.
	pendingEcho chan struct{}
	ctx         context.Context
	cancel      context.CancelFunc
	// flushDeadline bounds the flush from channel loss; zero uses Timing's default.
	flushDeadline time.Duration
	// flushing records that channel loss claimed the flush. relay.mu guards it.
	flushing bool
	// deadlineArmed records that the flush deadline timer exists, so the
	// closure watcher and channelLost arm it once. relay.mu guards it.
	deadlineArmed bool
	// lastRecv is the monotonic reading (see monotonicNow) of the last byte
	// received, so a wall-clock step never changes when the receive timeout
	// or the echo probe is due.
	lastRecv atomic.Int64
	// lastSend is the monotonic reading of the last successful send, so a
	// wall-clock step never changes when the keepalive is due.
	lastSend atomic.Int64
	// clock replaces monotonicNow for this connection in tests; nil uses
	// monotonicNow.
	clock func() time.Duration
	// probeFailed is set before an unanswered echo probe cancels the
	// connection; only then does the loop dial again without back-off.
	probeFailed atomic.Bool
	// queueFullLogged limits the queue-full cancellation warning to one
	// entry per connection.
	queueFullLogged atomic.Bool
	streams         map[uint64]*rstream
	highest         uint64
	credit          int64
	kinds           map[ownsandv1.DataFrameKind]bool
}

// armFlushDeadline bounds the entire flush from channel loss. HTTP/2 flow
// control can stall the writer while inbound keepalives keep the connection
// open. The timer covers enqueueing terminal frames, reaching the marker and
// closing the request side. It stops when the connection ends.
func (c *rconn) armFlushDeadline(lostAt time.Time) {
	deadline := c.flushDeadline
	if deadline <= 0 {
		deadline = DefaultTiming().FlushDeadline
	}
	timer := time.AfterFunc(time.Until(lostAt.Add(deadline)), c.cancel)
	context.AfterFunc(c.ctx, func() { timer.Stop() })
}

// closeAfterFlush queues the marker that closes the request side after all
// frames already queued. The caller arms cancellation before queuing it.
func (c *rconn) closeAfterFlush() {
	select {
	case c.out <- nil:
	case <-c.ctx.Done():
	}
}

// tryEnqueue offers a frame without waiting and reports whether the
// queue took it. A caller whose frame is optional (a periodic keepalive)
// uses it so it never waits on a writer that only its own cancel can end.
func (c *rconn) tryEnqueue(f *ownsandv1.DataFrame) bool {
	select {
	case c.out <- f:
		return true
	default:
		return false
	}
}

// enqueue queues a frame and waits for a free slot or the end of the
// connection; payload and startup frames use it to keep their order.
func (c *rconn) enqueue(f *ownsandv1.DataFrame) error {
	select {
	case c.out <- f:
		return nil
	case <-c.ctx.Done():
		return errors.New("dataplane: relay connection closed")
	}
}

type relay struct {
	d      *DataPlane
	limits RelayLimits
	client ownsandv1connect.RelayAgentServiceClient

	mu     sync.Mutex
	ch     agent.Channel
	grants map[string]*grant
	// revoked holds the IDs of relay grants that a revocation named. The
	// control plane sends the revocation of a pending grant right after it
	// removes the grant, and the grant message can still be queued or in
	// flight, so the revocation can reach the agent first. grant refuses an
	// ID with a tombstone. relay.mu guards it.
	revoked tombstones
	// clock replaces the system clock in tests; nil uses it.
	clock relayClock
	// connLived and retryWait replace the lifetime measurement of a closed
	// relay connection and the wait before the next dial in tests, so a test
	// controls both and reads the selected delay without waiting for it. They
	// are set before the loop starts and never change; nil uses the system
	// clock and a timer.
	connLived func(openedAt time.Time) time.Duration
	retryWait func(ctx context.Context, d time.Duration) error
	conn      *rconn
	running   bool
	idleFrom  time.Time
	wake      chan struct{}
	// granted wakes the back-off wait of the loop after grant installed a
	// grant while the loop runs.
	granted chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc

	// requestDone is a test hook that the request worker of a stream calls as
	// its last step, after the stream ended. A test fixture sets it before it
	// delivers the request frame and joins the worker through it; the field
	// never changes afterwards. nil, the production value, calls nothing.
	requestDone func()
	// grantRemoved is a test hook that runs right after the critical section
	// that removed a grant and ended its streams released relay.mu. A test
	// sets it before it removes a grant; the field never changes afterwards.
	// nil, the production value, calls nothing.
	grantRemoved func()
}

// outboundDequeued wakes stream senders to recheck admission and capacity.
func (r *relay) outboundDequeued(c *rconn) {
	r.mu.Lock()
	if c.outSpace != nil {
		close(c.outSpace)
		c.outSpace = nil
	}
	r.mu.Unlock()
}

// countingBody reports every block of bytes that arrives on the relay
// connection, also of a frame still in transit.
type countingBody struct {
	io.Reader
	note      func()
	closeBody func() error
	stopClose func() bool
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if n > 0 {
		b.note()
	}
	return n, err
}

func (b *countingBody) Close() error {
	b.stopClose()
	return b.closeBody()
}

// connCtxKey keys the relay connection that issued a request in the
// request context.
type connCtxKey struct{}

// withConn returns ctx bound to the relay connection c. connectOnce passes
// it to Connect, so countingTransport counts the bytes of that request's
// response for c and for no other connection.
func withConn(ctx context.Context, c *rconn) context.Context {
	return context.WithValue(ctx, connCtxKey{}, c)
}

// countingTransport counts the response bytes of a request for the relay
// connection that its context carries (see withConn). The connection is
// bound when the request is issued, not looked up when a read completes: a
// read of a retired response can finish after the loop installed a
// replacement connection (awaitTeardown waits at most teardownGrace for the
// old goroutines), and it must not refresh the replacement's receive clock.
// An unbound request keeps its original response body.
type countingTransport struct {
	base http.RoundTripper
}

func (t countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err == nil && resp.Body != nil {
		ctx := req.Context()
		if c, _ := ctx.Value(connCtxKey{}).(*rconn); c != nil {
			closeBody := sync.OnceValue(resp.Body.Close)
			// Register at acquisition so cleanup also reaches responses that
			// Connect rejects or has yet to publish. AfterFunc runs even if
			// ctx has ended and keeps a blocked close off the relay loop.
			resp.Body = &countingBody{
				Reader:    resp.Body,
				note:      c.noteRecv,
				closeBody: closeBody,
				stopClose: context.AfterFunc(ctx, func() { _ = closeBody() }),
			}
		}
	}
	return resp, err
}

// noteRecv records that bytes of this connection's response arrived.
func (c *rconn) noteRecv() { c.markRecv() }

func newRelay(d *DataPlane) *relay {
	ctx, cancel := context.WithCancel(context.Background())
	r := &relay{d: d, limits: d.opts.Limits.withDefaults(), grants: map[string]*grant{}, wake: make(chan struct{}, 1), granted: make(chan struct{}, 1), ctx: ctx, cancel: cancel}
	if d.opts.HTTP != nil {
		hc := *d.opts.HTTP
		base := hc.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		hc.Transport = countingTransport{base: base}
		r.client = ownsandv1connect.NewRelayAgentServiceClient(&hc, d.opts.APIURL, connect.WithReadMaxBytes(datapath.MaxFrameSize+(64<<10)))
	}
	go r.housekeeping()
	return r
}

func (r *relay) poke() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *relay) channelOpened(ch agent.Channel) {
	r.mu.Lock()
	r.ch = ch
	r.mu.Unlock()
}

// hasLiveGrantLocked reports an admittable grant of the current channel.
func (r *relay) hasLiveGrantLocked(now time.Time) bool {
	for _, g := range r.grants {
		if r.ch != nil && g.ch.Generation() == r.ch.Generation() && g.admittable(now, r.d.timing.AdmissionTolerance) {
			return true
		}
	}
	return false
}

// grant installs a relay grant and makes sure a relay connection runs.
func (r *relay) grant(ch agent.Channel, pg *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck {
	now := r.now()
	logger := r.d.logger.With("grant_id", pg.GetGrantId(), "sandbox_id", pg.GetSandboxId())
	if !uuidv7.Valid(pg.GetGrantId()) || pg.GetOperationKind() == ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_UNSPECIFIED {
		logger.Warn("ignoring a malformed relay grant")
		return nil
	}
	expiresIn := pg.GetExpiresIn().AsDuration()
	deadlineIn := pg.GetStreamDeadlineIn().AsDuration()
	g := &grant{id: pg.GetGrantId(), sandboxID: pg.GetSandboxId(), kind: pg.GetOperationKind(), opID: pg.GetOperationId(),
		digest: pg.GetRequestDigest(), ch: ch, received: now, expiresIn: expiresIn, deadlineIn: deadlineIn,
		streams: map[*rstream]bool{}, idleSince: now}
	ack := &ownsandv1.RelayGrantAck{GrantId: g.id, Result: ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED}
	r.mu.Lock()
	if r.revoked.has(g.id, now) {
		// The revocation arrived before this grant message. Drop the grant
		// without an acknowledgement, like a malformed grant: the control
		// plane removed the pending grant and no longer waits for the ack.
		// The tombstone stays, so a redelivered message is refused too.
		r.mu.Unlock()
		logger.Info("ignoring a relay grant that was revoked before it arrived")
		return nil
	}
	if existing, ok := r.grants[g.id]; ok {
		// A repeated grant message: acknowledge the installed grant.
		_ = existing
		r.mu.Unlock()
		return ack
	}
	var replaced *grant
	var replacedEnded func()
	if old := pg.GetReplacesGrantId(); old != "" {
		if og, ok := r.grants[old]; ok && og.ch.Generation() == ch.Generation() && now.Before(og.received.Add(og.deadlineIn)) {
			replaced = og
			replacedEnded = r.endGrantLocked(og, ownsandv1.SessionEndReason_SESSION_END_REASON_GRANT_REPLACED)
			ack.ReplacedGrantId = old
		}
	}
	if replaced == nil && len(r.grants) >= r.limits.MaxGrants {
		r.mu.Unlock()
		logger.Warn("relay grant rejected at the grant limit", "grants", r.limits.MaxGrants)
		return &ownsandv1.RelayGrantAck{GrantId: g.id, Result: ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_REJECTED_GRANT_LIMIT}
	}
	r.grants[g.id] = g
	r.armDeadlineTimerLocked(g)
	r.ch = ch
	conn := r.conn
	start := !r.running
	r.running = true
	r.mu.Unlock()
	if replaced != nil {
		replacedEnded()
		logger.Info("relay grant replaced its predecessor", "replaced_grant_id", replaced.id)
	}
	logger.Info("relay grant installed", "operation_kind", g.kind.String(), "expires_in_s", int64(expiresIn.Seconds()))
	if start {
		go r.loop(ch)
	} else {
		select {
		case r.granted <- struct{}{}:
		default:
		}
		if conn != nil {
			r.probe(conn)
		}
	}
	r.poke()
	return ack
}

// probe checks a connection that received nothing for ProbeIdle with an
// echo request; without any byte within ProbeTimeout it is treated as lost
// and dialed again at once. The echo is optional and grant calls probe on the
// agent channel receive loop, so the echo never waits on the outbound queue:
// a full queue (a blocked writer) skips the echo and the timeout still runs,
// because a connection that moves no byte in that time is lost anyway.
func (r *relay) probe(c *rconn) {
	if c.sinceRecv() < r.d.timing.ProbeIdle {
		return
	}
	sent := c.monoNow()
	if !c.tryEnqueue(&ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE, Payload: &ownsandv1.DataFrame_RelayKeepalive{RelayKeepalive: &ownsandv1.RelayKeepalive{EchoRequested: true}}}) {
		r.d.logger.Debug("relay echo probe skipped because the outbound queue is full", "generation", c.gen)
	}
	go func() {
		select {
		case <-c.ctx.Done():
		case <-time.After(r.d.timing.ProbeTimeout):
			if !c.receivedSince(sent) {
				r.d.logger.Warn("relay connection did not answer the echo probe; reconnecting")
				c.probeFailed.Store(true)
				c.cancel()
			}
		}
	}()
}

// loop keeps one relay connection while the current channel has a live
// grant. It follows r.ch: a grant of a new channel that arrives while the
// loop still serves the previous channel does not start a second loop, so
// this loop dials for the new channel next, without the rest of a back-off
// wait of the previous channel. The decision to stop and the reset of
// r.running happen under one lock, so a grant that arrives meanwhile starts
// a new loop.
func (r *relay) loop(ch agent.Channel) {
	b := backoff.Backoff{Min: 200 * time.Millisecond, Max: r.d.timing.ReconnectMax}
	for {
		r.mu.Lock()
		cur := r.ch
		closed := cur == nil
		if !closed {
			select {
			case <-cur.Done():
				closed = true
			case <-r.ctx.Done():
				closed = true
			default:
			}
		}
		if closed || !r.hasLiveGrantLocked(time.Now()) {
			r.running = false
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
		if cur != ch {
			r.d.logger.Info("relay connection follows the new agent channel", "generation", cur.Generation())
			ch = cur
			b.Reset()
		}
		var openedAt time.Time
		probeLost, err := r.connectOnce(ch, &openedAt)
		// A connection that stayed open for ReconnectReset was healthy, so
		// the failures before it say nothing about the next dial: the
		// back-off starts again at its first step. A failure before the
		// connection opened (the credential request, a dropped credential)
		// has no open time and keeps the back-off.
		var lived time.Duration
		if !openedAt.IsZero() {
			lived = r.connectionLived(openedAt)
			if lived >= r.d.timing.ReconnectReset {
				b.Reset()
			}
		}
		switch {
		case errors.Is(err, errIdle), errors.Is(err, errChannelChanged), errors.Is(err, errNoLiveGrant):
			continue
		case err != nil && !probeLost:
			delay := b.Next()
			r.d.logger.Warn("relay connection ended", "error", err,
				"open_ms", lived.Milliseconds(), "retry_in_ms", delay.Milliseconds())
			if r.waitBeforeRetry(ch, delay) != nil {
				r.mu.Lock()
				r.running = false
				r.mu.Unlock()
				return
			}
		case probeLost:
			r.d.logger.Warn("relay connection lost; dialing again", "error", err, "open_ms", lived.Milliseconds())
			b.Reset()
		}
	}
}

// connectionLived returns how long the connection that opened at openedAt
// stayed open.
func (r *relay) connectionLived(openedAt time.Time) time.Duration {
	if r.connLived != nil {
		return r.connLived(openedAt)
	}
	return time.Since(openedAt)
}

// waitBeforeRetry waits d before the next dial for channel ch. The delay
// belongs to the failures of ch, so the wait also ends as soon as another
// channel is current and has a live grant. It returns an error only when the
// relay closes.
func (r *relay) waitBeforeRetry(ch agent.Channel, d time.Duration) error {
	waitCtx, cancel := context.WithCancel(r.ctx)
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		// The check runs before the first receive, so a grant that arrived
		// before this wait started also ends it.
		for !r.replaced(ch) {
			select {
			case <-r.granted:
			case <-waitCtx.Done():
				return
			}
		}
		r.d.logger.Info("relay back-off wait ended for a new agent channel",
			"previous_generation", ch.Generation(), "skipped_retry_in_ms", d.Milliseconds())
		cancel()
	}()
	wait := backoff.Sleep
	if r.retryWait != nil {
		wait = r.retryWait
	}
	// The only error of a wait is its ended context, which r.ctx tells apart
	// from the end for a new channel.
	_ = wait(waitCtx, d)
	cancel()
	<-watchDone
	return r.ctx.Err()
}

// replaced reports whether a channel other than ch is current and has a live
// grant.
func (r *relay) replaced(ch agent.Channel) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ch != ch && r.hasLiveGrantLocked(time.Now())
}

var (
	errIdle           = errors.New("dataplane: relay connection idle")
	errChannelChanged = errors.New("dataplane: agent channel changed before the relay connection opened")
	errNoLiveGrant    = errors.New("dataplane: no live grant remains after the relay credential was issued")
)

// channelDone reports whether the agent channel closed.
func channelDone(ch agent.Channel) bool {
	select {
	case <-ch.Done():
		return true
	default:
		return false
	}
}

// acquireCredential gets a device session credential for a relay
// connection of channel ch. The request is bound to the channel: when the
// channel closes while the request is pending, the request context is
// canceled and errChannelChanged is returned, so the loop does not wait for
// a response that no connection may use and can dial for the next channel
// at once. Any other failure is returned as is and keeps the back-off. The
// cancellation covers only the credential request; an established
// connection ends through channelLost, which flushes its session-end
// frames first.
func (r *relay) acquireCredential(ch agent.Channel) (string, error) {
	authCtx, cancel := context.WithCancel(r.ctx)
	watchDone := make(chan struct{})
	defer func() {
		// Stop the watcher before returning so it never outlives the call.
		cancel()
		<-watchDone
	}()
	go func() {
		defer close(watchDone)
		select {
		case <-ch.Done():
			cancel()
		case <-authCtx.Done():
		}
	}()
	cred, err := r.d.opts.Auth.NewDeviceSession(authCtx)
	if err != nil && channelDone(ch) && r.ctx.Err() == nil {
		r.d.logger.Info("relay credential request canceled by agent channel loss",
			"generation", ch.Generation(), "outcome", "canceled_by_channel_loss")
		return "", errChannelChanged
	}
	return cred, err
}

// connectOnce runs one relay connection until it ends. It reports whether
// the echo probe ended it, and it stores in *openedAt the instant at which
// it installed the connection (it leaves it zero when the connection never
// opened), so the loop can tell how long the connection lived.
func (r *relay) connectOnce(ch agent.Channel, openedAt *time.Time) (bool, error) {
	if r.client == nil {
		return false, errors.New("dataplane: no relay client")
	}
	cred, err := r.acquireCredential(ch)
	if err != nil {
		return false, err
	}
	// The connection ends through channelLost, which first queues the
	// session-end frames of every stream and then closes the connection
	// after they were sent.
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	c := &rconn{gen: ch.Generation(), out: make(chan *ownsandv1.DataFrame, 256), pendingEcho: make(chan struct{}, 1),
		ctx: ctx, cancel: cancel, flushDeadline: r.d.timing.FlushDeadline,
		streams: map[uint64]*rstream{}, kinds: map[ownsandv1.DataFrameKind]bool{}}
	c.markRecv()
	c.markSent()
	// The channel can change while the credential is fetched. A
	// connection of a replaced or closed channel would serve no grant, and
	// channelLost closes only the installed connection, so the loop
	// dials again for the current channel instead. A credential that
	// arrived after the channel closed is dropped without a dial.
	r.mu.Lock()
	if r.ch != ch || channelDone(ch) {
		r.mu.Unlock()
		r.d.logger.Info("relay credential dropped: its agent channel is no longer current",
			"generation", ch.Generation(), "outcome", "stale_credential_dropped")
		return false, errChannelChanged
	}
	// A grant that was live before the credential request can be revoked or
	// expire meanwhile. Dialing without one would open a connection that
	// serves nothing, so the loop decides again: it stops when no grant
	// remains or dials when a new one arrived.
	if !r.hasLiveGrantLocked(time.Now()) {
		r.mu.Unlock()
		r.d.logger.Info("relay credential dropped: no live grant remains",
			"generation", ch.Generation(), "outcome", "no_live_grant_dropped")
		return false, errNoLiveGrant
	}
	r.conn = c
	r.idleFrom = time.Now()
	*openedAt = r.idleFrom
	r.mu.Unlock()
	defer r.connClosed(c)
	go r.watchChannelClosure(c, ch)
	stream := r.client.Connect(withConn(ctx, c))
	cpclient.SetBearer(stream.RequestHeader(), cred)
	guestclient.CloseOnDone(ctx, stream)

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for {
			var f *ownsandv1.DataFrame
			select {
			case <-ctx.Done():
				return
			case <-c.pendingEcho:
				f = keepaliveFrame(false)
			case f = <-c.out:
				r.outboundDequeued(c)
				if f == nil {
					// The flush marker of closeAfterFlush: end the request
					// side so the queued frames reach the control plane
					// before the stream is canceled.
					_ = stream.CloseRequest()
					time.AfterFunc(2*time.Second, cancel)
					return
				}
			}
			if err := stream.Send(&ownsandv1.ConnectRequest{Frame: f}); err != nil {
				cancel()
				return
			}
			c.markSent()
		}
	}()
	// The request headers go out with an initial keepalive at once, then
	// the supported frame kinds.
	c.enqueue(keepaliveFrame(false))
	c.enqueue(&ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_SUPPORTED_FRAME_KINDS,
		Payload: &ownsandv1.DataFrame_SupportedFrameKinds{SupportedFrameKinds: &ownsandv1.SupportedFrameKinds{Kinds: datapath.AllKinds()}}})
	r.d.logger.Info("relay connection open", "transport", ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY.String())

	recvErr := make(chan error, 1)
	go func() {
		for {
			resp, err := stream.Receive()
			if err != nil {
				recvErr <- err
				return
			}
			c.markRecv()
			if f := resp.GetFrame(); f != nil {
				r.onFrame(c, f)
			}
		}
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case err := <-recvErr:
			// This cancel only cleans up, so it does not count as a probe
			// loss: an ordinary connection error keeps the back-off.
			cancel()
			<-writerDone
			return c.probeFailed.Load() && r.ctx.Err() == nil, err
		case <-ctx.Done():
			awaitTeardown(writerDone, recvErr)
			return c.probeFailed.Load() && r.ctx.Err() == nil, errors.New("dataplane: relay connection canceled")
		case <-tick.C:
			now := time.Now()
			if r.watchdogTick(c) {
				cancel()
				awaitTeardown(writerDone, recvErr)
				return true, errors.New("dataplane: relay connection received nothing within the receive timeout")
			}
			r.mu.Lock()
			if r.hasLiveGrantLocked(now) || len(c.streams) > 0 {
				r.idleFrom = now
			}
			idle := now.Sub(r.idleFrom) >= r.d.timing.ConnectionIdle
			r.mu.Unlock()
			if idle {
				cancel()
				awaitTeardown(writerDone, recvErr)
				r.d.logger.Info("relay connection closed after its idle time")
				return false, errIdle
			}
		}
	}
}

// teardownGrace bounds how long a canceled relay connection waits for its
// writer and receive goroutines to end.
//
// Workaround: when the writer is blocked by HTTP/2 flow control, net/http
// does not abort the stream on context cancellation while the request body
// is still open, so the receive goroutine stays in its read until the
// transport itself fails. Without a bound, the loop would wait on that
// goroutine and never dial again, which defeats the receive timeout. The
// receive goroutine reports into a buffered channel, so it ends alone
// when the transport fails. Remove the bound when net/http aborts such a
// stream on context cancellation.
const teardownGrace = 2 * time.Second

// awaitTeardown waits for the writer and receive goroutines of a canceled
// relay connection, for at most teardownGrace.
func awaitTeardown(writerDone <-chan struct{}, recvErr <-chan error) {
	timer := time.NewTimer(teardownGrace)
	defer timer.Stop()
	for writerDone != nil || recvErr != nil {
		select {
		case <-writerDone:
			writerDone = nil
		case <-recvErr:
			recvErr = nil
		case <-timer.C:
			return
		}
	}
}

// watchdogTick runs the periodic checks of one relay connection and
// reports whether the receive timeout expired. It checks the receive
// timeout first and never waits on the outbound queue: when a blocked
// writer keeps the queue full, only this watchdog can cancel the
// connection, so a blocking keepalive enqueue would deadlock it. A
// periodic keepalive that finds no free slot is skipped, because the
// queued frames already show the connection is in use and the next tick
// offers it again. The receive timeout counts monotonic time since the
// last received byte and the keepalive interval counts monotonic time since
// the last successful send, so a wall-clock step changes neither.
func (r *relay) watchdogTick(c *rconn) bool {
	if c.sinceRecv() >= r.d.timing.ReceiveTimeout {
		return true
	}
	if c.sinceSend() >= r.d.timing.KeepaliveInterval {
		if !c.tryEnqueue(keepaliveFrame(false)) {
			r.d.logger.Debug("relay keepalive skipped because the outbound queue is full")
		}
	}
	return false
}

// monotonicBase anchors monotonicNow. time.Now carries a monotonic reading,
// and time.Since uses it, so the result ignores wall-clock steps.
var monotonicBase = time.Now()

// monotonicNow returns the monotonic time elapsed since the process
// anchored monotonicBase.
func monotonicNow() time.Duration { return time.Since(monotonicBase) }

func (c *rconn) monoNow() time.Duration {
	if c.clock != nil {
		return c.clock()
	}
	return monotonicNow()
}

// markSent records a successful send on the monotonic clock.
func (c *rconn) markSent() { c.lastSend.Store(int64(c.monoNow())) }

// markRecv records that bytes arrived on the monotonic clock. Bytes of an
// incomplete frame count too, because the receive timeout measures liveness
// of the connection, not completed frames.
func (c *rconn) markRecv() { c.lastRecv.Store(int64(c.monoNow())) }

// sinceRecv returns the monotonic time since the last received byte.
func (c *rconn) sinceRecv() time.Duration { return c.monoNow() - time.Duration(c.lastRecv.Load()) }

// receivedSince reports whether a byte arrived at or after the monotonic
// reading mark.
func (c *rconn) receivedSince(mark time.Duration) bool {
	return time.Duration(c.lastRecv.Load()) >= mark
}

// sinceSend returns the monotonic time since the last successful send.
func (c *rconn) sinceSend() time.Duration { return c.monoNow() - time.Duration(c.lastSend.Load()) }

func keepaliveFrame(echo bool) *ownsandv1.DataFrame {
	return &ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE,
		Payload: &ownsandv1.DataFrame_RelayKeepalive{RelayKeepalive: &ownsandv1.RelayKeepalive{EchoRequested: echo}}}
}

// connClosed ends every stream of a closed connection, as for a relay
// stream close frame; exec and file operations keep their own retention.
func (r *relay) connClosed(c *rconn) {
	r.mu.Lock()
	if r.conn == c {
		r.conn = nil
	}
	streams := make([]*rstream, 0, len(c.streams))
	for _, st := range c.streams {
		streams = append(streams, st)
	}
	r.mu.Unlock()
	for _, st := range streams {
		r.finishStream(st, nil, nil)
	}
}
