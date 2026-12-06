// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const execProbeTimeout = 2 * time.Second

func receiveProbeTime(t *testing.T, ch <-chan time.Time, stage string) time.Time {
	t.Helper()
	select {
	case at := <-ch:
		return at
	case <-time.After(execProbeTimeout):
		t.Fatalf("timed out waiting for the %s observation", stage)
		return time.Time{}
	}
}

// The enqueue observation is published at queue insertion, so it is available
// while the writer is still gated and the frame has not been sent.
func TestExecSendProbeEnqueuedAnchorsWhileWriterIsGated(t *testing.T) {
	t.Parallel()
	c := newExecProbeConn()
	s := openStream(t, c)
	if err := s.send.Add(1 << 20); err != nil {
		t.Fatalf("grant send credit: %v", err)
	}
	gate := make(chan struct{})
	entered := make(chan struct{})
	exec := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecRequest{ExecId: "exec"})
	filler := datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})
	enqueued, sent := c.WatchExecSendForTest(s.ID, "exec")
	runDone := runConn(c, blockingRecv(c), func(f *ownsandv1.DataFrame) error {
		if f == filler {
			close(entered)
			<-gate
		}
		return nil
	})
	t.Cleanup(func() {
		c.Close(ErrConnClosed)
		select {
		case <-gate:
		default:
			close(gate)
		}
		waitRun(t, runDone, execProbeTimeout)
	})

	if err := s.Send(context.Background(), filler); err != nil {
		t.Fatalf("queue the filler frame: %v", err)
	}
	awaitConfirmSignal(t, entered, "writer entering its gate")
	if err := s.Send(context.Background(), exec); err != nil {
		t.Fatalf("queue the Exec frame: %v", err)
	}
	at := receiveProbeTime(t, enqueued, "enqueue")
	select {
	case <-sent:
		t.Fatal("the Exec frame was sent while the writer was gated")
	default:
	}
	close(gate)
	if sentAt := receiveProbeTime(t, sent, "send"); sentAt.Before(at) {
		t.Fatalf("sent %v precedes enqueued %v", sentAt, at)
	}
}

// With an ungated writer the writer may take the frame the moment it is
// visible; the enqueue observation must still never be later than the send.
func TestExecSendProbeEnqueuedNeverFollowsSent(t *testing.T) {
	t.Parallel()
	for i := range 200 {
		probeEnqueuedNeverFollowsSent(t, i)
	}
}

// probeEnqueuedNeverFollowsSent runs one iteration. The deferred cleanup is
// registered as soon as Run starts, so a failing assertion (t.Fatalf unwinds
// through deferred calls) still closes the connection and waits for Run to
// return, within the fixture timeout, instead of leaking the Run goroutine.
func probeEnqueuedNeverFollowsSent(t *testing.T, i int) {
	t.Helper()
	c := newExecProbeConn()
	s := openStream(t, c)
	if err := s.send.Add(1 << 20); err != nil {
		t.Fatalf("iteration %d: grant send credit: %v", i, err)
	}
	exec := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecRequest{ExecId: "exec"})
	enqueued, sent := c.WatchExecSendForTest(s.ID, "exec")
	runDone := runConn(c, blockingRecv(c), func(*ownsandv1.DataFrame) error { return nil })
	defer func() {
		c.Close(ErrConnClosed)
		waitRun(t, runDone, execProbeTimeout)
	}()
	if err := s.Send(context.Background(), exec); err != nil {
		t.Fatalf("iteration %d: queue the Exec frame: %v", i, err)
	}
	sentAt := receiveProbeTime(t, sent, "send")
	enqueuedAt := receiveProbeTime(t, enqueued, "enqueue")
	if enqueuedAt.After(sentAt) {
		t.Fatalf("iteration %d: enqueued %v follows sent %v", i, enqueuedAt, sentAt)
	}
}

func newExecProbeConn() *Conn {
	limits := testLimits
	// Keep the idle timer and keepalives outside the fixture's deadlines.
	limits.Keepalive = time.Minute
	limits.IdleTimeout = time.Minute
	return NewConn(context.Background(), "device", 1, limits)
}
