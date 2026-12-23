// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestReadFileServedPeerAttemptEndsCapacityRetryWindow checks that a peer
// attempt that the agent served ends the retry window that an earlier capacity
// rejection started. The served attempt stays quiet (a keepalive, no chunk) for
// longer than the whole window. A channel failure then moves the read to the
// relay, where a fresh recovery continues the same read_id from the next
// undelivered offset. The stale window must neither stop the grant renewal nor
// replace the failure.
func TestReadFileServedPeerAttemptEndsCapacityRetryWindow(t *testing.T) {
	t.Parallel()
	const window = 300 * time.Millisecond
	for _, tc := range []struct {
		name string
		// first is the number of peer requests that deliver a chunk and end
		// the session before the capacity rejection.
		first   int
		offsets []int64
	}{
		{name: "NoBytesDelivered", first: 0, offsets: []int64{0, 0}},
		{name: "AfterDeliveredBytes", first: 1, offsets: []int64{0, 10, 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			cp.agent.readChunk = 10
			want := randomBytes(t, 35)
			cp.agent.setFile("/f", want)
			c := cp.client(t, TransportAuto)
			c.timing.recoveryWindow = window
			s := cp.handle(t, c)
			cp.p2pScript = func(n int) p2pAction {
				switch {
				case n <= tc.first:
					return p2pAction{endAfter: 1, reason: ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED}
				case n == tc.first+1:
					return p2pAction{raw: peerCapacityFrame}
				case n == tc.first+2:
					// The served attempt: once the client queued the
					// keepalive, keep it open past the whole window and then
					// fail the data channel.
					sess := s.installedSession()
					observed := tapReadKeepalive(t, s, 0)
					return p2pAction{afterReadKeepalive: func(sendErr error) {
						if sendErr != nil {
							t.Errorf("the agent could not send the read keepalive: %v", sendErr)
						}
						select {
						case <-observed:
						case <-time.After(10 * time.Second):
							t.Error("the client did not receive the read keepalive before the timeout")
						}
						time.Sleep(2 * window)
						sess.end(&errP2PFailed{cause: errors.New("test data channel failure")})
					}}
				}
				return p2pAction{}
			}
			var buf bytes.Buffer
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			size, err := s.ReadFile(ctx, "/f", &buf)
			if err != nil || size != int64(len(want)) || !bytes.Equal(buf.Bytes(), want) {
				t.Fatalf("ReadFile = %d, %v (buffer %d bytes), want the whole file on the relay", size, err, buf.Len())
			}
			if len(cp.authRequests()) == 0 {
				t.Error("AuthorizeRelay was not called, want the relay continuation")
			}
			if s.Transport() != ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY {
				t.Errorf("transport = %v, want the relay", s.Transport())
			}
			// The raw capacity rejection is not recorded. The last request is
			// the relay continuation with the same read_id.
			checkReadRequests(t, cp, tc.offsets)
		})
	}
}

// TestReadFileRepeatedPeerCapacityRejectionsEndAtRetryDeadline checks the bound
// that the served-attempt rule keeps: a peer that rejects every attempt at
// capacity and never serves one ends the read at the original retry window,
// with the capacity failure in the error chain.
func TestReadFileRepeatedPeerCapacityRejectionsEndAtRetryDeadline(t *testing.T) {
	t.Parallel()
	const window = 300 * time.Millisecond
	cp := newFakeCP(t)
	cp.agent.setFile("/f", randomBytes(t, 35))
	c := cp.client(t, TransportAuto)
	c.timing.recoveryWindow = window
	s := cp.handle(t, c)
	cp.p2pScript = func(int) p2pAction { return p2pAction{raw: peerCapacityFrame} }
	var buf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	begin := time.Now()
	size, err := s.ReadFile(ctx, "/f", &buf)
	elapsed := time.Since(begin)
	var dp *DataPathError
	var last *connect.Error
	if size != 0 || buf.Len() != 0 || !errors.As(err, &dp) || !errors.Is(err, errRecoveryDeadline) ||
		!errors.As(err, &last) || last.Code() != connect.CodeResourceExhausted {
		t.Fatalf("ReadFile = %d, %v, want a DataPathError with the recovery deadline and the capacity failure", size, err)
	}
	if elapsed < window || elapsed > 10*window {
		t.Errorf("ReadFile ended after %v, want about the window of %v", elapsed, window)
	}
	if len(cp.authRequests()) != 0 {
		t.Errorf("AuthorizeRelay called %d times, want none", len(cp.authRequests()))
	}
}
