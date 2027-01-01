// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

// deferredDeleteFixture registers two reconciled devices that each hold one
// deferred sandbox delete event and returns the generation of the cursor.
func deferredDeleteFixture(t *testing.T, h *cursorHarness) (stalled, healthy *hub.Conn, gen uint64) {
	t.Helper()
	h.acquire(0, nil)
	h.c.S.Timing.DeleteLookupTimeout = 50 * time.Millisecond
	stalled = h.c.S.Hub.Register(context.Background(), "dev-stalled", "org-1")
	healthy = h.c.S.Hub.Register(context.Background(), "dev-healthy", "org-1")
	stalled.SetReconciled()
	healthy.SetReconciled()
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	h.c.deferredDeletes = map[*hub.Conn][]events.Event{
		stalled: {{ID: 1, Kind: events.KindSandboxDeleteRequested, OrganizationID: "org-1", DeviceID: "dev-stalled", SandboxID: "sb-stalled"}},
		healthy: {{ID: 2, Kind: events.KindSandboxDeleteRequested, OrganizationID: "org-1", DeviceID: "dev-healthy", SandboxID: "sb-healthy"}},
	}
	return stalled, healthy, h.c.cursorGen
}

// requireQueuedDelete asserts that conn has exactly one queued envelope and
// that it is a DeleteSandboxCommand for sandboxID. It dequeues the envelope,
// so a later PendingOutbound check sees only commands queued afterwards.
func requireQueuedDelete(t *testing.T, conn *hub.Conn, sandboxID string) {
	t.Helper()
	if got := conn.PendingOutbound(); got != 1 {
		t.Fatalf("%s pending outbound = %d, want 1 delete command", conn.DeviceID, got)
	}
	// The queue holds the envelope already, so this receive does not block.
	env, ok := conn.ReceiveOutbound()
	if !ok {
		t.Fatalf("%s channel closed before the queued command was read", conn.DeviceID)
	}
	if got := env.GetCommand().GetDeleteSandbox().GetSandboxId(); got != sandboxID {
		t.Fatalf("%s command = %v, want a DeleteSandboxCommand for %s", conn.DeviceID, env, sandboxID)
	}
}

// deleteLookups is a fake delete target lookup. The lookup of sb-stalled
// blocks until its context ends or until release is called, so that a fixture
// can free it when the deadline under test is missing.
type deleteLookups struct {
	release  func()
	released chan struct{}

	mu        sync.Mutex
	recovered bool
	counts    map[string]int
}

func newDeleteLookups() *deleteLookups {
	released := make(chan struct{})
	return &deleteLookups{
		release:  sync.OnceFunc(func() { close(released) }),
		released: released,
		counts:   map[string]int{},
	}
}

func (l *deleteLookups) load(ctx context.Context, _, sandboxID string) (*sandboxRow, error) {
	l.mu.Lock()
	l.counts[sandboxID]++
	recovered := l.recovered
	l.mu.Unlock()
	if sandboxID == "sb-stalled" && !recovered {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-l.released:
			return nil, errors.New("the fixture released the stalled lookup")
		}
	}
	// A pending delete of a live sandbox, so deliverDelete queues the
	// command for the agent of the device.
	return &sandboxRow{ID: sandboxID, AgentState: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, DeletePending: true}, nil
}

func (l *deleteLookups) recover() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recovered = true
}

func (l *deleteLookups) count(sandboxID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.counts[sandboxID]
}

// runUnderWatchdog runs drain under a bound that does not depend on the lookup
// deadline under test. When the bound expires, it releases the stalled lookup,
// waits for drain to return and reports the expiry.
func runUnderWatchdog(bound time.Duration, release, drain func()) error {
	done := make(chan struct{})
	go func() {
		defer close(done)
		drain()
	}()
	select {
	case <-done:
		return nil
	case <-time.After(bound):
	}
	release()
	select {
	case <-done:
		return fmt.Errorf("drain was still blocked after %s", bound)
	case <-time.After(5 * time.Second):
		return fmt.Errorf("drain was still blocked after %s and did not return after the lookup was released", bound)
	}
}

func TestDrainDeferredDeletesBoundsStalledLookup(t *testing.T) {
	t.Parallel()
	h := newCursorHarness(t, 0)
	stalled, healthy, gen := deferredDeleteFixture(t, h)

	lookups := newDeleteLookups()
	h.c.loadDeleteTarget = lookups.load

	err := runUnderWatchdog(5*time.Second, lookups.release, func() {
		h.c.drainDeferredDeletes(context.Background(), nil, gen)
	})
	if err != nil {
		t.Fatalf("%v, want it bounded by the lookup timeout", err)
	}
	if healthyCount, stalledCount := lookups.count("sb-healthy"), lookups.count("sb-stalled"); healthyCount != 1 || stalledCount != 1 {
		t.Fatalf("lookups = healthy %d, stalled %d, want one per sandbox (the other delete advanced)", healthyCount, stalledCount)
	}
	h.c.mu.Lock()
	pending := h.c.deferredDeletes[stalled]
	_, healthyPending := h.c.deferredDeletes[h.c.S.Hub.Get("dev-healthy")]
	h.c.mu.Unlock()
	if len(pending) != 1 || pending[0].ID != 1 {
		t.Fatalf("stalled device pending = %v, want event 1 kept on its channel", pending)
	}
	if healthyPending {
		t.Fatal("the healthy device's delete stayed pending")
	}
	// The healthy delete reached its own channel; the stalled one queued
	// nothing while its lookup timed out.
	requireQueuedDelete(t, healthy, "sb-healthy")
	if got := stalled.PendingOutbound(); got != 0 {
		t.Fatalf("stalled pending outbound = %d, want 0 while its lookup stalls", got)
	}

	lookups.recover()
	h.c.drainDeferredDeletes(context.Background(), nil, gen)
	h.c.mu.Lock()
	left := len(h.c.deferredDeletes)
	h.c.mu.Unlock()
	if left != 0 {
		t.Fatalf("deferredDeletes has %d entries after recovery, want 0", left)
	}
	requireQueuedDelete(t, stalled, "sb-stalled")
	if got := healthy.PendingOutbound(); got != 0 {
		t.Fatalf("healthy pending outbound = %d, want 0 (its delete was sent once)", got)
	}
	if got := lookups.count("sb-stalled"); got != 2 {
		t.Fatalf("stalled lookups = %d, want 2 (retried after recovery)", got)
	}
	if got := lookups.count("sb-healthy"); got != 1 {
		t.Fatalf("healthy lookups = %d, want 1 (not delivered again)", got)
	}
}

func TestDrainDeferredDeletesNotFoundDropsDelete(t *testing.T) {
	t.Parallel()
	h := newCursorHarness(t, 0)
	stalled, _, gen := deferredDeleteFixture(t, h)
	h.c.loadDeleteTarget = func(context.Context, string, string) (*sandboxRow, error) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("sandbox not found"))
	}
	h.c.drainDeferredDeletes(context.Background(), nil, gen)
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	if _, ok := h.c.deferredDeletes[stalled]; ok || len(h.c.deferredDeletes) != 0 {
		t.Fatalf("deferredDeletes = %v, want the obsolete deletes dropped", h.c.deferredDeletes)
	}
}

func TestDrainDeferredDeletesCancellationKeepsCurrentQueues(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newCursorHarness(t, 0)
		stalled, healthy, gen := deferredDeleteFixture(t, h)
		third := queueDeferredSandboxDelete(t, h.c, "dev-third", "sb-third", 3)

		var logs bytes.Buffer
		h.c.S.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		lookups := 0
		h.c.loadDeleteTarget = func(ctx context.Context, _, _ string) (*sandboxRow, error) {
			lookups++
			<-ctx.Done()
			return nil, ctx.Err()
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.c.drainDeferredDeletes(ctx, nil, gen)
		}()

		synctest.Wait()
		// Publish another queue while the worker is blocked in its first lookup.
		published := queueDeferredSandboxDelete(t, h.c, "dev-published", "sb-published", 4)
		cancel()
		<-done

		if lookups != 1 {
			t.Fatalf("lookups = %d, want 1 after cancellation", lookups)
		}
		if logs.Len() != 0 {
			t.Fatalf("canceled drain logged: %s", logs.String())
		}
		h.c.loadDeleteTarget = func(_ context.Context, _, sandboxID string) (*sandboxRow, error) {
			return &sandboxRow{ID: sandboxID, AgentState: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, DeletePending: true}, nil
		}
		for _, want := range []struct {
			conn      *hub.Conn
			eventID   int64
			sandboxID string
		}{
			{stalled, 1, "sb-stalled"},
			{healthy, 2, "sb-healthy"},
			{third, 3, "sb-third"},
			{published, 4, "sb-published"},
		} {
			if pending := h.c.deferredDeletes[want.conn]; len(pending) != 1 || pending[0].ID != want.eventID {
				t.Errorf("%s deferred deletes = %v, want event %d", want.conn.DeviceID, pending, want.eventID)
			}
		}

		h.c.drainDeferredDeletes(t.Context(), nil, gen)
		requireQueuedDelete(t, stalled, "sb-stalled")
		requireQueuedDelete(t, healthy, "sb-healthy")
		requireQueuedDelete(t, third, "sb-third")
		requireQueuedDelete(t, published, "sb-published")
		if left := len(h.c.deferredDeletes); left != 0 {
			t.Fatalf("deferredDeletes has %d entries after recovery, want 0", left)
		}
	})
}

func TestDrainDeferredDeletesCancellationDoesNotRestoreObsoleteQueue(t *testing.T) {
	t.Parallel()
	for _, transition := range []string{"close", "replace", "new generation"} {
		t.Run(transition, func(t *testing.T) {
			h := newCursorHarness(t, 0)
			h.acquire(0, nil)
			old := queueDeferredSandboxDelete(t, h.c, "dev-1", "sb-old", 1)
			gen := h.c.cursorGen
			var current *hub.Conn
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			h.c.loadDeleteTarget = func(ctx context.Context, _, _ string) (*sandboxRow, error) {
				switch transition {
				case "close":
					old.Close(hub.ErrChannelClosed)
				case "replace":
					current = queueDeferredSandboxDelete(t, h.c, old.DeviceID, "sb-new", 2)
				case "new generation":
					// Leave the old channel open to exercise the generation
					// check independently of the channel check.
					h.acquire(0, nil)
					current = queueDeferredSandboxDelete(t, h.c, "dev-2", "sb-new", 2)
				}
				cancel()
				return nil, ctx.Err()
			}
			h.c.drainDeferredDeletes(ctx, nil, gen)
			if _, ok := h.c.deferredDeletes[old]; ok {
				t.Fatal("the drain restored the obsolete queue")
			}
			if current != nil {
				if pending := h.c.deferredDeletes[current]; len(pending) != 1 || pending[0].ID != 2 {
					t.Fatalf("current channel deferred deletes = %v, want event 2", pending)
				}
			}
		})
	}
}

func queueDeferredSandboxDelete(t *testing.T, c *Control, deviceID, sandboxID string, eventID int64) *hub.Conn {
	t.Helper()
	conn := c.S.Hub.Register(t.Context(), deviceID, "org-1")
	c.beginInitialReport(conn)
	if c.readyForDelete(conn, events.Event{
		ID: eventID, Kind: events.KindSandboxDeleteRequested,
		OrganizationID: conn.OrganizationID, DeviceID: deviceID, SandboxID: sandboxID,
	}) {
		t.Fatalf("%s was ready to deliver a delete before its first report finished", deviceID)
	}
	c.finishInitialReport(conn, reconcileResult{})
	return conn
}
