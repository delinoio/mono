// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestWriteFileAckAfterCallerDeadline checks that a WriteFile acknowledgement
// handled at or after the caller deadline is rejected while the context still
// reports no error: the write returns context.DeadlineExceeded, neither the
// byte count nor the progress advances for it, and it is not retried.
func TestWriteFileAckAfterCallerDeadline(t *testing.T) {
	t.Parallel()
	const chunk = datapath.MaxFileChunkSize
	for _, transport := range []struct {
		name string
		tr   Transport
	}{
		{name: "relay", tr: TransportRelay},
		{name: "peer", tr: TransportPeerToPeer},
	} {
		for _, tc := range []struct {
			name         string
			lateAck      int // the write request whose reply is late, from 1
			wantBytes    int64
			wantProgress []int64
		}{
			{name: "intermediate_chunk", lateAck: 1},
			{name: "final_chunk", lateAck: 2, wantBytes: chunk, wantProgress: []int64{chunk}},
		} {
			t.Run(transport.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				cp := newFakeCP(t)
				ctx := &elapsedDeadlineCtx{Context: t.Context()}
				// The deadline passes while the agent answers, before the SDK
				// can receive the reply.
				cp.agent.mutateWriteReply = func(attempt int, _ *ownsandv1.WriteFileResponse) {
					if attempt == tc.lateAck {
						ctx.elapse()
					}
				}
				c := cp.client(t, transport.tr)
				// Only the caller deadline may end a write here: the short
				// attempt deadline of the test timing can expire on a loaded
				// runner and resend the chunk.
				c.timing.writeAttemptDeadline = agentGateTimeout
				s := cp.handle(t, c)
				var progress []int64
				n, err := s.WriteFile(ctx, "/w", bytes.NewReader(make([]byte, chunk+1)), WriteOptions{
					Mode:       0o644,
					OnProgress: func(n int64) { progress = append(progress, n) },
				})
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("got %v, want context.DeadlineExceeded", err)
				}
				if ctx.Err() != nil {
					t.Fatalf("the test context ended with %v; the case needs a context that is not yet canceled", ctx.Err())
				}
				if n != tc.wantBytes {
					t.Fatalf("acknowledged %d bytes, want %d", n, tc.wantBytes)
				}
				if !slices.Equal(progress, tc.wantProgress) {
					t.Fatalf("progress = %v, want %v", progress, tc.wantProgress)
				}
				if got := len(cp.agent.writeRequests()); got != tc.lateAck {
					t.Fatalf("got %d write requests, want %d (no retry after the caller deadline)", got, tc.lateAck)
				}
			})
		}
	}
}
