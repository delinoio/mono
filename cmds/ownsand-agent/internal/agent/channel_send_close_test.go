// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
)

// TestConnSendRefusesEnvelopeWhenClosedDuringSend pauses a sender that saw an
// open connection and closes the connection before the envelope is admitted.
func TestConnSendRefusesEnvelopeWhenClosedDuringSend(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := newTestConn(1, cancel)
	paused := make(chan struct{})
	resume := make(chan struct{})
	c.beforeAdmit = func() {
		close(paused)
		<-resume
	}
	sent := make(chan bool, 1)
	go func() { sent <- c.Send(heartbeatEnvelope()) }()

	<-paused
	c.close()
	close(resume)

	if <-sent {
		t.Fatal("Send returned true although the connection closed before admission")
	}
	if len(c.queue) != 0 {
		t.Fatalf("closed connection retains %d envelopes, want 0", len(c.queue))
	}
	if ctx.Err() == nil {
		t.Fatal("close did not cancel the stream context")
	}
}

// TestConnSendConcurrentWithCloseAcceptsNothingAfterClosure checks that the
// queue does not grow after close returned, and that it holds exactly the
// envelopes for which Send returned true.
func TestConnSendConcurrentWithCloseAcceptsNothingAfterClosure(t *testing.T) {
	t.Parallel()
	const rounds, senders, sends = 200, 8, 4
	env := heartbeatEnvelope()
	for range rounds {
		c := newTestConn(senders*sends, func() {})
		start := make(chan struct{})
		var accepted atomic.Int64
		var wg sync.WaitGroup
		for range senders {
			wg.Go(func() {
				<-start
				for range sends {
					if c.Send(env) {
						accepted.Add(1)
					}
				}
			})
		}
		close(start)
		c.close()
		atClose := len(c.queue)
		wg.Wait()
		if len(c.queue) != atClose {
			t.Fatalf("queue grew from %d to %d envelopes after close", atClose, len(c.queue))
		}
		if int(accepted.Load()) != atClose {
			t.Fatalf("Send accepted %d envelopes, the queue holds %d", accepted.Load(), atClose)
		}
	}
}
