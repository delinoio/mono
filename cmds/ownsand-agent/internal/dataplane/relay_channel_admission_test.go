// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"context"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// recordingDispatcher records the requests that the relay dispatches.
type recordingDispatcher struct{ requests chan ops.Request }

func (d recordingDispatcher) Handle(_ context.Context, req ops.Request, _ ops.Sink) ops.Outcome {
	d.requests <- req
	return ops.Outcome{Finished: true}
}

func (recordingDispatcher) ExecEnded(string) bool { return false }

// A closed agent channel ends the eligibility of its grants at once, also
// before channelLost removed them.
func TestRelayAdmissionFollowsBoundChannel(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*relay, *rconn, *grant, *fakeChannel, recordingDispatcher) {
		t.Helper()
		ch := newChannel(1)
		g := &grant{
			id: newID(t), sandboxID: newID(t), ch: ch, received: time.Now(),
			expiresIn: time.Hour, deadlineIn: time.Hour, streams: map[*rstream]bool{},
		}
		r, c := newManualConn(t, Timing{}, 4)
		d := recordingDispatcher{requests: make(chan ops.Request, 1)}
		r.d.opts.Dispatcher = d
		r.ch, r.conn, r.limits = ch, c, DefaultRelayLimits()
		r.grants = map[string]*grant{g.id: g}
		c.gen, c.streams = ch.Generation(), map[uint64]*rstream{}
		return r, c, g, ch, d
	}
	open := func(r *relay, c *rconn, g *grant) {
		r.onFrame(c, datapath.MustNewFrame(1, g.sandboxID, &ownsandv1.RelayStreamOpen{
			GrantId: g.id, InitialWindowBytes: datapath.MinWindowSize,
		}))
	}
	request := func(r *relay, c *rconn, g *grant) {
		r.onFrame(c, datapath.MustNewFrame(1, g.sandboxID, &ownsandv1.ExecRequest{}))
	}
	// next returns the frame that admission queued before it returned.
	next := func(t *testing.T, c *rconn) *ownsandv1.DataFrame {
		t.Helper()
		select {
		case f := <-c.out:
			return f
		default:
			t.Fatal("no frame queued")
			return nil
		}
	}

	t.Run("live channel", func(t *testing.T) {
		t.Parallel()
		r, c, g, _, d := setup(t)
		done := make(chan struct{})
		r.requestDone = func() { close(done) }
		open(r, c, g)
		if f := next(t, c); f.GetRelayWindowUpdate() == nil {
			t.Fatalf("open on a live channel: %v", f)
		}
		request(r, c, g)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the request on a live channel was not served")
		}
		if len(d.requests) != 1 {
			t.Fatal("the request on a live channel was not dispatched")
		}
	})
	t.Run("open after closure", func(t *testing.T) {
		t.Parallel()
		r, c, g, ch, _ := setup(t)
		ch.Close()
		open(r, c, g)
		if f := next(t, c); f.GetSessionEnd().GetReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_GRANT_INVALID {
			t.Fatalf("open on a closed channel: %v", f)
		}
		if len(c.streams) != 0 || len(g.streams) != 0 || c.credit != 0 {
			t.Fatal("an open on a closed channel registered a stream")
		}
	})
	t.Run("first request after closure", func(t *testing.T) {
		t.Parallel()
		r, c, g, ch, d := setup(t)
		open(r, c, g)
		next(t, c)
		st := c.streams[1]
		ch.Close()
		request(r, c, g)
		if f := next(t, c); f.GetSessionEnd().GetReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_AGENT_CHANNEL_LOST {
			t.Fatalf("request on a closed channel: %v", f)
		}
		if !st.ended || len(c.streams) != 0 || len(g.streams) != 0 || c.credit != 0 || g.done {
			t.Fatal("the refused request did not end only its stream")
		}
		if len(d.requests) != 0 {
			t.Fatal("a request on a closed channel was dispatched")
		}
		// The later teardown of the channel adds no second terminal frame.
		r.channelLost(ch, time.Now())
		select {
		case f := <-c.out:
			if f != nil {
				t.Fatalf("frame after the session end: %v, want the flush marker", f)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no flush marker")
		}
	})
}
