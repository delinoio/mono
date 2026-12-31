// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// peerAckDeadline is the SDK-side WriteFile attempt deadline of the peer
// acknowledgement deadline tests. The agent holds the write at its gate
// (a real data channel cannot answer on a fake clock), so the tests wait
// in real time and use margins that a slow runner does not close.
const (
	peerAckDeadline = 300 * time.Millisecond
	peerAckLate     = 3 * peerAckDeadline
)

// peerAckFixture opens a peer-to-peer session whose attempt context never
// fires its deadline timer (the seam only cancels), so the attempt deadline
// callback cannot mark the attempt: only the monotonic comparison of the
// acknowledgement with the recorded deadline can reject a late reply.
func peerAckFixture(t *testing.T) (*fakeCP, *Sandbox, *p2pSession) {
	t.Helper()
	cp := newFakeCP(t)
	cp.agentGate = make(chan struct{})
	cp.agentHits = make(chan string, 8)
	c := cp.client(t, TransportPeerToPeer)
	c.timing.writeAttemptDeadline = peerAckDeadline
	c.timing.recoveryWindow = time.Minute
	c.timing.attemptContext = func(parent context.Context) (context.Context, context.CancelFunc) {
		return context.WithCancel(parent)
	}
	s := cp.handle(t, c)
	sess, err := s.dp.route(t.Context())
	if err != nil || sess == nil {
		t.Fatalf("open peer session: %v", err)
	}
	return cp, s, sess
}

func peerAckRequest(t *testing.T, s *Sandbox) *ownsandv1.WriteFileRequest {
	t.Helper()
	return &ownsandv1.WriteFileRequest{OrganizationId: s.org, SandboxId: s.id, WriteId: mustID(t), Path: "/w", Data: []byte("ab")}
}

func waitPeerAckHit(t *testing.T, cp *fakeCP) {
	t.Helper()
	select {
	case <-cp.agentHits:
	case <-time.After(agentGateTimeout):
		t.Fatal("the write did not reach the agent")
	}
}

// TestWriteFilePeerLateAckAtAttemptDeadline checks that a result frame that
// the SDK handles after the monotonic attempt deadline is not accepted, even
// though no timer callback has marked the attempt, and that a timely one is.
func TestWriteFilePeerLateAckAtAttemptDeadline(t *testing.T) {
	t.Parallel()
	t.Run("late", func(t *testing.T) {
		t.Parallel()
		cp, s, sess := peerAckFixture(t)
		op := &writeOp{s: s, id: mustID(t)}
		type result struct {
			res *ownsandv1.WriteFileResponse
			err error
		}
		done := make(chan result, 1)
		go func() {
			res, err := op.p2pAttempt(t.Context(), sess, peerAckRequest(t, s))
			done <- result{res, err}
		}()
		waitPeerAckHit(t, cp)
		time.Sleep(peerAckLate)
		close(cp.agentGate)
		select {
		case r := <-done:
			if r.res != nil || !errors.Is(r.err, errAttemptDeadline) {
				t.Fatalf("p2pAttempt: got %v, %v, want errAttemptDeadline", r.res, r.err)
			}
			if kind, _ := classify(t.Context(), r.err); kind != failInterrupted {
				t.Fatalf("classification = %v, want failInterrupted", kind)
			}
		case <-time.After(agentGateTimeout):
			t.Fatal("p2pAttempt did not return")
		}
	})
	t.Run("timely", func(t *testing.T) {
		t.Parallel()
		cp, s, sess := peerAckFixture(t)
		c := s.c
		c.timing.writeAttemptDeadline = agentGateTimeout
		close(cp.agentGate)
		op := &writeOp{s: s, id: mustID(t)}
		req := peerAckRequest(t, s)
		res, err := op.p2pAttempt(t.Context(), sess, req)
		if err != nil || res.GetWriteId() != req.GetWriteId() {
			t.Fatalf("p2pAttempt: got %v, %v", res, err)
		}
	})
}

// TestWriteFilePeerExpiredAckRetriesIdenticalRequest checks that send does
// not accept a late acknowledgement, resends the identical request and
// accepts the timely reply of the retry.
func TestWriteFilePeerExpiredAckRetriesIdenticalRequest(t *testing.T) {
	t.Parallel()
	cp, s, _ := peerAckFixture(t)
	// Only the first attempt, which the agent answers late, runs against the
	// short real deadline. The retry gets a generous one, so a slow runner
	// cannot classify its correct reply as late and add a third write.
	(&attemptDeadlineSchedule{first: peerAckDeadline, rest: agentGateTimeout}).install(s.c, withAttemptCancelOnly)
	op := &writeOp{s: s, id: mustID(t)}
	req := peerAckRequest(t, s)
	// The write runs on its own goroutine so that this goroutine can fail the
	// test when the agent stays silent. Cancelling ctx on every return path
	// (including that failure) ends the write instead of leaving it blocked
	// until the test context ends.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var (
		res *ownsandv1.WriteFileResponse
		err error
	)
	out := make(chan error, 1)
	go func() {
		res, err = op.send(ctx, req)
		out <- err
	}()
	awaitAgentGate(func(format string, args ...any) {
		t.Helper()
		t.Fatalf("the write did not reach the agent: "+format, args...)
	}, "write", "write", cp.agentHits, out, agentGateTimeout)
	time.Sleep(peerAckLate)
	close(cp.agentGate) // the retry passes the open gate at once
	// The retry must get a full attempt deadline of its own.
	select {
	case <-out:
	case <-time.After(agentGateTimeout):
		t.Fatal("send did not return")
	}
	if err != nil || res.GetWriteId() != req.GetWriteId() {
		t.Fatalf("send: got %v, %v", res, err)
	}
	reqs := cp.agent.writeRequests()
	if len(reqs) != 2 {
		t.Fatalf("got %d agent writes, want 2", len(reqs))
	}
	for _, r := range reqs {
		if !proto.Equal(r, req) {
			t.Fatalf("agent request = %v, want identical %v", r, req)
		}
	}
}

// TestWriteFilePeerExpiredAckYieldsToCaller checks that the caller's error
// wins over the attempt deadline.
func TestWriteFilePeerExpiredAckYieldsToCaller(t *testing.T) {
	t.Parallel()
	cp, s, sess := peerAckFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	op := &writeOp{s: s, id: mustID(t)}
	done := make(chan error, 1)
	go func() {
		_, err := op.p2pAttempt(ctx, sess, peerAckRequest(t, s))
		done <- err
	}()
	waitPeerAckHit(t, cp)
	time.Sleep(peerAckLate)
	cancel()
	close(cp.agentGate)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || errors.Is(err, errAttemptDeadline) {
			t.Fatalf("p2pAttempt: got %v, want the caller's cancellation", err)
		}
	case <-time.After(agentGateTimeout):
		t.Fatal("p2pAttempt did not return")
	}
}

// TestWriteFilePeerAckQueuedAtCallerCancelYieldsToCaller checks that a result
// frame that the receive path removes from the queue after the caller's
// context ended does not turn the attempt into a success: p2pAttempt reports
// the caller's error with the acknowledgement. The stream hook queues the
// acknowledgement during the post-cancellation queue check, so the race that
// a real peer only rarely wins happens in every run.
func TestWriteFilePeerAckQueuedAtCallerCancelYieldsToCaller(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agentGate = make(chan struct{})
	t.Cleanup(func() { close(cp.agentGate) })
	cp.agentHits = make(chan string, 8)
	c := cp.client(t, TransportPeerToPeer)
	c.timing.writeAttemptDeadline = agentGateTimeout
	c.timing.recoveryWindow = time.Minute
	s := cp.handle(t, c)
	sess, err := s.dp.route(t.Context())
	if err != nil || sess == nil {
		t.Fatalf("open peer session: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	op := &writeOp{s: s, id: mustID(t)}
	req := peerAckRequest(t, s)
	type result struct {
		res *ownsandv1.WriteFileResponse
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := op.p2pAttempt(ctx, sess, req)
		done <- result{res, err}
	}()
	waitPeerAckHit(t, cp)
	// The agent gate still holds the real reply. The stream hook queues a
	// result only after the receive path has observed the caller cancellation.
	sess.mu.Lock()
	st := sess.streams[1]
	if st == nil {
		sess.mu.Unlock()
		t.Fatal("the write stream is not registered")
	}
	st.afterQueueOpenCheck = func() {
		st.ch <- datapath.MustNewFrame(st.id, "", &ownsandv1.WriteFileResponse{
			WriteId: req.GetWriteId(),
			Length:  int64(len(req.GetData())),
		})
	}
	sess.mu.Unlock()
	cancel()
	select {
	case r := <-done:
		if !errors.Is(r.err, context.Canceled) || errors.Is(r.err, errAttemptDeadline) {
			t.Fatalf("p2pAttempt: got %v, %v, want the caller's cancellation", r.res, r.err)
		}
	case <-time.After(agentGateTimeout):
		t.Fatal("p2pAttempt did not return")
	}
}
