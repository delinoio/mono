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

// TestDrainDeferredDeletesWatchdogReleasesUnboundedLookup is the fixture
// control of the watchdog: the fake lookup receives a context without the
// lookup deadline, as it would if the drain stopped passing one.
func TestDrainDeferredDeletesWatchdogReleasesUnboundedLookup(t *testing.T) {
	t.Parallel()
	h := newCursorHarness(t, 0)
	_, _, gen := deferredDeleteFixture(t, h)
	lookups := newDeleteLookups()
	h.c.loadDeleteTarget = func(_ context.Context, org, sandboxID string) (*sandboxRow, error) {
		return lookups.load(context.Background(), org, sandboxID)
	}

	err := runUnderWatchdog(100*time.Millisecond, lookups.release, func() {
		h.c.drainDeferredDeletes(context.Background(), nil, gen)
	})
	if err == nil {
		t.Fatal("watchdog reported no failure for a lookup without a deadline")
	}
	select {
	case <-lookups.released:
	default:
		t.Fatal("watchdog did not release the stalled lookup")
	}
	if got := lookups.count("sb-stalled"); got != 1 {
		t.Fatalf("stalled lookups = %d, want 1", got)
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

func TestDrainDeferredDeletesLeaseLossStopsSilently(t *testing.T) {
	t.Parallel()
	h := newCursorHarness(t, 0)
	_, _, gen := deferredDeleteFixture(t, h)
	var logs bytes.Buffer
	h.c.S.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	lookups := 0
	h.c.loadDeleteTarget = func(ctx context.Context, _, _ string) (*sandboxRow, error) {
		lookups++
		cancel() // lease loss while the lookup runs
		<-ctx.Done()
		return nil, ctx.Err()
	}
	h.c.drainDeferredDeletes(ctx, nil, gen)
	if lookups != 1 {
		t.Fatalf("lookups = %d, want 1 (the batch stops after the lease loss)", lookups)
	}
	if logs.Len() != 0 {
		t.Fatalf("lease loss logged: %s", logs.String())
	}
}
