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

// feedEvery sends make() into rc.frames every interval until stop closes.
func feedEvery(rc *relayConn, interval time.Duration, stop <-chan struct{}, make func() *ownsandv1.DataFrame) {
	for {
		select {
		case <-stop:
			return
		case <-time.After(interval):
			select {
			case rc.frames <- make():
			case <-stop:
				return
			}
		}
	}
}

// TestRelayConnWaitIsBoundedPerCall pins one deadline per next or nextOn call:
// a steady stream of skipped frames must not keep the wait alive past
// relayFrameWait. The synthetic clock makes the 20 s bound exact.
func TestRelayConnWaitIsBoundedPerCall(t *testing.T) {
	t.Parallel()
	const interval = relayFrameWait / 10 // Each skipped frame arrives well inside the bound.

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
				go feedEvery(rc, interval, stop, tc.skip)
				defer close(stop)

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
