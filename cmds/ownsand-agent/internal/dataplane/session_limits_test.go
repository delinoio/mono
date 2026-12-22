// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// blockingDispatcher holds every request until its stream is released or its
// context ends, and records the streams that reached it.
type blockingDispatcher struct {
	mu      sync.Mutex
	started []uint64
	release map[uint64]chan struct{}
}

func newBlockingDispatcher() *blockingDispatcher {
	return &blockingDispatcher{release: map[uint64]chan struct{}{}}
}

func (b *blockingDispatcher) gate(id uint64) chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	g := b.release[id]
	if g == nil {
		g = make(chan struct{})
		b.release[id] = g
	}
	return g
}

func (b *blockingDispatcher) Handle(ctx context.Context, req ops.Request, _ ops.Sink) ops.Outcome {
	id := req.Frame.GetStreamId()
	g := b.gate(id)
	b.mu.Lock()
	b.started = append(b.started, id)
	b.mu.Unlock()
	select {
	case <-g:
	case <-ctx.Done():
	}
	return ops.Outcome{}
}

func (b *blockingDispatcher) ExecEnded(string) bool { return true }

func (b *blockingDispatcher) releaseStream(id uint64) { close(b.gate(id)) }

func (b *blockingDispatcher) startedStreams() []uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]uint64(nil), b.started...)
}

func (s *session) openStreams() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.streams)
}

// limitedSession opens one session on a data plane with the given limits and
// a blocking dispatcher.
func limitedSession(t *testing.T, w *world, limits SessionLimits, timing Timing) (*DataPlane, *blockingDispatcher, *caller, *session) {
	t.Helper()
	disp := newBlockingDispatcher()
	dp := New(Options{Dispatcher: disp, Sandboxes: w.m, Logger: logger(), Timing: timing, SessionLimits: limits, IncludeLoopback: true, InterfaceFilter: loopbackOnly})
	t.Cleanup(dp.Close)
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	c, id := w.session(t, dp, ch, time.Hour)
	dp.mu.Lock()
	s := dp.sessions[id]
	dp.mu.Unlock()
	if s == nil {
		t.Fatal("session not registered")
	}
	return dp, disp, c, s
}

// fatalReporter is the part of testing.TB that the rejection helpers use, so a
// control test can run a helper over a stub and observe that it fails.
type fatalReporter interface {
	Helper()
	Fatalf(format string, args ...any)
}

// frameReader is the caller side of a session: it sends request frames and
// reads the frames that the session answers with, in the order it wrote them.
type frameReader interface {
	send(*ownsandv1.DataFrame)
	next() *ownsandv1.DataFrame
}

// probeStreamID is a stream that carries only the completion probe of
// requireStreamRejectedOnce.
const probeStreamID = 9

// requireStreamRejected reads the one frame that answers a rejected request.
func requireStreamRejected(t fatalReporter, c frameReader, id uint64) {
	t.Helper()
	f := c.next()
	if f.GetStreamId() != id {
		t.Fatalf("frame on stream %d, want %d", f.GetStreamId(), id)
	}
	if got := f.GetError().GetCode(); got != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED {
		t.Fatalf("frame %v, want a resource_exhausted error", f)
	}
	if f.GetError().GetMessage() != "agent peer-to-peer stream capacity reached" {
		t.Fatalf("message %q", f.GetError().GetMessage())
	}
}

// requireStreamRejectedOnce requires exactly one resource_exhausted frame for
// the rejected stream. A frame that follows the first one cannot be waited
// for, so the helper sends a probe frame that the session answers on its own
// stream; the data channel is ordered and the session reads it after the
// rejected request, so a second frame for the rejected stream would arrive
// before the probe answer. sandboxID names the sandbox of the session.
func requireStreamRejectedOnce(t fatalReporter, c frameReader, id uint64, sandboxID string) {
	t.Helper()
	requireStreamRejected(t, c, id)
	// An error frame is not a request kind, so the session answers it with
	// one invalid_argument frame on the probe stream and starts nothing.
	c.send(datapath.MustNewFrame(probeStreamID, sandboxID, &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "probe"}))
	f := c.next()
	if f.GetStreamId() != probeStreamID {
		t.Fatalf("frame %v after the rejection of stream %d, want only the answer to the probe on stream %d", f, id, probeStreamID)
	}
	if got := f.GetError().GetCode(); got != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Fatalf("probe answer %v, want an invalid_argument error", f)
	}
}

// startedRecorder lists the streams that reached a dispatcher in order.
type startedRecorder interface {
	startedStreams() []uint64
}

// requireStreamNeverDispatched fails when stream id is among the streams that
// reached the dispatcher. Call it after a point that proves the dispatcher
// took a later request, such as a valid request entering it, so that a
// dispatch of the rejected stream that runs in a goroutine has had its turn
// before the valid one.
func requireStreamNeverDispatched(t fatalReporter, disp startedRecorder, id uint64) {
	t.Helper()
	got := disp.startedStreams()
	for _, started := range got {
		if started == id {
			t.Fatalf("dispatcher saw streams %v, want rejected stream %d never dispatched", got, id)
		}
	}
}

// stubFatal records a helper failure and stops the helper like testing.T does.
type stubFatal struct{ msg string }

type stubFatalStop struct{}

func (f *stubFatal) Helper() {}

func (f *stubFatal) Fatalf(format string, args ...any) {
	f.msg = fmt.Sprintf(format, args...)
	panic(stubFatalStop{})
}

// failed runs check and reports whether it ended in a Fatalf of the stub.
func (f *stubFatal) failed(check func()) (failed bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(stubFatalStop); !ok {
				panic(r)
			}
			failed = true
		}
	}()
	check()
	return false
}

// stubSession answers like a session: it queues the frames it was given at
// construction (the rejection and any duplicate of it) and answers a probe
// frame with an invalid_argument error on the probe stream, after them.
type stubSession struct {
	queue     []*ownsandv1.DataFrame
	sandboxID string
}

func (s *stubSession) send(f *ownsandv1.DataFrame) {
	s.queue = append(s.queue, datapath.MustNewFrame(f.GetStreamId(), s.sandboxID, &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, Message: "answer"}))
}

func (s *stubSession) next() *ownsandv1.DataFrame {
	f := s.queue[0]
	s.queue = s.queue[1:]
	return f
}

func stubRejection(sandboxID string, id uint64) *ownsandv1.DataFrame {
	return datapath.MustNewFrame(id, sandboxID, &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "agent peer-to-peer stream capacity reached"})
}

// The rejection helper accepts exactly one frame for the rejected stream and
// fails on a second identical frame, which the stream-limit tests would not
// see without the probe.
func TestRequireStreamRejectedOnceDetectsDuplicateFrame(t *testing.T) {
	t.Parallel()
	const sandboxID = "sandbox"
	for _, tt := range []struct {
		name       string
		frames     int
		wantFailed bool
	}{
		{"one frame", 1, false},
		{"two frames", 2, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := &stubSession{sandboxID: sandboxID}
			for range tt.frames {
				s.queue = append(s.queue, stubRejection(sandboxID, 3))
			}
			stub := &stubFatal{}
			if got := stub.failed(func() { requireStreamRejectedOnce(stub, s, 3, sandboxID) }); got != tt.wantFailed {
				t.Fatalf("helper failed = %v (%s), want %v", got, stub.msg, tt.wantFailed)
			}
		})
	}
}

// The dispatch helper fails on a rejected stream that reached the dispatcher,
// including one held back until after the valid stream entered it.
func TestRequireStreamNeverDispatchedDetectsLateDispatch(t *testing.T) {
	t.Parallel()
	disp := newBlockingDispatcher()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() { cancel(); wg.Wait() })
	handle := func(id uint64) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			disp.Handle(ctx, ops.Request{Frame: datapath.MustNewFrame(id, "sandbox", &ownsandv1.ErrorDetail{})}, nil)
		}()
	}
	handle(1)
	handle(2)
	waitFor(t, "two streams", func() bool { return len(disp.startedStreams()) == 2 })
	stub := &stubFatal{}
	if stub.failed(func() { requireStreamNeverDispatched(stub, disp, 3) }) {
		t.Fatalf("helper failed without a dispatch of stream 3: %s", stub.msg)
	}
	// Stream 3 enters the dispatcher after the valid stream 4 did.
	handle(4)
	waitFor(t, "stream 4", func() bool { return len(disp.startedStreams()) == 3 })
	handle(3)
	waitFor(t, "stream 3", func() bool { return len(disp.startedStreams()) == 4 })
	if !stub.failed(func() { requireStreamNeverDispatched(stub, disp, 3) }) {
		t.Fatal("helper accepted a rejected stream that reached the dispatcher")
	}
}

// A request on a new stream beyond the limit gets one resource_exhausted
// frame, registers nothing and reaches no dispatcher; the session stays open
// and takes a request again once a stream ended.
func TestSessionStreamLimit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	_, disp, c, s := limitedSession(t, w, SessionLimits{MaxStreamsPerSession: 2}, Timing{})
	c.send(datapath.MustNewFrame(1, w.sandbox, w.execReq("/bin/sh", "-c", ":")))
	c.send(datapath.MustNewFrame(2, w.sandbox, w.execReq("/bin/sh", "-c", ":")))
	waitFor(t, "two open streams", func() bool { return len(disp.startedStreams()) == 2 })

	c.send(datapath.MustNewFrame(3, w.sandbox, w.execReq("/bin/sh", "-c", ":")))
	requireStreamRejectedOnce(t, c, 3, w.sandbox)
	if n := s.openStreams(); n != 2 {
		t.Fatalf("%d open streams after a rejection, want 2", n)
	}
	if ended, _ := s.endState(); ended {
		t.Fatal("a rejected stream ended the session")
	}

	disp.releaseStream(1)
	waitFor(t, "one open stream", func() bool { return s.openStreams() == 1 })
	c.send(datapath.MustNewFrame(4, w.sandbox, w.execReq("/bin/sh", "-c", ":")))
	waitFor(t, "stream 4 to reach the dispatcher", func() bool { return len(disp.startedStreams()) == 3 })
	if got := disp.startedStreams(); len(got) != 3 || got[2] != 4 {
		t.Fatalf("dispatcher saw streams %v, want streams 1, 2 and 4", got)
	}
	// Stream 4 entered the dispatcher after stream 3 was rejected, so a
	// dispatch of stream 3 would be visible by now.
	requireStreamNeverDispatched(t, disp, 3)
}

// sendTouchesInRejectionStage is the number of outbound writes in the
// rejection stage of TestSessionStreamLimitKeepsIdleRule: the rejection frame
// and the reply to the probe frame of requireStreamRejectedOnce.
const sendTouchesInRejectionStage = 2

// waitSendTouches waits under one deadline for one notification per outbound
// write of the rejection stage, in the order of the writes. When the deadline
// expires, the error names the write whose activity update did not arrive.
func waitSendTouches(touched <-chan struct{}, timeout time.Duration) error {
	writes := [sendTouchesInRejectionStage]string{"rejection", "probe reply"}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for _, write := range writes {
		select {
		case <-touched:
		case <-deadline.C:
			return fmt.Errorf("the %s send never recorded its activity", write)
		}
	}
	return nil
}

// Fixture control: the caller can read the probe reply while the activity
// update of that send is still pending. The wait must stay pending after the
// rejection notification and finish after the probe notification.
func TestWaitSendTouchesWaitsForBothUpdates(t *testing.T) {
	t.Parallel()
	touched := make(chan struct{}, sendTouchesInRejectionStage)
	done := make(chan error, 1)
	go func() { done <- waitSendTouches(touched, 10*time.Second) }()

	touched <- struct{}{}
	select {
	case err := <-done:
		t.Fatalf("the wait ended after the rejection notification alone: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	touched <- struct{}{}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the wait failed after both notifications: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the wait stayed pending after the probe notification")
	}
}

// The error names the probe reply update when only the rejection arrived, and
// the rejection update when nothing arrived.
func TestWaitSendTouchesNamesMissingUpdate(t *testing.T) {
	t.Parallel()
	touched := make(chan struct{}, sendTouchesInRejectionStage)
	err := waitSendTouches(touched, 20*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "rejection send") {
		t.Fatalf("error %v, want one naming the rejection send", err)
	}
	touched <- struct{}{}
	err = waitSendTouches(touched, 20*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "probe reply send") {
		t.Fatalf("error %v, want one naming the probe reply send", err)
	}
}

// A rejected stream holds no slot, so it does not keep the session out of the
// idle rule.
func TestSessionStreamLimitKeepsIdleRule(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	_, disp, c, s := limitedSession(t, w, SessionLimits{MaxStreamsPerSession: 1}, Timing{SessionIdle: time.Hour})
	c.send(datapath.MustNewFrame(1, w.sandbox, w.execReq("/bin/sh", "-c", ":")))
	waitFor(t, "one open stream", func() bool { return len(disp.startedStreams()) == 1 })
	// A frame reaches the peer before the send path records its activity, so
	// wait for that update; otherwise it can land after the backdate below and
	// make the session look recently active. This stage has two outbound
	// writes: the rejection and the reply to the probe that
	// requireStreamRejectedOnce sends. The caller can read the probe reply
	// before its activity update runs, so the hook channel has one slot for
	// each write and the wait covers both.
	touched := make(chan struct{}, sendTouchesInRejectionStage)
	s.mu.Lock()
	s.sendTouchHook = func() {
		select {
		case touched <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
	c.send(datapath.MustNewFrame(2, w.sandbox, w.execReq("/bin/sh", "-c", ":")))
	requireStreamRejectedOnce(t, c, 2, w.sandbox)
	requireStreamNeverDispatched(t, disp, 2)
	if err := waitSendTouches(touched, 10*time.Second); err != nil {
		t.Fatal(err)
	}

	// The admitted request keeps the quiet session open.
	s.setActivity(time.Now().Add(-2 * time.Hour))
	if s.endIdle() {
		t.Fatal("a session with an open request ended as idle")
	}
	disp.releaseStream(1)
	waitFor(t, "no open stream", func() bool { return s.openStreams() == 0 })
	// The rejected stream left nothing behind; the session is idle again once
	// the finished request's activity is old.
	s.setActivity(time.Now().Add(-2 * time.Hour))
	if !s.endIdle() {
		t.Fatal("a rejected stream kept the session out of the idle rule")
	}
	if ended, reason := s.endState(); !ended || reason != ownsandv1.SessionEndReason_SESSION_END_REASON_IDLE {
		t.Fatalf("ended %v reason %v", ended, reason)
	}
	c.waitClosed()
}

// sessionCapacityAnswerError reports why a is not the session-capacity answer
// for session id: an error answer without an SDP body, with the
// resource_exhausted code and the exact session-capacity message.
func sessionCapacityAnswerError(a *ownsandv1.SignalingAnswer, id string) error {
	if a.GetSessionId() != id || a.GetSdp() != "" {
		return fmt.Errorf("answer %v, want an error answer for session %s without an SDP body", a, id)
	}
	if got := a.GetError().GetCode(); got != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED {
		return fmt.Errorf("answer error code %v, want resource_exhausted", got)
	}
	if got := a.GetError().GetMessage(); got != "agent peer-to-peer session capacity reached" {
		return fmt.Errorf("answer message %q, want the session capacity message", got)
	}
	return nil
}

func requireSessionCapacityAnswer(t *testing.T, a *ownsandv1.SignalingAnswer, id string) {
	t.Helper()
	if err := sessionCapacityAnswerError(a, id); err != nil {
		t.Fatal(err)
	}
}

// The session-capacity check must reject an answer whose message is empty or
// is another capacity message, so a missing message assertion cannot pass.
func TestSessionCapacityAnswerChecksMessage(t *testing.T) {
	t.Parallel()
	const id = "session-1"
	answer := func(message string) *ownsandv1.SignalingAnswer {
		return answerError(id, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, message)
	}
	for _, tt := range []struct {
		name    string
		answer  *ownsandv1.SignalingAnswer
		wantErr bool
	}{
		{"exact session capacity message", answer("agent peer-to-peer session capacity reached"), false},
		{"empty message", answer(""), true},
		{"stream capacity message", answer("agent peer-to-peer stream capacity reached"), true},
		{"other session", answerError("session-2", ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "agent peer-to-peer session capacity reached"), true},
		{"other code", answerError(id, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent peer-to-peer session capacity reached"), true},
		{"SDP body", &ownsandv1.SignalingAnswer{SessionId: id, Sdp: "v=0"}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := sessionCapacityAnswerError(tt.answer, id); (err != nil) != tt.wantErr {
				t.Fatalf("error %v, want error %v", err, tt.wantErr)
			}
		})
	}
}

// countPeerConnections replaces the constructor of dp with a spy that
// delegates to the real one and counts its calls. Install it after the
// sessions that must exist, so the count covers only the offer under test.
func countPeerConnections(dp *DataPlane) *atomic.Int32 {
	var calls atomic.Int32
	dp.newPeerConnection = func(stun []string) (*webrtc.PeerConnection, error) {
		calls.Add(1)
		return dp.createPeerConnection(stun)
	}
	return &calls
}

// An offer beyond the session limit gets a resource_exhausted answer without
// an SDP body and leaves no session; the sessions that exist stay open and
// the slot of an ended session is free again.
func TestOfferSessionLimit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp, _, c, s := limitedSession(t, w, SessionLimits{MaxSessions: 1}, Timing{})
	constructed := countPeerConnections(dp)
	ch := newChannel(1)
	_, sdp := newCaller(t, DataChannelLabel)
	id := newID(t)
	a := dp.Offer(context.Background(), ch, &ownsandv1.SignalingOffer{SessionId: id, SandboxId: w.sandbox, ExpiresIn: durationpb.New(time.Hour), Sdp: sdp})
	requireSessionCapacityAnswer(t, a, id)
	if n := constructed.Load(); n != 0 {
		t.Fatalf("a rejected offer constructed %d peer connections, want none", n)
	}
	if n := dp.sessionCount(); n != 1 {
		t.Fatalf("%d sessions, want 1", n)
	}
	if ended, _ := s.endState(); ended {
		t.Fatal("a rejected offer ended the existing session")
	}
	// A duplicate session ID is still an invalid offer, not a capacity error.
	dup := dp.Offer(context.Background(), ch, &ownsandv1.SignalingOffer{SessionId: s.id, SandboxId: w.sandbox, ExpiresIn: durationpb.New(time.Hour), Sdp: sdp})
	if got := dup.GetError().GetCode(); got != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Fatalf("duplicate answer %v", dup)
	}

	s.end(ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED)
	c.waitClosed()
	waitFor(t, "the session slot to free", func() bool { return dp.sessionCount() == 0 })
	c2, sdp2 := newCaller(t, DataChannelLabel)
	c2.accept(dp.Offer(context.Background(), ch, &ownsandv1.SignalingOffer{SessionId: newID(t), SandboxId: w.sandbox, ExpiresIn: durationpb.New(time.Hour), Sdp: sdp2}))
	if n := constructed.Load(); n != 1 {
		t.Fatalf("a valid offer constructed %d peer connections, want 1", n)
	}
}

// A session whose offer still gathers candidates counts against the limit,
// and the rejected offer creates no session.
func TestOfferSessionLimitCountsSessionsInSetup(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp := New(Options{Dispatcher: w.d, Sandboxes: w.m, Logger: logger(), SessionLimits: SessionLimits{MaxSessions: 1}, IncludeLoopback: true, InterfaceFilter: loopbackOnly})
	dp.Configure([]string{silentSTUN(t)})
	t.Cleanup(dp.Close)
	ch := newChannel(1)
	// Hold the first offer at its gathering select so it stays in setup for
	// the whole capacity check, however fast gathering would finish.
	_, firstSDP := newCaller(t, DataChannelLabel)
	first := newID(t)
	selecting, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	t.Cleanup(release)
	answers := make(chan *ownsandv1.SignalingAnswer, 1)
	go func() {
		answers <- dp.Offer(&gatheringOfferContext{Context: context.Background(), selecting: selecting, resume: resume}, ch, &ownsandv1.SignalingOffer{SessionId: first, SandboxId: w.sandbox, ExpiresIn: durationpb.New(time.Hour), Sdp: firstSDP})
	}()
	waitGathering(t, dp, first)
	select {
	case <-selecting:
	case <-time.After(3 * time.Second):
		t.Fatal("first offer did not wait for gathering")
	}
	constructed := countPeerConnections(dp)

	_, sdp := newCaller(t, DataChannelLabel)
	id := newID(t)
	a := dp.Offer(context.Background(), ch, &ownsandv1.SignalingOffer{SessionId: id, SandboxId: w.sandbox, ExpiresIn: durationpb.New(time.Hour), Sdp: sdp})
	requireSessionCapacityAnswer(t, a, id)
	if n := constructed.Load(); n != 0 {
		t.Fatalf("a rejected offer constructed %d peer connections, want none", n)
	}
	if n := dp.sessionCount(); n != 1 {
		t.Fatalf("%d sessions, want only the one in setup", n)
	}
	// Ending the first offer's session frees the slot; its offer answers
	// without waiting for the gathering timeout.
	dp.Close()
	release()
	requireEndedAnswer(t, answers, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
}

// cancelActionTimeout bounds a cancel action that runs while a peer
// construction is gated.
const cancelActionTimeout = 10 * time.Second

// requireReturnsWithin runs fn in a worker goroutine and fails t with a
// diagnostic that names action when fn has not returned after timeout. The
// worker is not stopped: the caller must register a cleanup that releases
// whatever fn waits for. A panic in fn crashes the test binary, as it would on
// the test goroutine.
func requireReturnsWithin(t fatalReporter, action string, timeout time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		t.Fatalf("%s did not return within %s", action, timeout)
	}
}

// TestRequireReturnsWithinFailsFastOnWaitingAction is the waiting-close
// control: an action that waits, as a Close that waits for the gated
// constructor would, fails promptly with a diagnostic that names the action.
func TestRequireReturnsWithinFailsFastOnWaitingAction(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	released := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(released)
	returned := make(chan struct{})
	stub := &stubFatal{}
	start := time.Now()
	failed := stub.failed(func() {
		requireReturnsWithin(stub, "cancel action shutdown", 50*time.Millisecond, func() {
			defer close(returned)
			<-gate
		})
	})
	if !failed {
		t.Fatal("a waiting action was not reported")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("failure took %s, want it bound by the timeout", elapsed)
	}
	if want := "cancel action shutdown did not return within 50ms"; stub.msg != want {
		t.Errorf("diagnostic %q, want %q", stub.msg, want)
	}
	select {
	case <-returned:
		t.Fatal("the action returned before its gate was released")
	default:
	}
	// Releasing the gate, as the registered cleanup does, ends the worker.
	released()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("the worker did not end after the gate was released")
	}
}

// TestRequireReturnsWithinPassesReturningAction proves that an action that
// returns in time reports nothing.
func TestRequireReturnsWithinPassesReturningAction(t *testing.T) {
	t.Parallel()
	ran := false
	requireReturnsWithin(t, "returning action", time.Minute, func() { ran = true })
	if !ran {
		t.Fatal("the action did not run")
	}
}

// pendingOfferJoinTimeout bounds how long a fixture cleanup waits for a
// pending offer worker after it opened the constructor gate.
const pendingOfferJoinTimeout = 10 * time.Second

// pendingOfferFixture owns the gated peer construction of a pending offer. It
// is the result path of the constructor: the constructor runs on the offer
// worker, which can outlive the test body, so it reports through reportf and
// never through the testing.T of the subtest. The cleanup of the test calls
// finish, on the test goroutine, to read the reports.
type pendingOfferFixture struct {
	releaseGate func()
	timeout     time.Duration

	mu      sync.Mutex
	done    <-chan struct{}
	reports []string
}

// newPendingOfferFixture returns a fixture whose releaseGate is idempotent and
// runs open once.
func newPendingOfferFixture(timeout time.Duration, open func()) *pendingOfferFixture {
	return &pendingOfferFixture{releaseGate: sync.OnceFunc(open), timeout: timeout}
}

// attach records the completion signal of the pending offer worker. A fixture
// without a signal has no worker to join.
func (f *pendingOfferFixture) attach(done <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.done = done
}

// reportf records a failure. It is safe to call from the offer worker at any
// time, including after the subtest has ended.
func (f *pendingOfferFixture) reportf(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reports = append(f.reports, fmt.Sprintf(format, args...))
}

// finish opens the constructor gate, waits up to the timeout for the offer
// worker to finish, runs teardown and returns the recorded failures. It waits
// for the completion signal and not for a reader of the answer, so it joins the
// worker whether or not the test consumed the answer. A worker that misses the
// deadline adds a report and teardown still runs, so that a stuck worker cannot
// leak the data plane and the world.
func (f *pendingOfferFixture) finish(teardown func()) []string {
	f.releaseGate()
	f.mu.Lock()
	done := f.done
	f.mu.Unlock()
	if done != nil {
		timer := time.NewTimer(f.timeout)
		select {
		case <-done:
		case <-timer.C:
			f.reportf("pending offer did not finish within %s after the constructor gate opened", f.timeout)
		}
		timer.Stop()
	}
	teardown()
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.reports...)
}

// TestPendingOfferFixtureFinishOrder proves the cleanup order of the fixture:
// the gate opens, the offer worker finishes, and only then does teardown run.
// It also proves that the join does not depend on the test reading the answer
// and that a worker that misses the deadline is reported without a testing.T.
func TestPendingOfferFixtureFinishOrder(t *testing.T) {
	t.Parallel()
	type events struct {
		mu   sync.Mutex
		list []string
	}
	record := func(e *events, name string) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.list = append(e.list, name)
	}
	// run starts a worker that waits for the gate, like the gated constructor,
	// reports a constructor error, and then completes.
	run := func(t *testing.T, timeout time.Duration, stuck bool) (*pendingOfferFixture, *events, chan string) {
		e := &events{}
		gate := make(chan struct{})
		f := newPendingOfferFixture(timeout, func() {
			record(e, "gate opened")
			close(gate)
		})
		hold := make(chan struct{})
		if stuck {
			t.Cleanup(func() { close(hold) })
		}
		answers := make(chan string, 1)
		done := make(chan struct{})
		f.attach(done)
		go func() {
			defer close(done)
			<-gate
			if stuck {
				<-hold
			}
			f.reportf("constructor error")
			record(e, "offer returned")
			answers <- "answer"
		}()
		return f, e, answers
	}
	teardownAfterJoin := func(e *events) func() { return func() { record(e, "teardown") } }
	wantOrder := []string{"gate opened", "offer returned", "teardown"}
	for _, tt := range []struct {
		name    string
		consume bool
	}{{"results unread", false}, {"results consumed", true}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, e, answers := run(t, time.Minute, false)
			if tt.consume {
				f.releaseGate()
				if got := <-answers; got != "answer" {
					t.Fatalf("answer %q", got)
				}
			}
			reports := f.finish(teardownAfterJoin(e))
			if got := strings.Join(e.list, ","); got != strings.Join(wantOrder, ",") {
				t.Errorf("cleanup order %q, want %q", got, strings.Join(wantOrder, ","))
			}
			if len(reports) != 1 || reports[0] != "constructor error" {
				t.Errorf("reports %q, want only the constructor error", reports)
			}
			if tt.consume {
				return
			}
			select {
			case <-answers:
			default:
				t.Error("the worker answer is missing: the cleanup did not join the worker")
			}
		})
	}
	t.Run("missed deadline", func(t *testing.T) {
		t.Parallel()
		f, e, _ := run(t, 50*time.Millisecond, true)
		start := time.Now()
		reports := f.finish(teardownAfterJoin(e))
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Errorf("finish took %s, want it bound by the timeout", elapsed)
		}
		e.mu.Lock()
		got := strings.Join(e.list, ",")
		e.mu.Unlock()
		if want := "gate opened,teardown"; got != want {
			t.Errorf("cleanup order %q, want %q", got, want)
		}
		if len(reports) != 1 || !strings.Contains(reports[0], "did not finish within 50ms") {
			t.Errorf("reports %q, want the missed deadline", reports)
		}
	})
}

func TestOfferSessionReservationDuringConstruction(t *testing.T) {
	t.Parallel()
	revoke := func(dp *DataPlane, ch *fakeChannel, id string) {
		dp.Revoke(ch, &ownsandv1.SessionRevocation{Target: &ownsandv1.SessionRevocation_SessionId{SessionId: id}})
	}
	for _, tt := range []struct {
		name   string
		code   ownsandv1.ErrorCode
		cancel func(*DataPlane, *fakeChannel, string)
	}{
		{"constructor failure", ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, nil},
		{"revoked", ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, revoke},
		{"channel lost", ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, func(dp *DataPlane, ch *fakeChannel, _ string) { dp.ChannelLost(ch) }},
		{"channel closed", ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, func(_ *DataPlane, ch *fakeChannel, _ string) { ch.Close() }},
		{"shutdown", ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, func(dp *DataPlane, _ *fakeChannel, _ string) { dp.Close() }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			dp := New(Options{
				Dispatcher: w.d, Sandboxes: w.m, Logger: logger(), SessionLimits: SessionLimits{MaxSessions: 1},
				IncludeLoopback: true, InterfaceFilter: loopbackOnly,
			})
			started := make(chan struct{})
			release := make(chan struct{})
			// The constructor runs on the offer worker, which can outlive an
			// assertion that aborts the subtest. The cleanup opens the gate,
			// joins the worker and only then closes the data plane. The world
			// registered its own cleanup first, so it is torn down after that.
			fixture := newPendingOfferFixture(pendingOfferJoinTimeout, func() { close(release) })
			releaseConstructor := fixture.releaseGate
			t.Cleanup(func() {
				for _, report := range fixture.finish(dp.Close) {
					t.Error(report)
				}
			})
			constructed := make(chan *webrtc.PeerConnection, 1)
			var calls atomic.Int32
			failConstruction := tt.cancel == nil
			shutdown := tt.code == ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE
			dp.newPeerConnection = func(stun []string) (*webrtc.PeerConnection, error) {
				if calls.Add(1) != 1 {
					return dp.createPeerConnection(stun)
				}
				close(started)
				<-release
				if failConstruction {
					return nil, errors.New("test constructor failed")
				}
				pc, err := dp.createPeerConnection(stun)
				if err == nil {
					// Start gathering so that closing the canceled peer has
					// transports to stop and takes long enough to observe.
					if _, err := pc.CreateDataChannel(DataChannelLabel, nil); err != nil {
						fixture.reportf("create data channel: %v", err)
					} else if offer, err := pc.CreateOffer(nil); err != nil {
						fixture.reportf("create offer: %v", err)
					} else if err := pc.SetLocalDescription(offer); err != nil {
						fixture.reportf("set local description: %v", err)
					}
				}
				constructed <- pc
				return pc, err
			}

			ch := newChannel(1)
			dp.ChannelOpened(ch)
			_, id, answers, offerDone := w.startOfferWithCompletion(t, dp, ch)
			fixture.attach(offerDone)
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("peer construction did not start")
			}

			nextChannel := newChannel(2)
			nextCaller, sdp := newCaller(t, DataChannelLabel)
			next := &ownsandv1.SignalingOffer{SessionId: newID(t), SandboxId: w.sandbox, ExpiresIn: durationpb.New(time.Hour), Sdp: sdp}
			dup := &ownsandv1.SignalingOffer{SessionId: id, SandboxId: w.sandbox, ExpiresIn: durationpb.New(time.Hour), Sdp: sdp}
			if failConstruction {
				revoke(dp, ch, next.GetSessionId())
			}
			requireSessionCapacityAnswer(t, dp.Offer(context.Background(), nextChannel, next), next.GetSessionId())
			if a := dp.Offer(context.Background(), ch, dup); a.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT || a.GetSdp() != "" {
				t.Fatalf("duplicate answer %v", a)
			}

			if tt.cancel != nil {
				// The constructor is still gated, so a cancel action that waits
				// for it would block this goroutine and its own timers. The
				// registered cleanup releases the gate if the bound fails.
				requireReturnsWithin(t, "cancel action "+tt.name, cancelActionTimeout, func() { tt.cancel(dp, ch, id) })
			}
			if shutdown {
				if a := dp.Offer(context.Background(), nextChannel, next); a.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE || a.GetSdp() != "" {
					t.Fatalf("offer after shutdown: %v", a)
				}
			} else {
				// Cancellation must not free the slot while construction owns it.
				requireSessionCapacityAnswer(t, dp.Offer(context.Background(), nextChannel, next), next.GetSessionId())
			}
			if n := calls.Load(); n != 1 {
				t.Errorf("constructor ran %d times while one slot was reserved, want 1", n)
			}
			releaseConstructor()
			var pc *webrtc.PeerConnection
			if !failConstruction {
				select {
				case pc = <-constructed:
				case <-time.After(3 * time.Second):
					t.Fatal("canceled construction did not return its peer connection")
				}
			}
			if pc != nil && !shutdown {
				requireSlotHeldUntilPeerClosed(t, dp, id, pc, answers, tt.code, nextChannel, sdp, w.sandbox)
			} else {
				requireEndedAnswer(t, answers, tt.code)
			}
			if !failConstruction {
				if pc == nil || pc.ConnectionState() != webrtc.PeerConnectionStateClosed || pc.RemoteDescription() != nil {
					t.Fatal("canceled construction must close the connection without using it")
				}
			}
			requireNoSession(t, dp)
			dp.mu.Lock()
			pending := len(dp.pendingSessions)
			dp.mu.Unlock()
			if pending != 0 {
				t.Fatalf("pending reservations after setup returned = %d, want 0", pending)
			}
			if shutdown {
				return
			}
			if failConstruction {
				// Capacity refusals leave the revocation for the next attempt.
				requireRefusedOffer(t, dp.Offer(context.Background(), nextChannel, next))
			}
			dp.ChannelOpened(nextChannel)
			nextCaller.accept(dp.Offer(context.Background(), nextChannel, next))
			if n := calls.Load(); n != 2 {
				t.Fatalf("constructor ran %d times after a valid retry, want 2", n)
			}
		})
	}
}

// requireSlotHeldUntilPeerClosed watches the canceled offer of the session ID
// after its constructor returned pc, until the offer answers. The slot belongs
// to the setup until the peer connection is closed, so a reservation that is
// gone while pc is not Closed, or a competing offer that is admitted while pc
// is still not Closed when the offer returns, means that the slot was released
// too early. Probe offers name a missing sandbox, so an admitted probe ends with a
// failed-precondition answer without constructing a peer connection.
func requireSlotHeldUntilPeerClosed(t *testing.T, dp *DataPlane, id string, pc *webrtc.PeerConnection, answers <-chan *ownsandv1.SignalingAnswer, code ownsandv1.ErrorCode, ch *fakeChannel, sdp, sandbox string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case a := <-answers:
			if a.GetError() == nil || a.GetSdp() != "" || a.GetError().GetCode() != code {
				t.Fatalf("canceled offer answer %v, want an error answer with code %v and no SDP body", a, code)
			}
			return
		case <-deadline:
			t.Fatal("offer did not end before the gathering timeout")
		default:
		}
		// Read the peer state under the lock that guards the reservation, so
		// the two observations belong to the same moment.
		dp.mu.Lock()
		_, reserved := dp.pendingSessions[id]
		closed := pc.ConnectionState() == webrtc.PeerConnectionStateClosed
		dp.mu.Unlock()
		if !reserved && !closed {
			t.Fatal("slot was released while the canceled peer connection was still open")
		}
		probe := &ownsandv1.SignalingOffer{SessionId: newID(t), SandboxId: sandbox + "-missing", ExpiresIn: durationpb.New(time.Hour), Sdp: sdp}
		a := dp.Offer(context.Background(), ch, probe)
		if a.GetError().GetCode() == ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED {
			requireSessionCapacityAnswer(t, a, probe.GetSessionId())
			continue
		}
		// Closed is final, so an offer that was admitted legitimately sees it
		// by the time Offer returns; an offer admitted early may still see the
		// peer open.
		if pc.ConnectionState() != webrtc.PeerConnectionStateClosed {
			t.Fatalf("competing offer was admitted (%v) while the canceled peer connection was still open", a.GetError().GetCode())
		}
	}
}
