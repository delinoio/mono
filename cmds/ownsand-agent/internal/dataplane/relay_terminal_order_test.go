// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func relayStdout(id uint64, data string) *ownsandv1.DataFrame {
	return datapath.MustNewFrame(id, "sandbox", &ownsandv1.ExecEvent{
		Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte(data)}},
	})
}

func TestRelayStreamEndRechecksAdmissionAfterQueueWake(t *testing.T) {
	t.Parallel()
	for _, inbound := range []struct {
		name  string
		frame *ownsandv1.DataFrame
	}{
		{"revocation", nil},
		{"close", closeFrame(1)},
		{"error", datapath.MustNewFrame(1, "sandbox", &ownsandv1.ErrorDetail{
			Code: ownsandv1.ErrorCode_ERROR_CODE_UNIMPLEMENTED,
		})},
	} {
		t.Run(inbound.name, func(t *testing.T) {
			for _, notice := range []string{"payload", "acceptance"} {
				t.Run(notice, func(t *testing.T) {
					f, g, st := blockedSendFixture(t)
					probe := newWaitProbeContext(st.ctx)
					probe.pause()
					st.ctx = probe
					var returned, acceptWorker <-chan struct{}
					var sendResult chan error
					if notice == "acceptance" {
						d := newAcceptNoticeDispatcher(probe)
						f.r.d.opts.Dispatcher = d
						// The dispatcher's return and the ended stream can both
						// precede the end of the request worker's tail, so the
						// teardown also joins the worker itself. Register the
						// join before the request starts the worker.
						workerDone := watchRelayRequestWorker(f.r, nil)
						registerRelayTeardown(t, f, []*waitProbeContext{probe}, []*rstream{st}, d.finished, workerDone)
						req := &ownsandv1.ExecRequest{OrganizationId: orgID, SandboxId: g.sandboxID, ExecId: newID(t), Command: []string{"/bin/sh", "-c", ":"}}
						f.r.onFrame(f.c, datapath.MustNewFrame(st.id, g.sandboxID, req))
						returned = d.accepted
						acceptWorker = workerDone
					} else {
						done := make(chan struct{})
						sendResult = make(chan error, 1)
						registerRelayTeardown(t, f, []*waitProbeContext{probe}, nil, done)
						probe.arm()
						go func() {
							defer close(done)
							sendResult <- (relaySink{f.r, st}).Send(st.ctx, relayStdout(st.id, "late"))
						}()
						returned = done
					}

					select {
					case <-probe.waited:
					case <-time.After(5 * time.Second):
						t.Fatal("sender did not reach the full queue")
					}
					// Pause before the wait selects a case. Hide the cancellation
					// from Done, so the sender can wake only through the queue
					// space and must find the stream end with its admission
					// recheck: Err still reports the cancellation, which the
					// recheck reads. Make capacity free and end the stream
					// before the sender continues, and keep the mask until the
					// send or acceptance callback returned.
					probe.hideCancellation()
					<-f.c.out
					f.r.outboundDequeued(f.c)
					if inbound.frame == nil {
						f.r.revoke(g.id)
						select {
						case frame := <-f.c.out:
							if frame.GetSessionEnd().GetReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED {
								t.Fatalf("queued frame %v, want revocation", frame)
							}
						default:
							t.Fatal("the revocation did not queue a terminal frame")
						}
					} else {
						f.r.onFrame(f.c, inbound.frame)
					}
					// Open the gate without showing cancellation: the queue
					// space is then the only case of the sender's select that
					// can be ready.
					probe.openGate()
					select {
					case <-returned:
					case <-time.After(5 * time.Second):
						t.Fatal("sender did not return after stream end")
					}
					probe.showCancellation()
					if notice == "acceptance" {
						// The callback return alone does not show that the
						// relay worker ended: wait for the dispatcher to
						// return and for the worker to end the stream.
						select {
						case <-f.r.d.opts.Dispatcher.(*acceptNoticeDispatcher).finished:
						case <-time.After(5 * time.Second):
							t.Fatal("dispatcher did not return after stream end")
						}
						// The dispatcher's return precedes the worker's
						// tail (credit release and stream end), so assert
						// the queue only after the worker returned.
						select {
						case <-acceptWorker:
						case <-time.After(5 * time.Second):
							t.Fatal("relay worker did not return after stream end")
						}
					}
					if sendResult != nil {
						if err := <-sendResult; !errors.Is(err, context.Canceled) {
							t.Fatalf("send returned %v, want context.Canceled", err)
						}
					}
					if len(f.c.out) != 0 || f.c.ctx.Err() != nil {
						t.Fatalf("queue holds %d frames, connection context error %v", len(f.c.out), f.c.ctx.Err())
					}
				})
			}
		})
	}
}

func TestRelayTerminalFollowsQueuedFrames(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"revocation", "protocol error", "dispatcher error"} {
		t.Run(action, func(t *testing.T) {
			f := newRevokeFixture(t, 4)
			g, streams := f.grant(time.Hour, time.Now(), 1)
			st := streams[0]
			st.send, _ = datapath.NewSendWindow(1 << 20)
			notice := datapath.MustNewFrame(st.id, g.sandboxID, &ownsandv1.RequestAccepted{})
			output := relayStdout(st.id, "before")
			for _, frame := range []*ownsandv1.DataFrame{notice, output} {
				if err := (relaySink{f.r, st}).Send(st.ctx, frame); err != nil {
					t.Fatal(err)
				}
			}
			invalid := &ownsandv1.DataFrame{StreamId: st.id, SandboxId: g.sandboxID, Kind: ownsandv1.DataFrameKind(99)}
			switch action {
			case "revocation":
				f.r.revoke(g.id)
			case "protocol error":
				f.r.onFrame(f.c, invalid)
			case "dispatcher error":
				detail := &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE}
				if err := (relaySink{f.r, st}).Send(st.ctx, datapath.MustNewFrame(st.id, g.sandboxID, detail)); err != nil {
					t.Fatal(err)
				}
				// The dispatcher has queued its final response and has
				// yet to return its outcome when revocation arrives.
				f.r.revoke(g.id)
			}
			// The action alone must tear the stream down. Check before the late
			// frame below, which would otherwise end a stream that revocation
			// left registered and hide the missing teardown.
			f.r.mu.Lock()
			ended, ctxErr := st.ended, st.ctx.Err()
			registered, grantStreams := f.c.streams[st.id] != nil, len(g.streams)
			f.r.mu.Unlock()
			if !ended || !errors.Is(ctxErr, context.Canceled) || registered || grantStreams != 0 {
				t.Fatalf("after %s: ended=%t ctx=%v registered=%t grantStreams=%d, want ended, canceled, unregistered, none",
					action, ended, ctxErr, registered, grantStreams)
			}
			if n := len(f.c.out); n != 3 {
				t.Fatalf("after %s the queue holds %d frames, want 3", action, n)
			}
			f.r.onFrame(f.c, invalid) // A late invalid frame must not elicit a second terminal.
			if err := (relaySink{f.r, st}).Send(st.ctx, relayStdout(st.id, "late")); !errors.Is(err, context.Canceled) {
				t.Fatalf("send after termination returned %v, want context.Canceled", err)
			}
			if n := len(f.c.out); n != 3 || f.c.ctx.Err() != nil {
				t.Fatalf("queue holds %d frames, want 3 with connection active", n)
			}
			if first, second := <-f.c.out, <-f.c.out; first != notice || second != output {
				t.Fatalf("queued frames out of order: %v, %v", first, second)
			}
			terminal := <-f.c.out
			switch action {
			case "revocation":
				if terminal.GetSessionEnd().GetReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED {
					t.Fatalf("last frame %v, want revocation", terminal)
				}
			case "protocol error":
				if terminal.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNIMPLEMENTED {
					t.Fatalf("last frame %v, want protocol error", terminal)
				}
			case "dispatcher error":
				if terminal.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
					t.Fatalf("last frame %v, want dispatcher error", terminal)
				}
			}
		})
	}
}

func TestRelayFileGrantCompletion(t *testing.T) {
	t.Parallel()
	read := ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE
	write := ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE
	for _, tc := range []struct {
		name       string
		kind       ownsandv1.RelayOperationKind
		outcome    ops.Outcome
		closeFirst bool
		replace    bool
		release    bool
	}{
		{name: "read outcome first", kind: read, outcome: ops.Outcome{Finished: true}, release: true},
		{name: "read close first", kind: read, outcome: ops.Outcome{Finished: true}, closeFirst: true, release: true},
		{name: "final write outcome first", kind: write, outcome: ops.Outcome{Finished: true}, release: true},
		{name: "final write close first", kind: write, outcome: ops.Outcome{Finished: true}, closeFirst: true, release: true},
		{name: "intermediate write", kind: write, closeFirst: true},
		{name: "late terminal error", kind: read, outcome: ops.Outcome{Terminal: true}, closeFirst: true, release: true},
		{name: "late retryable error", kind: read, outcome: ops.Outcome{}, closeFirst: true},
		{name: "superseded grant", kind: read, outcome: ops.Outcome{Finished: true}, closeFirst: true, replace: true},
		{name: "superseded grant terminal error", kind: read, outcome: ops.Outcome{Terminal: true}, closeFirst: true, replace: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRevokeFixture(t, 2)
			g, streams := f.grant(time.Hour, time.Now(), 1, 2)
			g.kind = tc.kind
			window := f.r.limits.StreamReceiveWindow
			f.c.credit = 2 * window
			f.r.wake = make(chan struct{}, 1)
			closeFirstStream := func() { f.r.onFrame(f.c, closeFrame(1)) }
			if tc.closeFirst {
				closeFirstStream()
				// The close frame is handled synchronously, so its sweep signal is
				// already buffered; a non-blocking read keeps a missing wake from
				// hanging until the package timeout.
				select {
				case <-f.r.wake:
				default:
					t.Fatal("first stream close did not wake the sweeper")
				}
			}
			// Use the same map key to require identity, not just presence.
			if tc.replace {
				replacement := *g
				replacement.streams = nil
				replacement.idleSince = time.Now()
				f.r.grants[g.id] = &replacement
			}
			f.r.finishStream(streams[0], &tc.outcome, nil)
			if !tc.closeFirst {
				closeFirstStream()
			}
			if g.done != tc.release {
				t.Fatalf("grant completed = %t, want %t", g.done, tc.release)
			}
			if pending := len(f.r.wake) > 0; pending != tc.release {
				t.Fatalf("sweep requested = %t, want %t", pending, tc.release)
			}
			if f.c.credit != window || f.c.streams[1] != nil || streams[0].ctx.Err() != context.Canceled {
				t.Fatalf("first stream teardown left credit %d and context error %v", f.c.credit, streams[0].ctx.Err())
			}
			f.r.sweep(time.Now())
			ch := g.ch.(*fakeChannel)
			if ch.released(g.id) {
				t.Fatal("grant released before its last stream closed")
			}
			f.r.onFrame(f.c, closeFrame(2))
			f.r.sweep(time.Now())
			if released := ch.released(g.id); released != tc.release {
				t.Fatalf("grant released = %t, want %t", released, tc.release)
			}
			if f.c.credit != 0 || len(f.c.out) != 0 {
				t.Fatalf("finished streams left credit %d and %d outbound frames", f.c.credit, len(f.c.out))
			}
		})
	}
}

func TestRelayFullQueueTerminationReleasesWaitingSenders(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"revocation", "protocol error"} {
		t.Run(action, func(t *testing.T) {
			f, g, st := blockedSendFixture(t)
			_, others := f.grant(time.Hour, time.Now(), 2)
			results := make(chan error, 2)
			for _, stream := range []*rstream{st, others[0]} {
				probe := newWaitProbeContext(stream.ctx)
				stream.ctx = probe
				probe.arm()
				joined := make(chan struct{})
				registerRelayTeardown(t, f, []*waitProbeContext{probe}, nil, joined)
				go func() {
					defer close(joined)
					results <- (relaySink{f.r, stream}).Send(stream.ctx,
						datapath.MustNewFrame(stream.id, g.sandboxID, &ownsandv1.RequestAccepted{}))
				}()
				select {
				case <-probe.waited:
				case <-time.After(5 * time.Second):
					t.Fatal("sender did not reach the full queue")
				}
			}

			runRelayAction(t, f, action, func() {
				if action == "revocation" {
					f.r.revoke(g.id)
					return
				}
				f.r.onFrame(f.c, &ownsandv1.DataFrame{StreamId: st.id, SandboxId: g.sandboxID, Kind: ownsandv1.DataFrameKind(99)})
			})
			for range 2 {
				select {
				case err := <-results:
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("blocked sender returned %v, want context.Canceled", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("connection close did not release a blocked sender")
				}
			}
			if len(f.c.out) != 1 || f.c.ctx.Err() == nil {
				t.Fatalf("queue holds %d frames, want original frame on canceled connection", len(f.c.out))
			}
		})
	}
}

// errLateEndedStreamFrame marks a frame on a stream whose relay stream ended.
var errLateEndedStreamFrame = errors.New("ended stream queued a late frame")

// filterAfterStreamEnd returns the next frame of stream id, skipping exec
// keepalives and frames of other streams, while it rejects any frame of the
// ended stream. One call starts one relayFrameWait timer, so skipped frames
// never restart the wait. The ended stream check runs before the target
// stream and exec keepalive checks, so a keepalive on the ended stream is
// still a late frame.
func filterAfterStreamEnd(rc *relayConn, id, ended uint64) (*ownsandv1.DataFrame, error) {
	timer := time.NewTimer(relayFrameWait)
	defer timer.Stop()
	for {
		f, ok := rc.recv(timer.C)
		if !ok {
			return nil, fmt.Errorf("no relay frame on stream %d from the agent within %v", id, relayFrameWait)
		}
		if f.GetStreamId() == ended {
			return nil, fmt.Errorf("%w: %v", errLateEndedStreamFrame, f)
		}
		if f.GetStreamId() == id && f.GetExecEvent().GetKeepalive() == nil {
			return f, nil
		}
	}
}

// nextOnAfterStreamEnd is filterAfterStreamEnd that fails the test on error.
func nextOnAfterStreamEnd(t *testing.T, rc *relayConn, id, ended uint64) *ownsandv1.DataFrame {
	t.Helper()
	f, err := filterAfterStreamEnd(rc, id, ended)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return f
}

// scheduledFrame is one frame that feedFrames offers at a time offset.
type scheduledFrame struct {
	at    time.Duration
	frame *ownsandv1.DataFrame
}

// feedFrames offers each scheduled frame to rc at its offset from the call. The
// schedule is finite, and the feeder also stops when stop closes. The returned
// channel closes when the feeder returns, so the caller can join it.
func feedFrames(rc *relayConn, stop <-chan struct{}, schedule []scheduledFrame) (done <-chan struct{}) {
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		start := time.Now()
		for _, s := range schedule {
			timer := time.NewTimer(s.at - time.Since(start))
			select {
			case <-stop:
				timer.Stop()
				return
			case <-timer.C:
			}
			select {
			case rc.frames <- s.frame:
			case <-stop:
				return
			}
		}
	}()
	return finished
}

// runFilterAfterStreamEnd runs filterAfterStreamEnd for stream 2 with stream 1
// ended against a finite schedule, and reports the result and the synthetic
// time the call took. It joins the feeder before it returns.
func runFilterAfterStreamEnd(t *testing.T, schedule []scheduledFrame) (*ownsandv1.DataFrame, error, time.Duration) {
	t.Helper()
	rc := &relayConn{t: t, frames: make(chan *ownsandv1.DataFrame, 16)}
	stop := make(chan struct{})
	done := feedFrames(rc, stop, schedule)
	start := time.Now()
	f, err := filterAfterStreamEnd(rc, 2, 1)
	elapsed := time.Since(start)
	close(stop)
	<-done
	return f, err, elapsed
}

// TestRelayEndedStreamFilterKeepsOneDeadline pins one relayFrameWait deadline
// per filter call: frames the filter skips at seconds 5, 10 and 15 must not
// push the wait past second 20, so the matching frame at second 24 is late.
func TestRelayEndedStreamFilterKeepsOneDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f, err, elapsed := runFilterAfterStreamEnd(t, []scheduledFrame{
			{5 * time.Second, execFrame(3)},
			{10 * time.Second, execKeepaliveFrame(2)},
			{15 * time.Second, execFrame(3)},
			{24 * time.Second, execFrame(2)},
		})
		if err == nil {
			t.Fatalf("filter returned %v, want a timeout", f)
		}
		if !strings.Contains(err.Error(), "stream 2") {
			t.Fatalf("timeout error %q does not name stream 2", err)
		}
		if elapsed != relayFrameWait {
			t.Fatalf("filter waited %v, want exactly %v", elapsed, relayFrameWait)
		}
	})
}

func TestRelayEndedStreamFilterReturnsMatchBeforeDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		want := execFrame(2)
		f, err, elapsed := runFilterAfterStreamEnd(t, []scheduledFrame{
			{5 * time.Second, execFrame(3)},
			{10 * time.Second, execKeepaliveFrame(2)},
			{15 * time.Second, execFrame(3)},
			{19 * time.Second, want},
		})
		if err != nil {
			t.Fatalf("filter failed: %v", err)
		}
		if f != want {
			t.Fatalf("filter returned %v, want %v", f, want)
		}
		if elapsed != 19*time.Second {
			t.Fatalf("filter returned after %v, want 19s", elapsed)
		}
	})
}

func TestRelayEndedStreamFilterRejectsLateEndedStreamKeepalive(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f, err, elapsed := runFilterAfterStreamEnd(t, []scheduledFrame{
			{19 * time.Second, execKeepaliveFrame(1)},
		})
		if !errors.Is(err, errLateEndedStreamFrame) {
			t.Fatalf("filter returned frame %v and error %v, want a late stream 1 frame", f, err)
		}
		if elapsed != 19*time.Second {
			t.Fatalf("filter failed after %v, want 19s", elapsed)
		}
	})
}

// This exercises the agent data plane over loopback HTTP/2 with the real
// process-runtime guest. A second exec lets the original command print its
// final output only after the first relay stream has ended.
func TestRelayTerminalOrderWithProcessGuest(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"revocation", "close", "error"} {
		t.Run(action, func(t *testing.T) {
			e := newRelayEnv(t, Timing{}, RelayLimits{})
			req := e.execReq("/bin/sh", "-c", "printf 'before\\n'; while [ ! -f relay-resume ]; do sleep 0.05; done; printf 'after\\n'")
			g := e.execGrant(req)
			rc := e.conn()
			e.openOK(rc, 1, g.GetGrantId())
			rc.send(datapath.MustNewFrame(1, e.sandbox, req))
			if f := rc.nextOn(1); f.GetRequestAccepted() == nil {
				t.Fatalf("first frame after window: %v, want acceptance", f)
			}
			if f := rc.nextOn(1); f.GetExecEvent().GetStarted() == nil {
				t.Fatalf("first frame after acceptance: %v, want exec started", f)
			}
			if f := rc.nextOn(1); string(f.GetExecEvent().GetStdout().GetData()) != "before\n" {
				t.Fatalf("initial output: %v, want before", f)
			}

			switch action {
			case "revocation":
				e.revokeGrant(g)
				if f := rc.nextOn(1); f.GetSessionEnd().GetReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED {
					t.Fatalf("revoked stream ended with %v", f)
				}
			case "close":
				rc.send(datapath.MustNewFrame(1, e.sandbox, &ownsandv1.RelayStreamClose{}))
			case "error":
				rc.send(datapath.MustNewFrame(1, e.sandbox, &ownsandv1.ErrorDetail{
					Code: ownsandv1.ErrorCode_ERROR_CODE_UNIMPLEMENTED,
				}))
			}
			waitFor(t, "first stream removal", func() bool {
				r := e.dp.relay
				r.mu.Lock()
				defer r.mu.Unlock()
				return r.conn != nil && r.conn.streams[1] == nil
			})

			// Read every frame until the attached exec exits, so an
			// unexpected reply or output on stream 1 cannot be skipped.
			nextOn := func(id uint64) *ownsandv1.DataFrame {
				t.Helper()
				return nextOnAfterStreamEnd(t, rc, id, 1)
			}
			run := func(id uint64, request *ownsandv1.DataFrame, grantID, want string) {
				t.Helper()
				e.open(rc, id, grantID, 64<<20)
				if f := nextOn(id); f.GetRelayWindowUpdate() == nil {
					t.Fatalf("stream %d did not open: %v", id, f)
				}
				rc.send(request)
				if f := nextOn(id); f.GetRequestAccepted() == nil {
					t.Fatalf("stream %d was not accepted: %v", id, f)
				}
				var output string
				for {
					f := nextOn(id)
					ev := f.GetExecEvent()
					if ev == nil || ev.GetFailed() != nil || ev.GetSandboxEnded() != nil {
						t.Fatalf("stream %d failed: %v", id, f)
					}
					output += string(ev.GetStdout().GetData())
					if exit := ev.GetExited(); exit != nil {
						if exit.GetExitCode() != 0 || output != want {
							t.Fatalf("stream %d exit %v with output %q, want %q", id, exit, output, want)
						}
						return
					}
				}
			}

			other := e.execReq("/bin/sh", "-c", "touch relay-resume && printf 'other\\n'")
			run(2, datapath.MustNewFrame(2, e.sandbox, other), e.execGrant(other).GetGrantId(), "other\n")
			attach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: req.GetExecId()}
			attachGrant, ack := e.grant(ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC, req.GetExecId(), nil, time.Minute, time.Minute, "")
			if ack.GetResult() != ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED {
				t.Fatalf("attach grant: %v", ack)
			}
			run(3, datapath.MustNewFrame(3, e.sandbox, attach), attachGrant.GetGrantId(), "before\nafter\n")
		})
	}
}
