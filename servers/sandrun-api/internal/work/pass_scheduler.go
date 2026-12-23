// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"
)

const (
	// maxPassOrganizations bounds the dispatcher passes that hold a slot at
	// once, and so the load of passes that run at their usual speed.
	maxPassOrganizations = 8
	// maxPassSlotHold is the longest time a pass holds its slot. A pass that
	// runs longer usually waits for a remote service, for example the claim
	// check of a vendor, so it gives the slot to the pass of another
	// organization and finishes outside the limit. This keeps any number of
	// stalled organizations from filling every slot.
	maxPassSlotHold = time.Second
)

// passScheduler runs the dispatcher passes of different organizations
// concurrently, at most one pass of an organization at a time.
type passScheduler struct {
	pass  func(ctx context.Context, orgID string)
	hold  time.Duration
	slots *semaphore.Weighted
	wg    sync.WaitGroup

	mu sync.Mutex
	// scheduled holds the organizations with a pass that waits for a slot or
	// runs. The value reports that another pass was asked for after the
	// current one started.
	scheduled map[string]bool
}

func newPassScheduler(limit int64, hold time.Duration, pass func(context.Context, string)) *passScheduler {
	return &passScheduler{pass: pass, hold: hold, slots: semaphore.NewWeighted(limit), scheduled: map[string]bool{}}
}

// schedule asks for a pass of the organization and never waits for it. While a
// pass of the organization runs, it asks for one more pass after that one,
// because the running pass may have read the work before it changed.
func (s *passScheduler) schedule(ctx context.Context, orgID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.scheduled[orgID]; ok {
		s.scheduled[orgID] = true
		return
	}
	s.scheduled[orgID] = false
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.serve(ctx, orgID)
	}()
}

// serve runs the scheduled passes of one organization. Every pass waits for a
// slot again, so an organization with continuous wakes takes its turn.
func (s *passScheduler) serve(ctx context.Context, orgID string) {
	for {
		if s.slots.Acquire(ctx, 1) == nil {
			// The pass that starts now covers every earlier request.
			s.mu.Lock()
			s.scheduled[orgID] = false
			s.mu.Unlock()
			s.runHeld(ctx, orgID)
		}
		s.mu.Lock()
		if !s.scheduled[orgID] || ctx.Err() != nil {
			delete(s.scheduled, orgID)
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
	}
}

// runHeld runs one pass with an acquired slot and frees the slot when the pass
// ends or after the hold time, whichever comes first.
func (s *passScheduler) runHeld(ctx context.Context, orgID string) {
	free := sync.OnceFunc(func() { s.slots.Release(1) })
	defer free()
	if ctx.Err() != nil {
		return
	}
	lend := time.AfterFunc(s.hold, free)
	defer lend.Stop()
	s.pass(ctx, orgID)
}

// wait returns after every scheduled pass ended. The caller cancels the context
// of the passes first and calls schedule no more.
func (s *passScheduler) wait() { s.wg.Wait() }
