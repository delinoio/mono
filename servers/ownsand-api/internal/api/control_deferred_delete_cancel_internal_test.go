// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

// threeReadyQueues registers three reconciled devices that each hold one
// deferred sandbox delete, and returns their channels with the cursor
// generation.
func threeReadyQueues(t *testing.T, h *cursorHarness) (conns []*hub.Conn, gen uint64) {
	t.Helper()
	h.acquire(0, nil)
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	h.c.deferredDeletes = make(map[*hub.Conn][]events.Event)
	for i, id := range []string{"dev-a", "dev-b", "dev-c"} {
		conn := h.c.S.Hub.Register(context.Background(), id, "org-1")
		conn.SetReconciled()
		conns = append(conns, conn)
		h.c.deferredDeletes[conn] = []events.Event{{
			ID: int64(i + 1), Kind: events.KindSandboxDeleteRequested,
			OrganizationID: "org-1", DeviceID: id, SandboxID: "sb-" + id,
		}}
	}
	return conns, h.c.cursorGen
}

func runningSandbox(_ context.Context, _, sandboxID string) (*sandboxRow, error) {
	return &sandboxRow{ID: sandboxID, AgentState: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, DeletePending: true}, nil
}

// An interrupted pass keeps the deletes of the channel it was visiting and of
// the channels it never reached, whatever order it claimed them in.
func TestDrainDeferredDeletesCancellationKeepsUnvisitedQueues(t *testing.T) {
	t.Parallel()
	h := newCursorHarness(t, 0)
	conns, gen := threeReadyQueues(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	lookups := 0
	h.c.loadDeleteTarget = func(ctx context.Context, _, _ string) (*sandboxRow, error) {
		lookups++
		cancel() // lease loss during the first lookup
		<-ctx.Done()
		return nil, ctx.Err()
	}
	h.c.drainDeferredDeletes(ctx, nil, gen)
	if lookups != 1 {
		t.Fatalf("lookups = %d, want 1", lookups)
	}
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	for _, conn := range conns {
		if got := len(h.c.deferredDeletes[conn]); got != 1 {
			t.Fatalf("%s: %d deferred deletes, want 1 kept (all: %v)", conn.DeviceID, got, h.c.deferredDeletes)
		}
		if got := conn.PendingOutbound(); got != 0 {
			t.Fatalf("%s: %d delivered commands, want 0", conn.DeviceID, got)
		}
	}
}

// A cancellation before the pass claims anything keeps every queue.
func TestDrainDeferredDeletesAdmissionLossKeepsEveryQueue(t *testing.T) {
	t.Parallel()
	h := newCursorHarness(t, 0)
	conns, gen := threeReadyQueues(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	h.c.loadDeleteTarget = func(ctx context.Context, org, sandboxID string) (*sandboxRow, error) {
		calls++
		return runningSandbox(ctx, org, sandboxID)
	}
	cancel()
	h.c.drainDeferredDeletes(ctx, nil, gen)
	if calls != 0 {
		t.Fatalf("lookups = %d, want 0 after cancellation", calls)
	}
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	if len(h.c.deferredDeletes) != len(conns) {
		t.Fatalf("deferredDeletes = %v, want all %d queues kept", h.c.deferredDeletes, len(conns))
	}
}

// Requeued deletes do not erase a delete that was published to the same
// channel after the pass claimed its queue.
func TestRequeueDeferredKeepsConcurrentlyPublishedEvents(t *testing.T) {
	t.Parallel()
	h := newCursorHarness(t, 0)
	conns, gen := threeReadyQueues(t, h)
	conn := conns[0]
	older := h.c.deferredDeletes[conn]
	newer := events.Event{ID: 9, Kind: events.KindSandboxDeleteRequested, OrganizationID: "org-1", DeviceID: conn.DeviceID, SandboxID: "sb-new"}
	h.c.mu.Lock()
	delete(h.c.deferredDeletes, conn)
	h.c.deferredDeletes[conn] = []events.Event{newer}
	h.c.mu.Unlock()

	h.c.requeueDeferred(conn, gen, older)

	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	got := h.c.deferredDeletes[conn]
	if len(got) != 2 || got[0].ID != older[0].ID || got[1].ID != newer.ID {
		t.Fatalf("deferred = %v, want the requeued event before the newer one", got)
	}
}

// A replaced channel and an old generation cannot regain work.
func TestRequeueDeferredIgnoresReplacedChannelAndOldGeneration(t *testing.T) {
	t.Parallel()
	h := newCursorHarness(t, 0)
	conns, gen := threeReadyQueues(t, h)
	pending := []events.Event{{ID: 7, Kind: events.KindSandboxDeleteRequested, OrganizationID: "org-1", SandboxID: "sb"}}

	replaced := conns[0]
	h.c.S.Hub.Register(context.Background(), replaced.DeviceID, "org-1")
	closed := conns[1]
	h.c.S.Hub.Unregister(closed)
	h.c.mu.Lock()
	for _, conn := range conns {
		delete(h.c.deferredDeletes, conn)
	}
	h.c.mu.Unlock()
	h.c.requeueDeferred(replaced, gen, pending)
	h.c.requeueDeferred(closed, gen, pending)
	h.c.requeueDeferred(conns[2], gen+1, pending)

	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	if len(h.c.deferredDeletes) != 0 {
		t.Fatalf("deferredDeletes = %v, want no work regained", h.c.deferredDeletes)
	}
}
