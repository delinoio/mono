// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// writeResultCall is one WriteFile call against a fake agent that answers
// only when the test releases the result.
type writeResultCall struct {
	env       *testenv.Env
	agent     *testenv.FakeAgent
	relay     *testenv.FakeRelay
	grant     string
	stream    uint64
	sandboxID string
	writeID   string
	// release makes the fake agent send the write result.
	release chan struct{}
	// The callback closes these channels when it receives the write chunk
	// and when it exits through fixture cleanup, respectively.
	callbackEntered chan struct{}
	callbackStopped chan struct{}
	// done receives the result of the call.
	done   chan error
	cancel context.CancelFunc
	// startedAt is when the call was sent; deadline is its request deadline.
	startedAt time.Time
	deadline  time.Duration
	resp      chan *ownsandv1.WriteFileResponse
}

// startWriteResultCall starts a WriteFile call with the given request
// deadline and waits until the agent holds the write chunk.
func startWriteResultCall(t *testing.T, deadline time.Duration) *writeResultCall {
	t.Helper()
	c := startWriteCall(t, deadline, 8<<20)
	c.relay.WaitFrame("write chunk", func(f *ownsandv1.DataFrame) bool { return f.GetStreamId() == c.stream && f.GetFileWriteChunk() != nil })
	return c
}

func startWriteCall(t *testing.T, deadline time.Duration, initialCredit int64, opts ...testenv.Option) *writeResultCall {
	t.Helper()
	// The relay timing comes first, so that an option of the caller can
	// adjust it.
	opts = append([]testenv.Option{func(o *app.Options) {
		o.RelayTiming = &api.RelayTiming{Rotation: 3 * time.Second, Keepalive: 200 * time.Millisecond, Acceptance: time.Second,
			RequestDeadline: deadline, GrantAck: time.Second, Signaling: 2 * time.Second}
	}}, opts...)
	env := testenv.New(t, opts...)
	org, agent, sandboxID := runningSandbox(t, env)
	writeID, _ := uuidv7.NewString()
	c := &writeResultCall{
		env: env, agent: agent, deadline: deadline, sandboxID: sandboxID, writeID: writeID,
		release: make(chan struct{}), callbackEntered: make(chan struct{}), callbackStopped: make(chan struct{}),
		done: make(chan error, 1), resp: make(chan *ownsandv1.WriteFileResponse, 1),
	}
	stop := make(chan struct{})
	c.relay = agent.ConnectRelayWithWindow(initialCredit, func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		w := f.GetFileWriteChunk()
		if w == nil || w.GetWriteId() != writeID {
			return
		}
		close(c.callbackEntered)
		select {
		case <-stop:
			close(c.callbackStopped)
		case <-c.release:
			s.Send(&ownsandv1.WriteFileResponse{WriteId: w.GetWriteId(), Offset: w.GetOffset(), Length: int64(len(w.GetData()))})
		}
	})
	// This cleanup runs before the relay closes.
	t.Cleanup(func() { close(stop) })
	c.relay.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	salt, _ := relaybinding.NewSalt()
	write := &ownsandv1.WriteFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, WriteId: writeID, Path: "/tmp/x", BindingSalt: salt, Data: []byte("chunk")}
	c.grant = authorize(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(write))
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	t.Cleanup(cancel)
	client := env.ClientsWith(testenv.UserToken(org.Owner), grantHeader(c.grant)).Relay
	c.startedAt = time.Now()
	go func() {
		resp, err := client.WriteFile(ctx, connect.NewRequest(write))
		if err == nil {
			c.resp <- resp.Msg
		}
		c.done <- err
	}()
	c.stream = streamOf(t, c.relay, c.grant)
	return c
}

// fillOutboundQueue stalls the agent relay connection and fills its outbound
// queue: the fake agent stops reading, so the writer blocks once the HTTP/2
// flow control window of the connection stream is full, and then the 1024
// ordinary places of the queue fill up behind it. It uses extra streams of
// the same connection, so the write call under test does not take part.
func fillOutboundQueue(t *testing.T, c *writeResultCall) *relay.Conn {
	t.Helper()
	plane := c.env.App.Plane
	g := plane.Grants.Get(c.grant)
	if g == nil {
		t.Fatal("the grant of the call is gone")
	}
	conn := plane.Relays.Get(g.DeviceID, g.ChannelGen)
	if conn == nil {
		t.Fatal("the agent relay connection is gone")
	}
	ctx := context.Background()
	filler, err := conn.Open(ctx, "filler-grant", g.SandboxID)
	if err != nil {
		t.Fatal(err)
	}
	// The agent grants the credit of the filler stream when it reads the
	// stream open frame, so wait for that before it stops reading.
	c.relay.WaitFrame("filler stream open", func(f *ownsandv1.DataFrame) bool {
		return f.GetRelayStreamOpen() != nil && f.GetStreamId() == filler.ID
	})
	time.Sleep(200 * time.Millisecond)
	c.relay.PauseReads()
	t.Cleanup(c.relay.ResumeReads)

	// Random data: Connect compresses a repetitive payload to a few bytes,
	// which would never fill the window of the agent's stream.
	data := make([]byte, 512<<10)
	_, _ = rand.Read(data)
	big := func() *ownsandv1.DataFrame {
		return datapath.MustNewFrame(0, "", &ownsandv1.WriteFileRequest{Data: data})
	}
	for i := 0; i < 12; i++ {
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := filler.Send(sctx, big())
		cancel()
		if err != nil {
			t.Fatalf("queue a large frame: %v", err)
		}
	}
	// Small frames then fill the ordinary places, until the queue refuses
	// them. A send that merely ran late on a busy machine must not pass for a
	// full queue, so three refusals in a row, each after a wait, count.
	refused := 0
	for i := 0; refused < 3; i++ {
		if i > 4096+3 {
			t.Fatal("the outbound queue of the agent connection never filled")
		}
		sctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		err := filler.Send(sctx, datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{}))
		cancel()
		switch {
		case err == nil:
			refused = 0
		case errors.Is(err, context.DeadlineExceeded):
			refused++
		default:
			t.Fatalf("fill the outbound queue: %v", err)
		}
	}
	return conn
}

// releaseWriteResult lets the fake agent send its result.
func (c *writeResultCall) releaseWriteResult() { close(c.release) }

func (c *writeResultCall) waitResultCreditReturn(t *testing.T, waiting <-chan struct{}, within time.Duration) {
	t.Helper()
	select {
	case <-waiting:
		t.Logf("stream %d: result credit return reached the full outbound queue", c.stream)
	case <-time.After(within):
		t.Fatalf("stream %d: timed out after %v waiting for the result credit return to reach the full outbound queue", c.stream, within)
	}
}

func (c *writeResultCall) waitStreamClose(t *testing.T) {
	t.Helper()
	c.relay.WaitFrame("stream close", func(f *ownsandv1.DataFrame) bool {
		return f.GetStreamId() == c.stream && f.GetRelayStreamClose() != nil
	})
}

// waitDone returns the result of the client WriteFile call. It takes a
// testing.TB so that a test can observe the timeout message with a fake. The
// watchdog sees only that the client result did not arrive in time, so the
// message names no phase of the call. A caller that can observe a phase adds
// it at its own call site.
func (c *writeResultCall) waitDone(t testing.TB, within time.Duration) error {
	t.Helper()
	select {
	case err := <-c.done:
		return err
	case <-time.After(within):
		t.Fatalf("stream %d: timed out after %v waiting for WriteFile to return", c.stream, within)
		return nil
	}
}

// streamWindowUpdates returns the increments of every window update that the
// frames carry for the stream, in order.
func streamWindowUpdates(frames []*ownsandv1.DataFrame, stream uint64) []int64 {
	var increments []int64
	for _, f := range frames {
		if f.GetStreamId() == stream && f.GetRelayWindowUpdate() != nil {
			increments = append(increments, f.GetRelayWindowUpdate().GetIncrementBytes())
		}
	}
	return increments
}

// resultCreditReturns returns the increments of all window updates of the
// call's stream and the credit of the agent's write result. A correct call
// returns exactly one update, and it equals that credit.
func (c *writeResultCall) resultCreditReturns(result *ownsandv1.WriteFileResponse) (got []int64, want int64) {
	want = datapath.FrameCost(datapath.MustNewFrame(c.stream, c.sandboxID, result))
	return streamWindowUpdates(c.relay.Frames(), c.stream), want
}

// callFrames returns the frames counter of the relay_rpc record of the call
// and whether the record exists.
func (c *writeResultCall) callFrames() (int, bool) {
	for _, line := range strings.Split(c.env.Logs.String(), "\n") {
		var rec struct {
			Msg     string `json:"msg"`
			GrantID string `json:"grant_id"`
			Frames  int    `json:"frames"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.Msg == "relay_rpc" && rec.GrantID == c.grant {
			return rec.Frames, true
		}
	}
	return 0, false
}

func (c *writeResultCall) requireCallFrames(t *testing.T, want int) {
	t.Helper()
	if n, ok := c.callFrames(); !ok || n != want {
		t.Fatalf("relay_rpc frames = %d (record found: %v), want %d", n, ok, want)
	}
}

// fatalRecorder is a testing.TB whose Fatalf records the message and stops the
// calling goroutine, as the real Fatalf does.
type fatalRecorder struct {
	testing.TB
	message chan string
}

func (r *fatalRecorder) Helper() {}

func (r *fatalRecorder) Fatalf(format string, args ...any) {
	r.message <- fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func TestRelayWriteFileWaitDoneTimeoutMessage(t *testing.T) {
	t.Parallel()
	c := &writeResultCall{stream: 7, done: make(chan error)}
	rec := &fatalRecorder{TB: t, message: make(chan string, 1)}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		c.waitDone(rec, 20*time.Millisecond)
	}()
	<-finished
	select {
	case msg := <-rec.message:
		if !strings.Contains(msg, "WriteFile") || !strings.Contains(msg, "timed out after 20ms") {
			t.Fatalf("watchdog message = %q, want it to report the timeout waiting for WriteFile", msg)
		}
		if strings.Contains(msg, "agent answered") {
			t.Fatalf("watchdog message = %q, must not claim that the agent answered", msg)
		}
	default:
		t.Fatal("waitDone returned without reporting a failure")
	}
}

func TestRelayWriteFileResultCallbackStopsOnCleanup(t *testing.T) {
	t.Parallel()
	var c *writeResultCall
	if !t.Run("withheld result", func(t *testing.T) {
		c = startWriteResultCall(t, 15*time.Second)
		select {
		case <-c.callbackEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("the fake agent did not enter the write-result callback")
		}
	}) || c == nil {
		return
	}

	select {
	case <-c.callbackStopped:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture cleanup did not stop the callback while the result was withheld")
	}
}

// TestRelayWriteFileResultCreditReturnHonorsDeadline checks that a credit
// return that waits for room in a full outbound queue cannot hold a WriteFile
// call beyond its request deadline: the call fails with deadline_exceeded at
// the deadline and its stream close frame is queued behind the frames that
// are already there.
func TestRelayWriteFileResultCreditReturnHonorsDeadline(t *testing.T) {
	t.Parallel()
	// The deadline counts from the stream allocation, and stalling the
	// connection takes a while, so it leaves room for that.
	c := startWriteResultCall(t, 4*time.Second)
	waiting := fillOutboundQueue(t, c).WatchWindowUpdateWaitForTest(c.stream)
	remaining := time.Until(c.startedAt.Add(c.deadline))
	if remaining < 500*time.Millisecond {
		t.Fatalf("stalling the connection took %v of the %v deadline; too slow to test the credit return", c.deadline-remaining, c.deadline)
	}
	c.releaseWriteResult()
	c.waitResultCreditReturn(t, waiting, remaining)
	// The agent answered before the deadline. A credit return that waits
	// without the call deadline never ends on its own.
	err := c.waitDone(t, time.Until(c.startedAt.Add(c.deadline+2*time.Second)))
	took := time.Since(c.startedAt)
	if testenv.Code(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("WriteFile = %v after %v, want deadline_exceeded", err, took)
	}
	if took < c.deadline-100*time.Millisecond {
		t.Fatalf("WriteFile ended after %v, before its %v deadline", took, c.deadline)
	}
	waitRelayRPC(t, c.env, c.grant, connect.CodeDeadlineExceeded)
	c.requireCallFrames(t, 1)

	// The reserved final place holds the stream close frame although the
	// queue is full; it reaches the agent once the agent reads again.
	c.relay.ResumeReads()
	c.waitStreamClose(t)
}

// TestRelayWriteFileCallerCancelDuringCreditReturn checks that a caller that
// cancels while the credit return waits keeps its precedence over the
// deadline: the handler ends with the caller's cancellation.
func TestRelayWriteFileCallerCancelDuringCreditReturn(t *testing.T) {
	t.Parallel()
	c := startWriteResultCall(t, 30*time.Second)
	waiting := fillOutboundQueue(t, c).WatchWindowUpdateWaitForTest(c.stream)
	c.releaseWriteResult()
	c.waitResultCreditReturn(t, waiting, 5*time.Second)
	c.cancel()
	err := c.waitDone(t, 5*time.Second)
	if testenv.Code(err) != connect.CodeCanceled {
		t.Fatalf("WriteFile = %v, want canceled", err)
	}
	waitRelayRPC(t, c.env, c.grant, connect.CodeCanceled)
	c.requireCallFrames(t, 1)
	c.relay.ResumeReads()
	c.waitStreamClose(t)
}

// TestRelayWriteFileResultWithinBudget checks that a result that arrives in
// time returns the agent's response, accounts for the result once and returns
// the credit once.
func TestRelayWriteFileResultWithinBudget(t *testing.T) {
	t.Parallel()
	c := startWriteResultCall(t, 2*time.Second)
	c.releaseWriteResult()
	if err := c.waitDone(t, 5*time.Second); err != nil {
		t.Fatalf("WriteFile = %v, want success", err)
	}
	resp := <-c.resp
	if resp.GetWriteId() != c.writeID || resp.GetOffset() != 0 || resp.GetLength() != int64(len("chunk")) {
		t.Fatalf("response = %v, want the agent's result for the 5 byte chunk", resp)
	}
	testenv.Eventually(t, "relay_rpc record of the call", func() bool { _, ok := c.callFrames(); return ok })
	c.requireCallFrames(t, 1)
	// The close is last on the stream, so all queued updates have arrived.
	c.waitStreamClose(t)
	if got, want := c.resultCreditReturns(resp); !slices.Equal(got, []int64{want}) {
		t.Fatalf("window updates on stream %d = %v, want exactly one of %d", c.stream, got, want)
	}
}

// TestStreamWindowUpdatesDetectsExtraIncrement checks that the credit
// assertion of the within-budget test fails on an extra update with another
// increment, on a missing update and on a repeated update.
func TestStreamWindowUpdatesDetectsExtraIncrement(t *testing.T) {
	t.Parallel()
	const stream, other = uint64(7), uint64(8)
	const want = int64(100)
	update := func(id uint64, n int64) *ownsandv1.DataFrame {
		return datapath.MustNewFrame(id, "sandbox", &ownsandv1.RelayWindowUpdate{IncrementBytes: n})
	}
	for _, tc := range []struct {
		name   string
		frames []*ownsandv1.DataFrame
		ok     bool
	}{
		{"exactly one", []*ownsandv1.DataFrame{update(stream, want)}, true},
		{"other stream ignored", []*ownsandv1.DataFrame{update(other, 5), update(stream, want)}, true},
		{"extra nonmatching increment", []*ownsandv1.DataFrame{update(stream, want), update(stream, 1)}, false},
		{"missing", []*ownsandv1.DataFrame{update(other, want)}, false},
		{"repeated", []*ownsandv1.DataFrame{update(stream, want), update(stream, want)}, false},
	} {
		got := streamWindowUpdates(tc.frames, stream)
		if ok := slices.Equal(got, []int64{want}); ok != tc.ok {
			t.Errorf("%s: updates %v accepted = %v, want %v", tc.name, got, ok, tc.ok)
		}
	}
}
