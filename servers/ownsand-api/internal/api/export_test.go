// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"

	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// SandboxPointLookupForTest is the unlocked statement that loadSandbox uses.
const SandboxPointLookupForTest = sandboxPointLookup

// ReconcileStateReportForTest applies a full state report of the device
// without an agent channel, so a test controls when the transaction runs.
// It reports whether the device was already removed when the report took
// the device row lock. The report has no channel ID, so an export that a
// snapshot of the device still has in EXPORTING counts as owned by another
// channel; the tests that use this hook have no such export.
func (s *Service) ReconcileStateReportForTest(ctx context.Context, deviceID string, report *ownsandv1.StateReport) (removed bool, err error) {
	res, err := s.reconcileStateReport(ctx, deviceID, "", report)
	return res.removed, err
}

// WatcherCount reports the number of live sandbox change registrations. It is
// exported for the external api_test package, which cannot reach the unexported
// watch registry and which testenv (importing api) prevents an internal test
// from using.
func (s *Service) WatcherCount() int { return s.watch.count() }

// SetAfterSandboxWaitReadForTest sets a hook that runs after a waiter
// reads a nonterminal state. Passing nil clears the hook.
func (s *Service) SetAfterSandboxWaitReadForTest(fn func(context.Context, string)) {
	if fn == nil {
		s.afterSandboxWaitRead.Store(nil)
		return
	}
	s.afterSandboxWaitRead.Store(&fn)
}

// WatchSandboxForTest subscribes directly so a test can observe a wakeup
// without creating a delete intent.
func (s *Service) WatchSandboxForTest(id string) (<-chan struct{}, func()) {
	return s.watch.watch(id)
}

// SetAfterConfigLimitsReadForTest sets a hook that runs after a configuration
// send read the device limits and before it queues the message; nil removes
// it. A test pauses a sender there to open the window between the read and the
// queueing.
func (s *Service) SetAfterConfigLimitsReadForTest(fn func(deviceID string)) {
	if fn == nil {
		s.afterConfigLimitsRead.Store(nil)
		return
	}
	s.afterConfigLimitsRead.Store(&fn)
}

// SetAfterInitialReportCommitForTest sets a hook before the first state
// report acknowledgement. Passing nil clears the hook.
func (s *Service) SetAfterInitialReportCommitForTest(fn func(*hub.Conn)) {
	if fn == nil {
		s.afterInitialReportCommit.Store(nil)
		return
	}
	s.afterInitialReportCommit.Store(&fn)
}

// SetBeforeCommandMarkClosedForTest sets a hook that the channel teardown
// calls after it closed the channel and before it marks the commands of the
// channel for expiry. Passing nil clears the hook.
func (s *Service) SetBeforeCommandMarkClosedForTest(fn func(*hub.Conn)) {
	if fn == nil {
		s.beforeCommandMarkClosed.Store(nil)
		return
	}
	s.beforeCommandMarkClosed.Store(&fn)
}

// SendConfigurationForTest runs the configuration send that the channel
// handler runs when the channel opens.
func (s *Service) SendConfigurationForTest(ctx context.Context, conn *hub.Conn) error {
	return s.sendConfiguration(ctx, conn)
}

// SessionCount reports the number of open or pending data path sessions on
// the lease holder, so an api_test test can check that a rejected OpenSession
// leaves none.
func (p *DataPlane) SessionCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.sessions)
}

// ReauthorizeForTest runs the authorization that OpenSession and
// AuthorizeRelay repeat after they register a pending session or grant, with
// the data path action. A test uses it where the registered call cannot reach
// that step, for example after the organization and its sandboxes are gone.
func (s *Service) ReauthorizeForTest(ctx context.Context, orgID, membershipID string) error {
	return s.reauthorizeDataPath(ctx, s.DB.Pool, orgID, membershipID)
}

// SetLatestIDForTest replaces the read of the newest control event ID that
// seeds the cursor. It returns the previous function so a test can fail or
// delay a baseline read before calling the original function.
func (c *Control) SetLatestIDForTest(fn func(ctx context.Context) (int64, error)) (previous func(ctx context.Context) (int64, error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	previous, c.latestID = c.latestID, fn
	return previous
}

// PollEventsForTest runs one event poll while the lease is held.
func (c *Control) PollEventsForTest(ctx context.Context) {
	c.processEvents(ctx)
}

// HasPendingKickForTest reports whether a kick is waiting for the worker.
func (e *BillingEnforcer) HasPendingKickForTest() bool {
	return len(e.kick) > 0
}

// RunWithCompletionForTest observes when the worker accounts for a completed
// command, including one canceled by lease loss.
func (e *BillingEnforcer) RunWithCompletionForTest(ctx context.Context, commandCompleted func()) {
	e.run(ctx, commandCompleted)
}

// Pass runs the selection and waits for its work without requiring the lease.
func (e *BillingEnforcer) Pass(ctx context.Context) error {
	return e.pass(ctx, nil, nil)
}

func (e *BillingEnforcer) pass(ctx context.Context, period *lease.Period, observeTargets func(pause, resume []billingTarget)) error {
	pause, resume, err := e.selectTargets(ctx, period)
	if err != nil {
		return err
	}
	if observeTargets != nil {
		observeTargets(pause, resume)
	}
	e.s.initOrderSlots()
	perOrg := max(1, min(billingEnforceOrgParallel, cap(e.s.orderSlots.sem)/2))
	return runBillingWork(ctx, e.billingWork(ctx, period, pause, resume), billingEnforceParallel, perOrg, func() error {
		return e.s.checkBillingPeriod(ctx, period)
	})
}

// PassUnderLeaseForTest runs one pass the way the scheduled worker does: it
// captures the current lease period, so the billing writes of the pass run in
// a transaction that rechecks the lease. It returns nil without a pass when
// the instance does not hold the lease.
func (e *BillingEnforcer) PassUnderLeaseForTest(ctx context.Context) error {
	var period *lease.Period
	e.s.Lease.WhileHeld(func(held *lease.Period) { period = held })
	if period == nil {
		return errBillingLeaseEnded
	}
	ctx, cancel := period.ContextUntilLoss(ctx)
	defer cancel()
	return e.pass(ctx, period, nil)
}

// PassWithTargetsForTest reports the selected sandbox IDs for this pass
// after both queries succeed and before any command dispatch.
func (e *BillingEnforcer) PassWithTargetsForTest(ctx context.Context, observe func(pause, resume []string)) error {
	sandboxIDs := func(targets []billingTarget) []string {
		ids := make([]string, len(targets))
		for i, target := range targets {
			ids[i] = target.sandboxID
		}
		return ids
	}
	return e.pass(ctx, nil, func(pause, resume []billingTarget) {
		observe(sandboxIDs(pause), sandboxIDs(resume))
	})
}

// SetAfterWriteResponseDequeuedForTest sets a hook that WriteFile runs with
// the caller and call contexts after dequeuing a result or terminal frame
// and before checking cancellation. A nil hook removes it.
func (p *DataPlane) SetAfterWriteResponseDequeuedForTest(fn func(caller, call context.Context)) {
	if fn == nil {
		p.afterWriteResponseDequeued.Store(nil)
		return
	}
	p.afterWriteResponseDequeued.Store(&fn)
}

// HandleEventForTest delivers a revocation event to one channel generation.
func (p *DataPlane) HandleEventForTest(ctx context.Context, e events.Event, generation uint64) {
	p.HandleEvent(ctx, e, channelGenerations{first: generation, last: generation})
}

// SetDataPathSender replaces enqueue for session offers and relay grants.
// Nil restores hub.Conn.Send.
func (p *DataPlane) SetDataPathSender(fn func(context.Context, *hub.Conn, *ownsandv1.AgentEnvelope) error) {
	if fn == nil {
		p.dataPathSender.Store(nil)
		return
	}
	p.dataPathSender.Store(&fn)
}
