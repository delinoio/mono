// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/pion/webrtc/v4"
)

type sessionTransitionLogHandler struct {
	slog.Handler
	handle func(slog.Record)
}

func (h sessionTransitionLogHandler) Handle(_ context.Context, record slog.Record) error {
	h.handle(record)
	return nil
}

// cancelOnSixthSessionError cancels from the synchronous log in
// handleSessionError, after the receive path has returned the peer error.
func cancelOnSixthSessionError(c *Client, message string, cancel context.CancelFunc) {
	var failures int
	c.logger = slog.New(sessionTransitionLogHandler{
		Handler: slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}),
		handle: func(record slog.Record) {
			if record.Message == message {
				failures++
				if failures == 6 {
					cancel()
				}
			}
		},
	})
}

func TestReentrantSessionTransitionLog(t *testing.T) {
	t.Parallel()

	const (
		sandboxID = "01900000-0000-7000-8000-000000000001"
		sessionID = "synthetic-peer-session"
		fallback  = "ownsand data path falls back to the relay after a session failure"
		idleFail  = "ownsand data path session failed while idle"
		idleEnd   = "ownsand data path session ended while idle"
	)
	failed := &errP2PFailed{cause: errors.New("synthetic channel failure")}
	for _, tc := range []struct {
		name      string
		forced    Transport
		active    bool
		endErr    error
		transport ownsandv1.DataPathTransport
		messages  []string
	}{
		{"active failure", TransportAuto, true, failed, relayTransport, []string{fallback}},
		{"idle failure", TransportAuto, false, failed, relayTransport, []string{idleFail, fallback}},
		{"idle routine end", TransportAuto, false, &errSessionRetired{}, p2pTransport, []string{idleEnd}},
		{"forced peer idle failure", TransportPeerToPeer, false, failed, p2pTransport, []string{idleFail}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s *Sandbox
			var messages []string
			logger := slog.New(sessionTransitionLogHandler{
				Handler: slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}),
				handle: func(record slog.Record) {
					messages = append(messages, record.Message)
					// Report a locked callback without hanging the test in Transport.
					if !s.dp.mu.TryLock() {
						t.Errorf("data path mutex held during %q", record.Message)
						return
					}
					s.dp.mu.Unlock()
					transport := s.Transport()
					if transport != tc.transport {
						t.Errorf("transport during %q = %v, want %v", record.Message, transport, tc.transport)
					}

					var attrs []slog.Attr
					record.Attrs(func(attr slog.Attr) bool {
						attrs = append(attrs, attr)
						return true
					})
					want := []slog.Attr{slog.String("sandbox_id", sandboxID)}
					if record.Message != fallback {
						want = append(want, slog.String("session_id", sessionID))
					}
					if !slices.EqualFunc(attrs, want, slog.Attr.Equal) {
						t.Errorf("attributes for %q = %v, want %v", record.Message, attrs, want)
					}
					t.Logf("%s: transport=%v, attributes=%v", record.Message, transport, attrs)
				},
			})
			c, err := New(Options{
				BaseURL: "http://127.0.0.1:1", APIKey: "synthetic-api-key", OrganizationID: "synthetic-org",
				Transport: tc.forced, Logger: logger,
			})
			if err != nil {
				t.Fatal(err)
			}
			s, err = c.Sandbox("", sandboxID)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })

			sess := &p2pSession{sessionID: sessionID, done: make(chan struct{})}
			sess.endOnce.Do(func() {
				sess.endErr = tc.endErr
				close(sess.done)
			})
			s.dp.sess = sess
			s.dp.inUse = p2pTransport

			if tc.active && !s.dp.handleSessionError(sess, tc.endErr) {
				t.Fatal("active failure did not end the session")
			}
			wantRelay := tc.transport == relayTransport
			for range 2 {
				if got, relay, err := s.dp.lookup(); got != nil || relay != wantRelay || err != nil {
					t.Fatalf("lookup = (%p, %v, %v), want (nil, %v, nil)", got, relay, err, wantRelay)
				}
			}
			if !slices.Equal(messages, tc.messages) {
				t.Errorf("messages = %q, want %q", messages, tc.messages)
			}
		})
	}
}

// idleEnd ends the installed session while no operation uses it, the way the
// peer, the network or the agent does.
type idleEnd struct {
	name string
	// failure reports whether the end is a channel failure (true) or a
	// routine end (false).
	failure bool
	end     func(t *testing.T, cp *fakeCP, sess *p2pSession)
}

var idleFailures = []idleEnd{
	{"channel closed without a session-end frame", true, func(t *testing.T, cp *fakeCP, _ *p2pSession) {
		cp.mu.Lock()
		pc := cp.answerers[0]
		cp.mu.Unlock()
		if err := pc.Close(); err != nil {
			t.Fatalf("close the agent peer connection: %v", err)
		}
	}},
	{"peer connection failure", true, func(_ *testing.T, _ *fakeCP, sess *p2pSession) {
		// Drive the production connection-state callback, not sess.end.
		sess.onConnectionState(webrtc.PeerConnectionStateFailed)
	}},
	{"invalid byte stream", true, func(_ *testing.T, _ *fakeCP, sess *p2pSession) {
		// A length varint that never ends is a malformed stream.
		sess.onMessage(webrtc.DataChannelMessage{IsString: false, Data: bytes.Repeat([]byte{0xff}, 32)})
	}},
}

var idleRoutineEnds = []idleEnd{
	{"valid session-end frame", false, func(_ *testing.T, _ *fakeCP, sess *p2pSession) {
		sess.dispatch(datapath.MustNewFrame(1, "", &ownsandv1.SessionEnd{Reason: ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED}))
	}},
	{"retirement", false, func(_ *testing.T, _ *fakeCP, sess *p2pSession) {
		sess.end(&errSessionRetired{})
	}},
	{"stream-free idle notice", false, func(_ *testing.T, _ *fakeCP, sess *p2pSession) {
		sess.dispatch(datapath.MustNewFrame(1, "", &ownsandv1.SessionEnd{Reason: ownsandv1.SessionEndReason_SESSION_END_REASON_IDLE}))
	}},
}

// openIdleSession runs one operation, which opens the peer-to-peer session,
// and returns that session, idle.
func openIdleSession(t *testing.T, cp *fakeCP, s *Sandbox) *p2pSession {
	t.Helper()
	if _, err := execOnce(t, s); err != nil {
		t.Fatalf("first exec: %v", err)
	}
	sess := s.installedSession()
	if sess == nil {
		t.Fatal("no session is installed after the first exec")
	}
	if cp.iceCallCount() != 1 || cp.openSessionCount() != 1 {
		t.Fatalf("setup calls after the first exec: ice %d, open %d, want 1 and 1", cp.iceCallCount(), cp.openSessionCount())
	}
	return sess
}

func endIdle(t *testing.T, cp *fakeCP, sess *p2pSession, e idleEnd) {
	t.Helper()
	e.end(t, cp, sess)
	select {
	case <-sess.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the session did not end")
	}
}

// TestIdleSessionFailureMovesAutomaticHandleToRelay checks that a session
// that fails while no operation uses it moves an automatic handle to the
// relay: the next and every later operation use the relay without another
// GetIceServers or OpenSession call.
func TestIdleSessionFailureMovesAutomaticHandleToRelay(t *testing.T) {
	t.Parallel()
	for _, tc := range idleFailures {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, TransportAuto))
			sess := openIdleSession(t, cp, s)
			endIdle(t, cp, sess, tc)

			for i := range 3 {
				res, err := execOnce(t, s)
				if err != nil || res == nil {
					t.Fatalf("exec %d after the idle failure: %v", i+1, err)
				}
				if got := s.Transport(); got != relayTransport {
					t.Fatalf("transport %v after exec %d, want relay", got, i+1)
				}
			}
			if cp.iceCallCount() != 1 || cp.openSessionCount() != 1 {
				t.Fatalf("setup calls after the idle failure: ice %d, open %d, want 1 and 1", cp.iceCallCount(), cp.openSessionCount())
			}
			if n := cp.relayCount("Exec"); n != 3 {
				t.Fatalf("%d relay Exec calls, want 3", n)
			}
			if !s.usesRelay() {
				t.Fatal("the handle did not move to the relay")
			}
			if s.installedSession() != nil {
				t.Fatal("the failed session is still installed")
			}
		})
	}
}

// TestIdleRoutineSessionEndKeepsDirectSetupAvailable checks that a valid
// session-end frame or a retirement of an idle session is not a failure: the
// next operation opens a new session on the same transport and uses no relay.
func TestIdleRoutineSessionEndKeepsDirectSetupAvailable(t *testing.T) {
	t.Parallel()
	for _, tc := range idleRoutineEnds {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, TransportAuto))
			sess := openIdleSession(t, cp, s)
			endIdle(t, cp, sess, tc)
			if ice, open, auth := cp.iceCallCount(), cp.openSessionCount(), len(cp.authRequests()); ice != 1 || open != 1 || auth != 0 {
				t.Fatalf("routine session end started setup before the next operation: ice %d, open %d, relay authorizations %d, want 1, 1 and 0", ice, open, auth)
			}

			if _, err := execOnce(t, s); err != nil {
				t.Fatalf("exec after the idle end: %v", err)
			}
			if cp.iceCallCount() != 2 || cp.openSessionCount() != 2 {
				t.Fatalf("setup calls: ice %d, open %d, want 2 and 2 (a new session)", cp.iceCallCount(), cp.openSessionCount())
			}
			if s.usesRelay() || s.Transport() != p2pTransport {
				t.Fatalf("the handle left peer-to-peer (transport %v)", s.Transport())
			}
			if n := len(cp.authRequests()) + cp.relayCount("Exec"); n != 0 {
				t.Fatalf("%d relay requests after a routine session end, want 0", n)
			}
			if got := s.installedSession(); got == nil || got == sess {
				t.Fatal("no new session is installed")
			}
		})
	}
}

// TestIdleSessionFailureOnForcedPeerToPeerReopens checks that a forced
// peer-to-peer handle never moves to the relay: after an idle failure the
// next operation opens a new session.
func TestIdleSessionFailureOnForcedPeerToPeerReopens(t *testing.T) {
	t.Parallel()
	for _, tc := range idleFailures {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))
			sess := openIdleSession(t, cp, s)
			endIdle(t, cp, sess, tc)

			if _, err := execOnce(t, s); err != nil {
				t.Fatalf("exec after the idle failure: %v", err)
			}
			if cp.iceCallCount() != 2 || cp.openSessionCount() != 2 {
				t.Fatalf("setup calls: ice %d, open %d, want 2 and 2", cp.iceCallCount(), cp.openSessionCount())
			}
			if s.usesRelay() || s.Transport() != p2pTransport {
				t.Fatalf("the forced handle left peer-to-peer (transport %v)", s.Transport())
			}
			if n := len(cp.authRequests()) + cp.relayCount("Exec"); n != 0 {
				t.Fatalf("%d relay requests on a forced peer-to-peer handle, want 0", n)
			}
		})
	}
}

// TestConcurrentOperationsAfterIdleFailureUseRelay checks that operations that
// start together after an idle failure all use the relay and none of them
// sets up a session.
func TestConcurrentOperationsAfterIdleFailureUseRelay(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportAuto))
	sess := openIdleSession(t, cp, s)
	endIdle(t, cp, sess, idleFailures[1])

	const n = 4
	var wg sync.WaitGroup
	errs := make([]error, n)
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = execOnce(t, s)
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent exec %d: %v", i, err)
		}
	}
	if cp.iceCallCount() != 1 || cp.openSessionCount() != 1 {
		t.Fatalf("setup calls: ice %d, open %d, want 1 and 1", cp.iceCallCount(), cp.openSessionCount())
	}
	if got := cp.relayCount("Exec"); got != n {
		t.Fatalf("%d relay Exec calls, want %d", got, n)
	}
}

// TestOldSessionFailureDoesNotChangeTheRouteOfItsReplacement checks that the
// terminal cause of a session that is no longer installed does not move the
// handle to the relay or forget the session that replaced it.
func TestOldSessionFailureDoesNotChangeTheRouteOfItsReplacement(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportAuto))
	old := openIdleSession(t, cp, s)
	endIdle(t, cp, old, idleRoutineEnds[1])
	if _, err := execOnce(t, s); err != nil {
		t.Fatalf("exec on the replacement: %v", err)
	}
	replacement := s.installedSession()
	if replacement == nil || replacement == old {
		t.Fatal("no replacement session is installed")
	}

	// An operation of the old session reports a failure late.
	s.dp.handleSessionError(old, &errP2PFailed{cause: errors.New("late failure of the old session")})

	if s.usesRelay() || s.Transport() != p2pTransport {
		t.Fatalf("a late failure of the old session moved the handle (transport %v)", s.Transport())
	}
	if s.installedSession() != replacement {
		t.Fatal("a late failure of the old session removed its replacement")
	}
	if _, err := execOnce(t, s); err != nil {
		t.Fatalf("exec after the late failure: %v", err)
	}
	if cp.iceCallCount() != 2 || cp.openSessionCount() != 2 {
		t.Fatalf("setup calls: ice %d, open %d, want 2 and 2", cp.iceCallCount(), cp.openSessionCount())
	}
}

// TestCloseAfterIdleFailureStillBlocksSetup checks that a closed handle
// rejects every operation with errHandleClosed after an idle failure, on the
// automatic and the forced transport, and calls nothing.
func TestCloseAfterIdleFailureStillBlocksSetup(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportAuto, TransportPeerToPeer} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, tr))
			sess := openIdleSession(t, cp, s)
			endIdle(t, cp, sess, idleFailures[1])
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}}); err != errHandleClosed {
				t.Fatalf("exec after the close: %v, want errHandleClosed", err)
			}
			if cp.iceCallCount() != 1 || cp.openSessionCount() != 1 {
				t.Fatalf("setup calls: ice %d, open %d, want 1 and 1", cp.iceCallCount(), cp.openSessionCount())
			}
			if n := len(cp.authRequests()) + cp.relayCount("Exec"); n != 0 {
				t.Fatalf("%d relay requests after the close, want 0", n)
			}
		})
	}
}

// TestSessionEndFrameSurvivesTheAgentClose checks that a session-end frame
// that the SDK received before the agent closed the connection still ends the
// session as a session end, even when the SDK has not dispatched it yet.
func TestSessionEndFrameSurvivesTheAgentClose(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportAuto))
	sess := openIdleSession(t, cp, s)
	cp.mu.Lock()
	agent := cp.agentSessions[0]
	cp.mu.Unlock()

	// The receive handler takes this lock before it dispatches a frame, so
	// the frame stays undispatched while the agent closes.
	sess.mu.Lock()
	unlock := sync.OnceFunc(sess.mu.Unlock)
	defer unlock()
	agent.endSession(datapath.MustNewFrame(1, agent.sandboxID, &ownsandv1.SessionEnd{Reason: ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED}))
	select {
	case <-sess.done:
		t.Fatalf("session ended before the frame was dispatched: %v", sess.endErr)
	case <-time.After(500 * time.Millisecond):
	}
	unlock()

	select {
	case <-sess.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the session did not end")
	}
	var ended *errSessionEnded
	if !errors.As(sess.endErr, &ended) {
		t.Fatalf("end error %T %v, want *errSessionEnded", sess.endErr, sess.endErr)
	}
}

// TestConnectionStateCallbackClassifiesPeerConnectionStates checks that the
// peer connection callback ends a session with a channel failure only for the
// Failed and Closed states.
func TestConnectionStateCallbackClassifiesPeerConnectionStates(t *testing.T) {
	t.Parallel()
	for _, st := range []webrtc.PeerConnectionState{
		webrtc.PeerConnectionStateNew,
		webrtc.PeerConnectionStateConnecting,
		webrtc.PeerConnectionStateConnected,
		webrtc.PeerConnectionStateDisconnected,
	} {
		t.Run("keeps running on "+st.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, TransportAuto))
			sess := openIdleSession(t, cp, s)
			sess.onConnectionState(st)
			if sess.isDone() {
				t.Fatalf("state %s ended the session", st)
			}
		})
	}
	for _, st := range []webrtc.PeerConnectionState{
		webrtc.PeerConnectionStateFailed,
		webrtc.PeerConnectionStateClosed,
	} {
		t.Run("fails on "+st.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, TransportAuto))
			sess := openIdleSession(t, cp, s)
			sess.onConnectionState(st)
			select {
			case <-sess.done:
			case <-time.After(10 * time.Second):
				t.Fatalf("state %s did not end the session", st)
			}
			var failed *errP2PFailed
			if !errors.As(sess.endErr, &failed) {
				t.Fatalf("end error %T %v, want *errP2PFailed", sess.endErr, sess.endErr)
			}
			if want := "peer connection " + st.String(); !strings.Contains(sess.endErr.Error(), want) {
				t.Fatalf("end error %q does not mention %q", sess.endErr, want)
			}
		})
	}
}
