// SPDX-License-Identifier: FSL-1.1-ALv2

package testcp

import (
	"context"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

func TestSendRejectsClosedChannel(t *testing.T) {
	env := &ownsandv1.AgentEnvelope{}
	var accepted, sendBuffered, sendOnBuffered int
	for range 100 {
		ch := &Channel{out: make(chan *ownsandv1.AgentEnvelope, 2), done: make(chan struct{})}
		s := &Server{channel: ch}
		ch.Close()

		if s.Send(env) {
			accepted++
		}
		queued := len(ch.out)
		sendBuffered += queued
		s.sendOn(ch, env)
		sendOnBuffered += len(ch.out) - queued
	}
	if accepted != 0 || sendBuffered != 0 {
		t.Errorf("Send accepted %d sends and queued %d envelopes after close", accepted, sendBuffered)
	}
	if sendOnBuffered != 0 {
		t.Errorf("sendOn queued %d envelopes after close", sendOnBuffered)
	}
}

func TestSendWithOpenOrMissingChannel(t *testing.T) {
	s := &Server{}
	env := &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_HeartbeatAck{
		HeartbeatAck: &ownsandv1.HeartbeatAck{Sequence: 42},
	}}
	if s.Send(env) {
		t.Fatal("Send accepted an envelope without a current channel")
	}

	ch := &Channel{out: make(chan *ownsandv1.AgentEnvelope, 1), done: make(chan struct{})}
	s.channel = ch
	if !s.Send(env) {
		t.Fatal("Send rejected an envelope on an open channel")
	}
	if len(ch.out) != 1 || <-ch.out != env {
		t.Fatal("Send did not queue the supplied envelope")
	}
	s.sendOn(ch, env)
	if len(ch.out) != 1 || <-ch.out != env {
		t.Fatal("sendOn did not queue the supplied envelope")
	}
}

func TestSendWakesOnCloseWithFullQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := &Channel{out: make(chan *ownsandv1.AgentEnvelope, 1), done: make(chan struct{})}
		s := &Server{channel: ch}
		defer ch.Close()
		original := &ownsandv1.AgentEnvelope{}
		ch.out <- original
		result := make(chan bool, 1)
		go func() { result <- s.Send(&ownsandv1.AgentEnvelope{}) }()

		synctest.Wait()
		select {
		case got := <-result:
			t.Fatalf("Send returned %t before the full channel closed", got)
		default:
		}

		ch.Close()
		synctest.Wait()
		select {
		case got := <-result:
			if got {
				t.Fatal("Send accepted an envelope after the full channel closed")
			}
		default:
			t.Fatal("Send remained blocked after the full channel closed")
		}
		if len(ch.out) != 1 || <-ch.out != original {
			t.Fatal("the full queue did not retain its original envelope")
		}
	})
}

func TestChannelCloseReleasesStalledResponse(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	gate := gatedResponseWriter{
		blocked:  make(chan struct{}),
		released: make(chan struct{}),
		done:     make(chan struct{}),
		ctx:      ctx,
	}
	handlerDone := make(chan struct{})
	s := newServer(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == ownsandv1connect.AgentServiceChannelProcedure &&
				r.Header.Get("Authorization") == "Bearer stalled" {
				defer close(handlerDone)
				gate.ResponseWriter = w
				w = &gate
			}
			next.ServeHTTP(w, r)
		})
	})
	s.mu.Lock()
	s.sessions["stalled"] = "device"
	s.sessions["normal"] = "device"
	s.mu.Unlock()

	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{Protocols: protocols}
	t.Cleanup(transport.CloseIdleConnections)
	client := ownsandv1connect.NewAgentServiceClient(&http.Client{Transport: transport}, s.URL)
	connections := make(chan net.Conn, 2)
	clientCtx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { connections <- info.Conn },
	})
	heartbeat := &ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{
		Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: 42}},
	}}
	open := func(credential string) *connect.BidiStreamForClient[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse] {
		t.Helper()
		stream := client.Channel(clientCtx)
		stream.RequestHeader().Set("Authorization", "Bearer "+credential)
		t.Cleanup(func() {
			_ = stream.CloseRequest()
			_ = stream.CloseResponse()
		})
		if err := stream.Send(heartbeat); err != nil {
			t.Fatalf("send heartbeat on %s stream: %v", credential, err)
		}
		return stream
	}

	stalled := open("stalled")
	select {
	case <-gate.blocked:
	case <-ctx.Done():
		t.Fatal("heartbeat response did not reach the write gate")
	}
	firstConn := <-connections

	s.Current().Close()
	select {
	case <-handlerDone:
	case <-ctx.Done():
		t.Fatal("handler did not return after closing the stalled channel")
	}
	select {
	case <-gate.released:
	default:
		t.Fatal("handler returned without releasing the stalled writer")
	}
	select {
	case <-gate.done:
	default:
		t.Fatal("handler returned before the gated write finished")
	}
	if _, err := stalled.Receive(); err == nil || ctx.Err() != nil {
		t.Fatalf("stalled stream did not end while its client context was live: receive error = %v, context error = %v", err, ctx.Err())
	}
	t.Log("closing the stalled channel released the heartbeat write and let the handler return")

	normal := open("normal")
	reply, err := normal.Receive()
	if err != nil {
		t.Fatalf("receive normal heartbeat acknowledgment: %v", err)
	}
	if ack := reply.GetEnvelope().GetHeartbeatAck(); ack == nil || ack.GetSequence() != 42 {
		t.Fatalf("unexpected heartbeat acknowledgment: %v", ack)
	}
	if secondConn := <-connections; secondConn != firstConn {
		t.Fatal("closing the stalled channel closed the underlying HTTP/2 connection")
	}
	s.Current().Close()
	if _, err := normal.Receive(); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("normal channel close: got %v, want unavailable", err)
	}
	t.Log("the same HTTP/2 connection delivered a normal heartbeat acknowledgment and close status")
}

type gatedResponseWriter struct {
	http.ResponseWriter
	blocked, released, done chan struct{}
	ctx                     context.Context
}

func (w *gatedResponseWriter) Write(p []byte) (int, error) {
	select {
	case <-w.blocked:
		return w.ResponseWriter.Write(p)
	default:
		close(w.blocked)
	}
	defer close(w.done)
	select {
	case <-w.released:
		return 0, os.ErrDeadlineExceeded
	case <-w.ctx.Done():
		return 0, w.ctx.Err()
	}
}

func (w *gatedResponseWriter) Flush() {
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *gatedResponseWriter) SetWriteDeadline(deadline time.Time) error {
	if err := http.NewResponseController(w.ResponseWriter).SetWriteDeadline(deadline); err != nil {
		return err
	}
	close(w.released)
	return nil
}

// appendWithoutSignal records env at the given time without waking waiters. It
// reproduces the interleaving in which a waiter resumes through its timer
// although a matching envelope was recorded since its last scan.
func appendWithoutSignal(s *Server, env *ownsandv1.AgentEnvelope, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.received = append(s.received, env)
	s.receivedAt = append(s.receivedAt, at)
}

// appendAndSignal records env at the given time and wakes waiters like record
// does. It reproduces a notification that wakes a waiter with an envelope whose
// receipt time lies after the cutoff of that waiter.
func appendAndSignal(s *Server, env *ownsandv1.AgentEnvelope, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.received = append(s.received, env)
	s.receivedAt = append(s.receivedAt, at)
	close(s.notify)
	s.notify = make(chan struct{})
}

func commandResultMatcher(id string) func(*ownsandv1.AgentEnvelope) bool {
	return func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommandResult().GetCommandId() == id }
}

func commandResultEnvelope(id string) *ownsandv1.AgentEnvelope {
	return &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{
		CommandResult: &ownsandv1.AgentCommandResult{CommandId: id},
	}}
}

func TestWaitForRescansAtDeadline(t *testing.T) {
	const timeout = 10 * time.Second
	tests := []struct {
		name      string
		offset    time.Duration // recorded time relative to the cutoff
		record    bool
		wantFound bool
	}{
		{name: "recorded before the cutoff", offset: -time.Nanosecond, record: true, wantFound: true},
		{name: "recorded at the cutoff", offset: 0, record: true, wantFound: true},
		{name: "recorded after the cutoff", offset: time.Nanosecond, record: true, wantFound: false},
		{name: "absent", record: false, wantFound: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &Server{notify: make(chan struct{})}
				cutoff := time.Now().Add(timeout)
				// An earlier envelope that does not match keeps the original index meaningful.
				s.record(nil, commandResultEnvelope("other"))
				type result struct {
					env *ownsandv1.AgentEnvelope
					idx int
				}
				done := make(chan result, 1)
				go func() {
					env, idx := s.WaitFor(timeout, 0, commandResultMatcher("want"))
					done <- result{env, idx}
				}()
				synctest.Wait()
				if tc.record {
					appendWithoutSignal(s, commandResultEnvelope("want"), cutoff.Add(tc.offset))
				}
				time.Sleep(timeout)
				synctest.Wait()
				select {
				case got := <-done:
					if tc.wantFound {
						if got.env == nil || got.idx != 1 || got.env.GetCommandResult().GetCommandId() != "want" {
							t.Fatalf("WaitFor = (%v, %d), want the recorded envelope at index 1", got.env, got.idx)
						}
					} else if got.env != nil || got.idx != -1 {
						t.Fatalf("WaitFor = (%v, %d), want a timeout", got.env, got.idx)
					}
				default:
					t.Fatal("WaitFor did not return at its timeout")
				}
			})
		})
	}
}

func TestWaitForAppliesCutoffWhenNotificationWakesWaiter(t *testing.T) {
	const timeout = 10 * time.Second
	tests := []struct {
		name      string
		offset    time.Duration // recorded time relative to the cutoff
		wantFound bool
	}{
		{name: "recorded before the cutoff", offset: -time.Nanosecond, wantFound: true},
		{name: "recorded at the cutoff", offset: 0, wantFound: true},
		{name: "recorded after the cutoff", offset: time.Nanosecond, wantFound: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &Server{notify: make(chan struct{})}
				cutoff := time.Now().Add(timeout)
				// An earlier envelope that does not match keeps the original index meaningful.
				s.record(nil, commandResultEnvelope("other"))
				type result struct {
					env *ownsandv1.AgentEnvelope
					idx int
				}
				done := make(chan result, 1)
				go func() {
					env, idx := s.WaitFor(timeout, 0, commandResultMatcher("want"))
					done <- result{env, idx}
				}()
				synctest.Wait()
				// The notification wakes the waiter before its timer fires, while the
				// receipt time of the envelope may lie after the cutoff.
				appendAndSignal(s, commandResultEnvelope("want"), cutoff.Add(tc.offset))
				synctest.Wait()
				if tc.wantFound {
					select {
					case got := <-done:
						if got.env == nil || got.idx != 1 || got.env.GetCommandResult().GetCommandId() != "want" {
							t.Fatalf("WaitFor = (%v, %d), want the recorded envelope at index 1", got.env, got.idx)
						}
					default:
						t.Fatal("WaitFor did not return the envelope recorded within the timeout")
					}
					return
				}
				select {
				case got := <-done:
					t.Fatalf("WaitFor = (%v, %d) before its timeout, want it to keep waiting", got.env, got.idx)
				default:
				}
				time.Sleep(timeout)
				synctest.Wait()
				select {
				case got := <-done:
					if got.env != nil || got.idx != -1 {
						t.Fatalf("WaitFor = (%v, %d), want a timeout", got.env, got.idx)
					}
				default:
					t.Fatal("WaitFor did not return at its timeout")
				}
			})
		})
	}
}

func TestWaitForReturnsMatchRecordedWhileWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Server{notify: make(chan struct{})}
		done := make(chan *ownsandv1.AgentCommandResult, 1)
		go func() { done <- s.CommandResult(time.Minute, "want") }()
		synctest.Wait()
		s.record(nil, commandResultEnvelope("want"))
		synctest.Wait()
		select {
		case got := <-done:
			if got.GetCommandId() != "want" {
				t.Fatalf("CommandResult = %v, want command id want", got)
			}
		default:
			t.Fatal("CommandResult did not return after the result was recorded")
		}
	})
}

func TestCommandResultTimesOutWithoutResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Server{notify: make(chan struct{})}
		if got := s.CommandResult(time.Second, "missing"); got != nil {
			t.Fatalf("CommandResult = %v, want nil", got)
		}
	})
}

func TestConsumedEnrollDeviceID(t *testing.T) {
	s := &Server{}
	if got := s.ConsumedEnrollDeviceID(); got != "" {
		t.Fatalf("ConsumedEnrollDeviceID before enrollment = %q, want empty", got)
	}
	s.consumedDev = "dev-1"
	if got := s.ConsumedEnrollDeviceID(); got != "dev-1" {
		t.Fatalf("ConsumedEnrollDeviceID = %q, want dev-1", got)
	}
}
