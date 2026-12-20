// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

type relayStall int

const (
	noRelayStall relayStall = iota
	stallRelayWrite
	stallRelayFlush
	stallRelayFinalStatus
)

// relayDeadlineWriter holds the configured write or flush until the real
// HTTP/2 transport closes that response, or the test releases it.
type relayDeadlineWriter struct {
	http.ResponseWriter
	ctx     context.Context
	stall   relayStall
	entered chan<- struct{}
	release <-chan struct{}
	onArm   func(time.Time)
	blocked bool
}

func (w *relayDeadlineWriter) SetWriteDeadline(deadline time.Time) error {
	err := http.NewResponseController(w.ResponseWriter).SetWriteDeadline(deadline)
	if err == nil && !deadline.IsZero() {
		w.onArm(deadline)
	}
	return err
}

func (w *relayDeadlineWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *relayDeadlineWriter) hold() error {
	w.blocked = true
	close(w.entered)
	select {
	case <-w.release:
		return nil
	case <-w.ctx.Done():
		return w.ctx.Err()
	}
}

func (w *relayDeadlineWriter) Write(p []byte) (int, error) {
	// Connect writes the five-byte envelope prefix separately from its body.
	// Bit 1 marks the end-of-stream message, which carries the RPC status.
	finalStatus := len(p) == 5 && p[0]&0x02 != 0
	if !w.blocked && (w.stall == stallRelayWrite || (w.stall == stallRelayFinalStatus && finalStatus)) {
		if err := w.hold(); err != nil {
			return 0, err
		}
	}
	return w.ResponseWriter.Write(p)
}

func (w *relayDeadlineWriter) Flush() {
	if !w.blocked && w.stall == stallRelayFlush {
		if err := w.hold(); err != nil {
			return
		}
	}
	w.ResponseWriter.(http.Flusher).Flush()
}

func relayRequestWithGrant[T any](token, grantID string, message *T) *connect.Request[T] {
	r := connect.NewRequest(message)
	r.Header().Set("Authorization", "Bearer "+token)
	r.Header().Set(api.RelayGrantHeader, grantID)
	return r
}

// rpcElapsed returns how long after the stream allocation the primary RPC
// completed, from the timestamp that the RPC goroutine recorded when run
// returned, not from the time at which the test reads the result.
func rpcElapsed(result acceptanceResult, allocated time.Time) time.Duration {
	return result.completedAt.Sub(allocated)
}

// beforeHardDeadline reports whether an RPC that completed elapsed after the
// allocation finished before the hard response-write deadline.
func beforeHardDeadline(elapsed, hard time.Duration) bool { return elapsed < hard }

// resetAfterHardDeadline reports whether a transport error at elapsed after the
// allocation falls from the hard deadline up to the 2 s scheduling allowance.
func resetAfterHardDeadline(elapsed, hard time.Duration) bool {
	return elapsed >= hard && elapsed <= hard+2*time.Second
}

// TestRelayResponseDeadlineTimingUsesCompletion checks the timing verdicts with
// synthetic timestamps that a late read of the result cannot change.
func TestRelayResponseDeadlineTimingUsesCompletion(t *testing.T) {
	t.Parallel()
	const hard = 1800 * time.Millisecond
	allocated := time.Unix(1_000, 0)
	at := func(offset time.Duration) acceptanceResult {
		return acceptanceResult{completedAt: allocated.Add(offset)}
	}
	// The test goroutine reads each result at 1,900 ms, after the hard
	// deadline. The verdicts must not depend on that read time.
	for _, tc := range []struct {
		name       string
		completed  time.Duration
		wantBefore bool
		wantReset  bool
	}{
		{name: "cancellation before the deadline", completed: 900 * time.Millisecond, wantBefore: true},
		{name: "reset before the deadline", completed: 1700 * time.Millisecond, wantBefore: true},
		{name: "completion at the deadline", completed: hard, wantReset: true},
		{name: "reset at the upper bound", completed: hard + 2*time.Second, wantReset: true},
		{name: "reset after the upper bound", completed: hard + 2*time.Second + time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			elapsed := rpcElapsed(at(tc.completed), allocated)
			if elapsed != tc.completed {
				t.Fatalf("elapsed = %v, want %v", elapsed, tc.completed)
			}
			if got := beforeHardDeadline(elapsed, hard); got != tc.wantBefore {
				t.Errorf("beforeHardDeadline(%v) = %v, want %v", elapsed, got, tc.wantBefore)
			}
			if got := resetAfterHardDeadline(elapsed, hard); got != tc.wantReset {
				t.Errorf("resetAfterHardDeadline(%v) = %v, want %v", elapsed, got, tc.wantReset)
			}
		})
	}
}

func TestRelayResponseWriteDeadline(t *testing.T) {
	t.Parallel()
	const (
		rotation = 450 * time.Millisecond
		hard     = 1800 * time.Millisecond
	)
	env := testenv.New(t, func(o *app.Options) {
		o.RelayTiming.Rotation = rotation
		o.RelayTiming.ResponseWriteDeadline = hard
		o.RelayTiming.Keepalive = 80 * time.Millisecond
	})
	org, agent, sandboxID := runningSandbox(t, env)
	peer := agent.ConnectRelay(nil)
	peer.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
	token := testenv.UserToken(org.Owner)

	for _, tc := range []struct {
		name        string
		stall       relayStall
		wantReset   bool
		terminal    bool
		callerClose bool
		rpcTimeout  bool
	}{
		{name: "write", stall: stallRelayWrite, wantReset: true},
		{name: "flush", stall: stallRelayFlush, wantReset: true},
		{name: "final status", stall: stallRelayFinalStatus, wantReset: true},
		{name: "rotation"},
		{name: "terminal event", terminal: true},
		{name: "caller cancellation", stall: stallRelayWrite, callerClose: true},
		{name: "earlier request deadline", stall: stallRelayWrite, rpcTimeout: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := newExec(org.ID, sandboxID)
			grant, err := authorizeExec(t, org.OwnerClient, req)
			if err != nil {
				t.Fatal(err)
			}
			// The agent accepts the sibling request and keeps it open. The relay
			// ends it at rotation, which falls after the stalled response
			// expires because the sibling starts shortly before that expiry.
			other := newExec(org.ID, sandboxID)
			peer.SetOnRequest(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
				if f.GetExecRequest().GetExecId() == other.GetExecId() {
					s.Send(&ownsandv1.RequestAccepted{})
					s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Started{
						Started: &ownsandv1.ExecStarted{ExecId: other.GetExecId()},
					}})
					return
				}
				if tc.terminal || f.GetExecRequest().GetExecId() != req.GetExecId() {
					serveExec(s, f)
					return
				}
				s.Send(&ownsandv1.RequestAccepted{})
				s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{
					Stdout: &ownsandv1.ExecOutput{Data: []byte("before rotation")},
				}})
			})
			entered, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
			armed := make(chan time.Time, 1)
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(api.RelayGrantHeader) == grant.GetGrantId() {
					defer close(returned)
					w = &relayDeadlineWriter{
						ResponseWriter: w, ctx: r.Context(), stall: tc.stall, entered: entered, release: release,
						onArm: func(deadline time.Time) {
							select {
							case armed <- deadline:
							default:
							}
						},
					}
				}
				env.App.Handler().ServeHTTP(w, r)
			}))
			srv.EnableHTTP2 = true
			srv.StartTLS()
			defer srv.Close()

			budget, stop := context.WithTimeout(t.Context(), 8*time.Second)
			defer stop()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			client := ownsandv1connect.NewRelayServiceClient(srv.Client(), srv.URL)
			run := func(ctx context.Context, req *ownsandv1.ExecRequest, grantID string) ([]*ownsandv1.ExecEvent, error) {
				r := relayRequestWithGrant(token, grantID, req)
				if tc.rpcTimeout && grantID == grant.GetGrantId() {
					r.Header().Set("Connect-Timeout-Ms", "400")
				}
				stream, err := client.Exec(ctx, r)
				if err != nil {
					return nil, err
				}
				return collectExec(t, stream)
			}

			gotConn := make(chan net.Conn, 1)
			ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
				GotConn: func(info httptrace.GotConnInfo) { gotConn <- info.Conn },
			})
			done := make(chan acceptanceResult, 1)
			started := time.Now()
			go func() {
				events, err := run(ctx, req, grant.GetGrantId())
				// Record the completion time here. The test goroutine can read
				// the result well after the RPC ended, which would change
				// every elapsed-time verdict below.
				done <- acceptanceResult{events: events, err: err, completedAt: time.Now()}
			}()
			var deadline time.Time
			select {
			case deadline = <-armed:
				if allocated := deadline.Add(-hard); allocated.Before(started) || allocated.After(time.Now()) {
					t.Fatalf("deadline %v is outside the allocation window", deadline)
				}
			case <-budget.Done():
				t.Fatal("relay handler did not arm the deadline")
			}

			open := peer.WaitFrameT(t, "stream open", func(f *ownsandv1.DataFrame) bool {
				return f.GetRelayStreamOpen().GetGrantId() == grant.GetGrantId()
			})
			waitForClose := func() {
				peer.WaitFrameT(t, "stream close", func(f *ownsandv1.DataFrame) bool {
					return f.GetStreamId() == open.GetStreamId() && f.GetRelayStreamClose() != nil
				})
			}
			if tc.stall != noRelayStall {
				select {
				case <-entered:
				case <-returned:
					t.Fatal("relay handler returned before the writer stalled")
				case <-budget.Done():
					t.Fatal("relay response did not stall")
				}
			}
			if tc.stall == stallRelayFinalStatus {
				// The relay has cleaned up at rotation. Connect is still
				// writing the final status under the same deadline.
				waitForClose()
				select {
				case <-returned:
					t.Fatal("Connect finalization did not remain blocked")
				default:
				}
			}

			type siblingResult struct {
				acceptanceResult
				finished time.Time
			}
			var sibling chan siblingResult
			var siblingConn chan net.Conn
			const siblingLead = 200 * time.Millisecond
			if tc.wantReset {
				otherGrant, err := authorizeExec(t, org.OwnerClient, other)
				if err != nil {
					t.Fatal(err)
				}
				// Start the sibling so that it is open on the shared connection
				// when the stalled response expires.
				time.Sleep(time.Until(deadline.Add(-siblingLead)))
				siblingConn = make(chan net.Conn, 1)
				otherCtx := httptrace.WithClientTrace(budget, &httptrace.ClientTrace{
					GotConn: func(info httptrace.GotConnInfo) { siblingConn <- info.Conn },
				})
				sibling = make(chan siblingResult, 1)
				go func() {
					events, err := run(otherCtx, other, otherGrant.GetGrantId())
					sibling <- siblingResult{acceptanceResult{events: events, err: err}, time.Now()}
				}()
				peer.WaitFrameT(t, "sibling stream open", func(f *ownsandv1.DataFrame) bool {
					return f.GetRelayStreamOpen().GetGrantId() == otherGrant.GetGrantId()
				})
				select {
				case <-returned:
					t.Fatal("stalled response ended before the sibling request was in flight")
				case r := <-sibling:
					t.Fatalf("sibling finished before the stalled response expired: %d events, error %v", len(r.events), r.err)
				default:
				}
			}

			if tc.callerClose {
				cancel()
			}
			if tc.rpcTimeout {
				// The RPC header expires before the transport deadline.
				// Release the write after the earlier deadline has passed.
				time.Sleep(time.Until(deadline.Add(-hard + 700*time.Millisecond)))
				close(release)
			}

			select {
			case <-returned:
			case <-budget.Done():
				t.Fatal("relay HTTP handler did not return")
			}
			var result acceptanceResult
			select {
			case result = <-done:
			case <-budget.Done():
				t.Fatal("caller did not observe the end of the response")
			}
			elapsed := rpcElapsed(result, deadline.Add(-hard))
			switch {
			case tc.wantReset:
				if result.err == nil || !resetAfterHardDeadline(elapsed, hard) {
					t.Fatalf("stalled response returned %v after %v, want a transport error at %v", result.err, elapsed, hard)
				}
			case tc.callerClose || tc.rpcTimeout:
				want := connect.CodeCanceled
				if tc.rpcTimeout {
					want = connect.CodeDeadlineExceeded
				}
				if connect.CodeOf(result.err) != want || !beforeHardDeadline(elapsed, hard) {
					t.Fatalf("caller returned %v after %v, want %v before the hard deadline", result.err, elapsed, want)
				}
				// Also check the handler outcome. A canceled client can
				// return its own context error before receiving a status.
				logged := false
				for _, line := range strings.Split(env.Logs.String(), "\n") {
					if strings.Contains(line, `"msg":"relay_rpc"`) && strings.Contains(line, fmt.Sprintf(`"grant_id":%q`, grant.GetGrantId())) {
						logged = strings.Contains(line, fmt.Sprintf(`"code":%q`, want.String()))
						break
					}
				}
				if !logged {
					t.Fatalf("relay handler did not report %v", want)
				}
			default:
				if result.err != nil || !hasAccepted(result.events) {
					t.Fatalf("writable response: accepted=%v, error=%v", hasAccepted(result.events), result.err)
				}
				last := result.events[len(result.events)-1]
				if tc.terminal && last.GetExited() == nil || !tc.terminal && (last.GetKeepalive() == nil || elapsed < rotation || elapsed >= hard) {
					t.Fatalf("writable response ended after %v with event %T", elapsed, last.GetEvent())
				}
			}
			if tc.wantReset {
				// Only the stalled stream is reset. The sibling that was open on
				// the same connection at expiry must still finish on it.
				select {
				case r := <-sibling:
					if r.err != nil || !hasAccepted(r.events) || !r.finished.After(deadline) {
						t.Fatalf("sibling did not finish after the stalled response expired: accepted=%v, error %v, finished %v after the deadline",
							hasAccepted(r.events), r.err, r.finished.Sub(deadline))
					}
				case <-budget.Done():
					t.Fatal("sibling did not finish after the stalled response expired")
				}
				if <-siblingConn != <-gotConn {
					t.Fatal("sibling did not finish on the stalled response's connection")
				}
			}
			waitForClose()
			// The close frame that waitForClose matched is not necessarily the
			// last one the relay sends. Open a barrier stream on the same
			// connection: its open frame enters the relay writer's FIFO queue
			// behind every frame queued before it, so once the peer has
			// received that frame, a duplicate close that was already queued
			// is in peer.Frames(). An echo cannot serve as this barrier,
			// because the writer answers echo requests ahead of queued frames.
			g := env.App.Plane.Grants.Get(grant.GetGrantId())
			if g == nil {
				t.Fatal("the grant is gone")
			}
			conn := env.App.Plane.Relays.Get(g.DeviceID, g.ChannelGen)
			if conn == nil {
				t.Fatal("the relay connection is gone")
			}
			barrier, err := conn.Open(budget, "barrier-grant", sandboxID)
			if err != nil {
				t.Fatal(err)
			}
			peer.WaitFrameT(t, "barrier stream open", func(f *ownsandv1.DataFrame) bool {
				return f.GetRelayStreamOpen() != nil && f.GetStreamId() == barrier.ID
			})
			barrier.Close(false)
			closes := 0
			for _, f := range peer.Frames() {
				if f.GetStreamId() == open.GetStreamId() && f.GetRelayStreamClose() != nil {
					closes++
				}
			}
			if closes != 1 {
				t.Fatalf("agent received %d closes for the response, want 1", closes)
			}
			t.Logf("HTTP/2 response returned after %v with status %v and released its relay stream", elapsed, result.err)
		})
	}
}

// TestRelayUnaryResponseWriteDeadline checks that the gate arms the response
// write deadline of a unary WriteFile at the call deadline plus the allowance
// for the terminal write, so that a blocked response write ends there, and
// that a reply or a deadline_exceeded status that Connect can write in time
// keeps its status.
func TestRelayUnaryResponseWriteDeadline(t *testing.T) {
	t.Parallel()
	const (
		callDeadline = 1200 * time.Millisecond
		allowance    = 800 * time.Millisecond
		hard         = callDeadline + allowance
	)
	for _, tc := range []struct {
		name string
		// silent keeps the agent from answering, so the call expires.
		silent bool
		stall  relayStall
		// wantCode is the status of a response that is delivered; a stalled
		// response is reset instead.
		wantCode  connect.Code
		wantReset bool
	}{
		{name: "reply", stall: noRelayStall},
		{name: "stalled reply", stall: stallRelayWrite, wantReset: true},
		{name: "call deadline status", silent: true, stall: noRelayStall, wantCode: connect.CodeDeadlineExceeded},
		{name: "stalled call deadline status", silent: true, stall: stallRelayWrite, wantReset: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t, func(o *app.Options) {
				o.RelayTiming = &api.RelayTiming{Rotation: 3 * time.Second, Keepalive: 200 * time.Millisecond, Acceptance: time.Second,
					RequestDeadline: callDeadline, UnaryResponseWriteAllowance: allowance, GrantAck: time.Second, Signaling: 2 * time.Second}
			})
			org, agent, sandboxID := runningSandbox(t, env)
			writeID, _ := uuidv7.NewString()
			peer := agent.ConnectRelayWithWindow(8<<20, func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
				w := f.GetFileWriteChunk()
				if w == nil || w.GetWriteId() != writeID || tc.silent {
					return
				}
				s.Send(&ownsandv1.WriteFileResponse{WriteId: w.GetWriteId(), Offset: w.GetOffset(), Length: int64(len(w.GetData()))})
			})
			peer.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

			salt, _ := relaybinding.NewSalt()
			write := &ownsandv1.WriteFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, WriteId: writeID, Path: "/tmp/x", BindingSalt: salt, Data: []byte("chunk")}
			grantID := authorize(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(write))

			entered, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
			armed := make(chan time.Time, 1)
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(api.RelayGrantHeader) == grantID {
					defer close(returned)
					w = &relayDeadlineWriter{
						ResponseWriter: w, ctx: r.Context(), stall: tc.stall, entered: entered, release: release,
						onArm: func(deadline time.Time) {
							select {
							case armed <- deadline:
							default:
							}
						},
					}
				}
				env.App.Handler().ServeHTTP(w, r)
			}))
			srv.EnableHTTP2 = true
			srv.StartTLS()
			defer srv.Close()

			budget, stop := context.WithTimeout(t.Context(), 8*time.Second)
			defer stop()
			client := ownsandv1connect.NewRelayServiceClient(srv.Client(), srv.URL)
			type callResult struct {
				resp *connect.Response[ownsandv1.WriteFileResponse]
				err  error
			}
			done := make(chan callResult, 1)
			started := time.Now()
			go func() {
				resp, err := client.WriteFile(budget, relayRequestWithGrant(testenv.UserToken(org.Owner), grantID, write))
				done <- callResult{resp, err}
			}()

			// The gate arms the deadline before it reads the request body, at
			// the call deadline plus the allowance from the stream allocation.
			var deadline time.Time
			select {
			case deadline = <-armed:
				if allocated := deadline.Add(-hard); allocated.Before(started) || allocated.After(time.Now()) {
					t.Fatalf("deadline %v is outside the allocation window; want the call deadline plus the allowance", deadline)
				}
			case <-budget.Done():
				t.Fatal("relay gate did not arm the response write deadline of the unary call")
			}
			allocated := deadline.Add(-hard)
			if tc.stall != noRelayStall {
				select {
				case <-entered:
				case <-budget.Done():
					t.Fatal("the unary response write did not stall")
				}
			}
			var result callResult
			select {
			case result = <-done:
			case <-budget.Done():
				t.Fatal("caller did not observe the end of the response")
			}
			select {
			case <-returned:
			case <-budget.Done():
				t.Fatal("relay HTTP handler did not return")
			}
			elapsed := time.Since(allocated)
			switch {
			case tc.wantReset:
				// A blocked write must not outlive the deadline of the call
				// plus the allowance for the terminal write.
				if result.err == nil || elapsed < hard-100*time.Millisecond || elapsed > hard+2*time.Second {
					t.Fatalf("stalled unary response ended with %v after %v, want a transport error at %v", result.err, elapsed, hard)
				}
			case tc.silent:
				// The status reaches the caller within the allowance.
				if connect.CodeOf(result.err) != tc.wantCode || elapsed < callDeadline-100*time.Millisecond || elapsed >= hard {
					t.Fatalf("WriteFile = %v after %v, want %v between the call deadline %v and %v", result.err, elapsed, tc.wantCode, callDeadline, hard)
				}
			default:
				if result.err != nil || result.resp.Msg.GetWriteId() != writeID || elapsed >= callDeadline {
					t.Fatalf("WriteFile = %v, %v after %v, want the agent's reply before the call deadline", result.resp, result.err, elapsed)
				}
			}
		})
	}
}
