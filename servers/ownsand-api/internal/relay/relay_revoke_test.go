// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

type nextResult struct {
	f   *ownsandv1.DataFrame
	err error
}

func nextAsync(ctx context.Context, s *Stream) <-chan nextResult {
	out := make(chan nextResult, 1)
	go func() {
		f, err := s.Next(ctx, nil)
		out <- nextResult{f, err}
	}()
	return out
}

func waitNext(t *testing.T, ch <-chan nextResult) nextResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(closeAssertionTimeout):
		t.Fatal("Next did not return in time")
		return nextResult{}
	}
}

// takeStreamKinds takes every queued frame like the writer and returns their kinds.
func takeStreamKinds(c *Conn) []ownsandv1.DataFrameKind {
	var out []ownsandv1.DataFrameKind
	for {
		f, ok := tryTakeOut(c)
		if !ok {
			return out
		}
		if f.GetStreamId() != 0 {
			out = append(out, f.GetKind())
		}
	}
}

func TestRevokeGrantEndsWaitingNext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	c := NewConn(context.Background(), "device", 1, testLimits)
	defer c.Close(ErrConnClosed)
	revoked := openStream(t, c)
	other, err := c.Open(ctx, "other-grant", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	waiting := nextAsync(ctx, revoked)

	c.RevokeGrant("grant")

	if r := waitNext(t, waiting); r.f != nil || !errors.Is(r.err, ErrRevoked) {
		t.Fatalf("Next = %v, %v, want ErrRevoked", r.f, r.err)
	}
	// The agent's session end arrives after the close and is dropped.
	if err := revoked.push(datapath.MustNewFrame(revoked.ID, revoked.SandboxID, &ownsandv1.SessionEnd{Reason: ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED})); err != nil {
		t.Fatal(err)
	}
	if _, err := revoked.Next(ctx, nil); !errors.Is(err, ErrRevoked) {
		t.Fatalf("second Next = %v, want ErrRevoked", err)
	}
	// Both stream open frames leave before the close of the revoked stream.
	kinds := takeStreamKinds(c)
	want := []ownsandv1.DataFrameKind{
		ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_STREAM_OPEN,
		ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_STREAM_OPEN,
		ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_STREAM_CLOSE,
	}
	if len(kinds) != len(want) || kinds[0] != want[0] || kinds[1] != want[1] || kinds[2] != want[2] {
		t.Fatalf("queued frames = %v, want %v", kinds, want)
	}
	if n := c.StreamCount(); n != 1 {
		t.Fatalf("StreamCount = %d, want 1", n)
	}
	if perGrantCount(c, "grant") != 0 || pendingFinals(c) != 0 {
		t.Fatal("the revoked stream kept its admission slots")
	}
	// The other grant's stream is untouched and still ends with the connection,
	// and the revoked stream keeps its own error.
	otherNext := nextAsync(ctx, other)
	c.Close(ErrIdle)
	if r := waitNext(t, otherNext); !errors.Is(r.err, ErrIdle) {
		t.Fatalf("other Next = %v, want ErrIdle", r.err)
	}
	if _, err := revoked.Next(ctx, nil); !errors.Is(err, ErrRevoked) {
		t.Fatalf("Next after the connection closed = %v, want ErrRevoked", err)
	}
}

func TestRevokeGrantDiscardsQueuedFrames(t *testing.T) {
	t.Parallel()
	c := NewConn(context.Background(), "device", 1, testLimits)
	defer c.Close(ErrConnClosed)
	s := openStream(t, c)
	if err := s.push(acceptedFrame(s)); err != nil {
		t.Fatal(err)
	}
	c.RevokeGrant("grant")
	if f, err := s.Next(t.Context(), nil); f != nil || !errors.Is(err, ErrRevoked) {
		t.Fatalf("Next = %v, %v, want ErrRevoked without a frame", f, err)
	}
}

func TestRevokeGrantEndsOpenWaitingForQueue(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	c := NewConn(context.Background(), "device", 1, testLimits)
	fillOutbound(c)
	var workers openWorkers
	cleanupOpenWorkers(t, &workers, c, cancel)
	opening := workers.openAsync(ctx, c, "grant")
	waitStreams(t, c, 1)

	c.RevokeGrant("grant")

	r := waitOpen(t, opening, closeAssertionTimeout)
	if !errors.Is(r.err, ErrRevoked) {
		t.Fatalf("Open = %v, %v, want ErrRevoked", r.s, r.err)
	}
	// The agent never saw the stream, so it gets neither frame.
	if kinds := takeStreamKinds(c); len(kinds) != 0 {
		t.Fatalf("queued stream frames = %v, want none", kinds)
	}
	if c.StreamCount() != 0 || perGrantCount(c, "grant") != 0 || pendingFinals(c) != 0 {
		t.Fatal("the revoked Open kept its admission slots")
	}
}

func TestRevokeGrantDuringOpenAdmission(t *testing.T) {
	t.Parallel()
	c := NewConn(context.Background(), "device", 1, testLimits)
	defer c.Close(ErrConnClosed)
	s, err := c.Open(t.Context(), "grant", "sandbox", WithAdmission(func(context.Context) error {
		c.RevokeGrant("grant")
		return nil
	}))
	if !errors.Is(err, ErrRevoked) {
		t.Fatalf("Open = %v, %v, want ErrRevoked", s, err)
	}
	if kinds := takeStreamKinds(c); len(kinds) != 0 {
		t.Fatalf("queued stream frames = %v, want none", kinds)
	}
	if c.StreamCount() != 0 || perGrantCount(c, "grant") != 0 {
		t.Fatal("the revoked Open kept its admission slots")
	}
}

// The request of a revoked stream may still wait for the agent's credit. The
// unary write then reads ErrRevoked with Next, and a confirmed send of a
// server-streaming call ends with ErrStreamClosed.
func TestRevokeGrantEndsSendWaitingForCredit(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		send func(context.Context, *Stream, *ownsandv1.DataFrame) error
		want error
	}{
		{"write request", func(ctx context.Context, s *Stream, f *ownsandv1.DataFrame) error {
			return s.SendWriteRequest(ctx, f, nil, nil)
		}, nil},
		{"confirmed send", func(ctx context.Context, s *Stream, f *ownsandv1.DataFrame) error {
			return s.SendConfirmed(ctx, f, nil, time.Second)
		}, ErrStreamClosed},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			c := NewConn(context.Background(), "device", 1, testLimits)
			defer c.Close(ErrConnClosed)
			s := openStream(t, c)
			reached := c.WatchCreditWaitForTest(s.ID)
			sent := make(chan error, 1)
			go func() {
				sent <- test.send(ctx, s, datapath.MustNewFrame(0, "", &ownsandv1.ExecRequest{}))
			}()
			select {
			case <-reached:
			case <-time.After(closeAssertionTimeout):
				t.Fatal("the send did not wait for credit")
			}

			c.RevokeGrant("grant")

			select {
			case err := <-sent:
				if !errors.Is(err, test.want) {
					t.Fatalf("send = %v, want %v", err, test.want)
				}
			case <-time.After(closeAssertionTimeout):
				t.Fatal("the send did not return in time")
			}
			if _, err := s.Next(ctx, nil); !errors.Is(err, ErrRevoked) {
				t.Fatalf("Next = %v, want ErrRevoked", err)
			}
		})
	}
}
