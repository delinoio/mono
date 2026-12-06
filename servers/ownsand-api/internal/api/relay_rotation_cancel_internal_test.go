// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

// rotationHarness runs serveStream against a real relay connection whose
// agent side the test drives frame by frame, so the request context can end at
// an exact point of the handler: while the accepted event is being sent, with
// the next agent frame already queued or not. Nothing here depends on timing.
type rotationHarness struct {
	t      *testing.T
	plane  *DataPlane
	conn   *relay.Conn
	call   *relayCall
	logs   *bytes.Buffer
	in     chan *ownsandv1.DataFrame
	idle   chan struct{}
	done   chan struct{}
	runEnd chan error
	// synced is set when the connection waits in recv for its next frame.
	synced bool

	// onSend, when set, runs after serve recorded each event the handler sent
	// to the caller, still inside the handler's send call.
	onSend func(*ownsandv1.ExecEvent)

	mu     sync.Mutex
	events []*ownsandv1.ExecEvent
	sent   chan *ownsandv1.DataFrame
}

func newRotationHarness(t *testing.T, timing RelayTiming, beforeSend func(*ownsandv1.DataFrame)) *rotationHarness {
	t.Helper()
	limits := relay.Limits{StreamBuffer: datapath.MinWindowSize, MaxStreamsPerConn: 4, MaxStreamsPerGrant: 4, Keepalive: time.Minute, IdleTimeout: time.Hour}
	h := &rotationHarness{
		t: t, logs: &bytes.Buffer{},
		in: make(chan *ownsandv1.DataFrame), idle: make(chan struct{}), done: make(chan struct{}),
		runEnd: make(chan error, 1), sent: make(chan *ownsandv1.DataFrame, 64),
	}
	conn := relay.NewConn(context.Background(), "device", 1, limits)
	h.conn = conn
	// recv signals on idle each time it asks for the next frame. The
	// connection dispatches a frame before it calls recv again, so a receive
	// from idle after a feed proves that the frame reached its stream queue.
	recv := func() (*ownsandv1.DataFrame, error) {
		select {
		case h.idle <- struct{}{}:
		case <-h.done:
			return nil, errors.New("test finished")
		}
		select {
		case f := <-h.in:
			return f, nil
		case <-h.done:
			return nil, errors.New("test finished")
		}
	}
	send := func(f *ownsandv1.DataFrame) error {
		if beforeSend != nil {
			beforeSend(f)
		}
		if f.GetRelayKeepalive() != nil {
			return nil
		}
		select {
		case h.sent <- f:
		default:
		}
		return nil
	}
	go func() { h.runEnd <- conn.Run(recv, send) }()
	t.Cleanup(func() {
		close(h.done)
		conn.Close(errors.New("test finished"))
		<-h.runEnd
	})
	stream, err := conn.Open(context.Background(), "grant-1", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	h.plane = &DataPlane{
		S:      &Service{Logger: slog.New(slog.NewJSONHandler(h.logs, nil)), Now: time.Now},
		Timing: timing,
	}
	// The stream was allocated an hour ago. With the one-minute Rotation of
	// pastRotation, the rotation time passed 59 minutes ago, so the rotation
	// branch is reached at the first frame on every platform. The tests must
	// not rely on a short rotation interval that elapses between two
	// time.Now calls: on Windows the Go clock only advances every 0.5 to
	// 15.6 ms, so the allocation time and the first frame can read the same
	// instant, the rotation check is false and the handler forwards the frame.
	stream.Started = time.Now().Add(-time.Hour)
	h.call = &relayCall{procedure: "/delino.ownsand.v1.RelayService/Exec", grant: &grants.Grant{ID: "grant-1"}, stream: stream, start: time.Now()}
	h.feed(&ownsandv1.RelayWindowUpdate{IncrementBytes: datapath.MinWindowSize})
	return h
}

// feed delivers one agent frame and returns after the connection queued it on
// its stream.
func (h *rotationHarness) feed(payload any) {
	h.t.Helper()
	var f *ownsandv1.DataFrame
	switch p := payload.(type) {
	case *ownsandv1.RequestAccepted:
		f = datapath.MustNewFrame(h.call.stream.ID, "sandbox", p)
	case *ownsandv1.ExecEvent:
		f = datapath.MustNewFrame(h.call.stream.ID, "sandbox", p)
	case *ownsandv1.RelayWindowUpdate:
		f = datapath.MustNewFrame(h.call.stream.ID, "sandbox", p)
	default:
		h.t.Fatalf("unsupported payload %T", payload)
	}
	// The connection calls recv, which signals on idle, once per frame, after
	// it dispatched the previous one. The signal that follows the delivery
	// below proves that f reached its stream queue; it stays consumed until
	// the next feed, which then needs no new signal.
	waitIdle := func() {
		select {
		case <-h.idle:
		case <-time.After(10 * time.Second):
			h.t.Fatal("the relay connection did not ask for a frame")
		}
	}
	if !h.synced {
		waitIdle()
	}
	h.in <- f
	waitIdle()
	h.synced = true
}

// serve runs serveStream with ctx. onAccepted runs inside the callback that
// sends the accepted event to the caller, which is the point at which the
// handler has committed to the accepted state and not yet read the next frame.
func (h *rotationHarness) serve(ctx context.Context, onAccepted func()) error {
	h.t.Helper()
	send := func(e *ownsandv1.ExecEvent) error {
		h.mu.Lock()
		h.events = append(h.events, e)
		h.mu.Unlock()
		if h.onSend != nil {
			h.onSend(e)
		}
		if e.GetAccepted() != nil && onAccepted != nil {
			onAccepted()
		}
		return nil
	}
	request := datapath.MustNewFrame(h.call.stream.ID, "sandbox", &ownsandv1.ExecRequest{})
	return h.plane.serveStream(ctx, h.call, time.Now().Add(time.Minute), request, execEvents(send))
}

func (h *rotationHarness) eventKinds() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var kinds []string
	for _, e := range h.events {
		switch {
		case e.GetAccepted() != nil:
			kinds = append(kinds, "accepted")
		case e.GetStdout() != nil:
			kinds = append(kinds, "stdout")
		case e.GetExited() != nil:
			kinds = append(kinds, "exited")
		case e.GetKeepalive() != nil:
			kinds = append(kinds, "keepalive")
		default:
			kinds = append(kinds, "other")
		}
	}
	return kinds
}

// waitClose waits for the relay stream close frame of the call on the agent
// connection.
func (h *rotationHarness) waitClose() {
	h.t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case f := <-h.sent:
			if f.GetStreamId() == h.call.stream.ID && f.GetRelayStreamClose() != nil {
				return
			}
		case <-timeout:
			h.t.Fatal("the agent did not receive a relay stream close frame")
		}
	}
}

// logCode returns the code of the relay_rpc log record.
func (h *rotationHarness) logCode() string {
	h.t.Helper()
	for _, line := range strings.Split(h.logs.String(), "\n") {
		var rec struct {
			Msg  string `json:"msg"`
			Code string `json:"code"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.Msg == "relay_rpc" {
			return rec.Code
		}
	}
	h.t.Fatalf("no relay_rpc log record in %q", h.logs.String())
	return ""
}

// pastRotation is a timing whose rotation time has already passed when the
// first frame after the accepted event is received: newRotationHarness
// allocates the stream an hour in the past, which is far beyond this one-minute
// Rotation and beyond the resolution of any platform clock.
var pastRotation = RelayTiming{Rotation: time.Minute, Keepalive: time.Minute, Acceptance: time.Minute, RequestDeadline: time.Minute}

func stdout(data string) *ownsandv1.ExecEvent {
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte(data)}}}
}

// rotationCleanupCheck is the number of Err calls of the request context after
// the accepted event on a path that rotates: the check that follows the
// accepted send, the check that follows the receive, and the check in the
// deferred cleanup that keeps a rotation from returning OK to a caller that
// left. Only the third check can see a caller error that appears after the
// rotation decision, so a fixture that ends the context at this call proves
// that the handler reached the decision first.
const rotationCleanupCheck = 3

// endAtRotation returns a request context that stays live through the checks
// that precede the rotation decision and ends with err at the cleanup check.
// The caller arms it inside the accepted callback.
func endAtRotation(err error) *cleanupCancelContext {
	return &cleanupCancelContext{Context: context.Background(), cancelAt: rotationCleanupCheck, err: err}
}

// requireRotationReached fails unless the handler made the checks of a path
// that rotated. Fewer checks mean that the handler returned before the
// rotation decision, for example at the response check of the accepted event,
// so the fixture would pass without the rotation-time check under test.
func requireRotationReached(t *testing.T, ctx *cleanupCancelContext) {
	t.Helper()
	if got := ctx.calls.Load(); got != rotationCleanupCheck {
		t.Fatalf("%d context checks after the accepted event, want %d: the handler did not reach the rotation decision and its cleanup check", got, rotationCleanupCheck)
	}
}

// TestRotationAfterRequestCancelReturnsContextError checks that a rotation
// that finds the request context ended does not return OK. Another agent frame
// is already queued when the handler sends the accepted event; the caller
// cancels after the handler passed every check before the rotation decision.
// The call is logged as canceled, the queued frame stays unsent, and the agent
// receives a stream close frame.
func TestRotationAfterRequestCancelReturnsContextError(t *testing.T) {
	t.Parallel()
	h := newRotationHarness(t, pastRotation, nil)
	h.feed(&ownsandv1.RequestAccepted{})
	ctx := endAtRotation(context.Canceled)
	err := h.serve(ctx, func() {
		h.feed(stdout("after"))
		ctx.armed.Store(true)
	})
	requireRotationReached(t, ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("serveStream = %v, want context.Canceled", err)
	}
	if got := h.logCode(); got != "canceled" {
		t.Errorf("logged code = %q, want canceled", got)
	}
	if got := h.eventKinds(); len(got) != 1 || got[0] != "accepted" {
		t.Errorf("events = %v, want only the accepted event", got)
	}
	if h.call.frames != 0 || h.call.bytes != 0 {
		t.Errorf("forwarded %d frames and %d bytes, want none", h.call.frames, h.call.bytes)
	}
	h.waitClose()
}

// TestRotationAfterRequestDeadlineReturnsDeadlineExceeded is the same check
// for a request context that ended with its deadline. Done stays open to
// simulate a deadline first observed through Err.
func TestRotationAfterRequestDeadlineReturnsDeadlineExceeded(t *testing.T) {
	t.Parallel()
	h := newRotationHarness(t, pastRotation, nil)
	h.feed(&ownsandv1.RequestAccepted{})
	ctx := endAtRotation(context.DeadlineExceeded)
	err := h.serve(ctx, func() {
		h.feed(stdout("after"))
		ctx.armed.Store(true)
	})
	requireRotationReached(t, ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("serveStream = %v, want context.DeadlineExceeded", err)
	}
	if got := h.logCode(); got != "deadline_exceeded" {
		t.Errorf("logged code = %q, want deadline_exceeded", got)
	}
	if got := h.eventKinds(); len(got) != 1 || got[0] != "accepted" {
		t.Errorf("events = %v, want only the accepted event", got)
	}
	if h.call.frames != 0 || h.call.bytes != 0 {
		t.Errorf("forwarded %d frames and %d bytes, want none", h.call.frames, h.call.bytes)
	}
	h.waitClose()
}

// TestRotationWithEmptyQueueAfterRequestCancel checks cancellation at
// rotation with no queued frame after the accepted event: the rotation
// decision happens on a keepalive wake.
func TestRotationWithEmptyQueueAfterRequestCancel(t *testing.T) {
	t.Parallel()
	timing := pastRotation
	timing.Keepalive = 4 * time.Millisecond // the handler wakes every millisecond
	h := newRotationHarness(t, timing, nil)
	h.feed(&ownsandv1.RequestAccepted{})
	ctx := endAtRotation(context.Canceled)
	err := h.serve(ctx, func() { ctx.armed.Store(true) })
	requireRotationReached(t, ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("serveStream = %v, want context.Canceled", err)
	}
	if got := h.logCode(); got != "canceled" {
		t.Errorf("logged code = %q, want canceled", got)
	}
	if got := h.eventKinds(); len(got) != 1 || got[0] != "accepted" {
		t.Errorf("events = %v, want only the accepted event", got)
	}
	if h.call.frames != 0 || h.call.bytes != 0 {
		t.Errorf("forwarded %d frames and %d bytes, want none", h.call.frames, h.call.bytes)
	}
	h.waitClose()
}

// TestRotationWithLiveContextReturnsOK is the control: the same queued frame
// with a live context still rotates with OK status, the frame at or after the
// deadline is not forwarded, no extra event is sent and the agent still gets
// its stream close frame.
func TestRotationWithLiveContextReturnsOK(t *testing.T) {
	t.Parallel()
	h := newRotationHarness(t, pastRotation, nil)
	h.feed(&ownsandv1.RequestAccepted{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := h.serve(ctx, func() { h.feed(stdout("after")) })
	if err != nil {
		t.Fatalf("serveStream = %v, want nil (rotation)", err)
	}
	if got := h.logCode(); got != "ok" {
		t.Errorf("logged code = %q, want ok", got)
	}
	if got := h.eventKinds(); len(got) != 1 || got[0] != "accepted" {
		t.Errorf("events = %v, want only the accepted event", got)
	}
	if h.call.frames != 0 || h.call.bytes != 0 {
		t.Errorf("forwarded %d frames and %d bytes, want none", h.call.frames, h.call.bytes)
	}
	h.waitClose()
}

// TestRotationWhileReturningRelayCredit holds the connection writer after
// request acceptance, so returning credit for delivered output must wait
// for room. Rotation still returns OK and reserves a close frame.
func TestRotationWhileReturningRelayCredit(t *testing.T) {
	t.Parallel()
	timing := pastRotation
	timing.Rotation = time.Second
	writerBlocked := make(chan struct{})
	releaseWriter := make(chan struct{})
	var block sync.Once
	h := newRotationHarness(t, timing, func(f *ownsandv1.DataFrame) {
		if f.GetStreamId() != 0 && f.GetRelayKeepalive() != nil {
			block.Do(func() {
				close(writerBlocked)
				<-releaseWriter
			})
		}
	})
	release := sync.OnceFunc(func() { close(releaseWriter) })
	t.Cleanup(release)
	h.call.stream.Started = time.Now()
	rotateAt := h.call.stream.Started.Add(timing.Rotation)
	ctx, cancel := context.WithDeadline(context.Background(), rotateAt.Add(time.Second))
	defer cancel()
	h.feed(&ownsandv1.RequestAccepted{})
	var creditWait <-chan struct{}
	err := h.serve(ctx, func() {
		fillCtx, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		defer stop()
		f := datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})
		if err := h.call.stream.Send(fillCtx, f); err != nil {
			t.Fatalf("send the frame that gates the writer: %v", err)
		}
		select {
		case <-writerBlocked:
		case <-fillCtx.Done():
			t.Fatal("the writer did not reach the gate")
		}
		// Use a fresh frame for each send because Send sets its identifiers.
		filled := 0
		for {
			f := datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})
			err := h.call.stream.Send(fillCtx, f)
			if errors.Is(err, context.DeadlineExceeded) {
				break
			}
			if err != nil {
				t.Fatalf("fill the agent connection's queue: %v", err)
			}
			filled++
		}
		if filled != 1024 {
			t.Fatalf("queued %d frames, want all 1024 ordinary slots filled", filled)
		}
		// Watch for the credit return of this stream before the stdout
		// reaches it. The probe fires only when the return finds the
		// outbound queue full and has to wait for a slot.
		creditWait = h.conn.WatchWindowUpdateWaitForTest(h.call.stream.ID)
		h.feed(stdout("before rotation"))
		if !time.Now().Before(rotateAt) {
			t.Fatal("the setup exceeded the rotation deadline")
		}
	})
	if err != nil {
		t.Fatalf("serveStream = %v, want clean rotation with credit pending", err)
	}
	if time.Now().Before(rotateAt) {
		t.Fatal("the stream ended before its rotation deadline")
	}
	// Rotation must interrupt a credit return that already waits for room.
	// Without this check, the test passes when no credit return happens.
	select {
	case <-creditWait:
	default:
		t.Fatal("the credit return for the delivered output never waited for an outbound slot")
	}
	if got := h.eventKinds(); len(got) != 2 || got[0] != "accepted" || got[1] != "stdout" {
		t.Fatalf("events = %v, want accepted and stdout without a final event", got)
	}
	if h.call.frames != 1 || h.call.bytes <= 0 {
		t.Fatalf("forwarded %d frames and %d bytes, want one payload frame", h.call.frames, h.call.bytes)
	}
	if got := h.logCode(); got != "ok" {
		t.Errorf("logged code = %q, want ok", got)
	}
	release()
	h.waitClose()
}

// queuedReplyContext exposes the error after the response check for the
// accepted event. This lets the test reach Next with the terminal reply queued.
type queuedReplyContext struct {
	context.Context
	err    error
	queued atomic.Bool
	checks atomic.Uint32
}

func (c *queuedReplyContext) Err() error {
	if c.queued.Load() && c.checks.Add(1) > 1 {
		return c.err
	}
	return c.Context.Err()
}

func TestRotationInFutureWithQueuedTerminalReply(t *testing.T) {
	t.Parallel()
	timing := pastRotation
	timing.Rotation = 2 * time.Hour // the harness sets Started one hour in the past
	for _, tc := range []struct {
		name       string
		wantErr    error
		wantCode   string
		wantEvents []string
	}{
		{
			name:       "canceled",
			wantErr:    context.Canceled,
			wantCode:   "canceled",
			wantEvents: []string{"accepted"},
		},
		{
			name:       "deadline exceeded",
			wantErr:    context.DeadlineExceeded,
			wantCode:   "deadline_exceeded",
			wantEvents: []string{"accepted"},
		},
		{
			name:       "live",
			wantCode:   "ok",
			wantEvents: []string{"accepted", "exited"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRotationHarness(t, timing, nil)
			h.feed(&ownsandv1.RequestAccepted{})
			ctx := &queuedReplyContext{Context: context.Background(), err: tc.wantErr}
			exited := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
				Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0},
			}}}
			err := h.serve(ctx, func() {
				h.feed(exited)
				ctx.queued.Store(tc.wantErr != nil)
			})
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("serveStream = %v, want %v", err, tc.wantErr)
			}
			if got := h.logCode(); got != tc.wantCode {
				t.Errorf("logged code = %q, want %q", got, tc.wantCode)
			}
			if got := h.eventKinds(); !slices.Equal(got, tc.wantEvents) {
				t.Errorf("events = %v, want %v", got, tc.wantEvents)
			}
			wantFrames, wantBytes := 0, int64(0)
			if tc.wantErr == nil {
				wantFrames = 1
				wantBytes = datapath.FrameCost(datapath.MustNewFrame(h.call.stream.ID, "sandbox", exited))
			}
			if h.call.frames != wantFrames || h.call.bytes != wantBytes {
				t.Errorf("forwarded %d frames and %d bytes, want %d frames and %d bytes", h.call.frames, h.call.bytes, wantFrames, wantBytes)
			}
			h.waitClose()
		})
	}
}

// cleanupCancelContext ends with context.Canceled at the cancelAt-th Err call
// after arm, and counts the Err calls after arm. The handler calls Err from one
// goroutine only after the accepted event, because the request upload ended by
// then, so the count is stable for one fixture. The last call of a rotation is
// the check that follows the stream close in the deferred cleanup, which no
// earlier check of the handler covers.
type cleanupCancelContext struct {
	context.Context
	armed    atomic.Bool
	calls    atomic.Int64
	cancelAt int64 // 0 never cancels
	err      error // the error from the cancelAt-th call; nil means context.Canceled
}

func (c *cleanupCancelContext) Err() error {
	if c.armed.Load() {
		if n := c.calls.Add(1); c.cancelAt > 0 && n >= c.cancelAt {
			if c.err != nil {
				return c.err
			}
			return context.Canceled
		}
	}
	return c.Context.Err()
}

// TestRotationCanceledDuringCleanup checks that a caller that cancels after
// the last response check and before the handler returns, while it closes the
// stream, does not get an OK rotation. The OK status would count as one billed
// Class A call, but a stream that the caller cancels is not billed. The
// uncanceled control rotates with OK and sets the check count at which the
// canceled run cancels.
func TestRotationCanceledDuringCleanup(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, cancelAt int64) (*cleanupCancelContext, *rotationHarness, error) {
		h := newRotationHarness(t, pastRotation, nil)
		h.feed(&ownsandv1.RequestAccepted{})
		ctx := &cleanupCancelContext{Context: context.Background(), cancelAt: cancelAt}
		err := h.serve(ctx, func() {
			h.feed(stdout("after"))
			ctx.armed.Store(true)
		})
		h.waitClose()
		return ctx, h, err
	}
	control, h, err := run(t, 0)
	if err != nil {
		t.Fatalf("control: serveStream = %v, want nil (rotation)", err)
	}
	if got := h.logCode(); got != "ok" {
		t.Errorf("control: logged code = %q, want ok", got)
	}
	checks := control.calls.Load()
	// After the accepted event the handler checks the context twice (before it
	// decides to rotate, in responseError of the receive and of the loop
	// top); the cleanup check is the third. A handler without the cleanup check
	// makes two and the canceled run below would cancel at an earlier check.
	if checks != 3 {
		t.Fatalf("control: %d context checks after the accepted event, want 3 including the cleanup check", checks)
	}
	_, h, err = run(t, checks) // cancels at the cleanup check only
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("serveStream = %v, want context.Canceled", err)
	}
	if got := h.logCode(); got != "canceled" {
		t.Errorf("logged code = %q, want canceled", got)
	}
	if got := h.eventKinds(); len(got) != 1 || got[0] != "accepted" {
		t.Errorf("events = %v, want only the accepted event", got)
	}
	if h.call.frames != 0 || h.call.bytes != 0 {
		t.Errorf("forwarded %d frames and %d bytes, want none", h.call.frames, h.call.bytes)
	}
}

// cancelAfterTerminalSendContext is a request context whose caller cancels in
// the window that follows the check after the terminal send: once armed, the
// first Err call, which is that check, reports no error and cancels the
// caller, and every later call reports the cancellation. A handler that
// applies the caller error again in its deferred cleanup therefore sees a
// canceled caller, while a handler that ignores it for a delivered final event
// does not.
type cancelAfterTerminalSendContext struct {
	context.Context
	cancel context.CancelFunc
	armed  atomic.Bool
	fired  atomic.Bool
}

func (c *cancelAfterTerminalSendContext) Err() error {
	if c.armed.Load() && c.fired.CompareAndSwap(false, true) {
		c.cancel()
		return nil
	}
	return c.Context.Err()
}

// TestTerminalEventStaysOKWhenCanceledDuringCleanup checks that a call that
// delivered its terminal event keeps its OK status when the caller cancels
// after the final event was sent and before the deferred cleanup classifies
// the outcome. The cleanup check applies to rotation returns only. The test
// proves that the cancellation happened before the handler returned: a
// cleanup that applied the caller error to every nil result would return
// context.Canceled and log canceled.
func TestTerminalEventStaysOKWhenCanceledDuringCleanup(t *testing.T) {
	t.Parallel()
	timing := pastRotation
	timing.Rotation = 2 * time.Hour // the harness sets Started one hour in the past
	h := newRotationHarness(t, timing, nil)
	h.feed(&ownsandv1.RequestAccepted{})
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &cancelAfterTerminalSendContext{Context: base, cancel: cancel}
	h.onSend = func(e *ownsandv1.ExecEvent) {
		if e.GetExited() != nil {
			ctx.armed.Store(true)
		}
	}
	exited := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
		Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0},
	}}}
	err := h.serve(ctx, func() { h.feed(exited) })
	if !ctx.fired.Load() {
		t.Fatal("the caller did not cancel after the terminal event was sent: the handler returned before the cleanup window under test")
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("request context = %v after serveStream, want context.Canceled", ctx.Err())
	}
	if err != nil {
		t.Fatalf("serveStream = %v, want nil", err)
	}
	if got := h.logCode(); got != "ok" {
		t.Errorf("logged code = %q, want ok", got)
	}
	if got := h.eventKinds(); !slices.Equal(got, []string{"accepted", "exited"}) {
		t.Errorf("events = %v, want accepted and exited", got)
	}
	h.waitClose()
}
