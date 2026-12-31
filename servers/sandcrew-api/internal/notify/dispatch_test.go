// SPDX-License-Identifier: FSL-1.1-ALv2

package notify

import (
	"context"
	"strconv"
	"testing"
	"time"
)

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for dispatcher")
		var zero T
		return zero
	}
}

func waitForDispatch(t *testing.T, d *Dispatcher) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		d.Wait()
		close(done)
	}()
	receive(t, done)
}

func TestDispatcherOwnerLimit(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	starts := make(chan string, 101)
	release := make(chan struct{})
	d := newDispatcher(ctx, func(ctx context.Context, session string, _ Reason) error {
		starts <- session
		if session == "other" {
			return nil
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})

	for i := range 100 {
		d.Notify("busy", strconv.Itoa(i), TurnEnded)
	}
	d.Notify("quiet", "other", TurnEnded)

	delivered := make(map[string]bool)
	for range 3 {
		delivered[receive(t, starts)] = true
	}
	if !delivered["0"] || !delivered["1"] || !delivered["other"] {
		t.Fatalf("started with busy owner's deliveries blocked: %v", delivered)
	}

	close(release)
	waitForDispatch(t, d)
	if len(starts) != 98 {
		t.Fatalf("remaining busy owner deliveries = %d, want 98", len(starts))
	}
}

func TestDispatcherCoalescesPendingAndActiveKeys(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	starts := make(chan deliveryKey, 5)
	release := make(chan struct{})
	d := newDispatcher(ctx, func(ctx context.Context, session string, reason Reason) error {
		select {
		case starts <- deliveryKey{session: session, reason: reason}:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})

	const owner = "owner"
	d.Notify(owner, "session", TurnEnded)
	if got := receive(t, starts); got != (deliveryKey{"session", TurnEnded}) {
		t.Fatalf("first delivery = %v", got)
	}
	for range 999 {
		d.Notify(owner, "session", TurnEnded)
	}
	d.Notify(owner, "session", PermissionRequested)
	if got := receive(t, starts); got != (deliveryKey{"session", PermissionRequested}) {
		t.Fatalf("second delivery = %v, want distinct reason", got)
	}

	for range 999 {
		d.Notify(owner, "other-session", TurnEnded)
	}
	close(release)
	waitForDispatch(t, d)
	if len(starts) != 2 {
		t.Fatalf("remaining deliveries = %d, want 2", len(starts))
	}
	delivered := map[deliveryKey]bool{<-starts: true, <-starts: true}
	if !delivered[deliveryKey{"session", TurnEnded}] || !delivered[deliveryKey{"other-session", TurnEnded}] {
		t.Fatalf("remaining deliveries = %v, want a follow-up and one delivery of the queued key", delivered)
	}
}

func TestDispatcherGlobalLimitAndCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	starts := make(chan string, 34)
	d := newDispatcher(ctx, func(ctx context.Context, session string, _ Reason) error {
		starts <- session
		<-ctx.Done()
		return ctx.Err()
	})

	for i := range 33 {
		id := strconv.Itoa(i)
		d.Notify(id, id, TurnEnded)
	}
	delivered := make(map[string]bool)
	for range 32 {
		delivered[receive(t, starts)] = true
	}
	if len(delivered) != 32 || delivered["32"] {
		t.Fatalf("deliveries before cancellation = %v, want the first 32", delivered)
	}

	d.Notify("0", "0", TurnEnded)
	cancel()
	waitForDispatch(t, d)

	d.Notify("late", "late", TurnEnded)
	waitForDispatch(t, d)
	if len(starts) != 0 {
		t.Fatalf("additional deliveries after cancellation = %d, want 0", len(starts))
	}
	if len(d.owners) != 0 || len(d.ready) != 0 {
		t.Fatal("dispatcher retained queued work after cancellation")
	}
}
