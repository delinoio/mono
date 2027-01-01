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
	return billingWork{org: org, sandboxID: name, run: func() {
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

// runBillingWork waits for a single test batch. It uses the same admission
// and completion paths as the scheduled worker.
func runBillingWork(ctx context.Context, work []billingWork, parallel, perOrg int, admit func() error) error {
	d := newBillingDispatcher(parallel, perOrg)
	d.enqueue(work)
	defer d.commands.Wait()
	for len(d.orgs) > 0 {
		if err := d.startReady(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return admit()
		}); err != nil {
			return err
		}
		if len(d.orgs) == 0 {
			break
		}
		select {
		case w := <-d.done:
			d.complete(w)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func TestBillingDispatcherDeduplicatesAcrossPassesAndDropsOldQueue(t *testing.T) {
	t.Parallel()
	d := newBillingDispatcher(2, 1)
	held := make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	t.Cleanup(func() {
		release()
		d.commands.Wait()
	})
	oldQueuedRan := make(chan struct{}, 1)
	old := []billingWork{
		{org: "org-a", sandboxID: "running", run: func() { <-held }},
		{org: "org-a", sandboxID: "queued", run: func() { oldQueuedRan <- struct{}{} }},
	}
	d.enqueue(old)
	if err := d.startReady(noAdmitCheck); err != nil {
		t.Fatal(err)
	}
	d.enqueue(old)
	if got := len(d.queued["org-a"]); got != 1 {
		t.Fatalf("queued sandboxes after a second selection = %d, want 1", got)
	}

	// The next lease period can select the discarded sandbox. The old
	// command still owns its sandbox and its slot until it returns.
	d.dropQueued()
	newPeriodRan := make(chan struct{}, 1)
	d.enqueue([]billingWork{
		old[0],
		{org: "org-a", sandboxID: "queued", run: func() { newPeriodRan <- struct{}{} }},
	})
	if err := d.startReady(noAdmitCheck); err != nil {
		t.Fatal(err)
	}
	if got := len(d.queued["org-a"]); got != 1 {
		t.Fatalf("queued sandboxes while the old command exits = %d, want 1", got)
	}
	release()
	d.complete(<-d.done)
	if err := d.startReady(noAdmitCheck); err != nil {
		t.Fatal(err)
	}
	d.commands.Wait()
	if len(newPeriodRan) != 1 || len(oldQueuedRan) != 0 {
		t.Fatal("only the queued command from the new period should run")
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
	work = append(work, billingWork{org: "org-b", sandboxID: "resume-b", run: func() { close(resumed) }})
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
		return billingWork{org: org, sandboxID: name, run: func() { order = append(order, name) }}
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
			work = append(work, billingWork{org: "org-a", sandboxID: fmt.Sprint(i), run: func() { mu.Lock(); ran++; mu.Unlock() }})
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
