// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/pion/webrtc/v4"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// DataChannelLabel is the label of the one data channel of a session.
const DataChannelLabel = "ownsand-data"

// p2pConfig holds peer-to-peer settings. Tests restrict ICE to loopback.
type p2pConfig struct {
	settingEngine func() *webrtc.SettingEngine
	// gateDataChannelOpen lets tests delay delivery of the open notification
	// before the final setup wait.
	gateDataChannelOpen func(context.Context, *webrtc.PeerConnection, <-chan struct{}) <-chan struct{}
	// setupDone lets tests close the handle or end the caller context after
	// a session setup ends and before the handle can install the session. It
	// receives the setup result, so a test can check that the setup produced
	// a live session before it triggers the shutdown event.
	setupDone func(sess *p2pSession, err error)
	// now replaces time.Now for the setup deadline check. Tests advance it
	// past the setup window to model a timer callback that has not run yet.
	now func() time.Time
}

// clock returns the current time, using the test override when set. The
// default time.Now carries a monotonic reading, so the elapsed time is immune
// to wall clock changes.
func (p *p2pConfig) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// errSessionEnded reports a session end frame: the agent ended the session
// (idle, expiry, revocation or agent channel loss). It is not a failure;
// the SDK opens a new session for the open operations.
type errSessionEnded struct {
	reason ownsandv1.SessionEndReason
}

func (e *errSessionEnded) Error() string {
	return fmt.Sprintf("ownsand: data path session ended (%s)", e.reason)
}

// errSessionRetired reports a session that the SDK itself ended because a
// send was interrupted (for example by a cancelled context) after some
// fragments of a frame were already written. The peer would read the next
// frame's bytes as the missing tail of the torn frame, so the session cannot
// carry another frame. Like errSessionEnded it is not a transport failure:
// the handle stays on peer-to-peer and opens a new session, and concurrent
// streams of the retired session continue on it.
type errSessionRetired struct{}

func (e *errSessionRetired) Error() string {
	return "ownsand: data path session retired after an interrupted frame"
}

// errSessionClosedByCaller reports a session that the SDK closed because the
// caller closed or deleted the handle. It is not a channel failure, so the
// handle neither moves to the relay nor logs a fall back; every later
// operation on the closed handle ends with errHandleClosed.
type errSessionClosedByCaller struct{}

func (e *errSessionClosedByCaller) Error() string {
	return "ownsand: data path session closed by the caller"
}

// errP2PFailed reports a data channel that closed without a session-end
// frame, an ICE failure or an invalid byte stream. The handle moves to the
// relay.
type errP2PFailed struct {
	cause error
}

func (e *errP2PFailed) Error() string {
	return "ownsand: peer-to-peer data channel failed: " + e.cause.Error()
}

func (e *errP2PFailed) Unwrap() error { return e.cause }

// errP2POpen reports that a new session could not open (ICE, DTLS or the
// 10-second open timeout).
type errP2POpen struct {
	cause error
}

func (e *errP2POpen) Error() string {
	return "ownsand: peer-to-peer data channel did not open: " + e.cause.Error()
}

func (e *errP2POpen) Unwrap() error { return e.cause }

// errOpenSessionFailed marks an error that the OpenSession call returned, so
// the router can tell it from the error of GetIceServers: only OpenSession
// reports the state of the sandbox (failed_precondition for a sandbox that is
// not RUNNING), while GetIceServers has no sandbox state. The wrapper is
// internal: route unwraps it before it returns or logs an error, so callers
// and errors.As see the original connect error.
type errOpenSessionFailed struct {
	cause error
}

func (e *errOpenSessionFailed) Error() string { return e.cause.Error() }

func (e *errOpenSessionFailed) Unwrap() error { return e.cause }

// p2pSession is one OpenSession session: one ordered, reliable data channel
// that carries the concurrent streams of a sandbox handle.
type p2pSession struct {
	sandboxID string
	sessionID string
	pc        *webrtc.PeerConnection
	dc        *webrtc.DataChannel

	// sendTurn is the send turn: a semaphore of capacity 1 (a token in the
	// channel means a sender holds the turn). It is a channel and not a
	// sync.Mutex so that a sender that waits for the turn also observes its
	// context and the end of the session.
	sendTurn chan struct{}
	lowWater chan struct{}
	// bufferedAmount reports the bytes queued on the data channel. It is a
	// field only so that tests can hold a send at a chosen fragment, which
	// a real data channel on loopback cannot do deterministically.
	bufferedAmount func() uint64

	queueTimeout time.Duration

	mu      sync.Mutex
	streams map[uint64]*p2pStream
	nextID  uint64
	dec     *datapath.Decoder

	done    chan struct{}
	endOnce sync.Once
	endErr  error
}

// maxBufferedAmount bounds the bytes queued on the data channel before the
// sender waits, so a large write applies back-pressure to the caller.
const maxBufferedAmount = 4 << 20

// errSetupTimeout is the cancel cause of a session setup that used the whole
// setup window.
var errSetupTimeout = errors.New("peer-to-peer session setup did not finish within the setup window")

// openP2PSession sets up one session. The setup window (timing.p2pOpenTimeout)
// starts with the call and covers GetIceServers, ICE gathering, OpenSession and
// the wait for the data channel to open. A setup that uses the whole window
// normally ends with *errP2POpen, so automatic routing uses the relay. A
// local credential failure keeps its cause. When ctx ends first, the router
// returns ctx.Err() without recovery.
func openP2PSession(ctx context.Context, c *Client, org, sandboxID string) (*p2pSession, error) {
	start := c.p2p.clock()
	sctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	timer := time.AfterFunc(c.timing.p2pOpenTimeout, func() { cancel(errSetupTimeout) })
	defer timer.Stop()
	// expired reports an error of a step that the setup window cut short, as
	// a setup failure that is not a caller cancellation.
	expired := func(err error) error {
		if isLocalCredentialError(err) {
			return err
		}
		if ctx.Err() == nil && errors.Is(context.Cause(sctx), errSetupTimeout) {
			return &errP2POpen{cause: errSetupTimeout}
		}
		return err
	}

	iceRes, err := c.dataPath.GetIceServers(sctx, connect.NewRequest(&ownsandv1.GetIceServersRequest{OrganizationId: org}))
	if err != nil {
		return nil, expired(err)
	}
	var servers []webrtc.ICEServer
	for _, s := range iceRes.Msg.GetIceServers() {
		servers = append(servers, webrtc.ICEServer{URLs: s.GetUrls()})
	}
	se := &webrtc.SettingEngine{}
	if c.p2p.settingEngine != nil {
		se = c.p2p.settingEngine()
	}
	// By default pion closes the connection in its own goroutine when the agent
	// closes its end. It then reports the closed state while the data channel
	// reader can still hold a received session-end frame, and the session would
	// end as a channel failure. The reader reports the close of the channel
	// only after it delivered every received message, so end the session there.
	se.DisableCloseByDTLS(true)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(*se))
	pc, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: servers})
	if err != nil {
		return nil, &errP2POpen{cause: err}
	}
	// PeerConnection.Close waits for the gathering goroutines of pion, which
	// can run until their STUN or TURN requests time out, so a setup that
	// ends early closes the connection in the background.
	closePC := func() { go func() { _ = pc.Close() }() }
	ordered := true
	dc, err := pc.CreateDataChannel(DataChannelLabel, &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		closePC()
		return nil, &errP2POpen{cause: err}
	}
	s := &p2pSession{
		sandboxID: sandboxID,
		pc:        pc,
		dc:        dc,
		streams:   map[uint64]*p2pStream{},
		dec:       datapath.NewDecoder(),
		done:      make(chan struct{}),
		sendTurn:  make(chan struct{}, 1),
		lowWater:  make(chan struct{}, 1),

		bufferedAmount: dc.BufferedAmount,
		queueTimeout:   c.timing.streamQueueTimeout,
	}
	opened := make(chan struct{})
	var openOnce sync.Once
	dc.OnOpen(func() { openOnce.Do(func() { close(opened) }) })
	dc.OnMessage(s.onMessage)
	dc.OnClose(func() { s.end(&errP2PFailed{cause: errors.New("data channel closed without a session-end frame")}) })
	dc.SetBufferedAmountLowThreshold(maxBufferedAmount / 4)
	dc.OnBufferedAmountLow(func() {
		select {
		case s.lowWater <- struct{}{}:
		default:
		}
	})
	pc.OnConnectionStateChange(s.onConnectionState)

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		closePC()
		return nil, &errP2POpen{cause: err}
	}
	// Non-trickle signaling: gather every candidate before the offer leaves.
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		closePC()
		return nil, &errP2POpen{cause: err}
	}
	select {
	case <-gathered:
	case <-sctx.Done():
		closePC()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, expired(context.Cause(sctx))
	}
	res, err := c.dataPath.OpenSession(sctx, connect.NewRequest(&ownsandv1.OpenSessionRequest{
		OrganizationId: org,
		SandboxId:      sandboxID,
		SdpOffer:       pc.LocalDescription().SDP,
	}))
	if err != nil {
		closePC()
		err = expired(err)
		var openErr *errP2POpen
		if errors.As(err, &openErr) {
			// The setup window ended the call: a setup failure and not an
			// answer of OpenSession.
			return nil, err
		}
		return nil, &errOpenSessionFailed{cause: err}
	}
	s.sessionID = res.Msg.GetSessionId()
	// pion verifies the DTLS fingerprint of the answer, which arrived over
	// the authenticated control plane connection.
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: res.Msg.GetSdpAnswer()}); err != nil {
		closePC()
		return nil, &errP2POpen{cause: err}
	}
	var openSignal <-chan struct{} = opened
	if c.p2p.gateDataChannelOpen != nil {
		openSignal = c.p2p.gateDataChannelOpen(sctx, pc, opened)
	}
	select {
	case <-openSignal:
		// The open signal and setup cancellation can both be ready.
		if sctx.Err() == nil {
			// The timer callback can run late. A channel that opened after
			// the setup window is a setup timeout even when the callback has
			// not canceled sctx yet. A caller cancellation is checked first.
			if ctx.Err() == nil && c.p2p.clock().Sub(start) >= c.timing.p2pOpenTimeout {
				closePC()
				return nil, &errP2POpen{cause: errSetupTimeout}
			}
			return s, nil
		}
	case <-s.done:
		closePC()
		return nil, &errP2POpen{cause: s.endErr}
	case <-sctx.Done():
	}
	closePC()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, expired(context.Cause(sctx))
}

// onConnectionState ends the session as a channel failure when the peer
// connection fails or closes. Other states leave the session running.
func (s *p2pSession) onConnectionState(st webrtc.PeerConnectionState) {
	if st == webrtc.PeerConnectionStateFailed || st == webrtc.PeerConnectionStateClosed {
		s.end(&errP2PFailed{cause: fmt.Errorf("peer connection %s", st)})
	}
}

// end ends the session once with err and closes the peer connection.
func (s *p2pSession) end(err error) {
	s.endOnce.Do(func() {
		s.endErr = err
		close(s.done)
		go func() { _ = s.pc.Close() }()
	})
}

func (s *p2pSession) isDone() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *p2pSession) close() {
	s.end(&errSessionClosedByCaller{})
}

// errP2PTextMessage is the fixed diagnostic for a text data channel message.
// It carries no payload contents.
var errP2PTextMessage = errors.New("received a text data channel message; the byte stream carries binary messages only")

func (s *p2pSession) onMessage(msg webrtc.DataChannelMessage) {
	// The frame byte stream uses binary messages only. A text message,
	// including an empty one, is a peer failure and never reaches the
	// decoder.
	if msg.IsString {
		s.end(&errP2PFailed{cause: errP2PTextMessage})
		return
	}
	s.mu.Lock()
	frames, err := s.dec.Push(msg.Data)
	s.mu.Unlock()
	for _, f := range frames {
		s.dispatch(f)
	}
	if err != nil {
		// The decoder stays failed; the receiver closes the data channel.
		s.end(&errP2PFailed{cause: err})
	}
}

func (s *p2pSession) dispatch(f *ownsandv1.DataFrame) {
	s.mu.Lock()
	st := s.streams[f.GetStreamId()]
	s.mu.Unlock()
	if err := datapath.ValidateFrame(f); err != nil {
		// Unknown kinds of a newer schema on stream 0 are ignored, and so is
		// a malformed frame on stream 0 or on a stream that is not open
		// (stream 0 has no p2pStream). Any other invalid frame fails only
		// its stream, so the operation ends with the error instead of
		// waiting for a frame that it can use.
		if st != nil {
			st.fail(&errInvalidFrame{cause: err})
		}
		return
	}
	// A valid session-end frame retires the session only after validation,
	// so a malformed one is handled like any other invalid frame.
	if f.GetKind() == ownsandv1.DataFrameKind_DATA_FRAME_KIND_SESSION_END {
		s.end(&errSessionEnded{reason: f.GetSessionEnd().GetReason()})
		return
	}
	if st == nil {
		return
	}
	select {
	case <-st.failed:
		// A failed stream receives no more frames.
		return
	default:
	}
	select {
	case st.ch <- f:
		return
	default:
	}
	// The queue is full. The data channel is ordered and this callback
	// serves every stream, so it waits only a bounded time for the
	// stream's consumer: a consumer that stays blocked (for example an exec
	// OnEvent callback that waits for another operation on the same
	// handle) would otherwise stop the responses of every other stream. The
	// failed stream's operation continues from its delivered offsets.
	timer := time.NewTimer(s.queueTimeout)
	defer timer.Stop()
	select {
	case st.ch <- f:
	case <-st.closed:
	case <-s.done:
	case <-timer.C:
		st.fail(errStreamOverrun)
	}
}

// errStreamOverrun reports a stream whose consumer did not take its queued
// frames within the stream queue timeout. It is a transport interruption:
// the operation continues on a new stream from its delivered offsets.
var errStreamOverrun = errors.New("ownsand: the peer-to-peer stream failed because its reader fell behind")

// acquireSendTurn waits for the send turn. A request whose context is done
// (or whose session ended) while it waits returns that error without a write,
// so it neither blocks behind a stalled sender nor changes the session state.
func (s *p2pSession) acquireSendTurn(ctx context.Context) error {
	// Check first: select picks at random among ready cases, and a request
	// that is already done must not take a free turn. A session end wins over
	// the context, as it does after the turn is taken.
	if s.isDone() {
		return s.endErr
	}
	if err := contextEnded(ctx); err != nil {
		return err
	}
	select {
	case s.sendTurn <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
		return s.endErr
	}
}

func (s *p2pSession) releaseSendTurn() { <-s.sendTurn }

// contextEnded returns the error of a context that is done, or
// context.DeadlineExceeded for a context whose deadline has passed while the
// timer that would cancel it has yet to run, so ctx.Err is still nil. A relay
// stream must not apply an event that it received in that state. A peer
// request in that state must not start a frame: the timer cancels the context
// a moment later anyway, and a first message written in between would leave a
// torn frame that only a retirement of the session could undo. A context that
// is already done reports its own error, which takes priority.
func contextEnded(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

// send writes one frame as data channel messages of at most 16 KiB.
//
// The frame is a varint length prefix and a body split over the messages, so
// an interruption after the first message leaves a torn frame on the ordered
// channel and the peer would take the next frame's bytes as its tail. Such an
// interruption retires the session (errSessionRetired); an interruption before
// the first message leaves the session reusable.
func (s *p2pSession) send(ctx context.Context, f *ownsandv1.DataFrame) error {
	msgs, err := datapath.EncodeMessages(f)
	if err != nil {
		return err
	}
	if err := s.acquireSendTurn(ctx); err != nil {
		return err
	}
	defer s.releaseSendTurn()
	for i, m := range msgs {
		for s.bufferedAmount() > maxBufferedAmount {
			select {
			case <-s.lowWater:
			case <-time.After(50 * time.Millisecond):
			case <-s.done:
				return s.endErr
			case <-ctx.Done():
				if i > 0 {
					s.end(&errSessionRetired{})
				}
				return ctx.Err()
			}
		}
		if s.isDone() {
			return s.endErr
		}
		// A request whose context is already done must not start a frame: once
		// the first message is written, only retirement can undo it. After the
		// first message, a frame that is not blocked by the buffer completes.
		if i == 0 {
			if err := contextEnded(ctx); err != nil {
				return err
			}
		}
		if err := s.dc.Send(m); err != nil {
			s.end(&errP2PFailed{cause: err})
			return s.endErr
		}
	}
	return nil
}

// errInvalidFrame reports a frame that the agent sent on a stream and that
// does not follow the framing rules (for example a kind of a newer schema).
// It ends the operation: a new attempt would receive the same frame.
type errInvalidFrame struct {
	cause error
}

func (e *errInvalidFrame) Error() string {
	return "ownsand: invalid frame on the peer-to-peer data channel: " + e.cause.Error()
}

func (e *errInvalidFrame) Unwrap() error { return e.cause }

// p2pStream is one request stream on a session.
type p2pStream struct {
	s      *p2pSession
	id     uint64
	ch     chan *ownsandv1.DataFrame
	closed chan struct{}
	once   sync.Once

	// failed is closed when the receiver fails the stream with failErr.
	// Frames queued before the failure are still delivered first.
	failed   chan struct{}
	failOnce sync.Once
	failErr  error

	// afterQueueOpenCheck lets tests run after queuedWriteResult observes an
	// open handle and before it dequeues a frame, so a test can close the
	// handle and queue a result in the same step. Remove it when a
	// receive-level seam can trigger the same race.
	afterQueueOpenCheck func()
}

// fail ends the stream with err for its receiver. Only the receive
// callback calls it, so no frame is queued after the failure.
func (st *p2pStream) fail(err error) {
	st.failOnce.Do(func() {
		st.failErr = err
		close(st.failed)
	})
}

// openStream allocates a new stream_id and sends the request payload.
func (s *p2pSession) openStream(ctx context.Context, payload proto.Message) (*p2pStream, error) {
	s.mu.Lock()
	s.nextID++
	st := &p2pStream{s: s, id: s.nextID, ch: make(chan *ownsandv1.DataFrame, 64), closed: make(chan struct{}), failed: make(chan struct{})}
	s.streams[st.id] = st
	s.mu.Unlock()
	f, err := datapath.NewFrame(st.id, s.sandboxID, payload)
	if err != nil {
		st.close()
		return nil, err
	}
	if err := s.send(ctx, f); err != nil {
		st.close()
		return nil, err
	}
	return st, nil
}

// recvUntilHandleClose returns the next frame of the stream, or the stream's
// failure or the session's end error after the queued frames. A caller whose
// context is done receives the context error and no frame, even when frames are
// queued: a canceled caller must not run further callbacks or writes for them.
// Delivery also stops when handleDone closes, because a peer exec can still hold
// a stream from a session the handle has since detached; a nil handleDone never
// closes. Only the context and handleDone end the receive early; a stream
// failure or session end still delivers the frames that were queued before it to
// a caller that is active.
func (st *p2pStream) recvUntilHandleClose(ctx context.Context, handleDone <-chan struct{}) (*ownsandv1.DataFrame, error) {
	if err := peerReceiveError(ctx, handleDone); err != nil {
		return nil, err
	}
	f, err := st.recvNext(ctx, handleDone)
	// A frame or transport error can win the select when delivery must stop.
	// Check again before handing the selected result to the caller.
	if recvErr := peerReceiveError(ctx, handleDone); recvErr != nil {
		return nil, recvErr
	}
	return f, err
}

// recvWriteResult is recvUntilHandleClose for a peer file write attempt.
// Unlike that receive, it returns a queued FILE_WRITE_RESULT frame when the
// caller's context ended, so FileWrite can return the validated acknowledgement
// with the context error. A frame queued after recvNext's initial queue check
// stays in the queue when the blocking select picks the context end; it is
// drained here before the error is returned. A closed handle still discards
// frames. Delivery stops when no result frame is waiting and the context ended.
func (st *p2pStream) recvWriteResult(ctx context.Context, handleDone <-chan struct{}) (*ownsandv1.DataFrame, error) {
	if err := peerReceiveError(ctx, handleDone); err != nil {
		if f := st.queuedWriteResult(handleDone); f != nil {
			return f, nil
		}
		return nil, err
	}
	f, err := st.recvNext(ctx, handleDone)
	recvErr := peerReceiveError(ctx, handleDone)
	if err == nil {
		// A frame or transport error can win the select when delivery must
		// stop. Check again before handing the selected result to the caller.
		if recvErr != nil {
			if f.GetKind() == ownsandv1.DataFrameKind_DATA_FRAME_KIND_FILE_WRITE_RESULT && !handleDoneClosed(handleDone) {
				return f, nil
			}
			return nil, recvErr
		}
		return f, nil
	}
	// recvNext can return the context error while a result frame is queued,
	// including one queued after its initial queue check. Recheck the queue on
	// an open handle before honoring the error.
	if recvErr != nil {
		if f := st.queuedWriteResult(handleDone); f != nil {
			return f, nil
		}
		return nil, recvErr
	}
	return nil, err
}

// queuedWriteResult removes queued frames until it finds a write result and
// returns it. It returns nil when the queue has no write result or the handle
// has closed. The write stream is private to one attempt, so a non-result frame
// discarded here has no other reader.
func (st *p2pStream) queuedWriteResult(handleDone <-chan struct{}) *ownsandv1.DataFrame {
	if handleDoneClosed(handleDone) {
		return nil
	}
	if st.afterQueueOpenCheck != nil {
		st.afterQueueOpenCheck()
	}
	for {
		select {
		case f := <-st.ch:
			if f.GetKind() == ownsandv1.DataFrameKind_DATA_FRAME_KIND_FILE_WRITE_RESULT {
				if handleDoneClosed(handleDone) {
					return nil
				}
				return f
			}
		default:
			return nil
		}
	}
}

func handleDoneClosed(handleDone <-chan struct{}) bool {
	select {
	case <-handleDone:
		return true
	default:
		return false
	}
}

// peerReceiveError returns the error that must stop delivery of a peer frame
// or reply to the caller, or nil when delivery may go on. The caller's context
// ends delivery first, including a deadline that has passed while the timer
// that would cancel the context has yet to run (see contextEnded): a frame
// that arrives in that window must not reach a callback, a writer or a
// completion result. The close of the handle ends delivery after that.
func peerReceiveError(ctx context.Context, handleDone <-chan struct{}) error {
	if err := contextEnded(ctx); err != nil {
		return err
	}
	select {
	case <-handleDone:
		return closedHandleError(ctx)
	default:
		return nil
	}
}

func (st *p2pStream) recvNext(ctx context.Context, handleDone <-chan struct{}) (*ownsandv1.DataFrame, error) {
	select {
	case f := <-st.ch:
		return f, nil
	default:
	}
	select {
	case f := <-st.ch:
		return f, nil
	case <-st.failed:
		select {
		case f := <-st.ch:
			return f, nil
		default:
		}
		return nil, st.failErr
	case <-st.s.done:
		select {
		case f := <-st.ch:
			return f, nil
		default:
		}
		return nil, postDrainSessionEnd(st.failed, func() error { return st.failErr }, st.s.endErr)
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-handleDone:
		return nil, errHandleClosed
	}
}

// postDrainSessionEnd picks the error that a receive returns once the session
// has ended and the stream queue is empty. A stream that already recorded an
// invalid frame keeps that validation error, whatever ended the session: a
// normal session end or a data channel closure that follows the bad frame must
// not turn it into a transport failure that triggers recovery. Without a
// recorded invalid frame, the session end error is returned unchanged.
//
// failErr is a function, not a value, because the stream writes its failure
// error before it closes failed: only a receive from failed orders a read of
// that error after the write. The function runs only after failed is observed
// closed, so a concurrent fail never races with this read.
func postDrainSessionEnd(failed <-chan struct{}, failErr func() error, endErr error) error {
	select {
	case <-failed:
		if err := failErr(); isInvalidFrame(err) {
			return err
		}
	default:
	}
	return endErr
}

func isInvalidFrame(err error) bool {
	_, invalid := err.(*errInvalidFrame)
	return invalid
}

func (st *p2pStream) close() {
	st.once.Do(func() {
		close(st.closed)
		st.s.mu.Lock()
		delete(st.s.streams, st.id)
		st.s.mu.Unlock()
	})
}
