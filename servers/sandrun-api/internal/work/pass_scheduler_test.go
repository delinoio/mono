// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"maps"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// heldPasses records the passes of a scheduler and holds each of them until the
// test releases its organization or the context ends.
type heldPasses struct {
	mu      sync.Mutex
	started map[string]int
	gates   map[string]chan struct{}
}

func newHeldPasses() *heldPasses {
	return &heldPasses{started: map[string]int{}, gates: map[string]chan struct{}{}}
}

func (p *heldPasses) pass(ctx context.Context, orgID string) {
	p.mu.Lock()
	p.started[orgID]++
	gate := p.gate(orgID)
	p.mu.Unlock()
	select {
	case <-gate:
	case <-ctx.Done():
	}
}

func (p *heldPasses) gate(orgID string) chan struct{} {
	if p.gates[orgID] == nil {
		p.gates[orgID] = make(chan struct{})
	}
	return p.gates[orgID]
}

// release ends one held pass of the organization.
func (p *heldPasses) release(orgID string) {
	p.mu.Lock()
	gate := p.gate(orgID)
	p.mu.Unlock()
	gate <- struct{}{}
}

func (p *heldPasses) assertStarted(t *testing.T, want map[string]int) {
	t.Helper()
	synctest.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	if !maps.Equal(p.started, want) {
		t.Fatalf("started passes = %v, want %v", p.started, want)
	}
}

func TestPassSchedulerRunsOnePassPerOrganization(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := newHeldPasses()
		s := newPassScheduler(2, time.Minute, p.pass)
		s.schedule(t.Context(), "a")
		p.assertStarted(t, map[string]int{"a": 1})
		// Wakes during a pass ask for exactly one more pass after it.
		s.schedule(t.Context(), "a")
		s.schedule(t.Context(), "a")
		p.assertStarted(t, map[string]int{"a": 1})
		p.release("a")
		p.assertStarted(t, map[string]int{"a": 2})
		p.release("a")
		p.assertStarted(t, map[string]int{"a": 2})
		s.wait()
	})
}

func TestPassSchedulerFreesSlotsOfStalledPasses(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := newHeldPasses()
		s := newPassScheduler(2, time.Second, p.pass)
		for _, org := range []string{"a", "b"} {
			s.schedule(t.Context(), org)
		}
		synctest.Wait()
		s.schedule(t.Context(), "c")
		p.assertStarted(t, map[string]int{"a": 1, "b": 1})
		// The stalled passes keep running, but their slots go to the next one.
		time.Sleep(time.Second)
		p.assertStarted(t, map[string]int{"a": 1, "b": 1, "c": 1})
		// A lent slot is freed once: the limit still holds afterwards.
		p.release("a")
		p.release("b")
		p.release("c")
		synctest.Wait()
		for _, org := range []string{"d", "e"} {
			s.schedule(t.Context(), org)
		}
		synctest.Wait()
		s.schedule(t.Context(), "f")
		p.assertStarted(t, map[string]int{"a": 1, "b": 1, "c": 1, "d": 1, "e": 1})
		// A pass that ends gives its slot to the waiting one at once.
		p.release("d")
		p.assertStarted(t, map[string]int{"a": 1, "b": 1, "c": 1, "d": 1, "e": 1, "f": 1})
		p.release("e")
		p.release("f")
		s.wait()
	})
}

func TestPassSchedulerStopsWithItsContext(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := newHeldPasses()
		s := newPassScheduler(1, time.Minute, p.pass)
		ctx, cancel := context.WithCancel(t.Context())
		s.schedule(ctx, "a")
		synctest.Wait()
		s.schedule(ctx, "a")
		s.schedule(ctx, "b")
		synctest.Wait()
		cancel()
		s.wait()
		// Neither the rerun of a nor the waiting pass of b starts.
		p.assertStarted(t, map[string]int{"a": 1})
	})
}
