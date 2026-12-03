// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"sync"
	"testing"
)

// closeOrderRecorder records the order of stream operations.
type closeOrderRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *closeOrderRecorder) add(e string) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

func (r *closeOrderRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

// TestCloseStreamOrderedJoinsReaderBeforeCloseResponse covers the shared
// close path of FakeAgent.Close and FakeRelay.Close. The fixture reader sits
// in a Receive that only returns on cancellation.
func TestCloseStreamOrderedJoinsReaderBeforeCloseResponse(t *testing.T) {
	t.Parallel()

	for _, what := range []string{"the fake agent channel", "the fake relay connection"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			rec := &closeOrderRecorder{}
			ctx, cancel := context.WithCancel(context.Background())
			closed := make(chan struct{})
			go func() {
				defer close(closed)
				<-ctx.Done() // Receive returns only after cancellation.
				rec.add("receive-returned")
			}()
			closeStreamOrdered(t, what, cancel, func() { rec.add("close-request") }, closed, func() { rec.add("close-response") })
			got := rec.snapshot()
			// close-request may run before or after the reader returns;
			// close-response must be last, after receive-returned.
			if len(got) != 3 || got[2] != "close-response" {
				t.Fatalf("operation order = %v, want close-response last, after receive-returned", got)
			}
		})
	}
}
