// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// streamEnvelope is an envelope that the test server received, tagged with
// the sequence number of the stream that carried it.
type streamEnvelope struct {
	stream int
	env    *ownsandv1.AgentEnvelope
}

// replaceHarness serves the agent channel and reports every received
// envelope with the stream that carried it.
type replaceHarness struct {
	t        *testing.T
	client   ownsandv1connect.AgentServiceClient
	received chan streamEnvelope
	mu       sync.Mutex
	opened   int
	cancels  []context.CancelFunc
	// ends[n] makes the server end stream n with the error it receives; a nil
	// error ends the stream cleanly, which the client reads as io.EOF.
	ends map[int]chan error
	// sends[n] carries the envelopes that the server sends on stream n.
	sends map[int]chan *ownsandv1.AgentEnvelope
}

func newReplaceHarness(t *testing.T) *replaceHarness {
	t.Helper()
	h := &replaceHarness{t: t, received: make(chan streamEnvelope, 16), ends: map[int]chan error{}, sends: map[int]chan *ownsandv1.AgentEnvelope{}}
	handler := connect.NewBidiStreamHandler(ownsandv1connect.AgentServiceChannelProcedure,
		func(ctx context.Context, stream *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
			// The first envelope of a stream is the marker that open sends,
			// and its heartbeat sequence is the number of the stream.
			first, err := stream.Receive()
			if err != nil {
				return nil //nolint:nilerr // the client ending the stream is the expected end.
			}
			n := int(first.GetEnvelope().GetHeartbeat().GetSequence())
			h.mu.Lock()
			end, sends := h.ends[n], h.sends[n]
			h.mu.Unlock()
			go func() {
				for {
					req, err := stream.Receive()
					if err != nil {
						return
					}
					select {
					case h.received <- streamEnvelope{stream: n, env: req.GetEnvelope()}:
					case <-ctx.Done():
						return
					}
				}
			}()
			for {
				select {
				case err := <-end:
					return err
				case env := <-sends:
					if err := stream.Send(&ownsandv1.ChannelResponse{Envelope: env}); err != nil {
						return nil //nolint:nilerr // the client ending the stream is the expected end.
					}
				case <-ctx.Done():
					return nil
				}
			}
		})
	server := httptest.NewUnstartedServer(handler)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	t.Cleanup(h.cancelAll)
	h.client = ownsandv1connect.NewAgentServiceClient(server.Client(), server.URL)
	return h
}

// cancelAll ends every stream that the harness opened, so the server can close.
func (h *replaceHarness) cancelAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	// Ending the handlers first lets a stream that already carries server
	// envelopes finish; a client cancellation alone leaves the server
	// connection active until the stream timeout in that case (observed with the
	// HTTP/2 test server).
	for _, end := range h.ends {
		select {
		case end <- nil:
		default:
		}
	}
	for _, cancel := range h.cancels {
		cancel()
	}
}

// open publishes a new channel on a, as OpenChannel does after a reconnect.
// Streams are numbered from 1 in the order of open.
func (h *replaceHarness) open(a *FakeAgent) {
	h.t.Helper()
	h.openWrapped(a, nil)
}

// openWrapped is open for a stream whose cancel callback, as the fake agent
// sees it, is wrap(cancel). The harness keeps the unwrapped cancel for its own
// cleanup, so a wrapper that blocks never holds up cancelAll. A nil wrap leaves
// the callback unchanged.
func (h *replaceHarness) openWrapped(a *FakeAgent, wrap func(cancel context.CancelFunc) context.CancelFunc) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	h.mu.Lock()
	h.opened++
	n := h.opened
	h.cancels = append(h.cancels, cancel)
	h.ends[n] = make(chan error, 1)
	h.sends[n] = make(chan *ownsandv1.AgentEnvelope, 8)
	h.mu.Unlock()
	streamCancel := cancel
	if wrap != nil {
		streamCancel = wrap(cancel)
	}
	next := newAgentStream(ctx, streamCancel, h.client.Channel(ctx))
	if err := next.stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{
		Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: uint64(n)}},
	}}); err != nil {
		h.t.Fatalf("sending the stream marker: %v", err)
	}
	a.publishChannel(next)
	go a.readChannel(next)
}

// endStream makes the server end stream n with err and waits until the agent
// observed that end on the stream snapshot s.
func (h *replaceHarness) endStream(n int, s agentStream, err error) {
	h.t.Helper()
	h.mu.Lock()
	end := h.ends[n]
	h.mu.Unlock()
	end <- err
	select {
	case <-s.closed:
	case <-time.After(10 * time.Second):
		h.t.Fatalf("stream %d did not close", n)
	}
}

// closeClient ends the client side of s the way FakeAgent.Close does: it cancels
// the stream and closes its request side. A bare cancel of a stream that already
// received a server message does not end it until the 20s deadline of open
// expires.
func (h *replaceHarness) closeClient(a *FakeAgent, s agentStream) {
	h.t.Helper()
	closeStreamOrdered(h.t, "the superseded stream", s.cancel, func() {
		a.sendMu.Lock()
		_ = s.stream.CloseRequest()
		a.sendMu.Unlock()
	}, s.closed, func() { _ = s.stream.CloseResponse() })
}

// deliver makes the server send env on stream n.
func (h *replaceHarness) deliver(n int, env *ownsandv1.AgentEnvelope) {
	h.t.Helper()
	h.mu.Lock()
	sends := h.sends[n]
	h.mu.Unlock()
	sends <- env
}

// tryNext returns the next envelope that the server received, or false when
// none arrived within the bound of next.
func (h *replaceHarness) tryNext() (streamEnvelope, bool) {
	select {
	case got := <-h.received:
		return got, true
	case <-time.After(10 * time.Second):
		return streamEnvelope{}, false
	}
}

// tryNextWithin is tryNext with a caller-chosen bound, for a check that no
// envelope arrives.
func (h *replaceHarness) tryNextWithin(d time.Duration) (streamEnvelope, bool) {
	select {
	case got := <-h.received:
		return got, true
	case <-time.After(d):
		return streamEnvelope{}, false
	}
}

func (h *replaceHarness) next() streamEnvelope {
	h.t.Helper()
	got, ok := h.tryNext()
	if !ok {
		h.t.Fatal("timed out waiting for an envelope at the server")
	}
	return got
}

// gateT is the part of testing.T that resultGate uses, so a test can drive the
// gate cleanup with a fake.
type gateT interface {
	Helper()
	Cleanup(func())
	Errorf(format string, args ...any)
}

// resultGate holds command, grant and offer replies of a fake agent behind a
// test-owned gate and joins the workers that wait on it. The cleanup that
// newResultGate registers releases the gate and joins the workers on any exit,
// so a failed setup, such as a fatal in open, leaves no goroutine blocked. t.Cleanup
// runs in reverse order: register the gate after the cleanups of the agent and
// the harness that the workers use, and the release runs before them.
type resultGate struct {
	ch          chan struct{}
	once        sync.Once
	wg          sync.WaitGroup
	joinTimeout time.Duration
}

func newResultGate(t gateT) *resultGate {
	t.Helper()
	g := &resultGate{ch: make(chan struct{}), joinTimeout: 10 * time.Second}
	t.Cleanup(func() {
		g.release()
		joined := make(chan struct{})
		go func() { g.wg.Wait(); close(joined) }()
		select {
		case <-joined:
		case <-time.After(g.joinTimeout):
			t.Errorf("the result workers did not finish after the gate was released")
		}
	})
	return g
}

// release opens the gate. It is idempotent.
func (g *resultGate) release() { g.once.Do(func() { close(g.ch) }) }

// wait blocks until the gate is open.
func (g *resultGate) wait() { <-g.ch }

// run starts f as a worker that the gate cleanup joins.
func (g *resultGate) run(f func()) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		f()
	}()
}

// runDone is run for a worker that the test also waits on; the returned channel
// closes when f returns.
func (g *resultGate) runDone(f func()) <-chan struct{} {
	done := make(chan struct{})
	g.run(func() {
		defer close(done)
		f()
	})
	return done
}

func gatedResultAgent(t *testing.T) (*FakeAgent, *resultGate) {
	t.Helper()
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	t.Cleanup(a.Close)
	gate := newResultGate(t)
	a.OnCommand = func(_ *FakeAgent, _ *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		gate.wait()
		return &ownsandv1.AgentCommandResult{}
	}
	return a, gate
}

// commandAnswer returns the answer of a held command hook for tests.
func commandAnswer(id string) *ownsandv1.AgentCommand { return &ownsandv1.AgentCommand{CommandId: id} }

// A result that completes after the stream that received its command closed is
// dropped, and the replacement stream carries no trace of it. The replacement
// still answers its own commands.
func TestFakeAgentLateResultOfClosedStreamIsDropped(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a, gate := gatedResultAgent(t)
	h.open(a)
	first := a.channel()

	// Hold the callback across the reconnect.
	done := gate.runDone(func() {
		a.answerOn(first, commandAnswer("late"), a.commandHook())
	})
	h.open(a)
	first.cancel()
	<-first.closed
	gate.release()
	<-done

	// The replacement answers a command of its own, and that is the only
	// command result that the server sees; the marker orders the check, since
	// the stream preserves the order of its envelopes.
	a.answerOn(a.channel(), commandAnswer("fresh"), a.commandHook())
	a.Heartbeat(99)
	if err := checkOnlyFreshResult(h.tryNext); err != nil {
		t.Fatal(err)
	}
}

// checkOnlyFreshResult reads envelopes from next until the heartbeat with
// sequence 99, and requires that the heartbeat arrives on stream 2 after
// exactly one command result, with the ID "fresh", on stream 2. Every command
// result counts, also one with an empty ID. The caller reports the error as a
// test failure.
func checkOnlyFreshResult(next func() (streamEnvelope, bool)) error {
	fresh := 0
	for {
		got, ok := next()
		if !ok {
			return fmt.Errorf("timed out waiting for heartbeat 99 with %d %q results", fresh, "fresh")
		}
		if result := got.env.GetCommandResult(); result != nil {
			if id := result.GetCommandId(); id != "fresh" || got.stream != 2 {
				return fmt.Errorf("command result %q on stream %d, want only %q on stream 2", id, got.stream, "fresh")
			}
			fresh++
			if fresh > 1 {
				return fmt.Errorf("command result %q delivered more than once", "fresh")
			}
			continue
		}
		if got.env.GetHeartbeat().GetSequence() == 99 {
			if got.stream != 2 {
				return fmt.Errorf("heartbeat 99 on stream %d, want stream 2", got.stream)
			}
			if fresh != 1 {
				return fmt.Errorf("heartbeat 99 arrived after %d %q results, want one", fresh, "fresh")
			}
			return nil
		}
	}
}

// Each invalid sequence of envelopes fails the replacement result assertion.
func TestFakeAgentFreshResultCheckRejectsInvalidSequences(t *testing.T) {
	t.Parallel()

	result := func(stream int, id string) streamEnvelope {
		return streamEnvelope{stream: stream, env: &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{
			CommandResult: &ownsandv1.AgentCommandResult{CommandId: id},
		}}}
	}
	marker := func(stream int) streamEnvelope {
		return streamEnvelope{stream: stream, env: &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{
			Heartbeat: &ownsandv1.Heartbeat{Sequence: 99},
		}}}
	}

	for _, tc := range []struct {
		name      string
		envelopes []streamEnvelope
		want      string // empty for a valid sequence
	}{
		{"one fresh result", []streamEnvelope{result(2, "fresh"), marker(2)}, ""},
		{"heartbeat alone", []streamEnvelope{marker(2)}, "after 0"},
		{"duplicate result", []streamEnvelope{result(2, "fresh"), result(2, "fresh"), marker(2)}, "more than once"},
		{"empty ID", []streamEnvelope{result(2, ""), result(2, "fresh"), marker(2)}, `result "" on stream 2`},
		{"other ID", []streamEnvelope{result(2, "late"), result(2, "fresh"), marker(2)}, `result "late" on stream 2`},
		{"result on stream 1", []streamEnvelope{result(1, "fresh"), marker(2)}, `result "fresh" on stream 1`},
		{"heartbeat on stream 1", []streamEnvelope{result(2, "fresh"), marker(1)}, "heartbeat 99 on stream 1"},
		{"no heartbeat", []streamEnvelope{result(2, "fresh")}, "timed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			queue := tc.envelopes
			err := checkOnlyFreshResult(func() (streamEnvelope, bool) {
				if len(queue) == 0 {
					return streamEnvelope{}, false
				}
				got := queue[0]
				queue = queue[1:]
				return got, true
			})
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("error = %v, want nil", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// callbackReadyLimit bounds the wait for a command callback to start, like the
// other waits of the harness.
const callbackReadyLimit = 10 * time.Second

// waitCallbackEntered waits until the command callback signalled that it
// started by closing entered. It stops with an error when the first stream
// closes, because a read loop that ends on a receive failure never dispatches
// the callback, and when limit passes. The caller reports the error as a test
// failure.
func waitCallbackEntered(entered, firstClosed <-chan struct{}, limit time.Duration) error {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-entered:
		return nil
	case <-firstClosed:
		// The callback can enter just before the close; the entry wins.
		select {
		case <-entered:
			return nil
		default:
		}
		return errors.New("the command callback was not entered before the first stream closed")
	case <-timer.C:
		return fmt.Errorf("the command callback was not entered within %v", limit)
	}
}

// A callback that never enters is a local failure: the readiness wait ends
// when the first stream closes or the limit passes, and the gate cleanup of the
// test still joins a callback that enters late.
func TestFakeAgentCallbackReadinessFailsWhenFirstStreamClosesOrTimesOut(t *testing.T) {
	t.Parallel()

	t.Run("first stream closed", func(t *testing.T) {
		t.Parallel()

		h := newReplaceHarness(t)
		entered := make(chan struct{})
		a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
		t.Cleanup(a.Close)
		gate := newResultGate(t)
		a.OnCommand = func(_ *FakeAgent, _ *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
			close(entered)
			gate.wait()
			return &ownsandv1.AgentCommandResult{}
		}
		h.open(a)
		first := a.channel()

		// No command is delivered, so the callback does not enter. The first
		// stream closes, as when the read loop ends on a receive failure.
		h.closeClient(a, first)

		start := time.Now()
		err := waitCallbackEntered(entered, first.closed, callbackReadyLimit)
		if err == nil || !strings.Contains(err.Error(), "command callback") || !strings.Contains(err.Error(), "first stream closed") {
			t.Fatalf("readiness error = %v, want a command callback diagnostic for the closed first stream", err)
		}
		if elapsed := time.Since(start); elapsed > callbackReadyLimit/2 {
			t.Fatalf("the readiness wait took %v after the first stream closed, want a prompt failure", elapsed)
		}
	})

	t.Run("limit reached", func(t *testing.T) {
		t.Parallel()

		err := waitCallbackEntered(make(chan struct{}), make(chan struct{}), 50*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "command callback") || !strings.Contains(err.Error(), "within") {
			t.Fatalf("readiness error = %v, want a command callback timeout diagnostic", err)
		}
	})

	t.Run("entry before the close wins", func(t *testing.T) {
		t.Parallel()

		entered, closed := make(chan struct{}), make(chan struct{})
		close(entered)
		close(closed)
		if err := waitCallbackEntered(entered, closed, time.Second); err != nil {
			t.Fatalf("readiness error = %v, want nil after the callback entered", err)
		}
	})
}

// The reply of a command that the read loop received is bound to the stream of
// that read loop, so a callback that a reconnect outlives drops its reply while
// the replacement stream keeps answering.
func TestFakeAgentReadLoopBindsReplyToReceivingStream(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	held := make(chan struct{})
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	t.Cleanup(a.Close)
	gate := newResultGate(t)
	a.OnCommand = func(_ *FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetCommandId() == "late" {
			close(held)
			gate.wait()
		}
		return &ownsandv1.AgentCommandResult{}
	}
	h.open(a)
	first := a.channel()

	h.deliver(1, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: commandAnswer("late")}})
	// The gate cleanup of newResultGate releases a callback that enters after
	// a readiness failure, so a fatal here leaves no worker blocked.
	if err := waitCallbackEntered(held, first.closed, callbackReadyLimit); err != nil {
		t.Fatal(err)
	}

	h.open(a)
	h.closeClient(a, first)
	gate.release()

	h.deliver(2, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: commandAnswer("fresh")}})
	got := h.next()
	if id := got.env.GetCommandResult().GetCommandId(); id != "fresh" || got.stream != 2 {
		t.Fatalf("first envelope = %q on stream %d, want the result of %q on stream 2", id, got.stream, "fresh")
	}
	if extra, ok := h.tryNextWithin(300 * time.Millisecond); ok {
		t.Fatalf("unexpected envelope %v on stream %d, want the late reply dropped", extra.env, extra.stream)
	}
}

// A reply that the replacement did not close the older stream for goes out on
// the stream that received its command, never on the replacement.
func TestFakeAgentLateResultOfSupersededOpenStreamStaysOnItsStream(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a, gate := gatedResultAgent(t)
	h.open(a)
	first := a.channel()

	done := gate.runDone(func() {
		a.answerOn(first, commandAnswer("late"), a.commandHook())
	})
	h.open(a)
	gate.release()
	<-done

	got := h.next()
	if got.env.GetCommandResult().GetCommandId() != "late" || got.stream != 1 {
		t.Fatalf("envelope %v on stream %d, want the late result on stream 1", got.env, got.stream)
	}
}

// Relay grant and signaling replies are bound to the stream that received the
// request, like command results, and a closed stream drops them.
func TestFakeAgentGrantAndOfferRepliesOfClosedStreamAreDropped(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	t.Cleanup(a.Close)
	gate := newResultGate(t)
	h.open(a)
	first := a.channel()

	grantDone := gate.runDone(func() {
		a.ackGrantOn(first, &ownsandv1.RelayGrant{GrantId: "g"}, func(*ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck {
			gate.wait()
			return &ownsandv1.RelayGrantAck{GrantId: "g"}
		})
	})
	offerDone := gate.runDone(func() {
		a.answerOfferOn(first, &ownsandv1.SignalingOffer{SessionId: "s"}, func(*ownsandv1.SignalingOffer) *ownsandv1.SignalingAnswer {
			gate.wait()
			return &ownsandv1.SignalingAnswer{SessionId: "s"}
		})
	})
	h.open(a)
	first.cancel()
	<-first.closed
	gate.release()
	<-grantDone
	<-offerDone

	a.Heartbeat(99)
	got := h.next()
	if got.env.GetHeartbeat().GetSequence() != 99 || got.stream != 2 {
		t.Fatalf("envelope %v on stream %d, want only the heartbeat on stream 2", got.env, got.stream)
	}
}

// Without a replacement, a result that completes after Close is dropped as well
// and does not touch the closed stream.
func TestFakeAgentLateResultAfterCloseIsDropped(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a, gate := gatedResultAgent(t)
	h.open(a)
	first := a.channel()

	done := gate.runDone(func() {
		a.answerOn(first, commandAnswer("late"), a.commandHook())
	})
	a.Close()
	gate.release()
	<-done
	if a.sendOn(first, &ownsandv1.AgentEnvelope{}) {
		t.Fatal("sendOn handed an envelope to a closed stream")
	}
}

// Publishing a replacement while late results, Send and Closed run is
// race-free; run with -race. Both streams stay open, so every delivery is
// expected: each late result reaches the stream that received its command
// exactly once and never the replacement, each heartbeat reaches exactly one
// stream exactly once, and the replacement keeps carrying the sends that
// follow. TestFakeAgentReplacementOverlapsClose covers Close in the same race.
func TestFakeAgentReplacementRacesWithLateResult(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a, gate := gatedResultAgent(t)
	h.open(a)
	first := a.channel()

	const commands, heartbeats, marker = 8, 4, 99
	var wg sync.WaitGroup
	for i := range commands {
		wg.Add(1)
		gate.run(func() {
			defer wg.Done()
			// Each result has its own ID, so a lost or duplicated result is visible.
			a.answerOn(first, commandAnswer(fmt.Sprintf("late-%d", i)), a.commandHook())
		})
	}
	wg.Add(1)
	gate.run(func() {
		defer wg.Done()
		for seq := uint64(1); seq <= heartbeats; seq++ {
			a.Heartbeat(seq)
			_ = a.Closed()
		}
	})
	gate.release()
	h.open(a)
	wg.Wait()

	// The replacement marker is the last envelope that the replacement carries,
	// because sends on one stream are ordered. The streams are independent, so
	// the old stream can deliver after the marker: wait until every expected
	// envelope arrived instead of stopping at the marker.
	a.Heartbeat(marker)
	results := map[string]int{}
	beats := map[uint64]int{}
	sawMarker := false
	for len(results) < commands || len(beats) < heartbeats || !sawMarker {
		got, ok := h.tryNext()
		if !ok {
			t.Fatalf("timed out with %d of %d results, %d of %d heartbeats and marker seen = %v",
				len(results), commands, len(beats), heartbeats, sawMarker)
		}
		if res := got.env.GetCommandResult(); res != nil {
			if got.stream != 1 {
				t.Fatalf("late command result %q on stream %d, want it on stream 1", res.GetCommandId(), got.stream)
			}
			results[res.GetCommandId()]++
			if results[res.GetCommandId()] > 1 {
				t.Fatalf("command result %q delivered %d times, want once", res.GetCommandId(), results[res.GetCommandId()])
			}
			continue
		}
		hb := got.env.GetHeartbeat()
		if hb == nil {
			t.Fatalf("unexpected envelope %v on stream %d", got.env, got.stream)
		}
		seq := hb.GetSequence()
		if seq == marker {
			if got.stream != 2 || sawMarker {
				t.Fatalf("marker on stream %d (seen before = %v), want it once on stream 2", got.stream, sawMarker)
			}
			sawMarker = true
			continue
		}
		if seq < 1 || seq > heartbeats {
			t.Fatalf("unexpected heartbeat %d on stream %d", seq, got.stream)
		}
		beats[seq]++
		if beats[seq] > 1 {
			t.Fatalf("heartbeat %d delivered %d times, want once", seq, beats[seq])
		}
	}
	for i := range commands {
		if id := fmt.Sprintf("late-%d", i); results[id] != 1 {
			t.Fatalf("command result %q delivered %d times, want once", id, results[id])
		}
	}
	if extra, ok := h.tryNextWithin(300 * time.Millisecond); ok {
		t.Fatalf("unexpected extra envelope %v on stream %d", extra.env, extra.stream)
	}
}

// Close runs while a replacement is published, with Send, sendOn and Closed
// workers racing it. The test holds Close inside the cancel callback of the
// initial stream and publishes the replacement there, so the close of the
// initial snapshot overlaps the replacement. Sends on the canceled initial
// stream may fail; the replacement stays usable and carries a later heartbeat.
// Run with -race.
func TestFakeAgentReplacementOverlapsClose(t *testing.T) {
	t.Parallel()

	const (
		deadline        = 10 * time.Second
		workers         = 2
		perWorker       = 4
		initialOnlyBase = 50 // sequences of sendOn on the initial stream
		marker          = 99
	)

	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	t.Cleanup(a.Close)

	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce, releaseOnce sync.Once
	releaseCancel := func() { releaseOnce.Do(func() { close(release) }) }
	start := make(chan struct{})
	var startOnce sync.Once
	startWorkers := func() { startOnce.Do(func() { close(start) }) }
	var wg sync.WaitGroup
	// Release every gate and join the workers on any exit, so a failed setup or
	// assertion leaves no goroutine blocked. It runs before the cleanup of the
	// agent and the harness because t.Cleanup runs in reverse order.
	t.Cleanup(func() {
		startWorkers()
		releaseCancel()
		joined := make(chan struct{})
		go func() { wg.Wait(); close(joined) }()
		select {
		case <-joined:
		case <-time.After(deadline):
			t.Error("the workers did not finish")
		}
	})

	h.openWrapped(a, func(cancel context.CancelFunc) context.CancelFunc {
		return func() {
			enteredOnce.Do(func() { close(entered) })
			<-release
			cancel()
		}
	})
	first := a.channel()

	closeDone := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(closeDone)
		<-start
		a.Close()
	}()
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := range perWorker {
				a.Heartbeat(uint64(10 + w*perWorker + i))
				_ = a.Closed()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for i := range perWorker {
			// The canceled initial stream may reject this send.
			_ = a.sendOn(first, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: uint64(initialOnlyBase + i)}}})
		}
	}()

	startWorkers()
	select {
	case <-entered:
	case <-time.After(deadline):
		t.Fatal("Close did not reach the cancel callback of the initial stream")
	}
	select {
	case <-closeDone:
		t.Fatal("Close returned before the cancel callback was released")
	case <-first.closed:
		t.Fatal("the initial stream closed before its cancel callback ran")
	default:
	}

	// Publish the replacement while Close is in flight on the initial snapshot.
	h.open(a)
	releaseCancel()

	joined := make(chan struct{})
	go func() { wg.Wait(); close(joined) }()
	select {
	case <-joined:
	case <-time.After(deadline):
		t.Fatal("Close and the workers did not finish")
	}
	select {
	case <-first.closed:
	default:
		t.Fatal("the reader of the initial stream did not stop")
	}

	// Close ended the initial snapshot only; the replacement carries this
	// heartbeat. Everything that the workers sent came before it on stream 2.
	a.Heartbeat(marker)
	seen := map[uint64]int{}
	for {
		got, ok := h.tryNext()
		if !ok {
			t.Fatal("timed out waiting for the marker on the replacement stream")
		}
		hb := got.env.GetHeartbeat()
		if hb == nil {
			t.Fatalf("unexpected envelope %v on stream %d", got.env, got.stream)
		}
		seq := hb.GetSequence()
		if seq == marker {
			if got.stream != 2 {
				t.Fatalf("marker on stream %d, want stream 2", got.stream)
			}
			return
		}
		seen[seq]++
		if seen[seq] > 1 {
			t.Fatalf("heartbeat %d delivered %d times, want at most once", seq, seen[seq])
		}
		if seq >= initialOnlyBase && seq < initialOnlyBase+perWorker {
			if got.stream != 1 {
				t.Fatalf("heartbeat %d bound to the initial stream arrived on stream %d", seq, got.stream)
			}
			continue
		}
		if seq < 10 || seq >= 10+workers*perWorker {
			t.Fatalf("unexpected heartbeat %d on stream %d", seq, got.stream)
		}
	}
}

func requireCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if got := connect.CodeOf(err); err == nil || got != want {
		t.Fatalf("CloseErr = %v (code %v), want code %v", err, got, want)
	}
}

// The end of an older stream does not make an open replacement report an
// error, and the replacement reports its own end once it closes.
func TestFakeAgentCloseErrIgnoresOlderStreamWhileReplacementOpen(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	h.open(a)
	first := a.channel()
	h.open(a)
	second := a.channel()

	h.endStream(1, first, connect.NewError(connect.CodeAborted, errors.New("older stream")))
	if err := a.CloseErr(); err != nil {
		t.Fatalf("CloseErr while the replacement is open = %v, want nil", err)
	}
	select {
	case <-a.Closed():
		t.Fatal("Closed is closed while the replacement is open")
	default:
	}

	h.endStream(2, second, connect.NewError(connect.CodeDataLoss, errors.New("replacement")))
	requireCode(t, a.CloseErr(), connect.CodeDataLoss)
}

// A closed replacement keeps its own error when an older stream ends later,
// and a clean end of the replacement reports the raw io.EOF.
func TestFakeAgentCloseErrKeepsReplacementErrorAgainstOlderClosure(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	h.open(a)
	first := a.channel()
	h.open(a)
	second := a.channel()

	h.endStream(2, second, connect.NewError(connect.CodeDataLoss, errors.New("replacement")))
	requireCode(t, a.CloseErr(), connect.CodeDataLoss)
	h.endStream(1, first, connect.NewError(connect.CodeAborted, errors.New("older stream")))
	requireCode(t, a.CloseErr(), connect.CodeDataLoss)

	h.open(a)
	third := a.channel()
	h.endStream(3, third, nil)
	if err := a.CloseErr(); !errors.Is(err, io.EOF) {
		t.Fatalf("CloseErr after a clean end = %v, want io.EOF", err)
	}
}

// heartbeatAckEnvelope is a server envelope with no side effect on the fake
// agent, so a test can use it to arm a read stall and to probe whether the read
// loop of a stream still reads.
func heartbeatAckEnvelope(seq uint64) *ownsandv1.AgentEnvelope {
	return &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_HeartbeatAck{HeartbeatAck: &ownsandv1.HeartbeatAck{Sequence: seq}}}
}

func receivedHeartbeatAck(a *FakeAgent, seq uint64) bool {
	for _, env := range a.Received() {
		if env.GetHeartbeatAck().GetSequence() == seq {
			return true
		}
	}
	return false
}

// The end of an older stream releases only its own stall. The read stall that
// the test armed on the replacement stays in effect until ResumeReads.
func TestFakeAgentOlderStreamEndKeepsReplacementStalled(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	h.open(a)
	first := a.channel()
	h.open(a)

	// The replacement receives the envelope that arms the stall.
	const armSeq, probeSeq = 7, 8
	a.StallReadsAfter(func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == armSeq })
	h.deliver(2, heartbeatAckEnvelope(armSeq))
	a.WaitFor("the envelope that stalls the replacement", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetHeartbeatAck().GetSequence() == armSeq
	})
	// A probe that the replacement reads only after its stall is gone.
	h.deliver(2, heartbeatAckEnvelope(probeSeq))

	// The older stream ends and its read loop runs its cleanup.
	h.endStream(1, first, nil)
	time.Sleep(200 * time.Millisecond)
	if receivedHeartbeatAck(a, probeSeq) {
		t.Fatal("the end of the older stream released the stall of the replacement")
	}

	a.ResumeReads()
	a.WaitFor("the probe after ResumeReads", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetHeartbeatAck().GetSequence() == probeSeq
	})
}

// Closing a stalled stream ends its own read loop and drops its stall.
func TestFakeAgentCloseEndsStalledStream(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	h.open(a)
	stream := a.channel()

	const armSeq = 3
	a.StallReadsAfter(func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == armSeq })
	h.deliver(1, heartbeatAckEnvelope(armSeq))
	a.WaitFor("the envelope that stalls the stream", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetHeartbeatAck().GetSequence() == armSeq
	})

	a.Close()
	select {
	case <-stream.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the read loop of the stalled stream did not end after Close")
	}
	a.mu.Lock()
	armed := len(a.stalls)
	a.mu.Unlock()
	if armed != 0 {
		t.Fatalf("the closed stream left %d armed stalls, want none", armed)
	}
}
