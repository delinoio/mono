// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

// runBillingWork drains one batch for tests that drive enforcement manually.
func runBillingWork(ctx context.Context, work []billingWork, parallel, perOrg int, admit func() error) error {
	var commands sync.WaitGroup
	d := newBillingDispatcher(parallel, perOrg, &commands)
	defer commands.Wait()
	d.enqueue(work)
	for len(d.pending) != 0 {
		if err := d.dispatch(ctx, admit); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case w := <-d.done:
			d.complete(w)
		}
	}
	return nil
}

// gatedWork is a command that reports its start and ends when released.
type gatedWork struct {
	mu             sync.Mutex
	started        []string
	inflight, peak int
	inflightByOrg  map[string]int
	peakByOrg      map[string]int
	startedOrder   chan string
	release        chan struct{}
}

func newGatedWork() *gatedWork {
	return &gatedWork{
		inflightByOrg: map[string]int{},
		peakByOrg:     map[string]int{},
		startedOrder:  make(chan string, 256),
		release:       make(chan struct{}),
	}
}

// work returns a command of org that blocks until the gate opens.
func (g *gatedWork) work(org, name string) billingWork {
	return billingWork{org: org, sandbox: name, run: func() {
		g.mu.Lock()
		g.started = append(g.started, name)
		g.inflight++
		g.inflightByOrg[org]++
		g.peak = max(g.peak, g.inflight)
		g.peakByOrg[org] = max(g.peakByOrg[org], g.inflightByOrg[org])
		g.mu.Unlock()
		g.startedOrder <- name
		<-g.release
		g.mu.Lock()
		g.inflight--
		g.inflightByOrg[org]--
		g.mu.Unlock()
	}}
}

func (g *gatedWork) startedNames() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.started)
}

func waitStarted(t *testing.T, g *gatedWork, name string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		if slices.Contains(g.startedNames(), name) {
			return
		}
		select {
		case <-g.startedOrder:
		case <-deadline:
			t.Fatalf("command %s did not start; started = %v", name, g.startedNames())
		}
	}
}

func noAdmitCheck() error { return nil }

func TestBillingDispatcherDeduplicatesAndDropsQueuedWork(t *testing.T) {
	t.Parallel()
	var commands sync.WaitGroup
	d := newBillingDispatcher(2, 1, &commands)
	defer commands.Wait()
	old := newGatedWork()
	release := sync.OnceFunc(func() { close(old.release) })
	defer release()
	batch := []billingWork{old.work("org-a", "a1"), old.work("org-a", "a2")}
	d.enqueue(batch)
	if err := d.dispatch(t.Context(), noAdmitCheck); err != nil {
		t.Fatal(err)
	}
	waitStarted(t, old, "a1")
	for range 5 {
		d.enqueue(batch)
	}
	if got := len(d.queues["org-a"]); got != 1 || len(d.pending) != 2 {
		t.Fatalf("repeated selections left %d queued and %d pending, want 1 and 2", got, len(d.pending))
	}

	d.dropQueued()
	// Work selected in the new period can reuse a queued ID. The ID of a
	// started command stays reserved until that command releases its slot.
	fresh := make(chan struct{})
	d.enqueue([]billingWork{batch[0], {org: "org-a", sandbox: "a2", run: func() { close(fresh) }}})
	if err := d.dispatch(t.Context(), noAdmitCheck); err != nil {
		t.Fatal(err)
	}
	if d.total != 1 || len(d.queues["org-a"]) != 1 {
		t.Fatal("new work for the organization started before its old command returned")
	}
	release()
	d.complete(<-d.done)
	if err := d.dispatch(t.Context(), noAdmitCheck); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fresh:
	case <-time.After(10 * time.Second):
		t.Fatal("the fresh selection did not start")
	}
	if got := old.startedNames(); !slices.Equal(got, []string{"a1"}) {
		t.Fatalf("old work started %v, want only a1", got)
	}
}

// TestRunBillingWorkUnresponsiveOrganizationLeavesSlots checks the case of
// the old FIFO admission: 16 pauses of one organization never answer, and the
// resume of another organization still starts and finishes, because the 16
// pauses hold only the per-organization limit of the 8 slots.
func TestRunBillingWorkUnresponsiveOrganizationLeavesSlots(t *testing.T) {
	t.Parallel()
	hung := newGatedWork() // never released until the end
	var work []billingWork
	for i := 0; i < 16; i++ {
		work = append(work, hung.work("org-a", "pause-a"+string(rune('a'+i))))
	}
	resumed := make(chan struct{})
	work = append(work, billingWork{org: "org-b", sandbox: "resume-b", run: func() { close(resumed) }})
	done := make(chan error, 1)
	go func() {
		done <- runBillingWork(t.Context(), work, billingEnforceParallel, billingEnforceOrgParallel, noAdmitCheck)
	}()
	select {
	case <-resumed:
	case <-time.After(10 * time.Second):
		t.Fatal("the resume of the other organization waited for the unanswered pauses")
	}
	// The unanswered pauses of org-a keep exactly their organization limit.
	deadline := time.After(10 * time.Second)
	for len(hung.startedNames()) < billingEnforceOrgParallel {
		select {
		case <-hung.startedOrder:
		case <-deadline:
			t.Fatalf("unanswered pauses started = %d, want %d", len(hung.startedNames()), billingEnforceOrgParallel)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if got := len(hung.startedNames()); got != billingEnforceOrgParallel {
		t.Fatalf("pauses of one organization in flight = %d, want %d", got, billingEnforceOrgParallel)
	}
	close(hung.release)
	if err := <-done; err != nil {
		t.Fatalf("runBillingWork: %v", err)
	}
	if got := len(hung.startedNames()); got != 16 {
		t.Fatalf("started pauses = %d, want 16", got)
	}
	if hung.peakByOrg["org-a"] > billingEnforceOrgParallel {
		t.Fatalf("peak of one organization = %d, want at most %d", hung.peakByOrg["org-a"], billingEnforceOrgParallel)
	}
}

// TestRunBillingWorkKeepsGlobalLimit checks that several organizations that
// never answer fill the global limit and not more.
func TestRunBillingWorkKeepsGlobalLimit(t *testing.T) {
	t.Parallel()
	g := newGatedWork()
	var work []billingWork
	for _, org := range []string{"org-a", "org-b", "org-c"} {
		for i := 0; i < 6; i++ {
			work = append(work, g.work(org, fmt.Sprintf("%s-%d", org, i)))
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- runBillingWork(t.Context(), work, billingEnforceParallel, billingEnforceOrgParallel, noAdmitCheck)
	}()
	deadline := time.After(10 * time.Second)
	for len(g.startedNames()) < billingEnforceParallel {
		select {
		case <-g.startedOrder:
		case <-deadline:
			t.Fatalf("started = %d, want %d", len(g.startedNames()), billingEnforceParallel)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if got := len(g.startedNames()); got != billingEnforceParallel {
		t.Fatalf("commands in flight = %d, want the global limit %d", got, billingEnforceParallel)
	}
	close(g.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if g.peak != billingEnforceParallel {
		t.Fatalf("peak = %d, want %d", g.peak, billingEnforceParallel)
	}
	for org, peak := range g.peakByOrg {
		if peak > billingEnforceOrgParallel {
			t.Fatalf("peak of %s = %d, want at most %d", org, peak, billingEnforceOrgParallel)
		}
	}
}

// TestRunBillingWorkRoundRobinOrder checks the admission order: one command
// at a time, organizations in turn, the order of each organization kept.
func TestRunBillingWorkRoundRobinOrder(t *testing.T) {
	t.Parallel()
	var order []string
	record := func(org, name string) billingWork {
		return billingWork{org: org, sandbox: name, run: func() { order = append(order, name) }}
	}
	work := []billingWork{
		record("org-a", "a1"), record("org-a", "a2"), record("org-a", "a3"),
		record("org-b", "b1"),
		record("org-c", "c1"), record("org-c", "c2"),
	}
	if err := runBillingWork(t.Context(), work, 1, 1, noAdmitCheck); err != nil {
		t.Fatal(err)
	}
	want := []string{"a1", "b1", "c1", "a2", "c2", "a3"}
	if !slices.Equal(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

// TestRunBillingWorkStopsAdmission checks that an admission error and the end
// of the context start no further command, and that every started command
// finishes before the function returns.
func TestRunBillingWorkStopsAdmission(t *testing.T) {
	t.Parallel()
	t.Run("admit error", func(t *testing.T) {
		t.Parallel()
		errStop := errors.New("lease lost")
		var mu sync.Mutex
		ran := 0
		var work []billingWork
		for i := 0; i < 5; i++ {
			work = append(work, billingWork{org: "org-a", sandbox: fmt.Sprint(i), run: func() { mu.Lock(); ran++; mu.Unlock() }})
		}
		calls := 0
		err := runBillingWork(t.Context(), work, 1, 1, func() error {
			calls++
			if calls > 2 {
				return errStop
			}
			return nil
		})
		if !errors.Is(err, errStop) {
			t.Fatalf("error = %v, want %v", err, errStop)
		}
		if ran != 2 {
			t.Fatalf("commands run = %d, want 2", ran)
		}
	})
	t.Run("context", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		g := newGatedWork()
		work := []billingWork{g.work("org-a", "a1"), g.work("org-a", "a2"), g.work("org-a", "a3")}
		done := make(chan error, 1)
		go func() { done <- runBillingWork(ctx, work, 1, 1, noAdmitCheck) }()
		waitStarted(t, g, "a1")
		cancel()
		close(g.release)
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context canceled", err)
		}
		if got := g.startedNames(); !slices.Equal(got, []string{"a1"}) {
			t.Fatalf("started = %v, want only a1", got)
		}
	})
}
