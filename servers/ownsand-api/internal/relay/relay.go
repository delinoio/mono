// SPDX-License-Identifier: FSL-1.1-ALv2

// Package relay holds the agent relay connections of the lease holder
// (RelayAgentService.Connect) and the relay streams that the RelayService
// RPCs open on them: stream_id allocation, frame routing, credit windows in
// both directions, keepalives, the idle timeout and the supported frame
// kinds. Frames stay in process memory; nothing here logs, persists or
// inspects sandbox content. The owning contracts are the Relay section of
// docs/servers-ownsand-api-foundation.md and the data path framing of
// docs/protos-ownsand-api-contract.md.
package relay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Limits are the relay limits (recorded in the contract).
type Limits struct {
	// StreamBuffer is the per-stream buffer toward the caller and the first
	// credit window granted to the agent (at least one maximum frame).
	StreamBuffer int64
	// MaxStreamsPerConn bounds the open streams of one agent connection.
	MaxStreamsPerConn int
	// MaxStreamsPerGrant bounds the open streams of one grant.
	MaxStreamsPerGrant int
	// Keepalive is the outbound idle time after which a keepalive frame is
	// sent.
	Keepalive time.Duration
	// IdleTimeout closes a connection that received nothing.
	IdleTimeout time.Duration
	// MaxQueuedFrames bounds the frames that consume credit and wait in
	// one stream queue. Zero selects the default.
	MaxQueuedFrames int
	// MaxQueuedControlFrames bounds the frames that carry no credit (request
	// accepted, session end, error, stream close and stream open frames) that
	// wait in one stream queue for the handler. Zero selects the default.
	MaxQueuedControlFrames int
	// MaxQueuedControlBytes bounds the encoded bytes of those frames in one
	// stream queue. A frame without credit can be as large as a maximum frame,
	// so the count alone does not bound the memory. Zero selects the default.
	MaxQueuedControlBytes int64
}

const (
	defaultMaxQueuedFrames              = 4096
	defaultMaxQueuedControlFrames       = 4
	defaultMaxQueuedControlBytes  int64 = 64 << 10
)

// DefaultLimits returns the recorded limits.
func DefaultLimits() Limits {
	return Limits{
		StreamBuffer:       4 << 20,
		MaxStreamsPerConn:  64,
		MaxStreamsPerGrant: 4,
		Keepalive:          30 * time.Second,
		IdleTimeout:        90 * time.Second,

		MaxQueuedFrames:        defaultMaxQueuedFrames,
		MaxQueuedControlFrames: defaultMaxQueuedControlFrames,
		MaxQueuedControlBytes:  defaultMaxQueuedControlBytes,
	}
}

// writerGrace gives an in-flight send time to finish after the connection
// closes, before Conn.Run interrupts a writer that is still blocked.
const writerGrace = 100 * time.Millisecond

// outboundQueue bounds the ordinary frames waiting for the connection writer.
// Every admitted stream also owns one reserved place for its final frame (see
// Conn.out), so the physical queue holds outboundQueue plus
// Limits.MaxStreamsPerConn frames at most.
const outboundQueue = 1024

// Errors.
var (
	ErrConnClosed     = errors.New("the agent relay connection closed")
	ErrReplaced       = errors.New("a newer agent relay connection replaced this one")
	ErrStaleChannel   = errors.New("the agent channel of this relay connection is no longer current")
	ErrTooManyStreams = errors.New("too many relay streams")
	ErrWindowExceeded = errors.New("the agent sent beyond its credit window")
	ErrControlFlood   = errors.New("the agent queued too many frames without credit on one stream")
	ErrQueueLimit     = errors.New("the agent queued too many frames on one stream")
	ErrStreamClosed   = errors.New("the relay stream closed")
	ErrRevoked        = errors.New("the relay grant was revoked")
	ErrIdle           = errors.New("no byte received for the idle timeout")
	ErrUnknownKind    = errors.New("unknown frame kind on a stream")
	errMalformedFrame = errors.New("malformed frame")
	firstVersionKinds = datapath.AllKinds()
)

// Conn is one agent relay connection.
type Conn struct {
	DeviceID string
	// Generation is the agent channel generation the connection is bound to.
	Generation uint64
	limits     Limits

	// out is the outbound queue drained by the single writer. Its capacity is
	// outboundQueue plus MaxStreamsPerConn. An ordinary frame takes one of the
	// outboundQueue tokens of slots first and returns the token when the writer
	// dequeues it, so ordinary frames never use more than outboundQueue places.
	// A stream's final frame (stream close or error) bypasses the tokens and
	// uses the place that the stream reserved by being admitted: Open admits a
	// stream only while the open streams and the finals that wait for the
	// writer stay within MaxStreamsPerConn, so the physical queue always has
	// room for every final and closeWith never blocks or drops one.
	out    chan outFrame
	slots  chan struct{}
	ctx    context.Context
	cancel context.CancelCauseFunc

	// replaced is independent of the close cause because a connection can
	// receive EOF while a replacement registers and its RPCs are still open.
	replaced atomic.Bool

	// pendingEcho coalesces echo requests while the writer is busy. It
	// lets the receiver keep reading even when no ordinary slot is free.
	pendingEcho chan struct{}

	// sendInterrupt is set by SetSendInterrupt before Run starts.
	sendInterrupt func() error
	// meterWireWrites is set by SetWireWriteMeter before Run starts.
	meterWireWrites func(send func() error, onWritten func([]WireWrite)) error

	// clk supplies monotonic readings for deadlines and wall timestamps
	// for observers.
	clk Clock
	// lastRecv and lastSend are the monotonic readings (clk.Elapsed, in
	// nanoseconds) of the last received frame and the last sent frame. The
	// idle and keepalive thresholds use them, so wall-clock steps do not
	// change them.
	lastRecv atomic.Int64
	lastSend atomic.Int64
	// lastRecvWall is the wall timestamp (Unix nanoseconds) that belongs to
	// lastRecv, for LastReceive.
	lastRecvWall atomic.Int64
	// lastLarge is the wall timestamp (Unix nanoseconds) of the last large
	// frame that the connection received on an open stream (zero before the
	// first one); see LargeFrameBytes.
	lastLarge atomic.Int64

	// receiptMu orders receipt publication against acceptance timeout checks,
	// idle checks and stream closure. dispatch takes it before any other lock,
	// so the receipt time is sampled at the receive boundary even while
	// c.mu is held elsewhere. It is a leaf lock: nothing waits for another
	// lock while holding it. It guards pendingReceipt, receiptElapsed,
	// openStreamIDs and the lastRecv store of dispatch (against the idle
	// check's read).
	receiptMu      sync.Mutex
	pendingReceipt bool
	receiptElapsed time.Duration
	// openStreamIDs holds the IDs of the streams that are open. Open adds an
	// ID under c.mu and receiptMu, and markClosedLocked removes it under
	// receiptMu. dispatch reads it in the same critical section as the clock
	// sample, so a stream's closure is ordered against a receipt without
	// c.mu: the frame arrived while the stream was open if and only if the
	// ID is present at the sample.
	openStreamIDs map[uint64]struct{}

	// openGate serializes Open: a holder allocates a stream_id and enqueues
	// the stream open frame before the next Open starts, so the stream open
	// frames reach the agent in increasing stream_id order. It is a channel
	// and not a mutex so that a waiting Open honors its context and the
	// connection closing.
	openGate chan struct{}

	mu               sync.Mutex
	next             uint64
	streams          map[uint64]*Stream // nil after Close takes ownership of the streams
	closeStreamCount int
	// pendingFinals counts the final frames that wait for the writer (in out
	// or in its hands). They keep their admission slot, in pendingFinals for
	// the connection and in perGrant for the grant, until the writer is done
	// with them.
	pendingFinals int
	// perGrant counts, for each grant, the open streams plus the pending
	// final frames.
	perGrant  map[string]int
	peerKinds map[ownsandv1.DataFrameKind]bool

	// writeWaiters maps a frame that SendConfirmed queued to the channel on
	// which the writer reports the result of its send (see sendMeasured).
	// The queue and the outFrame stay unchanged for every other sender.
	writeWaiters sync.Map // *ownsandv1.DataFrame -> *confirmedWrite
	// beforeAcceptanceBegin is a test checkpoint. It is nil outside tests.
	// sendMeasured calls it after it publishes the result of a send that
	// starts an acceptance window and before it takes mu to open the window.
	// Set it before the writer starts.
	beforeAcceptanceBegin func()

	windowUpdateWait atomic.Pointer[windowUpdateWaitProbe]
	creditWait       atomic.Pointer[creditWaitProbe]
	execSend         atomic.Pointer[execSendProbe]
	confirmWait      atomic.Pointer[confirmWaitProbe]
}

type windowUpdateWaitProbe struct {
	streamID uint64
	reached  chan struct{}
}

// WatchWindowUpdateWaitForTest signals the first window update for streamID
// that needs to wait for an ordinary outbound slot. The fixture must keep
// the queue full until its call ends.
func (c *Conn) WatchWindowUpdateWaitForTest(streamID uint64) <-chan struct{} {
	probe := &windowUpdateWaitProbe{streamID: streamID, reached: make(chan struct{})}
	c.windowUpdateWait.Store(probe)
	return probe.reached
}

type confirmWaitProbe struct {
	streamID uint64
	reached  chan struct{}
}

// WatchConfirmationWaitForTest signals the first time the RPC handler of
// streamID reports, through Stream.NoteConfirmationWait, that it consumed the
// agent's acceptance while the forwarding confirmation is still pending and
// that it is about to wait for that confirmation. It only observes: the
// handler takes the same path as without the probe.
func (c *Conn) WatchConfirmationWaitForTest(streamID uint64) <-chan struct{} {
	probe := &confirmWaitProbe{streamID: streamID, reached: make(chan struct{})}
	c.confirmWait.Store(probe)
	return probe.reached
}

type creditWaitProbe struct {
	streamID uint64
	reached  chan struct{}
}

// WatchCreditWaitForTest signals the first credit-consuming frame of streamID
// that finds too little send credit and goes on to wait for the agent's
// credit. It only observes: the frame takes the same path as without the
// probe. A wait that began before the call also signals.
func (c *Conn) WatchCreditWaitForTest(streamID uint64) <-chan struct{} {
	probe := &creditWaitProbe{streamID: streamID, reached: make(chan struct{})}
	c.creditWait.Store(probe)
	c.mu.Lock()
	s := c.streams[streamID]
	c.mu.Unlock()
	if s != nil && s.creditWaited.Load() && c.creditWait.CompareAndSwap(probe, nil) {
		close(probe.reached)
	}
	return probe.reached
}

// outFrame is a frame in the outbound queue. final marks a stream's final
// frame, which owns a reserved place instead of an ordinary token.
type outFrame struct {
	frame   *ownsandv1.DataFrame
	final   bool
	grantID string
	// onWritten, when set, receives the bytes that the send of the frame
	// wrote (see Stream.SendMetered).
	onWritten func([]WireWrite)
	// onDone releases the usage registration after accounting or discard.
	onDone func()
	// expired, when set, reports why the sender no longer wants the frame
	// sent (its context ended or its deadline passed). The writer checks it
	// right before the transport send and skips an expired frame, see
	// Conn.sendMeasured.
	expired func() error
}

// NewConn returns a connection for the device bound to an agent channel
// generation.
func NewConn(parent context.Context, deviceID string, gen uint64, limits Limits) *Conn {
	return NewConnWithClock(parent, deviceID, gen, limits, nil)
}

// NewConnWithClock is NewConn with an injected clock. A nil clock uses
// the system clock.
func NewConnWithClock(parent context.Context, deviceID string, gen uint64, limits Limits, clk Clock) *Conn {
	if clk == nil {
		clk = newSystemClock()
	}
	if limits.MaxQueuedFrames <= 0 {
		limits.MaxQueuedFrames = defaultMaxQueuedFrames
	}
	if limits.MaxQueuedControlFrames <= 0 {
		limits.MaxQueuedControlFrames = defaultMaxQueuedControlFrames
	}
	if limits.MaxQueuedControlBytes <= 0 {
		limits.MaxQueuedControlBytes = defaultMaxQueuedControlBytes
	}
	ctx, cancel := context.WithCancelCause(parent)
	reserved := max(limits.MaxStreamsPerConn, 0)
	c := &Conn{DeviceID: deviceID, Generation: gen, limits: limits, out: make(chan outFrame, outboundQueue+reserved),
		slots: make(chan struct{}, outboundQueue), pendingEcho: make(chan struct{}, 1), ctx: ctx, cancel: cancel, openGate: make(chan struct{}, 1), streams: map[uint64]*Stream{}, openStreamIDs: map[uint64]struct{}{}, perGrant: map[string]int{}, clk: clk}
	c.lastRecv.Store(int64(clk.Elapsed()))
	c.lastSend.Store(int64(clk.Elapsed()))
	c.lastRecvWall.Store(clk.Now().UnixNano())
	return c
}

// SetSendInterrupt registers the function that makes a blocked send fail
// (for an HTTP response, a write deadline in the past). Run calls it if the
// writer is still active after the grace period. When the interrupt fails,
// the caller must end the underlying stream to unblock the send. Call it
// before Run.
func (c *Conn) SetSendInterrupt(interrupt func() error) { c.sendInterrupt = interrupt }

// WireWrite is the positive byte count and time of one response body write.
type WireWrite struct {
	Bytes int64
	At    time.Time
}

// SetWireWriteMeter registers the transport's scope for measuring a metered
// frame. Without it, a successful send counts the encoded ConnectResponse
// plus the envelope prefix. Call it before Run.
func (c *Conn) SetWireWriteMeter(meter func(send func() error, onWritten func([]WireWrite)) error) {
	c.meterWireWrites = meter
}

// envelopePrefix is the size of the Connect and gRPC message envelope
// prefix (one flag byte and a 4-byte length).
const envelopePrefix = 5

// sendCounted reports the bytes and times of writes made during send,
// including positive bytes from a partial write.
func (c *Conn) sendCounted(of outFrame, send func(*ownsandv1.DataFrame) error) error {
	if of.onWritten == nil {
		return send(of.frame)
	}
	if c.meterWireWrites != nil {
		return c.meterWireWrites(func() error { return send(of.frame) }, of.onWritten)
	}
	err := send(of.frame)
	if err == nil {
		of.onWritten([]WireWrite{{
			Bytes: int64(proto.Size(&ownsandv1.ConnectResponse{Frame: of.frame})) + envelopePrefix,
			At:    c.clk.Now(),
		}})
	}
	return err
}

// Done is closed when the connection closes.
func (c *Conn) Done() <-chan struct{} { return c.ctx.Done() }

// Err returns why the connection closed.
func (c *Conn) Err() error { return context.Cause(c.ctx) }

// Close closes the connection, fails its streams and discards queued frames.
func (c *Conn) Close(cause error) {
	if errors.Is(cause, ErrReplaced) {
		c.replaced.Store(true)
	}
	c.cancel(cause)
	c.mu.Lock()
	streams := c.streams
	if streams != nil {
		c.closeStreamCount = len(streams)
		c.streams = nil
		// A closed connection has no open streams for a later receipt.
		c.receiptMu.Lock()
		clear(c.openStreamIDs)
		c.receiptMu.Unlock()
	}
	c.mu.Unlock()
	for _, s := range streams {
		s.fail(cause)
	}
	// Queue insertion checks cancellation under c.mu. After taking that
	// lock above, no more frames can enter the queue. A frame already taken
	// by the writer remains its responsibility until accounting completes.
	for {
		select {
		case of := <-c.out:
			c.dequeued(of)
			c.sent(of)
		default:
			return
		}
	}
}

// StreamCount returns the current number of open streams.
func (c *Conn) StreamCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.streams)
}

// CloseStreamCount returns the number of streams detached by the first Close.
func (c *Conn) CloseStreamCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeStreamCount
}

// LastAllocatedStreamID returns the last stream ID allocated on this
// connection, even if the stream has already closed. It is zero before the
// first allocation.
func (c *Conn) LastAllocatedStreamID() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.next
}

// LastReceive returns when the connection last received a frame.
// It returns a wall timestamp; the idle timeout does not use it (see lastRecv).
func (c *Conn) LastReceive() time.Time { return time.Unix(0, c.lastRecvWall.Load()) }

// LargeFrameBytes is the encoded size from which a received stream frame
// counts as large. The control plane cannot see a frame in transit, because
// Connect delivers whole frames, so only a large frame, which can still have
// been arriving when the agent's request accepted notice was ready, extends
// the wait for that notice.
const LargeFrameBytes = 64 << 10

// LastLargeReceive returns when the connection last received a frame of an
// open stream that is at least LargeFrameBytes large, or the zero time when
// it received none. Keepalives, other connection-level frames, frames of a
// closed stream and small frames do not count.
func (c *Conn) LastLargeReceive() time.Time {
	n := c.lastLarge.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// enqueue queues an ordinary frame. It waits for one of the outboundQueue
// tokens, and returns when ctx ends or the connection closes.
func (c *Conn) enqueue(ctx context.Context, f *ownsandv1.DataFrame) error {
	return c.enqueueFrame(ctx, outFrame{frame: f}, nil, nil)
}

// enqueueFrame queues an ordinary outFrame; see enqueue.
//
// A non-nil admit is an admission check. It runs
// after the wait for an outbound queue token, which is the last wait before
// the frame is published, and before the connection lock is taken, so a check
// that reads a database never runs under c.mu. A failed check returns its
// error wrapped in an AdmissionError, gives the token back and queues nothing.
//
// A non-nil opening is the stream whose stream open frame of is. Only a
// revocation closes a stream before Open returns it, so a closed opening
// stream fails with ErrRevoked and queues nothing.
func (c *Conn) enqueueFrame(ctx context.Context, of outFrame, admit AdmitFunc, opening *Stream) error {
	var revoked <-chan struct{}
	if opening != nil {
		revoked = opening.closedCh
	}
	select {
	case c.slots <- struct{}{}:
	case <-revoked:
		return ErrRevoked
	case <-c.ctx.Done():
		return ErrConnClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		<-c.slots
		return err
	}
	if admit != nil {
		if err := admit(ctx); err != nil {
			<-c.slots
			return &AdmissionError{Err: err}
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Hold c.mu across the connection check and insertion so Close can
	// discard the queue. The caller can also cancel while waiting for c.mu.
	if c.ctx.Err() != nil {
		<-c.slots
		return ErrConnClosed
	}
	if err := ctx.Err(); err != nil {
		<-c.slots
		return err
	}
	if opening != nil {
		// revoke marks the stream closed under s.mu and then queues its stream
		// close frame under c.mu, so the check and the insert here order the
		// open frame before that close frame, or drop both.
		opening.mu.Lock()
		defer opening.mu.Unlock()
		if opening.closed {
			<-c.slots
			return ErrRevoked
		}
		opening.published = true
	}
	// The token guarantees room: ordinary frames never exceed outboundQueue,
	// and the queue also holds the reserved places of the finals.
	c.out <- of
	return nil
}

// dequeued runs when a frame leaves the queue. An ordinary frame
// returns its token at once, so enqueue can proceed while the frame is sent.
func (c *Conn) dequeued(of outFrame) {
	if !of.final {
		<-c.slots
	}
}

// sent releases the frame's usage registration and any reserved admission
// slots after the writer accounts for the send or Close discards the frame.
func (c *Conn) sent(of outFrame) {
	if of.onDone != nil {
		of.onDone()
	}
	if !of.final {
		return
	}
	c.mu.Lock()
	c.releaseFinalLocked(of.grantID)
	c.mu.Unlock()
}

// releaseFinalLocked releases the admission slots that a final frame kept.
func (c *Conn) releaseFinalLocked(grantID string) {
	c.pendingFinals--
	if c.perGrant[grantID]--; c.perGrant[grantID] <= 0 {
		delete(c.perGrant, grantID)
	}
}

// Supports reports whether the agent listed kind (or, without a list, the
// kind belongs to the first version).
func (c *Conn) Supports(kind ownsandv1.DataFrameKind) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.peerKinds == nil {
		return datapath.IsKnownKind(kind)
	}
	return c.peerKinds[kind]
}

// Run serves the connection: it sends the supported frame kinds, writes
// queued frames with send, reads frames with recv, sends keepalives and
// closes an idle connection. It returns when the connection closes.
//
// The idle timer (watchIdle) runs separately because a send can block on the peer's
// flow control. After the connection closes, Run gives any in-flight send
// writerGrace to finish. This lets an HTTP handler send its final status
// when the transport can still write.
//
// If the writer stays blocked, Run calls the interrupt from SetSendInterrupt
// and waits for the writer to stop after a successful interrupt. An HTTP
// handler must wait because Connect finishes the response after the handler
// returns. Without an interrupt, or if it fails, Run returns after writerGrace
// so the caller can end the underlying stream and unblock the send.
func (c *Conn) Run(recv func() (*ownsandv1.DataFrame, error), send func(*ownsandv1.DataFrame) error) error {
	// guardedSend skips send once the connection closed, so the writer does
	// not start a send after Run returned. A send that is already blocked
	// ends when the caller ends the underlying stream.
	guardedSend := func(f *ownsandv1.DataFrame) error {
		if c.ctx.Err() != nil {
			return context.Cause(c.ctx)
		}
		return send(f)
	}
	tick := c.limits.Keepalive / 3
	go c.watchIdle()
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		ticker := time.NewTicker(tick)
		defer ticker.Stop()
		sendKeepalive := func() error {
			if err := guardedSend(datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})); err != nil {
				return err
			}
			c.lastSend.Store(int64(c.clk.Elapsed()))
			return nil
		}
		for {
			// Serve an echo that arrived during a send before taking more
			// queued frames. Then give the ordinary queue a turn in the select.
			select {
			case <-c.pendingEcho:
				if err := sendKeepalive(); err != nil {
					c.Close(err)
					return
				}
			default:
			}

			var err error
			select {
			case of := <-c.out:
				c.dequeued(of)
				err = c.sendMeasured(of, guardedSend)
				c.sent(of)
				if errors.Is(err, errSendSkipped) {
					// The frame was discarded before the transport send. The
					// connection is healthy and nothing reached the wire.
					err = nil
				} else if err == nil {
					c.lastSend.Store(int64(c.clk.Elapsed()))
				}
			case <-c.pendingEcho:
				err = sendKeepalive()
			case <-ticker.C:
				if c.clk.Elapsed()-time.Duration(c.lastSend.Load()) >= c.limits.Keepalive {
					err = sendKeepalive()
				}
			case <-c.ctx.Done():
				return
			}
			if err != nil {
				c.Close(err)
				return
			}
		}
	}()
	_ = c.enqueue(c.ctx, datapath.MustNewFrame(0, "", &ownsandv1.SupportedFrameKinds{Kinds: datapath.AllKinds()}))
	go func() {
		for {
			f, err := recv()
			if err != nil {
				c.Close(err)
				return
			}
			if err := c.dispatch(f); err != nil {
				c.Close(err)
				return
			}
		}
	}()
	<-c.ctx.Done()
	c.Close(c.Err()) // The parent context can also cancel the connection.
	grace := time.NewTimer(writerGrace)
	defer grace.Stop()
	select {
	case <-writerDone:
		return c.Err()
	case <-grace.C:
	}
	// The writer may have stopped by the time Run observes the timer.
	select {
	case <-writerDone:
		return c.Err()
	default:
	}
	if c.sendInterrupt != nil && c.sendInterrupt() == nil {
		<-writerDone
	}
	return c.Err()
}

// watchIdle closes the connection with ErrIdle once the monotonic clock
// reaches lastRecv+IdleTimeout. It sleeps on one timer until that deadline.
// When the timer fires, it reads lastRecv again: a frame that arrived in the
// meantime moved the deadline, so the timer restarts for the remaining time.
// The check takes receiptMu, so a receipt that dispatch is publishing is
// never missed.
// The receive path therefore does not touch the timer, and a blocked writer
// cannot delay the closure.
func (c *Conn) watchIdle() {
	timer := time.NewTimer(c.limits.IdleTimeout - (c.clk.Elapsed() - time.Duration(c.lastRecv.Load())))
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			// Sample the clock and read lastRecv under receiptMu, the lock
			// under which dispatch samples a receipt and stores lastRecv. A
			// frame that dispatch sampled before this check's clock reading
			// is then always visible here.
			c.receiptMu.Lock()
			idle := c.clk.Elapsed() - time.Duration(c.lastRecv.Load())
			c.receiptMu.Unlock()
			if idle >= c.limits.IdleTimeout {
				c.Close(ErrIdle)
				return
			}
			timer.Reset(c.limits.IdleTimeout - idle)
		case <-c.ctx.Done():
			return
		}
	}
}

func (c *Conn) dispatch(f *ownsandv1.DataFrame) error {
	// The receipt time is the monotonic reading at the decoded receive
	// boundary. Sample it before any bookkeeping lock: c.mu can be held by
	// the writer or by stream bookkeeping for a long time, and a reply that
	// arrived before its acceptance deadline must not expire because the
	// reader waited for that lock.
	//
	// Sample the clock, record whether the source stream is open and publish
	// the pending receipt in one critical section under receiptMu. A timer
	// check that takes receiptMu later then sees the receipt, and a stream
	// closure is ordered against it (markClosedLocked takes receiptMu), so a
	// close that races with the bookkeeping cannot erase the receipt of a
	// large frame that arrived while the stream was open.
	c.receiptMu.Lock()
	_, openAtReceipt := c.openStreamIDs[f.GetStreamId()]
	elapsed := c.clk.Elapsed()
	c.pendingReceipt = f.GetStreamId() != 0
	c.receiptElapsed = elapsed
	// Publish lastRecv in the same critical section as the sample. watchIdle
	// reads it under receiptMu, so it either sees this receipt or runs
	// entirely before the sample. A reader that pauses after it sampled the
	// clock cannot let the idle check judge the previous receipt.
	c.lastRecv.Store(int64(elapsed))
	c.receiptMu.Unlock()
	wall := c.clk.Now().UnixNano()
	c.lastRecvWall.Store(wall)

	err := c.dispatchFrame(f, elapsed, wall, openAtReceipt)
	c.receiptMu.Lock()
	c.pendingReceipt = false
	c.receiptMu.Unlock()
	return err
}

func (c *Conn) dispatchFrame(f *ownsandv1.DataFrame, receivedAt time.Duration, receivedWall int64, openAtReceipt bool) error {
	size := datapath.EncodedSize(f)
	if size > datapath.MaxFrameSize {
		return errMalformedFrame
	}
	if f.GetStreamId() == 0 {
		// Validate before the frame can change connection state: a keepalive
		// that requests an echo queues a reply and a capability update
		// replaces the negotiated kinds. A connection-level frame that fails
		// validation (unknown, unset or mismatched kind, or a sandbox_id on
		// stream 0) is discarded like an unknown kind, without closing the
		// connection, as the agent does.
		if err := datapath.ValidateFrame(f); err != nil {
			return nil
		}
		switch p := f.GetPayload().(type) {
		case *ownsandv1.DataFrame_RelayKeepalive:
			if p.RelayKeepalive.GetEchoRequested() {
				select {
				case c.pendingEcho <- struct{}{}:
				default:
				}
			}
		case *ownsandv1.DataFrame_SupportedFrameKinds:
			kinds := map[ownsandv1.DataFrameKind]bool{}
			for _, k := range p.SupportedFrameKinds.GetKinds() {
				kinds[k] = true
			}
			if len(kinds) == 0 {
				for _, k := range firstVersionKinds {
					kinds[k] = true
				}
			}
			c.mu.Lock()
			c.peerKinds = kinds
			c.mu.Unlock()
		}
		// Unknown kinds on stream 0 are ignored.
		return nil
	}
	s := c.recordStreamReceipt(f, size, receivedAt, receivedWall, openAtReceipt)
	if s == nil {
		// A late frame of a closed stream is dropped.
		return nil
	}
	if err := datapath.ValidateFrame(f); err != nil {
		var unknown *datapath.UnknownKindError
		if errors.As(err, &unknown) {
			// End the stream with an error frame, not a stream close frame:
			// the agent ends the stream on it without a reply. The stream
			// closes before it fails, so the RPC, which wakes on the failure,
			// finds it closed and sends no stream close frame behind the
			// error frame.
			s.closeWith(datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ErrorDetail{
				Code:    ownsandv1.ErrorCode_ERROR_CODE_UNIMPLEMENTED,
				Message: fmt.Sprintf("unknown frame kind %d on stream %d", int32(unknown.Kind), unknown.StreamID),
			}))
			s.fail(ErrUnknownKind)
			return nil
		}
		return errMalformedFrame
	}
	if win, ok := f.GetPayload().(*ownsandv1.DataFrame_RelayWindowUpdate); ok {
		if err := s.send.Add(win.RelayWindowUpdate.GetIncrementBytes()); err != nil {
			return err
		}
		return nil
	}
	if datapath.ConsumesCredit(f.GetKind()) {
		if err := s.recv.Receive(datapath.FrameCost(f)); err != nil {
			return ErrWindowExceeded
		}
	}
	return s.push(f)
}

// Stream is one relay stream.
type Stream struct {
	// creditWaited records that a credit-consuming frame found too little
	// send credit (see Conn.WatchCreditWaitForTest).
	creditWaited atomic.Bool

	ID        uint64
	GrantID   string
	SandboxID string
	conn      *Conn
	recv      *datapath.ReceiveWindow
	send      *datapath.SendWindow

	acceptance streamAcceptance // guarded by conn.mu
	// pendingAcceptance is the window start that the writer recorded at
	// transport completion and has not yet applied to acceptance.
	pendingAcceptance atomic.Pointer[acceptanceStart]
	mu                sync.Mutex
	queue             []*ownsandv1.DataFrame
	queuedFrames      int // queued frames that consume credit
	// controlFrames and controlBytes count the queued frames without credit.
	controlFrames int
	controlBytes  int64
	notify        chan struct{}
	err           error
	closed        bool
	agentEnded    bool
	// published records that the stream open frame is in the outbound queue,
	// so the agent sees the stream.
	published   bool
	cancelWrite context.CancelFunc
	// closedCh is closed when the stream closes (markClosedLocked), so a wait
	// that does not use cancelWrite can observe the close.
	closedCh chan struct{}
	// Started is when the stream_id was allocated.
	Started time.Time
}

// AdmitFunc is the final admission check of Open (see WithAdmission). It
// returns nil to admit the stream; any error rejects it.
type AdmitFunc func(ctx context.Context) error

// AdmissionError is the error of an Open whose AdmitFunc rejected the
// stream. Err is the check's error.
type AdmissionError struct{ Err error }

func (e *AdmissionError) Error() string { return "relay stream admission rejected: " + e.Err.Error() }

func (e *AdmissionError) Unwrap() error { return e.Err }

// OpenOption changes how Open admits a stream.
type OpenOption func(*openOptions)

type openOptions struct{ admit AdmitFunc }

// WithAdmission adds a final admission check to Open. admit runs after Open
// has its place in the open order, a stream slot and room in the outbound
// queue, immediately before the stream open frame is queued, so a decision
// that changed while Open waited is seen at publication. It runs with the open
// gate held but without the connection lock. A rejected stream queues no
// stream open frame and sends no stream close frame, because the agent never
// saw the stream; it releases its stream and grant slots like a canceled
// Open, and Open returns an AdmissionError. Streams that are already open are
// not affected.
func WithAdmission(admit AdmitFunc) OpenOption {
	return func(o *openOptions) { o.admit = admit }
}

// Open allocates a new stream_id (increasing from 1, never reused) and
// sends the stream open frame with the first credit window.
//
// The agent treats the highest stream_id that it has seen as its replay
// protection and drops a stream open frame whose stream_id is not above it,
// without a reply. Open therefore holds the connection's open gate from the
// stream_id allocation until the stream open frame is in the outbound queue
// (the single writer preserves the queue order), so that concurrent opens
// reach the agent in increasing stream_id order. An Open that waits for the
// gate, or for room in a full outbound queue, returns when ctx ends or the
// connection closes; it then holds no stream slot, and the stream_id of an
// Open that allocated one is not reused. Only Open waits on the gate: frames
// of existing streams, including a sender that waits for the agent's
// credit, never do.
func (c *Conn) Open(ctx context.Context, grantID, sandboxID string, opts ...OpenOption) (*Stream, error) {
	var o openOptions
	for _, opt := range opts {
		opt(&o)
	}
	recv, err := datapath.NewReceiveWindow(c.limits.StreamBuffer)
	if err != nil {
		return nil, err
	}
	send, _ := datapath.NewSendWindow(0)
	select {
	case c.openGate <- struct{}{}:
	case <-c.ctx.Done():
		return nil, ErrConnClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-c.openGate }()
	c.mu.Lock()
	select {
	case <-c.ctx.Done():
		c.mu.Unlock()
		return nil, ErrConnClosed
	default:
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if len(c.streams)+c.pendingFinals >= c.limits.MaxStreamsPerConn || c.perGrant[grantID] >= c.limits.MaxStreamsPerGrant {
		c.mu.Unlock()
		return nil, ErrTooManyStreams
	}
	c.next++
	s := &Stream{ID: c.next, GrantID: grantID, SandboxID: sandboxID, conn: c, recv: recv, send: send, notify: make(chan struct{}), closedCh: make(chan struct{}), Started: time.Now()}
	c.streams[s.ID] = s
	c.receiptMu.Lock()
	c.openStreamIDs[s.ID] = struct{}{}
	c.receiptMu.Unlock()
	c.perGrant[grantID]++
	c.mu.Unlock()
	if err := c.enqueueFrame(ctx, outFrame{frame: datapath.MustNewFrame(s.ID, sandboxID, &ownsandv1.RelayStreamOpen{GrantId: grantID, InitialWindowBytes: recv.InitialWindow()})}, o.admit, s); err != nil {
		// The agent never saw the stream open frame, so no stream close
		// frame is sent; the stream_id stays used.
		s.Close(false)
		return nil, err
	}
	return s, nil
}

// Send sends f on the stream. Credit-consuming frames wait for the agent's
// credit; other frames go out at once.
func (s *Stream) Send(ctx context.Context, f *ownsandv1.DataFrame) error {
	return s.SendMetered(ctx, f, nil)
}

// SendMetered is Send with a callback that receives the bytes and time of
// each write of f on the agent connection. The callback runs once after
// the send settles if the frame wrote any bytes.
func (s *Stream) SendMetered(ctx context.Context, f *ownsandv1.DataFrame, onWritten func([]WireWrite)) error {
	return s.sendFrame(ctx, outFrame{frame: f, onWritten: onWritten})
}

func (s *Stream) sendFrame(ctx context.Context, of outFrame) error {
	f := of.frame
	f.StreamId, f.SandboxId = s.ID, s.SandboxID
	if datapath.ConsumesCredit(f.GetKind()) {
		// A closed stream rejects the frame at once: waiting for credit that
		// the agent no longer grants would only delay the same result.
		if s.isClosed() {
			return ErrStreamClosed
		}
		waitCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			// Wake the credit wait when the connection or only this stream
			// ends; neither returns credit to a waiting sender.
			select {
			case <-s.conn.Done():
				cancel()
			case <-s.closedCh:
				cancel()
			case <-waitCtx.Done():
			}
		}()
		if s.send.Available() < datapath.FrameCost(f) && waitCtx.Err() == nil {
			s.creditWaited.Store(true)
			if probe := s.conn.creditWait.Load(); probe != nil &&
				probe.streamID == s.ID && s.conn.creditWait.CompareAndSwap(probe, nil) {
				close(probe.reached)
			}
		}
		if err := s.send.Consume(waitCtx, datapath.FrameCost(f)); err != nil {
			switch {
			case s.conn.ctx.Err() != nil:
				return ErrConnClosed
			case ctx.Err() != nil:
				// The caller ended the wait; its error stays as it was.
				return err
			case s.isClosed():
				return ErrStreamClosed
			}
			return err
		}
	}
	// The queue wait ends by itself when the stream or the connection closes,
	// so it takes the caller's context and not the credit wait's.
	return s.enqueueFrame(ctx, of)
}

// SendWriteRequest waits for the relay to queue the unary write request or
// for the agent, the queue limit or a revocation to end the stream. The
// caller reads the result with Next after this returns. The stream has one
// write request. SendWriteRequest takes ownership of onDone. It calls onDone
// on rejection, or transfers it to the queue to run after accounting or
// discard.
func (s *Stream) SendWriteRequest(ctx context.Context, f *ownsandv1.DataFrame, onWritten func([]WireWrite), onDone func()) error {
	defer func() {
		if onDone != nil {
			onDone()
		}
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	s.mu.Lock()
	if s.endedWithResultLocked() {
		s.mu.Unlock()
		return nil
	}
	s.cancelWrite = cancel
	s.mu.Unlock()

	err := s.sendFrame(ctx, outFrame{frame: f, onWritten: onWritten, onDone: onDone})
	if err == nil {
		// Transfer ownership using the admission result, even if the agent
		// ended the stream and this method returns its usual nil.
		onDone = nil
	}
	s.mu.Lock()
	s.cancelWrite = nil
	ended := s.endedWithResultLocked()
	s.mu.Unlock()
	if ended {
		return nil
	}
	return err
}

// endedWithResultLocked reports whether the stream ended in a way that the
// caller of SendWriteRequest reads with Next. The caller holds s.mu.
func (s *Stream) endedWithResultLocked() bool {
	return s.agentEnded || s.err == ErrQueueLimit || s.err == ErrRevoked
}

// enqueueFrame queues an ordinary frame of this stream. It waits for one of
// the connection's outboundQueue tokens like Conn.enqueueFrame, and then
// inserts the frame only while the stream is open: the check and the insert
// happen under s.mu, which closeWith also holds when it sets closed, so a
// frame can never enter the queue behind the stream's final frame. A frame of
// a closed stream returns its token, is not queued (its onWritten callback
// never runs) and fails with ErrStreamClosed. The insert never blocks, because
// the token guarantees room; the wait for the token happens outside s.mu.
func (s *Stream) enqueueFrame(ctx context.Context, of outFrame) error {
	c := s.conn
	if s.isClosed() {
		return ErrStreamClosed
	}
	if probe := c.windowUpdateWait.Load(); probe != nil &&
		probe.streamID == s.ID && of.frame.GetRelayWindowUpdate() != nil &&
		len(c.slots) == cap(c.slots) && ctx.Err() == nil && c.ctx.Err() == nil &&
		c.windowUpdateWait.CompareAndSwap(probe, nil) {
		close(probe.reached)
	}
	select {
	case c.slots <- struct{}{}:
	case <-s.closedCh:
		// The stream closed while it waited for a token. Without this case
		// the wait would last until unrelated outbound progress frees a
		// token or the caller's context ends.
		return ErrStreamClosed
	case <-c.ctx.Done():
		return ErrConnClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	c.mu.Lock()
	s.mu.Lock()
	// A terminal frame can cancel the write while credit or a queue slot
	// becomes available. Check again while holding the same lock as push.
	var err error
	switch {
	case s.closed:
		err = ErrStreamClosed
	case c.ctx.Err() != nil:
		err = ErrConnClosed
	default:
		err = ctx.Err()
		if err == nil {
			// The token guarantees room, see Conn.enqueueFrame.
			// Test probe only: sample and publish the enqueue time before
			// the frame becomes visible to the writer, so the observation
			// is ordered before any send observation of the same frame.
			if probe := c.execSend.Load(); probe.matches(of.frame) {
				recordExecSendTime(probe.enqueued, time.Now())
			}
			c.out <- of
		}
	}
	s.mu.Unlock()
	c.mu.Unlock()
	if err != nil {
		<-c.slots
		return err
	}
	return nil
}

func (s *Stream) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// push queues a frame from the agent. For frames that consume credit, the
// receive window bounds the encoded size and the queue limit bounds the
// decoded message count. Exceeding the count ends only this stream. For
// frames without credit, exceeding the count or byte limit returns
// ErrControlFlood and ends the connection.
func (s *Stream) push(f *ownsandv1.DataFrame) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	if datapath.ConsumesCredit(f.GetKind()) {
		if s.queuedFrames >= s.conn.limits.MaxQueuedFrames {
			queued, count := s.queue, s.queuedFrames
			// Publish the error and drop the queue together so Next
			// cannot deliver a frame from the discarded queue.
			s.markClosedLocked()
			if s.err == nil {
				s.err = ErrQueueLimit
			}
			if s.cancelWrite != nil {
				s.cancelWrite()
			}
			close(s.notify)
			s.notify = make(chan struct{})
			s.mu.Unlock()
			s.finishClose(datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.RelayStreamClose{}))
			queuedBytes := 0
			for _, frame := range queued {
				queuedBytes += datapath.EncodedSize(frame)
			}
			slog.WarnContext(s.conn.ctx, "relay_stream_queue_limit",
				slog.String("device_id", s.conn.DeviceID), slog.Uint64("stream_id", s.ID), slog.String("grant_id", s.GrantID),
				slog.Int("queued_frames", count), slog.Int("queued_bytes", queuedBytes))
			return nil
		}
		s.queuedFrames++
	} else {
		size := int64(datapath.EncodedSize(f))
		if s.controlFrames+1 > s.conn.limits.MaxQueuedControlFrames || s.controlBytes+size > s.conn.limits.MaxQueuedControlBytes {
			s.mu.Unlock()
			return ErrControlFlood
		}
		s.controlFrames++
		s.controlBytes += size
	}
	s.queue = append(s.queue, f)
	switch f.GetKind() {
	case ownsandv1.DataFrameKind_DATA_FRAME_KIND_ERROR, ownsandv1.DataFrameKind_DATA_FRAME_KIND_SESSION_END:
		s.agentEnded = true
		if s.cancelWrite != nil {
			s.cancelWrite()
		}
	}
	ch := s.notify
	s.notify = make(chan struct{})
	s.mu.Unlock()
	close(ch)
	return nil
}

func (s *Stream) fail(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	ch := s.notify
	s.notify = make(chan struct{})
	s.mu.Unlock()
	close(ch)
}

// NoteConfirmationWait is called by an RPC handler right before it blocks on
// the forwarding confirmation of its request after it received the agent's
// acceptance. It is a no-op unless a test installed
// Conn.WatchConfirmationWaitForTest for this stream, so it has no effect in
// production.
func (s *Stream) NoteConfirmationWait() {
	if probe := s.conn.confirmWait.Load(); probe != nil &&
		probe.streamID == s.ID && s.conn.confirmWait.CompareAndSwap(probe, nil) {
		close(probe.reached)
	}
}

// Replaced reports whether a newer connection replaced the stream's connection.
func (s *Stream) Replaced() bool { return s.conn.replaced.Load() }

// Next returns the next frame from the agent. Replacement takes precedence
// over queued frames. For other failures Next drains the queue first so an
// agent can send its terminal frame and then close its send side.
// Next returns the stream error when the stream or connection fails, and
// ctx.Err() when ctx ends. If wake fires, Next can return (nil, nil).
func (s *Stream) Next(ctx context.Context, wake <-chan time.Time) (*ownsandv1.DataFrame, error) {
	for {
		s.mu.Lock()
		if s.Replaced() {
			s.mu.Unlock()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, ErrReplaced
		}
		if len(s.queue) > 0 {
			f := s.queue[0]
			s.queue[0] = nil
			s.queue = s.queue[1:]
			if datapath.ConsumesCredit(f.GetKind()) {
				s.queuedFrames--
			} else {
				s.controlFrames--
				s.controlBytes -= int64(datapath.EncodedSize(f))
			}
			s.mu.Unlock()
			return f, nil
		}
		if s.err != nil {
			err := s.err
			s.mu.Unlock()
			return nil, err
		}
		ch := s.notify
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wake:
			if !s.Replaced() {
				return nil, nil
			}
		}
	}
}

// Consumed returns the credit of a frame that the caller consumed to the
// agent with a window update.
func (s *Stream) Consumed(ctx context.Context, f *ownsandv1.DataFrame) {
	if !datapath.ConsumesCredit(f.GetKind()) {
		return
	}
	inc, err := s.recv.Release(datapath.FrameCost(f))
	if err != nil || inc == 0 {
		return
	}
	// A closed stream returns ErrStreamClosed: the agent ended the stream on
	// its side already, so the window update has no receiver.
	_ = s.enqueueFrame(ctx, outFrame{frame: datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.RelayWindowUpdate{IncrementBytes: inc})})
}

// Close removes the stream from its connection. sendClose sends a relay
// stream close frame, which the control plane does whenever an RPC ends
// for a reason other than an agent session-end or error frame.
func (s *Stream) Close(sendClose bool) {
	var final *ownsandv1.DataFrame
	if sendClose {
		final = datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.RelayStreamClose{})
	}
	s.closeWith(final)
}

// closeWith removes the stream from its connection like Close and enqueues
// final, when not nil, as the last frame of the stream. The enqueue never
// blocks, because the callers include the receive loop, and never drops the
// frame: the stream reserved a place for it when Open admitted it. The stream
// keeps its connection and grant admission slots until the writer is done with
// final, so the pending finals stay bounded by MaxStreamsPerConn. A closed
// connection ends the stream on the agent too, so then no frame is queued. A
// stream that already closed sends nothing.
func (s *Stream) closeWith(final *ownsandv1.DataFrame) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.markClosedLocked()
	s.mu.Unlock()
	s.finishClose(final)
}

func (s *Stream) markClosedLocked() {
	if !s.closed {
		close(s.closedCh)
	}
	// Leave the open set under receiptMu, the lock under which dispatch
	// samples a receipt. A frame sampled before this point counts as received
	// while the stream was open. receiptMu is a leaf lock, so taking it under
	// s.mu cannot deadlock.
	s.conn.receiptMu.Lock()
	delete(s.conn.openStreamIDs, s.ID)
	s.conn.receiptMu.Unlock()
	s.closed = true
	s.queue = nil
	s.queuedFrames, s.controlFrames, s.controlBytes = 0, 0, 0
}

// finishClose finalizes the close after the caller releases s.mu. The
// connection's receive path can hold c.mu while checking if a stream closed.
func (s *Stream) finishClose(final *ownsandv1.DataFrame) {
	c := s.conn
	c.mu.Lock()
	if c.streams[s.ID] == s {
		delete(c.streams, s.ID)
	}
	if final != nil && c.ctx.Err() == nil {
		// Keep the admission slots, and with them the reserved place.
		c.pendingFinals++
		select {
		case c.out <- outFrame{frame: final, final: true, grantID: s.GrantID}:
			c.mu.Unlock()
			return
		default:
			// Unreachable while the admission invariant holds: log it and
			// release the slots instead of leaking them.
			c.releaseFinalLocked(s.GrantID)
			c.mu.Unlock()
			slog.Error("relay final frame dropped: the outbound queue has no reserved place",
				slog.String("device_id", c.DeviceID), slog.Uint64("stream_id", s.ID), slog.String("grant_id", s.GrantID))
			return
		}
	}
	if c.perGrant[s.GrantID]--; c.perGrant[s.GrantID] <= 0 {
		delete(c.perGrant, s.GrantID)
	}
	c.mu.Unlock()
}

// Registry maps devices to their current relay connection.
type Registry struct {
	mu      sync.Mutex
	conns   map[string]*Conn
	changed chan struct{}
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{conns: map[string]*Conn{}, changed: make(chan struct{})}
}

// Register makes c the device's connection and closes an older one, whose
// RPCs end with unavailable. current reports whether the agent channel that c
// is bound to is still the device's current channel; it runs under the
// registry lock, so a stale channel cannot replace a newer connection between
// the caller's channel lookup and the swap. When it returns false, Register
// changes nothing and returns ErrStaleChannel. When c's context is already
// canceled, Register also changes nothing and returns the context error, so a
// dead replacement never evicts a live connection that can still serve (Get
// ignores connections with a canceled context). current must not call back
// into the registry. A nil current accepts every connection.
func (r *Registry) Register(c *Conn, current func() bool) error {
	r.mu.Lock()
	if err := c.ctx.Err(); err != nil {
		r.mu.Unlock()
		return err
	}
	if current != nil && !current() {
		r.mu.Unlock()
		return ErrStaleChannel
	}
	// current() may run caller code that cancels the replacement; check again
	// so a canceled replacement never marks or closes the live connection.
	if err := c.ctx.Err(); err != nil {
		r.mu.Unlock()
		return err
	}
	old := r.conns[c.DeviceID]
	if old != nil {
		// Mark the old connection before new RPCs can use the replacement.
		old.replaced.Store(true)
	}
	r.conns[c.DeviceID] = c
	ch := r.changed
	r.changed = make(chan struct{})
	r.mu.Unlock()
	close(ch)
	if old != nil {
		old.Close(ErrReplaced)
	}
	return nil
}

// Unregister removes c when it is still current.
func (r *Registry) Unregister(c *Conn) {
	r.mu.Lock()
	if r.conns[c.DeviceID] == c {
		delete(r.conns, c.DeviceID)
	}
	r.mu.Unlock()
}

// Get returns the device's open connection bound to gen, or nil.
func (r *Registry) Get(deviceID string, gen uint64) *Conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.conns[deviceID]
	if c == nil || c.Generation != gen || c.ctx.Err() != nil {
		return nil
	}
	return c
}

// Wait returns the device's connection, waiting up to timeout for one to
// register.
func (r *Registry) Wait(ctx context.Context, deviceID string, gen uint64, timeout time.Duration) *Conn {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		r.mu.Lock()
		ch := r.changed
		r.mu.Unlock()
		if c := r.Get(deviceID, gen); c != nil {
			return c
		}
		select {
		case <-ch:
		case <-deadline.C:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// CloseChannel closes the device's connections bound to an agent channel
// generation that closed.
func (r *Registry) CloseChannel(deviceID string, gen uint64) {
	r.mu.Lock()
	c := r.conns[deviceID]
	r.mu.Unlock()
	if c != nil && c.Generation == gen {
		c.Close(errors.New("the agent channel closed"))
	}
}

// RevokeGrant ends only the streams admitted under the revoked grant. Next of
// each of them returns ErrRevoked at once and discards the frames that still
// wait for the handler. A stream whose stream open frame is queued gets a
// stream close frame; a stream that Open has not published gets no frame, and
// its Open returns ErrRevoked.
func (c *Conn) RevokeGrant(id string) {
	c.mu.Lock()
	var streams []*Stream
	for _, stream := range c.streams {
		if stream.GrantID == id {
			streams = append(streams, stream)
		}
	}
	c.mu.Unlock()
	if len(streams) == 0 {
		return
	}
	slog.InfoContext(c.ctx, "relay_grant_streams_revoked",
		slog.String("device_id", c.DeviceID), slog.String("grant_id", id), slog.Int("streams", len(streams)))
	for _, stream := range streams {
		stream.revoke()
	}
}

// revoke closes the stream for a revoked grant and wakes its handler with
// ErrRevoked. The agent's own REVOKED session end cannot reach the handler,
// because a closed stream drops its frames. A stream that already closed stays
// as it is.
func (s *Stream) revoke() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.markClosedLocked()
	if s.err == nil {
		s.err = ErrRevoked
	}
	ch := s.notify
	s.notify = make(chan struct{})
	published := s.published
	s.mu.Unlock()
	close(ch)
	var final *ownsandv1.DataFrame
	if published {
		final = datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.RelayStreamClose{})
	}
	s.finishClose(final)
}
