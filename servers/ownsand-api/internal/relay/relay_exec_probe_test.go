// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const execProbeTimeout = 2 * time.Second

// receiveProbeTime waits for one observation on ch. A probe channel that is
// closed without a value means the watched frame never reached the stage, so
// the zero time a plain receive would return must not stand in for a real
// observation: that would let an ordering assertion pass or fail on a bogus
// timestamp. The fake-able fatalfer lets a control test observe the failure.
func receiveProbeTime(t fatalfer, ch <-chan time.Time, stage string) time.Time {
	t.Helper()
	select {
	case at, ok := <-ch:
		if !ok {
			t.Fatalf("the %s observation channel closed without a timestamp (the Exec frame never reached the %s stage)", stage, stage)
			return time.Time{}
		}
		return at
	case <-time.After(execProbeTimeout):
		t.Fatalf("timed out waiting for the %s observation", stage)
		return time.Time{}
	}
}

func TestReceiveProbeTimeRejectsClosedEmptyChannel(t *testing.T) {
	t.Parallel()
	ch := make(chan time.Time)
	close(ch)
	rec := &recordingFatalfer{}
	if got := receiveProbeTime(rec, ch, "enqueue"); !got.IsZero() {
		t.Fatalf("receiveProbeTime = %v, want the zero time after the failure", got)
	}
	if len(rec.messages) != 1 || !strings.Contains(rec.messages[0], "enqueue") ||
		!strings.Contains(rec.messages[0], "closed without a timestamp") {
		t.Fatalf("diagnostics = %q, want one closed-channel diagnostic naming the enqueue stage", rec.messages)
	}
}

func TestReceiveProbeTimeReturnsBufferedValueFromClosedChannel(t *testing.T) {
	t.Parallel()
	want := time.Unix(1700000000, 0)
	ch := make(chan time.Time, 1)
	ch <- want
	close(ch)
	rec := &recordingFatalfer{}
	if got := receiveProbeTime(rec, ch, "send"); !got.Equal(want) {
		t.Fatalf("receiveProbeTime = %v, want %v", got, want)
	}
	if len(rec.messages) != 0 {
		t.Fatalf("diagnostics = %q, want none for a buffered value", rec.messages)
	}
	// The value is consumed once; the closed channel then reports a failure.
	if got := receiveProbeTime(rec, ch, "send"); !got.IsZero() || len(rec.messages) != 1 {
		t.Fatalf("second receive = %v with diagnostics %q, want the zero time and one diagnostic", got, rec.messages)
	}
}

func TestReceiveProbeTimeKeepsTimeoutForOpenChannel(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		rec := &recordingFatalfer{}
		start := time.Now()
		got := receiveProbeTime(rec, make(chan time.Time), "send")
		if !got.IsZero() {
			t.Fatalf("receiveProbeTime = %v, want the zero time after the timeout", got)
		}
		if elapsed := time.Since(start); elapsed != execProbeTimeout {
			t.Fatalf("waited %v, want %v", elapsed, execProbeTimeout)
		}
		if len(rec.messages) != 1 || !strings.Contains(rec.messages[0], "timed out waiting for the send observation") {
			t.Fatalf("diagnostics = %q, want one timeout diagnostic", rec.messages)
		}
	})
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
