// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/stun/v3"
	"github.com/pion/webrtc/v4"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// loopbackOnly keeps ICE on the loopback interface, so tests do not wait
// for connectivity checks on every host interface.
func loopbackOnly(name string) bool { return name == "lo" || name == "lo0" }

// caller is a pion offerer like the SDK: one ordered, reliable data
// channel, non-trickle.
type caller struct {
	t      *testing.T
	pc     *webrtc.PeerConnection
	dc     *webrtc.DataChannel
	frames chan *ownsandv1.DataFrame
	open   chan struct{}
	closed chan struct{}
}

func newCaller(t *testing.T, label string) (*caller, string) {
	t.Helper()
	var se webrtc.SettingEngine
	se.SetIncludeLoopbackCandidate(true)
	se.SetInterfaceFilter(loopbackOnly)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	ordered := true
	dc, err := pc.CreateDataChannel(label, &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		t.Fatal(err)
	}
	c := &caller{t: t, pc: pc, dc: dc, frames: make(chan *ownsandv1.DataFrame, 1024), open: make(chan struct{}), closed: make(chan struct{})}
	dec := datapath.NewDecoder()
	dc.OnOpen(func() { close(c.open) })
	dc.OnClose(func() { close(c.closed) })
	dc.OnMessage(func(m webrtc.DataChannelMessage) {
		fs, err := dec.Push(m.Data)
		if err != nil {
			t.Errorf("decode: %v", err)
		}
		for _, f := range fs {
			c.frames <- f
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	return c, pc.LocalDescription().SDP
}

func (c *caller) accept(answer *ownsandv1.SignalingAnswer) {
	c.t.Helper()
	if answer.GetError() != nil {
		c.t.Fatalf("answer error %v", answer.GetError())
	}
	if err := c.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.GetSdp()}); err != nil {
		c.t.Fatal(err)
	}
	select {
	case <-c.open:
	case <-time.After(15 * time.Second):
		c.t.Fatal("data channel did not open")
	}
}

func (c *caller) send(f *ownsandv1.DataFrame) {
	msgs, err := datapath.EncodeMessages(f)
	if err != nil {
		c.t.Fatal(err)
	}
	for _, m := range msgs {
		if err := c.dc.Send(m); err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c *caller) next() *ownsandv1.DataFrame {
	c.t.Helper()
	select {
	case f := <-c.frames:
		return f
	case <-time.After(20 * time.Second):
		c.t.Fatal("no frame from the agent")
	}
	return nil
}

func (c *caller) waitClosed() {
	c.t.Helper()
	select {
	case <-c.closed:
	case <-time.After(15 * time.Second):
		c.t.Fatal("data channel did not close")
	}
}

func (w *world) session(t *testing.T, dp *DataPlane, ch *fakeChannel, expiresIn time.Duration) (*caller, string) {
	c, sdp := newCaller(t, DataChannelLabel)
	id := newID(t)
	c.accept(dp.Offer(context.Background(), ch, &ownsandv1.SignalingOffer{SessionId: id, SandboxId: w.sandbox, ExpiresIn: durationpb.New(expiresIn), Sdp: sdp}))
	waitAgentChannelOpen(t, dp, id)
	return c, id
}

// waitAgentChannelOpen waits until the agent side of the session's data
// channel is open. The caller's channel opens when the agent's
// DATA_CHANNEL_ACK arrives, but pion sends that ACK before it runs the
// agent's OnDataChannel handler and only then opens the agent's channel.
// A session that ends in this window has no open channel for its
// session-end frame, so a test that ends the session right after setup
// would wait for a frame that the agent never sends.
func waitAgentChannelOpen(t *testing.T, dp *DataPlane, id string) {
	t.Helper()
	waitFor(t, "the agent data channel to open", func() bool {
		dp.mu.Lock()
		s := dp.sessions[id]
		dp.mu.Unlock()
		if s == nil {
			return false
		}
		s.mu.Lock()
		dc, _ := s.dc.(*webrtc.DataChannel)
		s.mu.Unlock()
		return dc != nil && dc.ReadyState() == webrtc.DataChannelStateOpen
	})
}

func newPlane(w *world, timing Timing) *DataPlane {
	return newPlaneWithLogger(w, timing, logger())
}

func newPlaneWithLogger(w *world, timing Timing, logger *slog.Logger) *DataPlane {
	dp := New(Options{Dispatcher: w.d, Sandboxes: w.m, Logger: logger, Timing: timing, IncludeLoopback: true, InterfaceFilter: loopbackOnly})
	w.t.Cleanup(dp.Close)
	return dp
}

func TestSessionServesExec(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp := newPlane(w, Timing{})
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	c, _ := w.session(t, dp, ch, time.Hour)
	req := w.execReq("/bin/sh", "-c", "head -c 100000 /dev/zero | tr '\\0' a; printf done")
	c.send(datapath.MustNewFrame(5, w.sandbox, req))
	var out []byte
	for {
		f := c.next()
		if f.GetStreamId() != 5 {
			t.Fatalf("frame on stream %d", f.GetStreamId())
		}
		ev := f.GetExecEvent()
		out = append(out, ev.GetStdout().GetData()...)
		if exited := ev.GetExited(); exited != nil {
			status, ok := exited.GetStatus().(*ownsandv1.ExecExited_ExitCode)
			if !ok {
				t.Fatalf("exec exit status %T, want exit code", exited.GetStatus())
			}
			if status.ExitCode != 0 || exited.GetTimedOut() {
				t.Fatalf("exec exit code %d, timed_out=%t, want code 0 and timed_out=false", status.ExitCode, exited.GetTimedOut())
			}
			break
		}
	}
	want := strings.Repeat("a", 100000) + "done"
	if len(out) != len(want) {
		t.Fatalf("stdout length %d, want %d", len(out), len(want))
	}
	for i, got := range out {
		if got != want[i] {
			t.Fatalf("stdout byte at offset %d = %#02x, want %#02x", i, got, want[i])
		}
	}
	// A frame for another sandbox is rejected.
	c.send(datapath.MustNewFrame(6, newID(t), w.execReq("/bin/sh", "-c", ":")))
	if f := c.next(); f.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED {
		t.Fatalf("other sandbox %v", f)
	}
	// A non-request frame gets an error.
	c.send(datapath.MustNewFrame(7, w.sandbox, &ownsandv1.ExecEvent{}))
	if f := c.next(); f.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Fatalf("non-request %v", f)
	}
}

func TestSessionEndRules(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	cases := []struct {
		name   string
		reason ownsandv1.SessionEndReason
		end    func(dp *DataPlane, ch *fakeChannel, id string)
		expiry time.Duration
	}{
		{"revoked", ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED, func(dp *DataPlane, ch *fakeChannel, id string) {
			dp.Revoke(ch, &ownsandv1.SessionRevocation{RevocationId: "r", Target: &ownsandv1.SessionRevocation_SessionId{SessionId: id}})
		}, time.Hour},
		{"channel lost", ownsandv1.SessionEndReason_SESSION_END_REASON_AGENT_CHANNEL_LOST, func(dp *DataPlane, ch *fakeChannel, _ string) {
			dp.ChannelLost(ch)
		}, time.Hour},
		{"expired", ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED, func(*DataPlane, *fakeChannel, string) {}, 2 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dp := newPlane(w, Timing{})
			ch := newChannel(1)
			dp.ChannelOpened(ch)
			c, id := w.session(t, dp, ch, tc.expiry)
			c.send(datapath.MustNewFrame(1, w.sandbox, w.execReq("/bin/sh", "-c", "sleep 30")))
			if f := c.next(); f.GetExecEvent().GetStarted() == nil {
				t.Fatalf("first frame %v", f)
			}
			tc.end(dp, ch, id)
			for {
				f := c.next()
				if f.GetExecEvent().GetKeepalive() != nil {
					continue
				}
				if f.GetSessionEnd().GetReason() != tc.reason || f.GetStreamId() != 1 {
					t.Fatalf("frame %v", f)
				}
				break
			}
			c.waitClosed()
		})
	}
}

func TestSessionIdleAndLabel(t *testing.T) {
	t.Parallel()
	t.Run("idle after an operation", func(t *testing.T) {
		w := newWorld(t)
		const idle = time.Hour
		c, s := idleSession(t, w, idle)
		c.send(datapath.MustNewFrame(5, w.sandbox, w.execReq("/bin/sh", "-c", ":")))
		for {
			f := c.next()
			if f.GetStreamId() != 5 || f.GetExecEvent() == nil {
				t.Fatalf("exec frame: %v", f)
			}
			if f.GetExecEvent().GetExited() != nil {
				break
			}
		}
		// The session can still hold the stream after the caller receives the exit event.
		waitFor(t, "exec stream to close", func() bool { return s.openStreams() == 0 })
		s.setActivity(time.Now().Add(-idle))
		if !s.endIdle() {
			t.Fatal("the session did not end as idle after exec")
		}
		f := c.next()
		if f.GetStreamId() != 1 || f.GetSandboxId() != w.sandbox || f.GetSessionEnd().GetReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_IDLE {
			t.Fatalf("idle notice: %v", f)
		}
		if err := datapath.ValidateFrame(f); err != nil {
			t.Fatalf("validate idle notice: %v", err)
		}
		c.waitClosed()
		if len(c.frames) != 0 {
			t.Fatal("extra frames after the idle notice")
		}
	})

	t.Run("unexpected label", func(t *testing.T) {
		const lifetime = time.Hour
		w := newWorld(t)
		logs := &logBuffer{}
		dp := newPlaneWithLogger(w, Timing{SessionIdle: lifetime}, slog.New(slog.NewJSONHandler(logs, nil)))
		ch := newChannel(1)
		dp.ChannelOpened(ch)
		c, sdp := newCaller(t, "something-else")
		id := newID(t)
		answer := dp.Offer(context.Background(), ch, &ownsandv1.SignalingOffer{SessionId: id, SandboxId: w.sandbox, ExpiresIn: durationpb.New(lifetime), Sdp: sdp})
		if err := answer.GetError(); err != nil {
			t.Fatalf("offer failed: %v", err)
		}
		if err := c.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.GetSdp()}); err != nil {
			t.Fatal(err)
		}
		c.waitClosed()

		// The agent writes the warning before it closes the data channel.
		output := logs.String()
		for line := range strings.Lines(output) {
			var event struct {
				Message   string `json:"msg"`
				SessionID string `json:"session_id"`
				LabelOK   *bool  `json:"label_ok"`
				Reliable  bool   `json:"reliable"`
			}
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				t.Fatalf("decode data plane log: %v", err)
			}
			if event.Message == "rejecting a data channel" && event.SessionID == id && event.LabelOK != nil && !*event.LabelOK && event.Reliable {
				return
			}
		}
		t.Fatalf("data channel closed without a rejection for session %s (label_ok=false, reliable=true):\n%s", id, output)
	})

	t.Run("unknown sandbox", func(t *testing.T) {
		w := newWorld(t)
		dp := newPlane(w, Timing{})
		ch := newChannel(1)
		dp.ChannelOpened(ch)
		_, sdp := newCaller(t, DataChannelLabel)
		answer := dp.Offer(context.Background(), ch, &ownsandv1.SignalingOffer{SessionId: newID(t), SandboxId: newID(t), ExpiresIn: durationpb.New(time.Hour), Sdp: sdp})
		if answer.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
			t.Fatalf("unknown sandbox %v", answer)
		}
	})
}

// idleSession opens a session with a long idle time, so the watcher never
// ends it during the test, and returns it with its caller.
func idleSession(t *testing.T, w *world, idle time.Duration) (*caller, *session) {
	t.Helper()
	dp := newPlane(w, Timing{SessionIdle: idle})
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	c, id := w.session(t, dp, ch, time.Hour)
	dp.mu.Lock()
	s := dp.sessions[id]
	dp.mu.Unlock()
	if s == nil {
		t.Fatal("session not registered")
	}
	return c, s
}

func (s *session) setActivity(at time.Time) {
	s.mu.Lock()
	s.activity = at
	s.mu.Unlock()
}

func (s *session) endState() (bool, ownsandv1.SessionEndReason) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ended, s.endReason
}

// Activity or an open request keeps the idle transition from ending the
// session, and the session ends again once both are gone and the idle time
// has passed.
func TestSessionIdleEndNeedsQuietAndNoOpenRequest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	c, s := idleSession(t, w, time.Hour)

	// A frame within the idle time keeps the session open.
	if s.endIdle() {
		t.Fatal("a session with recent activity ended as idle")
	}
	// An open request keeps it open although the last frame is old.
	s.setActivity(time.Now().Add(-2 * time.Hour))
	s.mu.Lock()
	s.streams[99] = func() {}
	s.mu.Unlock()
	if s.endIdle() {
		t.Fatal("a session with an open request ended as idle")
	}
	if ended, _ := s.endState(); ended {
		t.Fatal("session ended")
	}
	// Activity after the check that found it idle restarts the idle time.
	s.mu.Lock()
	delete(s.streams, 99)
	s.mu.Unlock()
	s.touch()
	if s.endIdle() {
		t.Fatal("a session touched just now ended as idle")
	}
	// A quiet session without a request ends with IDLE.
	s.setActivity(time.Now().Add(-2 * time.Hour))
	if !s.endIdle() {
		t.Fatal("a quiet session did not end as idle")
	}
	if ended, reason := s.endState(); !ended || reason != ownsandv1.SessionEndReason_SESSION_END_REASON_IDLE {
		t.Fatalf("ended %v reason %v", ended, reason)
	}
	f := c.next()
	if f.GetStreamId() != 1 || f.GetSessionEnd().GetReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_IDLE {
		t.Fatalf("idle notice on a session without requests: %v", f)
	}
	c.waitClosed()
	if s.endIdle() {
		t.Fatal("an ended session ended again")
	}
}

// Once the idle transition won, a request cannot register a stream or reach
// the dispatcher.
func TestSessionRejectsRequestAfterIdleEnd(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	const streamID = 7
	frame := datapath.MustNewFrame(streamID, w.sandbox, w.execReq("/bin/sh", "-c", ":"))
	for _, tc := range []struct {
		name        string
		endIdle     bool
		wantStarted []uint64
	}{
		{name: "active", wantStarted: []uint64{streamID}},
		{name: "after idle end", endIdle: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, dispatcher, c, s := limitedSession(t, w, SessionLimits{}, Timing{SessionIdle: time.Hour})
			if tc.endIdle {
				s.setActivity(time.Now().Add(-2 * time.Hour))
				if !s.endIdle() {
					t.Fatal("a quiet session did not end as idle")
				}
			}

			// Release the gate before delivery so the handler records the
			// call and returns immediately without sending a response.
			dispatcher.releaseStream(streamID)
			// Deliver the frame at the handler so the test can wait for any
			// dispatch goroutine. The WebRTC peers run outside this scope.
			synctest.Test(t, func(t *testing.T) {
				s.onFrame(frame)
				synctest.Wait()
				if open := s.openStreams(); open != 0 {
					t.Errorf("%d streams still registered after handling the frame", open)
				}
				if got := dispatcher.startedStreams(); !slices.Equal(got, tc.wantStarted) {
					t.Errorf("dispatcher started streams %v, want %v", got, tc.wantStarted)
				}
			})
			if tc.endIdle {
				c.waitClosed()
			}
		})
	}
}

// The expiry path ends the session unconditionally, also while a request is
// open and the session is not idle.
func TestSessionExpiryEndsBusySession(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	_, s := idleSession(t, w, time.Hour)
	s.mu.Lock()
	s.streams[99] = func() {}
	s.mu.Unlock()
	s.end(ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED)
	if ended, reason := s.endState(); !ended || reason != ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED {
		t.Fatalf("ended %v reason %v", ended, reason)
	}
}

// A revocation ends a session whose operation waits for a stalled data
// channel to drain: the end interrupts the waiting send instead of waiting
// for its lock.
func TestSessionEndInterruptsBackpressuredSend(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp := newPlane(w, Timing{})
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	c, id := w.session(t, dp, ch, time.Hour)
	// The caller stops reading, so the agent's send buffer fills up.
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	c.dc.OnMessage(func(webrtc.DataChannelMessage) { <-gate })
	c.send(datapath.MustNewFrame(1, w.sandbox, w.execReq("/bin/sh", "-c", "head -c 100000000 /dev/zero")))
	dp.mu.Lock()
	s := dp.sessions[id]
	dp.mu.Unlock()
	waitFor(t, "a stalled send", func() bool {
		s.mu.Lock()
		dc := s.dc
		s.mu.Unlock()
		return dc != nil && dc.BufferedAmount() > maxBuffered
	})
	done := make(chan struct{})
	go func() {
		dp.Revoke(ch, &ownsandv1.SessionRevocation{RevocationId: "r", Target: &ownsandv1.SessionRevocation_SessionId{SessionId: id}})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("revocation blocked behind a backpressured send")
	}
	// Teardown runs after Revoke returns, so the removal is asynchronous.
	waitFor(t, "revoked session removal", func() bool {
		dp.mu.Lock()
		defer dp.mu.Unlock()
		return dp.sessions[id] == nil
	})
	release()
}

type sessionChannelFixture struct {
	messages       [][]byte
	afterFirstSend func()
	closed         bool
}

func (dc *sessionChannelFixture) BufferedAmount() uint64 { return 0 }

func (dc *sessionChannelFixture) Send(message []byte) error {
	dc.messages = append(dc.messages, bytes.Clone(message))
	if len(dc.messages) == 1 && dc.afterFirstSend != nil {
		dc.afterFirstSend()
	}
	return nil
}

func (dc *sessionChannelFixture) Close() error {
	dc.closed = true
	return nil
}

func TestSessionMultipartSend(t *testing.T) {
	t.Parallel()
	frame := datapath.MustNewFrame(1, "sandbox", &ownsandv1.ExecEvent{
		Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{
			Data: make([]byte, 2*datapath.MaxDataChannelMessageSize),
		}},
	})
	want, err := datapath.EncodeMessages(frame)
	if err != nil || len(want) < 2 {
		t.Fatalf("encode multipart frame: %d fragments, %v", len(want), err)
	}

	t.Run("active", func(t *testing.T) {
		dc := &sessionChannelFixture{}
		s := &session{dc: dc, stop: make(chan struct{})}
		if err := s.send(t.Context(), frame); err != nil {
			t.Fatal(err)
		}
		if !slices.EqualFunc(dc.messages, want, bytes.Equal) || s.torn {
			t.Fatalf("active send wrote %d fragments, want %d intact fragments", len(dc.messages), len(want))
		}
	})

	t.Run("ending after first fragment", func(t *testing.T) {
		pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pc.Close() })
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		dc := &sessionChannelFixture{}
		s := &session{
			d:         &DataPlane{logger: logger()},
			dc:        dc,
			pc:        pc,
			sandboxID: frame.GetSandboxId(),
			ctx:       ctx,
			cancel:    cancel,
			stop:      make(chan struct{}),
			streams:   map[uint64]context.CancelFunc{frame.GetStreamId(): func() {}},
		}
		ended := make(chan struct{})
		dc.afterFirstSend = func() {
			go func() {
				s.end(ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED)
				close(ended)
			}()
			// Hold the accepted fragment at the send boundary until teardown starts.
			select {
			case <-s.stop:
			case <-time.After(5 * time.Second):
				t.Error("teardown did not start while the first fragment was accepted")
			}
		}
		sendErr := s.send(ctx, frame)
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatal("teardown did not finish")
		}
		if len(dc.messages) != 1 || !bytes.Equal(dc.messages[0], want[0]) {
			t.Fatalf("channel accepted %d messages, want only the first fragment", len(dc.messages))
		}
		if !errors.Is(sendErr, errSessionEnding) || !s.torn || !dc.closed || ctx.Err() == nil {
			t.Fatalf("send error = %v, torn = %v, closed = %v, context error = %v", sendErr, s.torn, dc.closed, ctx.Err())
		}
	})
}

// silentSTUN is a loopback UDP socket that never answers, so the ICE
// gathering of an offer that uses it as STUN server waits for the STUN
// timeout of pion (5 seconds) instead of finishing at once. That keeps an
// offer in its gathering step for a test.
func silentSTUN(t *testing.T) string {
	t.Helper()
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return "stun:" + conn.LocalAddr().String()
}

// delayedSTUN is a loopback STUN server that holds every Binding response
// until delay after it received its first request, then answers all pending
// and later requests at once. The ICE gathering of an offer that uses it as
// STUN server therefore takes a time that the test chooses, at least delay
// and far below the 5 second STUN timeout of pion, instead of the fixed
// timeout that silentSTUN forces. A test that needs setup time to pass, and
// then needs the session to be live, can pick a short setup and spend the
// rest of its lifetime budget on the connection that follows.
func delayedSTUN(t *testing.T, delay time.Duration) string {
	t.Helper()
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu     sync.Mutex
		opened time.Time
		timers []*time.Timer
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 1500)
		for {
			n, addr, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			req := &stun.Message{Raw: append([]byte(nil), buf[:n]...)}
			if req.Decode() != nil || req.Type != stun.BindingRequest {
				continue
			}
			udp, ok := addr.(*net.UDPAddr)
			if !ok {
				continue
			}
			mu.Lock()
			if opened.IsZero() {
				opened = time.Now()
			}
			wait := time.Until(opened.Add(delay))
			timers = append(timers, time.AfterFunc(wait, func() {
				res, err := stun.Build(stun.NewTransactionIDSetter(req.TransactionID), stun.BindingSuccess,
					&stun.XORMappedAddress{IP: udp.IP, Port: udp.Port}, stun.Fingerprint)
				if err != nil {
					return
				}
				_, _ = conn.WriteTo(res.Raw, addr)
			}))
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		conn.Close()
		<-done
		mu.Lock()
		defer mu.Unlock()
		for _, timer := range timers {
			timer.Stop()
		}
	})
	return "stun:" + conn.LocalAddr().String()
}

// newGatheringPlane returns a data plane whose offers gather candidates
// until the STUN timeout.
func newGatheringPlane(w *world, stunURL string) *DataPlane {
	dp := New(Options{Dispatcher: w.d, Sandboxes: w.m, Logger: logger(), IncludeLoopback: true, InterfaceFilter: loopbackOnly})
	dp.Configure([]string{stunURL})
	w.t.Cleanup(dp.Close)
	return dp
}

// startOffer starts an offer with a one hour lifetime on ch in a goroutine
// and returns its caller, its session ID and the channel of its answer.
func (w *world) startOffer(t *testing.T, dp *DataPlane, ch *fakeChannel) (*caller, string, <-chan *ownsandv1.SignalingAnswer) {
	t.Helper()
	c, id, answers, _ := w.startOfferWithCompletion(t, dp, ch)
	return c, id, answers
}

// startOfferWithCompletion is startOffer with a fourth result: a channel that
// closes after the dp.Offer call has returned and the producer goroutine has
// delivered its answer. It closes whether or not the test has consumed the
// answer, so a cleanup can join the offer worker without reading the answer.
func (w *world) startOfferWithCompletion(t *testing.T, dp *DataPlane, ch *fakeChannel) (*caller, string, <-chan *ownsandv1.SignalingAnswer, <-chan struct{}) {
	t.Helper()
	run := w.startTimedOffer(t, dp, ch, 0, offerLifetimeSetters[0].set(time.Hour))
	answers := make(chan *ownsandv1.SignalingAnswer, 1)
	go func() { answers <- (<-run.results).answer }()
	return run.caller, run.id, answers, run.done
}

// timedOfferResult is the answer of an offer with the instants that the
// producer goroutine stamped around the dp.Offer call.
type timedOfferResult struct {
	answer *ownsandv1.SignalingAnswer
	// delivered is the instant just before dp.Offer ran. The absolute
	// expire_time of the offer derives from it.
	delivered time.Time
	// answeredAt is the instant dp.Offer returned, stamped by the producer
	// goroutine and so independent of the scheduling of the test goroutine
	// that receives the result.
	answeredAt time.Time
}

// elapsed is the time that the agent took to return its answer, measured on
// the producer goroutine alone.
func (r timedOfferResult) elapsed() time.Duration { return r.answeredAt.Sub(r.delivered) }

// timedOffer is an offer in flight whose clocks start at its delivery.
type timedOffer struct {
	caller  *caller
	id      string
	results <-chan timedOfferResult
	// done closes after dp.Offer has returned and the result is buffered in
	// results. It does not depend on a reader of results.
	done <-chan struct{}
}

// startTimedOffer builds the offer and its caller first. The local gathering
// of the caller, and the optional preDelivery pause that a test uses to prove
// its insensitivity to setup time, therefore happen before the lifetime
// clocks start. The producer goroutine then stamps the delivery instant, calls
// setLifetime with it so that an absolute expire_time derives from it, and
// delivers the offer to dp.Offer. The goroutine stamps the answer on arrival,
// so a slow consumer cannot make the measured time longer.
func (w *world) startTimedOffer(t *testing.T, dp *DataPlane, ch *fakeChannel, preDelivery time.Duration, setLifetime func(o *ownsandv1.SignalingOffer, delivered time.Time)) *timedOffer {
	t.Helper()
	c, sdp := newCaller(t, DataChannelLabel)
	id := newID(t)
	offer := &ownsandv1.SignalingOffer{SessionId: id, SandboxId: w.sandbox, Sdp: sdp}
	results := make(chan timedOfferResult, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(preDelivery)
		delivered := time.Now()
		setLifetime(offer, delivered)
		answer := dp.Offer(context.Background(), ch, offer)
		results <- timedOfferResult{answer: answer, delivered: delivered, answeredAt: time.Now()}
	}()
	return &timedOffer{caller: c, id: id, results: results, done: done}
}

// waitGathering waits until the offer of the session ID gathers candidates
// and returns its session.
func waitGathering(t *testing.T, dp *DataPlane, id string) *session {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		dp.mu.Lock()
		s := dp.sessions[id]
		dp.mu.Unlock()
		if s != nil && s.pc.ICEGatheringState() == webrtc.ICEGatheringStateGathering {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("offer did not start to gather candidates")
	return nil
}

func (d *DataPlane) sessionCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.sessions)
}

func requireNoSession(t *testing.T, dp *DataPlane) {
	t.Helper()
	if n := dp.sessionCount(); n != 0 {
		t.Fatalf("%d sessions in the session map, want 0", n)
	}
}

// requireEndedAnswer fails unless the offer returns an error answer with the
// given code and without an SDP body before the silent STUN server times out
// its gathering.
func requireEndedAnswer(t *testing.T, answers <-chan *ownsandv1.SignalingAnswer, code ownsandv1.ErrorCode) {
	t.Helper()
	select {
	case a := <-answers:
		if a.GetError() == nil || a.GetSdp() != "" {
			t.Fatalf("answer %v, want an error answer without an SDP body", a)
		}
		if got := a.GetError().GetCode(); got != code {
			t.Fatalf("answer error code %v, want %v", got, code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("offer did not end before the gathering timeout")
	}
}

// A revocation that arrives while the offer gathers candidates ends the
// session with REVOKED and the offer returns an error answer.
func TestRevokeDuringOfferGathering(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp := newGatheringPlane(w, silentSTUN(t))
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	_, id, answers := w.startOffer(t, dp, ch)
	s := waitGathering(t, dp, id)
	dp.Revoke(ch, &ownsandv1.SessionRevocation{RevocationId: "r", Target: &ownsandv1.SessionRevocation_SessionId{SessionId: id}})
	requireEndedAnswer(t, answers, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION)
	// Revoke returns before the teardown finishes, so wait for the removal.
	waitFor(t, "revoked session removal", func() bool { return dp.sessionCount() == 0 })
	s.mu.Lock()
	reason := s.endReason
	s.mu.Unlock()
	if reason != ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED {
		t.Fatalf("end reason %v", reason)
	}
	waitFor(t, "peer connection close", func() bool { return s.pc.ConnectionState() == webrtc.PeerConnectionStateClosed })
	if st := s.pc.ConnectionState(); st != webrtc.PeerConnectionStateClosed {
		t.Fatalf("peer connection state %v", st)
	}
}

// Close ends a session whose offer gathers candidates: none exists after
// Close returns.
func TestCloseDuringOfferGathering(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp := newGatheringPlane(w, silentSTUN(t))
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	_, id, answers := w.startOffer(t, dp, ch)
	waitGathering(t, dp, id)
	dp.Close()
	requireNoSession(t, dp)
	requireEndedAnswer(t, answers, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
	requireNoSession(t, dp)
}

// A lost channel cancels its pending offer and closes its peer connection;
// an offer on a live channel continues and gets its answer. The test keeps
// the lost channel's Done open, so only the ChannelLost callback can end an
// offer. One lost offer gathers candidates (a live session). Another is still
// a reservation inside the peer connection constructor, which only the
// pendingSessions cleanup of ChannelLost can reach.
// TestChannelDoneDuringOfferGathering covers the Done-only path.
func TestChannelLostDuringOfferGathering(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp := newGatheringPlane(w, silentSTUN(t))
	// The constructor of a held offer reports that it was entered, waits for
	// the release and records the peer connection it returns.
	var holdNext atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseHeld := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseHeld)
	var heldMu sync.Mutex
	var heldPC *webrtc.PeerConnection
	newPeerConnection := dp.newPeerConnection
	dp.newPeerConnection = func(stun []string) (*webrtc.PeerConnection, error) {
		if !holdNext.CompareAndSwap(true, false) {
			return newPeerConnection(stun)
		}
		close(entered)
		<-release
		pc, err := newPeerConnection(stun)
		heldMu.Lock()
		heldPC = pc
		heldMu.Unlock()
		return pc, err
	}
	lost, live := newChannel(1), newChannel(2)
	dp.ChannelOpened(lost)
	dp.ChannelOpened(live)
	_, lostID, lostAnswers := w.startOffer(t, dp, lost)
	liveCaller, liveID, liveAnswers := w.startOffer(t, dp, live)
	lostSession := waitGathering(t, dp, lostID)
	waitGathering(t, dp, liveID)
	holdNext.Store(true)
	_, heldID, heldAnswers := w.startOffer(t, dp, lost)
	select {
	case <-entered:
	case <-time.After(15 * time.Second):
		t.Fatal("the held offer did not reach the peer connection constructor")
	}
	dp.mu.Lock()
	heldPending := dp.pendingSessions[heldID] != nil
	dp.mu.Unlock()
	if !heldPending {
		t.Fatal("the held offer has no reservation")
	}
	// Do not close lost: its Done stays open until teardown.
	t.Cleanup(lost.Close)
	dp.ChannelLost(lost)
	requireEndedAnswer(t, lostAnswers, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION)
	if reason := lostSession.endedBy(); reason != ownsandv1.SessionEndReason_SESSION_END_REASON_AGENT_CHANNEL_LOST {
		t.Fatalf("end reason %v, want AGENT_CHANNEL_LOST", reason)
	}
	select {
	case <-lost.Done():
		t.Fatal("the lost channel's Done closed before teardown")
	default:
	}
	waitFor(t, "lost offer cleanup", func() bool {
		dp.mu.Lock()
		defer dp.mu.Unlock()
		return dp.sessions[lostID] == nil
	})
	dp.mu.Lock()
	_, liveKept := dp.sessions[liveID]
	dp.mu.Unlock()
	if !liveKept {
		t.Fatal("the live session was removed")
	}
	waitFor(t, "lost peer connection close", func() bool { return lostSession.pc.ConnectionState() == webrtc.PeerConnectionStateClosed })
	// Release the held offer after the loss: its reservation carries the end
	// reason that ChannelLost set, so it must not become a session.
	releaseHeld()
	requireEndedAnswer(t, heldAnswers, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION)
	waitFor(t, "held offer cleanup", func() bool {
		dp.mu.Lock()
		defer dp.mu.Unlock()
		return dp.pendingSessions[heldID] == nil && dp.sessions[heldID] == nil
	})
	heldMu.Lock()
	hpc := heldPC
	heldMu.Unlock()
	if hpc == nil {
		t.Fatal("the held offer did not construct a peer connection")
	}
	waitFor(t, "held peer connection close", func() bool { return hpc.ConnectionState() == webrtc.PeerConnectionStateClosed })
	select {
	case a := <-liveAnswers:
		liveCaller.accept(a)
	case <-time.After(15 * time.Second):
		t.Fatal("offer on the live channel did not return")
	}
}

// An offer whose channel closes without a ChannelLost call ends too.
func TestChannelDoneDuringOfferGathering(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp := newGatheringPlane(w, silentSTUN(t))
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	_, id, answers := w.startOffer(t, dp, ch)
	waitGathering(t, dp, id)
	ch.Close()
	requireEndedAnswer(t, answers, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION)
	requireNoSession(t, dp)
}

// gatheringOfferContext lets the test set both cancellation signals before
// the gathering select can choose between them.
type gatheringOfferContext struct {
	context.Context
	selecting chan<- struct{}
	resume    <-chan struct{}
	once      sync.Once
}

func (c *gatheringOfferContext) Done() <-chan struct{} {
	c.once.Do(func() {
		close(c.selecting)
		<-c.resume
	})
	return c.Context.Done()
}

func TestOfferContextCanceledDuringGathering(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		closeChannel bool
		revoke       bool
		code         ownsandv1.ErrorCode
		reason       ownsandv1.SessionEndReason
	}{
		{
			name:   "independent cancellation",
			code:   ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT,
			reason: ownsandv1.SessionEndReason_SESSION_END_REASON_UNSPECIFIED,
		},
		{
			name:         "signaling disconnect",
			closeChannel: true,
			code:         ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION,
			reason:       ownsandv1.SessionEndReason_SESSION_END_REASON_AGENT_CHANNEL_LOST,
		},
		{
			name:         "revocation before disconnect",
			closeChannel: true,
			revoke:       true,
			code:         ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION,
			reason:       ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			dp := newGatheringPlane(w, silentSTUN(t))
			ch := newChannel(1)
			dp.ChannelOpened(ch)
			_, sdp := newCaller(t, DataChannelLabel)
			id := newID(t)
			offer := &ownsandv1.SignalingOffer{SessionId: id, SandboxId: w.sandbox, Sdp: sdp, ExpiresIn: durationpb.New(time.Hour)}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			selecting, resume := make(chan struct{}), make(chan struct{}, 1)
			defer close(resume)
			answers := make(chan *ownsandv1.SignalingAnswer, 1)
			go func() {
				answers <- dp.Offer(&gatheringOfferContext{Context: ctx, selecting: selecting, resume: resume}, ch, offer)
			}()
			s := waitGathering(t, dp, id)
			select {
			case <-selecting:
			case <-time.After(3 * time.Second):
				t.Fatal("offer did not wait for gathering")
			}
			if tc.revoke {
				dp.Revoke(ch, &ownsandv1.SessionRevocation{RevocationId: "r", Target: &ownsandv1.SessionRevocation_SessionId{SessionId: id}})
			}
			if tc.closeChannel {
				ch.Close()
			}
			cancel()
			resume <- struct{}{}

			requireEndedAnswer(t, answers, tc.code)
			// A revocation tears the session down after Revoke returns.
			waitFor(t, "released session slots", func() bool {
				dp.mu.Lock()
				defer dp.mu.Unlock()
				return len(dp.pendingSessions)+len(dp.sessions) == 0
			})
			if reason := s.endedBy(); reason != tc.reason {
				t.Fatalf("end reason %v, want %v", reason, tc.reason)
			}
			waitFor(t, "peer connection close", func() bool { return s.pc.ConnectionState() == webrtc.PeerConnectionStateClosed })
			if st := s.pc.ConnectionState(); st != webrtc.PeerConnectionStateClosed {
				t.Fatalf("peer connection state %v, want closed", st)
			}
		})
	}
}

type cancelAfterGatherChannel struct {
	*fakeChannel
	selecting     <-chan struct{}
	cancel        context.CancelFunc
	selectingSeen bool
}

func (c *cancelAfterGatherChannel) Done() <-chan struct{} {
	select {
	case <-c.selecting:
		// The first call evaluates the gathering select. The next call
		// checks channel loss after that select chose gathering completion.
		if c.selectingSeen {
			c.cancel()
		}
		c.selectingSeen = true
	default:
	}
	return c.fakeChannel.Done()
}

func TestOfferContextCanceledAfterGathering(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp := newPlane(w, Timing{})
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	caller, sdp := newCaller(t, DataChannelLabel)
	id := newID(t)
	offer := &ownsandv1.SignalingOffer{SessionId: id, SandboxId: w.sandbox, Sdp: sdp, ExpiresIn: durationpb.New(time.Hour)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	selecting, resume := make(chan struct{}), make(chan struct{})
	close(resume)

	answer := dp.Offer(
		&gatheringOfferContext{Context: ctx, selecting: selecting, resume: resume},
		&cancelAfterGatherChannel{fakeChannel: ch, selecting: selecting, cancel: cancel},
		offer,
	)
	if ctx.Err() != context.Canceled {
		t.Fatal("offer context was not canceled after gathering")
	}
	if answer.GetSessionId() != id || answer.GetSdp() != "" ||
		answer.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT ||
		answer.GetError().GetMessage() != "offer could not be answered: candidate gathering" {
		t.Fatalf("answer code %v, message %q, SDP length %d, session %q; want the canceled gathering error for %q",
			answer.GetError().GetCode(), answer.GetError().GetMessage(), len(answer.GetSdp()), answer.GetSessionId(), id)
	}
	// Reusing the same session ID on the same channel tests that teardown
	// released the slot and that a live offer can still open a data channel.
	caller.accept(dp.Offer(context.Background(), ch, offer))
}

// The gathering select chooses at random among ready cases. The gate holds
// the select until the gathering window has ended, so the completed
// gathering and the timeout are both ready when it runs. A late gathering
// must still return the candidate gathering error and release the session.
func TestOfferGatheringFinishedAfterTimeout(t *testing.T) {
	t.Parallel()
	const (
		gatherTimeout = 250 * time.Millisecond
		gateHold      = gatherTimeout + 100*time.Millisecond
	)
	// Several rounds make a regression likely to show: without the late check,
	// each round picks the completed gathering with probability one half.
	for round := range 8 {
		t.Run(fmt.Sprintf("round-%d", round), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			dp := newPlane(w, Timing{GatherTimeout: gatherTimeout})
			ch := newChannel(1)
			dp.ChannelOpened(ch)
			caller, sdp := newCaller(t, DataChannelLabel)
			id := newID(t)
			offer := &ownsandv1.SignalingOffer{SessionId: id, SandboxId: w.sandbox, Sdp: sdp, ExpiresIn: durationpb.New(time.Hour)}
			selecting, resume := make(chan struct{}), make(chan struct{})
			go func() {
				<-selecting
				time.Sleep(gateHold)
				close(resume)
			}()

			answer := dp.Offer(&gatheringOfferContext{Context: context.Background(), selecting: selecting, resume: resume}, ch, offer)
			if answer.GetSessionId() != id || answer.GetSdp() != "" ||
				answer.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT ||
				answer.GetError().GetMessage() != "offer could not be answered: candidate gathering" {
				t.Fatalf("answer code %v, message %q, SDP length %d, session %q; want the candidate gathering error for %q",
					answer.GetError().GetCode(), answer.GetError().GetMessage(), len(answer.GetSdp()), answer.GetSessionId(), id)
			}
			// Reusing the session ID on the same channel tests that the late
			// answer released the slot.
			caller.accept(dp.Offer(context.Background(), ch, offer))
		})
	}
}

// A gathering that finishes inside its window still returns the SDP.
func TestOfferGatheringFinishedBeforeTimeout(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp := newPlane(w, Timing{GatherTimeout: time.Hour})
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	caller, sdp := newCaller(t, DataChannelLabel)
	id := newID(t)
	offer := &ownsandv1.SignalingOffer{SessionId: id, SandboxId: w.sandbox, Sdp: sdp, ExpiresIn: durationpb.New(time.Hour)}
	answer := dp.Offer(context.Background(), ch, offer)
	if answer.GetError() != nil || answer.GetSdp() == "" {
		t.Fatalf("answer error %v, SDP length %d; want an SDP", answer.GetError(), len(answer.GetSdp()))
	}
	caller.accept(answer)
}

// A channel that closed before the offer started cancels it before it
// gathers.
func TestOfferOnClosedChannel(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp := newPlane(w, Timing{})
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	ch.Close()
	_, sdp := newCaller(t, DataChannelLabel)
	a := dp.Offer(context.Background(), ch, &ownsandv1.SignalingOffer{SessionId: newID(t), SandboxId: w.sandbox, ExpiresIn: durationpb.New(time.Hour), Sdp: sdp})
	if a.GetError() == nil || a.GetSdp() != "" {
		t.Fatalf("answer %v", a)
	}
	requireNoSession(t, dp)
}

// A failed answer leaves no session in the map.
func TestFailedOfferLeavesNoSession(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp := newPlane(w, Timing{})
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	a := dp.Offer(context.Background(), ch, &ownsandv1.SignalingOffer{SessionId: newID(t), SandboxId: w.sandbox, ExpiresIn: durationpb.New(time.Hour), Sdp: "not an sdp"})
	if a.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Fatalf("answer %v", a)
	}
	requireNoSession(t, dp)
}

// setupObservation is a persistent record of the setup of one offer on one
// data plane. It captures the peer connection when the data plane creates it,
// records every ICE gathering state change, and captures the session when
// gathering starts, so a fixture can prove that gathering started, and read
// the end reason of the session, after the expiry cleanup removed the session
// from the live session map. The fixtures use one offer per data plane.
type setupObservation struct {
	dp *DataPlane

	mu        sync.Mutex
	pc        *webrtc.PeerConnection
	sess      *session
	states    []webrtc.ICEGatheringState
	gathering chan struct{}
	once      sync.Once
}

// observeSetup installs the observation on the peer connection constructor of
// dp. Call it before the first offer.
func observeSetup(dp *DataPlane) *setupObservation {
	o := &setupObservation{dp: dp, gathering: make(chan struct{})}
	newPeerConnection := dp.newPeerConnection
	dp.newPeerConnection = func(stun []string) (*webrtc.PeerConnection, error) {
		pc, err := newPeerConnection(stun)
		if err != nil {
			return pc, err
		}
		o.mu.Lock()
		o.pc = pc
		o.mu.Unlock()
		pc.OnICEGatheringStateChange(func(st webrtc.ICEGatheringState) { o.record(pc, st) })
		return pc, err
	}
	return o
}

// record stores a gathering state change of pc. The first Gathering state also
// captures the session of pc: the data plane registers the session before it
// sets the local description that starts the gathering, and keeps it
// registered until the offer ends, so the lookup cannot miss it.
func (o *setupObservation) record(pc *webrtc.PeerConnection, st webrtc.ICEGatheringState) {
	var sess *session
	if st == webrtc.ICEGatheringStateGathering {
		o.dp.mu.Lock()
		for _, s := range o.dp.sessions {
			if s.pc == pc {
				sess = s
			}
		}
		o.dp.mu.Unlock()
	}
	o.mu.Lock()
	o.states = append(o.states, st)
	if sess != nil {
		o.sess = sess
	}
	o.mu.Unlock()
	if st == webrtc.ICEGatheringStateGathering {
		o.once.Do(func() { close(o.gathering) })
	}
}

// expiredDuringSetupError returns nil only if the offer of run returned the
// "session already expired" error answer at its deadline, long before the
// silent STUN server times out the gathering, the agent started to gather
// candidates, and the expiry left no session with an open peer connection and
// ended the session with EXPIRED. The deadline is measured from the delivery
// of the offer to the answer arrival, both stamped by the producer goroutine.
//
// The check reads the recorded observation and never polls the live session
// map, so it gives the same result whether it runs before the expiry, or only
// after the answer is queued and the session is cleaned up.
func (o *setupObservation) expiredDuringSetupError(run *timedOffer, lifetime time.Duration) error {
	var r timedOfferResult
	select {
	case r = <-run.results:
	case <-time.After(lifetime + 3*time.Second):
		return errors.New("offer outlived its lifetime")
	}
	if r.answer.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION || r.answer.GetSdp() != "" {
		return fmt.Errorf("answer %v, want a failed-precondition error answer without an SDP body", r.answer)
	}
	if got := r.elapsed(); got < lifetime-100*time.Millisecond || got > lifetime+1500*time.Millisecond {
		return fmt.Errorf("offer returned %v after its delivery, want about its lifetime %v", got, lifetime)
	}
	// The gathering began long before the deadline. The grace only covers the
	// asynchronous delivery of the state callback.
	select {
	case <-o.gathering:
	case <-time.After(3 * time.Second):
		o.mu.Lock()
		states := slices.Clone(o.states)
		o.mu.Unlock()
		return fmt.Errorf("offer did not start to gather candidates, recorded states %v", states)
	}
	if n := o.dp.sessionCount(); n != 0 {
		return fmt.Errorf("%d sessions in the session map, want 0", n)
	}
	o.mu.Lock()
	s := o.sess
	o.mu.Unlock()
	if s == nil {
		return errors.New("the observation did not capture the session")
	}
	s.mu.Lock()
	reason := s.endReason
	s.mu.Unlock()
	if reason != ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED {
		return fmt.Errorf("end reason %v", reason)
	}
	if st := s.pc.ConnectionState(); st != webrtc.PeerConnectionStateClosed {
		return fmt.Errorf("peer connection state %v", st)
	}
	return nil
}

// requireExpiredDuringSetup fails unless expiredDuringSetupError returns nil.
func requireExpiredDuringSetup(t *testing.T, obs *setupObservation, run *timedOffer, lifetime time.Duration) {
	t.Helper()
	if err := obs.expiredDuringSetupError(run, lifetime); err != nil {
		t.Fatal(err)
	}
}

// offerLifetimeSetters are the two ways that an offer carries its lifetime.
// The absolute expire_time derives from the delivery instant of the offer.
var offerLifetimeSetters = []struct {
	name string
	set  func(lifetime time.Duration) func(o *ownsandv1.SignalingOffer, delivered time.Time)
}{
	{"expires_in", func(lifetime time.Duration) func(*ownsandv1.SignalingOffer, time.Time) {
		return func(o *ownsandv1.SignalingOffer, _ time.Time) { o.ExpiresIn = durationpb.New(lifetime) }
	}},
	{"expire_time", func(lifetime time.Duration) func(*ownsandv1.SignalingOffer, time.Time) {
		return func(o *ownsandv1.SignalingOffer, delivered time.Time) {
			o.ExpireTime = timestamppb.New(delivered.Add(lifetime))
		}
	}},
}

// An offer whose lifetime runs out while the agent gathers candidates gets an
// error answer at its deadline, closes its peer connection and registers no
// live session. The gathering takes the 5 seconds of the silent STUN server.
func TestOfferExpiresDuringGathering(t *testing.T) {
	t.Parallel()
	const lifetime = 2 * time.Second
	w := newWorld(t)
	dp := newGatheringPlane(w, silentSTUN(t))
	obs := observeSetup(dp)
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	run := w.startTimedOffer(t, dp, ch, 0, offerLifetimeSetters[0].set(lifetime))
	requireExpiredDuringSetup(t, obs, run, lifetime)
}

// The absolute expire_time fallback has the same deadline as expires_in.
func TestOfferExpireTimeExpiresDuringGathering(t *testing.T) {
	t.Parallel()
	const lifetime = 2 * time.Second
	w := newWorld(t)
	dp := newGatheringPlane(w, silentSTUN(t))
	obs := observeSetup(dp)
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	run := w.startTimedOffer(t, dp, ch, 0, offerLifetimeSetters[1].set(lifetime))
	requireExpiredDuringSetup(t, obs, run, lifetime)
}

// The expiry fixtures start their clocks at the delivery of the offer, so a
// controlled pause between building the offer and delivering it, as slow
// caller gathering or a busy scheduler causes, cannot change whether a valid
// agent timeout passes. The pause is as long as most of the lifetime: a clock
// that started before it would give the agent an expire_time that is nearly
// over on arrival.
func TestOfferExpiryFixtureIgnoresPreDeliveryDelay(t *testing.T) {
	t.Parallel()
	const (
		lifetime    = 2 * time.Second
		preDelivery = 1500 * time.Millisecond
	)
	for _, tc := range offerLifetimeSetters {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			dp := newGatheringPlane(w, silentSTUN(t))
			obs := observeSetup(dp)
			ch := newChannel(1)
			dp.ChannelOpened(ch)
			run := w.startTimedOffer(t, dp, ch, preDelivery, tc.set(lifetime))
			requireExpiredDuringSetup(t, obs, run, lifetime)
		})
	}
}

// The session lifetime includes the time that the agent needs to answer: with
// an 8 second lifetime and 3 seconds of gathering, the session ends with
// EXPIRED about 8 seconds after the offer arrived, not 8 seconds after the
// answer. Control case: the answered session still carries an exec and its
// data channel until then.
//
// The gathering time is the gap that separates the two readings of the
// lifetime, so it only has to exceed the tolerance of the end-time check
// below. The rest of the lifetime is the budget of the control case, which
// must connect the peer and start the exec after the answer. A STUN server
// that answers after a chosen delay keeps the gathering short and
// deterministic, so that budget is 5 seconds. The earlier fixture used the
// fixed 5 second STUN timeout of pion with a 7 second lifetime, which left
// 2 seconds: a loaded runner that needed longer to connect and start the exec
// saw the session end before the first exec frame.
func TestSessionLifetimeIncludesSetup(t *testing.T) {
	t.Parallel()
	const (
		lifetime  = 8 * time.Second
		gathering = 3 * time.Second
	)
	for _, tc := range offerLifetimeSetters {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			dp := newGatheringPlane(w, delayedSTUN(t, gathering))
			ch := newChannel(1)
			dp.ChannelOpened(ch)
			run := w.startTimedOffer(t, dp, ch, 0, tc.set(lifetime))
			c := run.caller
			var result timedOfferResult
			select {
			case result = <-run.results:
			case <-time.After(lifetime):
				t.Fatal("offer did not answer")
			}
			answer, started := result.answer, result.delivered
			answered := result.elapsed()
			if answered < gathering {
				t.Fatalf("answered after %v; the test needs a gathering that takes %v", answered, gathering)
			}
			c.accept(answer)
			c.send(datapath.MustNewFrame(1, w.sandbox, w.execReq("/bin/sh", "-c", "sleep 30")))
			if f := c.next(); f.GetExecEvent().GetStarted() == nil {
				t.Fatalf("first frame %v", f)
			}
			for {
				f := c.next()
				if f.GetExecEvent().GetKeepalive() != nil {
					continue
				}
				if f.GetSessionEnd().GetReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED || f.GetStreamId() != 1 {
					t.Fatalf("frame %v", f)
				}
				break
			}
			// The lower bound is the scheduler tolerance. The upper bound
			// allows the bounded end-frame flush and scheduler delay, and
			// stays below the end time of a lifetime that would start at the
			// answer: the gathering time plus the lifetime after delivery.
			if got := time.Since(started); got < lifetime-500*time.Millisecond || got > lifetime+gathering-500*time.Millisecond {
				t.Fatalf("session ended %v after the offer (answered after %v), want about %v", got, answered, lifetime)
			}
			c.waitClosed()
		})
	}
}

// gatedDrainChannel reports buffered data until its gate opens, so the
// teardown of a session that owns it waits for the drain.
type gatedDrainChannel struct {
	sessionChannelFixture
	mu       sync.Mutex
	gate     chan struct{}
	polled   chan struct{}
	pollOnce sync.Once
	closedCh chan struct{}
}

func (dc *gatedDrainChannel) BufferedAmount() uint64 {
	dc.pollOnce.Do(func() { close(dc.polled) })
	select {
	case <-dc.gate:
		return 0
	default:
		return 1
	}
}

func (dc *gatedDrainChannel) Send(message []byte) error {
	dc.mu.Lock()
	defer dc.mu.Unlock()
	return dc.sessionChannelFixture.Send(message)
}

func (dc *gatedDrainChannel) Close() error {
	close(dc.closedCh)
	return nil
}

// A revocation stops the session's admission before it returns, but the wait
// for a buffered peer to drain does not hold the caller, which is the
// control receive loop. The transport closes once the drain finishes.
func TestRevokeDoesNotWaitForPeerDrain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dp := newPlane(w, Timing{})
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dc := &gatedDrainChannel{gate: make(chan struct{}), polled: make(chan struct{}), closedCh: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(dc.gate) }) }
	t.Cleanup(release)
	s := &session{
		d: dp, id: "revoked-session", dc: dc, pc: pc, sandboxID: w.sandbox,
		ctx: ctx, cancel: cancel, stop: make(chan struct{}),
		streams: map[uint64]context.CancelFunc{1: func() {}},
	}
	dp.mu.Lock()
	dp.sessions[s.id] = s
	dp.mu.Unlock()

	done := make(chan struct{})
	go func() {
		dp.Revoke(newChannel(1), &ownsandv1.SessionRevocation{RevocationId: "r", Target: &ownsandv1.SessionRevocation_SessionId{SessionId: s.id}})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("revocation waited for the peer drain")
	}
	select {
	case <-s.stop:
	default:
		t.Fatal("the session still accepted operations after the revocation returned")
	}
	select {
	case <-dc.polled:
	case <-time.After(5 * time.Second):
		t.Fatal("teardown did not reach the drain wait")
	}
	select {
	case <-dc.closedCh:
		t.Fatal("transport closed before the drain finished")
	default:
	}

	release()
	select {
	case <-dc.closedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("transport did not close after the drain")
	}
	waitFor(t, "session removal", func() bool {
		dp.mu.Lock()
		defer dp.mu.Unlock()
		return dp.sessions[s.id] == nil
	})
	dc.mu.Lock()
	n := len(dc.messages)
	dc.mu.Unlock()
	if n == 0 {
		t.Fatal("no session-end notice was sent")
	}
}
