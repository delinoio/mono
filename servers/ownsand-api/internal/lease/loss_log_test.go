// SPDX-License-Identifier: FSL-1.1-ALv2

package lease

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// lossLogGate records the reason of every lease_lost record and keeps the
// record from returning until release is closed, as a blocked log output does.
type lossLogGate struct {
	slog.Handler
	release chan struct{}
	entered chan string
}

// Enabled overrides the embedded discard handler, which would skip Handle.
func (g lossLogGate) Enabled(context.Context, slog.Level) bool { return true }

func (g lossLogGate) Handle(ctx context.Context, r slog.Record) error {
	if r.Message != "lease_lost" {
		return nil
	}
	var reason string
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "reason" {
			reason = a.Value.String()
		}
		return true
	})
	g.entered <- reason
	<-g.release
	return nil
}

// TestLossRunsOnLoseWhileLogBlocked checks that every path that ends an
// ownership period runs OnLose without waiting for the lease_lost record.
func TestLossRunsOnLoseWhileLogBlocked(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		reason string
		lose   func(l *Lease, clock *testClock)
	}{
		{reasonReleased, func(l *Lease, _ *testClock) { l.lose(reasonReleased) }},
		{reasonExpired, func(l *Lease, clock *testClock) {
			clock.Advance(TTL)
			l.expireIfDue(nil)
		}},
		{reasonNotHolder, func(l *Lease, _ *testClock) {
			epoch, _, _ := l.snapshot()
			l.applyRenewal(context.Background(), epoch, false, reasonNotHolder, time.Time{})
		}},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			gate := lossLogGate{
				Handler: slog.DiscardHandler,
				release: make(chan struct{}),
				entered: make(chan string, 1),
			}
			closed := make(chan struct{})
			l := &Lease{InstanceID: "test", Logger: slog.New(gate), DeadlineNow: clock.Now,
				OnLose: func() { close(closed) }}
			acquireFor(t, l, clock.Now().Add(TTL))

			done := make(chan struct{})
			go func() {
				defer close(done)
				tc.lose(l, clock)
			}()
			release := sync.OnceFunc(func() {
				close(gate.release)
				<-done
			})
			defer release()

			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Fatal("OnLose did not run while the lease_lost record was blocked")
			}
			select {
			case reason := <-gate.entered:
				if reason != tc.reason {
					t.Fatalf("lease_lost reason = %q, want %q", reason, tc.reason)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the loss was not logged")
			}
			release()
		})
	}
}
