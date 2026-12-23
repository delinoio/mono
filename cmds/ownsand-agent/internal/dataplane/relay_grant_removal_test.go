// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestRelayRemovedGrantAdmitsNoFurtherFrames sends a response at the point
// where a grant removal released the relay lock. The streams of the removed
// grant refuse it, keep the frames admitted earlier ahead of their single
// session end, and an ending by the request worker cannot replace that end.
func TestRelayRemovedGrantAdmitsNoFurtherFrames(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		reason ownsandv1.SessionEndReason
		remove func(t *testing.T, f *revokeFixture, g *grant)
	}{
		{"revocation", ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED,
			func(_ *testing.T, f *revokeFixture, g *grant) { f.r.revoke(g.id) }},
		{"replacement", ownsandv1.SessionEndReason_SESSION_END_REASON_GRANT_REPLACED,
			func(t *testing.T, f *revokeFixture, g *grant) {
				// The fixture runs no relay loop and no echo probe.
				f.r.running = true
				f.c.markRecv()
				ack := f.r.grant(newChannel(7), &ownsandv1.RelayGrant{
					GrantId: newID(t), SandboxId: g.sandboxID, ReplacesGrantId: &g.id,
					OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, OperationId: newID(t),
					ExpiresIn: durationpb.New(time.Hour), StreamDeadlineIn: durationpb.New(time.Hour),
				})
				if ack.GetReplacedGrantId() != g.id {
					t.Errorf("replacement ack %v", ack)
				}
			}},
		{"deadline timer", ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED,
			func(_ *testing.T, f *revokeFixture, g *grant) { f.r.expireGrant(g, true) }},
		{"deadline sweep", ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED,
			func(_ *testing.T, f *revokeFixture, g *grant) { f.r.sweep(g.streamDeadline()) }},
		{"channel loss", ownsandv1.SessionEndReason_SESSION_END_REASON_AGENT_CHANNEL_LOST,
			func(_ *testing.T, f *revokeFixture, g *grant) { f.r.channelLost(g.ch, time.Now()) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newRevokeFixture(t, 8)
			g, streams := f.grant(time.Hour, time.Now(), 1, 2)
			// The unrelated grant belongs to another channel generation and
			// ends later, so none of the removals reaches it.
			other, others := f.grant(2*time.Hour, time.Now(), 3)
			other.ch = newChannel(8)
			for _, st := range append(streams, others...) {
				st.send, _ = datapath.NewSendWindow(1 << 20)
			}
			send := func(st *rstream, frame *ownsandv1.DataFrame) error {
				return (relaySink{f.r, st}).Send(context.Background(), frame)
			}
			before := relayStdout(1, "before")
			if err := send(streams[0], before); err != nil {
				t.Fatal(err)
			}
			unrelated := relayStdout(3, "unrelated")
			ran := false
			f.r.grantRemoved = func() {
				ran = true
				for _, st := range streams {
					final := datapath.MustNewFrame(st.id, g.sandboxID, &ownsandv1.ErrorDetail{
						Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE,
					})
					if err := send(st, final); !errors.Is(err, context.Canceled) {
						t.Errorf("send on stream %d after grant removal returned %v, want context.Canceled", st.id, err)
					}
					// The request worker ends the stream after a refused send.
					f.r.finishStream(st, &ops.Outcome{Terminal: true}, nil)
				}
				if err := send(others[0], unrelated); err != nil {
					t.Errorf("send on the unrelated grant: %v", err)
				}
			}

			tc.remove(t, f, g)

			if !ran {
				t.Fatal("the removal did not run the hook")
			}
			next := func() *ownsandv1.DataFrame {
				t.Helper()
				select {
				case frame := <-f.c.out:
					return frame
				case <-time.After(5 * time.Second):
					t.Fatal("no queued frame")
					return nil
				}
			}
			if frame := next(); frame != before {
				t.Fatalf("first frame %v, want the frame admitted before the removal", frame)
			}
			ended := map[uint64]bool{}
			for range streams {
				frame := next()
				if frame.GetSessionEnd().GetReason() != tc.reason || ended[frame.GetStreamId()] {
					t.Fatalf("frame %v, want one %v session end per stream", frame, tc.reason)
				}
				ended[frame.GetStreamId()] = true
			}
			if frame := next(); frame != unrelated {
				t.Fatalf("frame %v, want the frame of the unrelated grant", frame)
			}
			if f.c.ctx.Err() != nil || others[0].ctx.Err() != nil {
				t.Fatalf("connection %v and unrelated stream %v, want both active", f.c.ctx.Err(), others[0].ctx.Err())
			}
		})
	}
}
