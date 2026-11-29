// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// newObserveRelay returns a FakeRelay that only has the bookkeeping state, so
// tests drive observe without a Connect stream.
func newObserveRelay() *FakeRelay {
	return &FakeRelay{
		changed:  make(chan struct{}),
		closed:   make(chan struct{}),
		streams:  map[uint64]*RelayStream{},
		received: map[uint64]bool{},
	}
}

func TestFakeRelayWaitFrameFindsFinalFrameAfterClosure(t *testing.T) {
	t.Parallel()

	r := newObserveRelay()
	feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "grant"})
	want := datapath.MustNewFrame(1, "sandbox", &ownsandv1.RelayStreamClose{})
	cause := errors.New("receive failed")
	ready := make(chan struct{})
	sent := false
	go r.read(func() (*ownsandv1.ConnectResponse, error) {
		if sent {
			return nil, cause
		}
		<-ready
		sent = true
		return &ownsandv1.ConnectResponse{Frame: want}, nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	match := func(f *ownsandv1.DataFrame) bool { return f.GetRelayStreamClose() != nil }
	frame, err := r.waitFrame(ctx, "stream close", func(f *ownsandv1.DataFrame) bool {
		if f.GetRelayStreamOpen() != nil {
			close(ready)
			select {
			case <-r.Closed():
			case <-ctx.Done():
			}
		}
		return match(f)
	})
	if err != nil || frame != want {
		t.Fatalf("wait racing with closure returned %v, %v, want stream close", frame, err)
	}
	buffered, err := r.waitFrame(ctx, "buffered stream close", match)
	if err != nil || buffered != frame {
		t.Fatalf("wait after closure returned %v, %v, want the buffered frame", buffered, err)
	}
}

func TestFakeRelayWaitFrameReportsReceiveError(t *testing.T) {
	t.Parallel()

	r := newObserveRelay()
	feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "grant"})
	cause := errors.New("receive failed")
	ready := make(chan struct{})
	go r.read(func() (*ownsandv1.ConnectResponse, error) {
		<-ready
		return nil, cause
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	frame, err := r.waitFrame(ctx, "stream close", func(f *ownsandv1.DataFrame) bool {
		close(ready)
		return f.GetRelayStreamClose() != nil
	})
	if frame != nil || !errors.Is(err, cause) {
		t.Fatalf("wait for a missing frame returned %v, %v, want receive error %v", frame, err, cause)
	}
}

// feed passes one frame through observe, like read does, and reports whether
// the frame would dispatch OnRequest.
func feed(r *FakeRelay, streamID uint64, payload proto.Message) (dispatched bool) {
	f := datapath.MustNewFrame(streamID, "sandbox", payload)
	_, _, first, ch := r.observe(f)
	close(ch)
	return first
}

func hasBookkeeping(r *FakeRelay, id uint64) (stream, received bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, stream = r.streams[id]
	_, received = r.received[id]
	return stream, received
}

func TestObserveDispatchesTheFirstRequestOfAnActiveStreamOnce(t *testing.T) {
	r := newObserveRelay()
	feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "grant"})
	if !feed(r, 1, &ownsandv1.ExecRequest{}) {
		t.Fatal("first request of an active stream was not dispatched")
	}
	if feed(r, 1, &ownsandv1.ExecRequest{}) {
		t.Fatal("second request of the stream was dispatched")
	}
}

func TestObserveRetiresStreamOnTerminalFrame(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal proto.Message
	}{
		{"close", &ownsandv1.RelayStreamClose{}},
		{"error", &ownsandv1.ErrorDetail{Message: "failed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newObserveRelay()
			feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "grant"})
			if stream, _ := hasBookkeeping(r, 1); !stream {
				t.Fatal("stream was not registered on open")
			}
			feed(r, 1, tc.terminal)
			if stream, received := hasBookkeeping(r, 1); stream || received {
				t.Fatalf("after the terminal frame: streams entry = %v, received entry = %v, want neither", stream, received)
			}
			if feed(r, 1, &ownsandv1.ExecRequest{}) {
				t.Fatal("a first request after the terminal frame was dispatched")
			}
			if stream, received := hasBookkeeping(r, 1); stream || received {
				t.Fatalf("request after the terminal frame recreated bookkeeping: streams = %v, received = %v", stream, received)
			}
			if got := len(r.Frames()); got != 3 {
				t.Fatalf("history has %d frames, want 3 including the terminal frame", got)
			}
			if !proto.Equal(r.Frames()[1], datapath.MustNewFrame(1, "sandbox", tc.terminal)) {
				t.Fatal("history does not hold the terminal frame at its position")
			}
		})
	}
}

func TestObserveRetiresStreamAfterItsFirstRequest(t *testing.T) {
	r := newObserveRelay()
	feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "grant"})
	if !feed(r, 1, &ownsandv1.ExecRequest{}) {
		t.Fatal("first request was not dispatched")
	}
	if _, received := hasBookkeeping(r, 1); !received {
		t.Fatal("first request was not recorded")
	}
	feed(r, 1, &ownsandv1.RelayStreamClose{})
	if stream, received := hasBookkeeping(r, 1); stream || received {
		t.Fatalf("after close: streams = %v, received = %v, want neither", stream, received)
	}
}

func TestObserveTerminalFrameLeavesOtherStreamsActive(t *testing.T) {
	r := newObserveRelay()
	feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "one"})
	feed(r, 2, &ownsandv1.RelayStreamOpen{GrantId: "two"})
	feed(r, 1, &ownsandv1.RelayStreamClose{})
	if feed(r, 1, &ownsandv1.ExecRequest{}) {
		t.Fatal("request on the closed stream was dispatched")
	}
	if !feed(r, 2, &ownsandv1.ExecRequest{}) {
		t.Fatal("request on the other stream was not dispatched")
	}
	if feed(r, 2, &ownsandv1.ExecRequest{}) {
		t.Fatal("other stream dispatched its first request twice")
	}
	if stream, _ := hasBookkeeping(r, 2); !stream {
		t.Fatal("closing stream 1 retired stream 2")
	}
}
