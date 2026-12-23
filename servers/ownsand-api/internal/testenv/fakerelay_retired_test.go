// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// observeOpen passes one stream open frame through observe and reports whether
// the fake admitted it, which is when read sends the first window update.
func observeOpen(r *FakeRelay, id uint64, grantID string) (opened bool) {
	f := datapath.MustNewFrame(id, "sandbox", &ownsandv1.RelayStreamOpen{GrantId: grantID})
	_, opened, _, ch := r.observe(f)
	close(ch)
	return opened
}

func TestObserveIgnoresAnOpenForARetiredStreamID(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		terminal proto.Message
	}{
		{"close", &ownsandv1.RelayStreamClose{}},
		{"error", &ownsandv1.ErrorDetail{Message: "failed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newObserveRelay()
			observeOpen(r, 1, "one")
			observeOpen(r, 2, "two")
			feed(r, 1, tc.terminal)

			if observeOpen(r, 1, "reused") {
				t.Fatal("an open for a retired stream ID was admitted")
			}
			if feed(r, 1, &ownsandv1.ExecRequest{}) {
				t.Fatal("a request was dispatched through a retired stream ID")
			}
			if stream, received := hasBookkeeping(r, 1); stream || received {
				t.Fatalf("retired stream ID has bookkeeping: streams = %v, received = %v", stream, received)
			}

			// The retired ID does not affect the other stream or a new ID.
			if !feed(r, 2, &ownsandv1.ExecRequest{}) {
				t.Fatal("request on the other stream was not dispatched")
			}
			if !observeOpen(r, 3, "three") {
				t.Fatal("an open for a new increasing stream ID was not admitted")
			}
			if !feed(r, 3, &ownsandv1.ExecRequest{}) {
				t.Fatal("first request of the new stream was not dispatched")
			}

			// The history keeps the ignored open for the waiters.
			frames := r.Frames()
			if got := len(frames); got != 8 {
				t.Fatalf("history has %d frames, want 8", got)
			}
			if got := frames[3].GetRelayStreamOpen().GetGrantId(); got != "reused" {
				t.Fatalf("history frame 3 is the open of grant %q, want the ignored open", got)
			}
		})
	}
}

func TestObserveIgnoresAnOpenThatDoesNotIncreaseTheStreamID(t *testing.T) {
	t.Parallel()

	r := newObserveRelay()
	if !observeOpen(r, 5, "five") {
		t.Fatal("the first open was not admitted")
	}
	// An ID below the highest one was never opened, but the agent drops it too.
	if observeOpen(r, 3, "lower") {
		t.Fatal("an open below the highest stream ID was admitted")
	}
	if feed(r, 3, &ownsandv1.ExecRequest{}) {
		t.Fatal("a request was dispatched through the lower stream ID")
	}

	// A second open of an active stream does not replace the stream and does
	// not let it dispatch a second request.
	if !feed(r, 5, &ownsandv1.ExecRequest{}) {
		t.Fatal("first request of the active stream was not dispatched")
	}
	if observeOpen(r, 5, "repeated") {
		t.Fatal("a repeated open of an active stream was admitted")
	}
	if feed(r, 5, &ownsandv1.ExecRequest{}) {
		t.Fatal("the repeated open let the stream dispatch a second request")
	}
	r.mu.Lock()
	grantID := r.streams[5].GrantID
	r.mu.Unlock()
	if grantID != "five" {
		t.Fatalf("active stream belongs to grant %q, want five", grantID)
	}
}
