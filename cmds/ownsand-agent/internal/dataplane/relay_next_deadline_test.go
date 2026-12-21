// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"testing"
	"testing/synctest"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func connKeepaliveFrame() *ownsandv1.DataFrame {
	return &ownsandv1.DataFrame{
		Kind:    ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE,
		Payload: &ownsandv1.DataFrame_RelayKeepalive{RelayKeepalive: &ownsandv1.RelayKeepalive{}},
	}
}

func execKeepaliveFrame(id uint64) *ownsandv1.DataFrame {
	return &ownsandv1.DataFrame{
		Kind:     ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_EVENT,
		StreamId: id,
		Payload: &ownsandv1.DataFrame_ExecEvent{ExecEvent: &ownsandv1.ExecEvent{
			Event: &ownsandv1.ExecEvent_Keepalive{Keepalive: &ownsandv1.Keepalive{}},
		}},
	}
}

func execFrame(id uint64) *ownsandv1.DataFrame {
	return &ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_EVENT, StreamId: id}
}

// skippedFrameSchedule is the finite synthetic schedule of the deadline test.
// Skipped frames arrive every relayFrameWait/10 until skippedUntil, which lies
// past the relayFrameWait boundary, and one matching frame arrives at
// matchAt. A receiver that restarts its timer after each skipped frame would
// return that matching frame, so the test fails at its frame assertion
// instead of waiting for an endless feeder.
const (
	skippedInterval = relayFrameWait / 10
	skippedUntil    = relayFrameWait + 2*time.Second
	matchAt         = relayFrameWait + 4*time.Second
)

// feedSchedule offers skip() every skippedInterval until skippedUntil and then
// match() at matchAt, all measured from the call. It returns when the schedule
// ends or stop closes, including while it waits to send, and closes done on
// return so the caller can join it.
func feedSchedule(rc *relayConn, stop <-chan struct{}, done chan<- struct{}, skip, match func() *ownsandv1.DataFrame) {
	defer close(done)
	start := time.Now()
	offer := func(at time.Duration, make func() *ownsandv1.DataFrame) bool {
		timer := time.NewTimer(at - time.Since(start))
		defer timer.Stop()
		select {
		case <-stop:
			return false
		case <-timer.C:
		}
		select {
		case rc.frames <- make():
			return true
		case <-stop:
			return false
		}
	}
	for at := skippedInterval; at <= skippedUntil; at += skippedInterval {
		if !offer(at, skip) {
			return
		}
	}
	offer(matchAt, match)
}

// TestRelayConnWaitIsBoundedPerCall pins one deadline per next or nextOn call:
// a steady stream of skipped frames must not keep the wait alive past
// relayFrameWait. The synthetic clock makes the 20 s bound exact. The feeder
// follows a finite schedule and a matching frame arrives after the bound, so
// a regression that renews the timer per skipped frame fails the frame
// assertion below instead of hanging the test.
func TestRelayConnWaitIsBoundedPerCall(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		wait func(rc *relayConn, deadline <-chan time.Time) (*ownsandv1.DataFrame, bool)
		skip func() *ownsandv1.DataFrame
	}{
		{
			name: "connection keepalives are skipped by recv",
			wait: func(rc *relayConn, d <-chan time.Time) (*ownsandv1.DataFrame, bool) { return rc.recv(d) },
			skip: connKeepaliveFrame,
		},
		{
			name: "frames of other streams are skipped by recvOn",
			wait: func(rc *relayConn, d <-chan time.Time) (*ownsandv1.DataFrame, bool) { return rc.recvOn(d, 7) },
			skip: func() *ownsandv1.DataFrame { return execFrame(8) },
		},
		{
			name: "exec keepalives are skipped by recvOn",
			wait: func(rc *relayConn, d <-chan time.Time) (*ownsandv1.DataFrame, bool) { return rc.recvOn(d, 7) },
			skip: func() *ownsandv1.DataFrame { return execKeepaliveFrame(7) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				rc := &relayConn{t: t, frames: make(chan *ownsandv1.DataFrame, 4096)}
				stop := make(chan struct{})
				done := make(chan struct{})
				go feedSchedule(rc, stop, done, tc.skip, func() *ownsandv1.DataFrame { return execFrame(7) })
				// Stop and join the feeder on success and on failure.
				defer func() {
					close(stop)
					<-done
				}()

				start := time.Now()
				deadline := time.NewTimer(relayFrameWait)
				defer deadline.Stop()
				f, ok := tc.wait(rc, deadline.C)
				if ok {
					t.Fatalf("wait returned frame %v, want the deadline to fire", f)
				}
				if got := time.Since(start); got != relayFrameWait {
					t.Fatalf("wait lasted %v, want exactly %v", got, relayFrameWait)
				}
			})
		})
	}
}

// TestRelayConnReturnsMatchingFrameInsideDeadline checks that the helpers still
// return the frame they always returned: the first non-keepalive frame for
// recv and the first frame of the requested stream for recvOn, even after
// skipped frames arrived.
func TestRelayConnReturnsMatchingFrameInsideDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		rc := &relayConn{t: t, frames: make(chan *ownsandv1.DataFrame, 16)}
		echo := &ownsandv1.DataFrame{
			Kind:    ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE,
			Payload: &ownsandv1.DataFrame_RelayKeepalive{RelayKeepalive: &ownsandv1.RelayKeepalive{EchoRequested: true}},
		}
		want := execFrame(7)
		go func() {
			time.Sleep(relayFrameWait - time.Second)
			rc.frames <- connKeepaliveFrame()
			rc.frames <- execFrame(8)
			rc.frames <- execKeepaliveFrame(7)
			rc.frames <- want
		}()

		// next: the echo-requesting keepalive is returned, not skipped.
		rc.frames <- echo
		if got := rc.next(); got != echo {
			t.Fatalf("next returned %v, want the echo-requesting keepalive", got)
		}
		// nextOn waits for the matching frame, which only arrives late in the
		// window after other frames were skipped.
		if got := rc.nextOn(7); got != want {
			t.Fatalf("nextOn returned %v, want %v", got, want)
		}
	})
}
