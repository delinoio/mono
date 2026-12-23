// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/delinoio/mono/internal/backoff"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// Watch is one integration's watch, as a Vendor sees it.
type Watch struct {
	h  *Hub
	v  Vendor
	In integration.Integration
	// OwnSandLinkID is the dispatchable link selected for this watcher.
	OwnSandLinkID string
	// Logger has the organization, integration and vendor attributes.
	Logger *slog.Logger

	// leaseContext outlives this watch when its integration changes.
	leaseContext context.Context
}

// Credential decrypts one credential of the integration for the call that
// uses it.
func (w *Watch) Credential(ctx context.Context, cred sandrunv1.AgentCredential) (string, error) {
	return w.h.Credential(ctx, w.In, cred)
}

// Admit claims a pending vendor request and creates its SandRun request; a
// repeated event of the same entry creates nothing. Errors are logged by
// the caller; the next list retries the entry.
func (w *Watch) Admit(ctx context.Context, d Demand) error {
	return w.h.admit(ctx, w.leaseContext, w.v, w.In, w.OwnSandLinkID, d)
}

// Lost confirms loss of the observed claim before settling it. A QUEUED
// request ends with CANCELED and CANCELED_BY_SOURCE.
func (w *Watch) Lost(ctx context.Context, claim *Claim, confirm func(context.Context) (bool, error)) error {
	return w.h.lost(ctx, claim, confirm, false)
}

// ReconcileQueuedClaims checks held queued claims for this integration and
// vendor scope. A failed lookup leaves the claim eligible for a later check.
func (w *Watch) ReconcileQueuedClaims(ctx context.Context, scope string, check func(context.Context, *Claim) (ClaimOwnership, error)) error {
	claims, err := w.h.heldClaims(ctx, bestEffortClaimLookup,
		"c.agent_integration_id = $1 AND c.scope = $2 AND r.state = $3",
		w.In.ID, scope, int16(sandrunv1.RequestState_REQUEST_STATE_QUEUED))
	if err != nil {
		return err
	}
	for _, hc := range claims {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := w.h.checkQueuedClaim(ctx, hc.claim, check); err != nil && ctx.Err() == nil {
			w.Logger.WarnContext(ctx, "agent_queued_claim_check_failed", slog.String("request_id", hc.claim.RequestID), slog.Any("error", err))
		}
	}
	return ctx.Err()
}

// Claim returns the claim of the open request of a vendor request and that
// request; without an open request, the newest claim and its request; or nil.
func (w *Watch) Claim(ctx context.Context, vendorRequestID string) (*Claim, *work.Request, error) {
	c, req, err := w.h.currentClaim(ctx, w.h.svc.DB.Pool, w.In.OrganizationID, w.In.Vendor, vendorRequestID)
	return c, req, err
}

// Taken reports that the runner program with workerID took the session of
// a vendor request: the runner becomes BUSY and the request RUNNING.
func (w *Watch) Taken(ctx context.Context, vendorRequestID, workerID string) error {
	c, req, err := w.h.currentClaim(ctx, w.h.svc.DB.Pool, w.In.OrganizationID, w.In.Vendor, vendorRequestID)
	if err != nil || c == nil || c.WorkerID != workerID || req.State != sandrunv1.RequestState_REQUEST_STATE_STARTING {
		return err
	}
	return w.h.markBusy(ctx, req)
}

// markBusy marks the runner of a STARTING request BUSY when it waits for
// work.
func (h *Hub) markBusy(ctx context.Context, req *work.Request) error {
	if req.RunnerID == "" {
		return nil
	}
	r, err := h.engine.GetRunner(ctx, h.svc.DB.Pool, req.OrganizationID, req.RunnerID)
	if err != nil || r.State != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		return err
	}
	if err := h.engine.MarkBusy(ctx, req.OrganizationID, r.ID, ""); err != nil {
		return err
	}
	h.log.InfoContext(ctx, "agent_session_taken", slog.String("organization_id", req.OrganizationID), slog.String("request_id", req.ID), slog.String("runner_id", r.ID))
	return nil
}

// watcher is one running watch goroutine.
type watcher struct {
	in      integration.Integration
	version string
	cancel  context.CancelFunc
	done    chan struct{}
}

// drainWatcher moves an active watcher to the draining set under h.mu.
// The caller cancels and joins it after releasing h.mu.
func (h *Hub) drainWatcher(w *watcher) {
	delete(h.watchers, w.in.ID)
	select {
	case <-w.done:
		return
	default:
	}
	orgID := w.in.OrganizationID
	if h.draining[orgID] == nil {
		h.draining[orgID] = map[*watcher]struct{}{}
	}
	h.draining[orgID][w] = struct{}{}
}

// finishWatcher marks a watcher as ended and removes it from the draining
// set. It then schedules a sync, because a replacement for the same
// integration waits for this watcher's done (see isDrainingLocked).
func (h *Hub) finishWatcher(w *watcher) {
	h.mu.Lock()
	close(w.done)
	orgID := w.in.OrganizationID
	delete(h.draining[orgID], w)
	if len(h.draining[orgID]) == 0 {
		delete(h.draining, orgID)
	}
	h.mu.Unlock()
	h.kickSync()
}

// isDrainingLocked reports whether a watcher of the integration is still in
// the draining set. The caller holds h.mu.
func (h *Hub) isDrainingLocked(orgID, integrationID string) bool {
	for w := range h.draining[orgID] {
		if w.in.ID == integrationID {
			return true
		}
	}
	return false
}

func stopWatchers(watchers []*watcher) {
	for _, w := range watchers {
		w.cancel()
	}
	for _, w := range watchers {
		<-w.done
	}
}

// desired is one integration that needs a watcher.
type desired struct {
	in      integration.Integration
	linkID  string
	version string
}

// desiredWatchers returns the integrations of registered vendors whose
// organization has an ACTIVE OwnSand link that is not being removed and a
// runner profile that names the integration. The watcher restarts when the
// link, settings, or credentials change.
func (h *Hub) desiredWatchers(ctx context.Context) (map[string]desired, error) {
	vendors := make([]int16, 0, len(h.vendors))
	for v, impl := range h.vendors {
		if _, push := impl.(Pusher); !push {
			vendors = append(vendors, int16(v))
		}
	}
	rows, err := h.svc.DB.Pool.Query(ctx, `SELECT i.agent_integration_id::text, i.organization_id::text, i.vendor, i.name, i.pool_name, i.outpost_name,
		i.create_time, i.update_time, COALESCE((SELECT max(c.set_time) FROM agent_integration_credentials c WHERE c.agent_integration_id = i.agent_integration_id), i.create_time),
		l.ownsand_link_id::text
		FROM agent_integrations i JOIN ownsand_links l ON l.organization_id = i.organization_id
		WHERE l.state = $2 AND NOT l.removing AND i.vendor = ANY($1)
		AND EXISTS (SELECT 1 FROM runner_profiles p WHERE p.organization_id = i.organization_id AND p.agent_integration_id = i.agent_integration_id)`,
		vendors, int16(sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]desired{}
	for rows.Next() {
		var in integration.Integration
		var vendor int16
		var credTime time.Time
		var linkID string
		if err := rows.Scan(&in.ID, &in.OrganizationID, &vendor, &in.Name, &in.PoolName, &in.OutpostName, &in.CreateTime, &in.UpdateTime, &credTime, &linkID); err != nil {
			return nil, err
		}
		in.Vendor = sandrunv1.AgentVendor(vendor)
		out[in.ID] = desired{in: in, linkID: linkID, version: linkID + "/" + in.UpdateTime.UTC().Format(time.RFC3339Nano) + "/" + credTime.UTC().Format(time.RFC3339Nano)}
	}
	return out, rows.Err()
}

// runWatchers is the agent_watchers lease component: it keeps one watcher
// per desired integration and stops them all when ctx ends.
func (h *Hub) runWatchers(ctx context.Context) error {
	defer func() {
		h.mu.Lock()
		for _, w := range h.watchers {
			h.drainWatcher(w)
		}
		var stop []*watcher
		for _, watchers := range h.draining {
			for w := range watchers {
				stop = append(stop, w)
			}
		}
		h.mu.Unlock()
		stopWatchers(stop)
	}()
	t := time.NewTicker(h.timing.SyncInterval)
	defer t.Stop()
	for {
		h.syncWatchers(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		case <-h.syncNow:
		}
	}
}

// syncWatchers reconciles the running watchers with the desired set. It never
// waits for a stopping watcher: a vendor watch can take its whole drain budget
// to return (the Claude orchestrator takes up to 55 seconds), and waiting here
// would delay the start or update of every unrelated watcher by that time.
// A stopped watcher stays in h.draining until it returns. The integration of a
// draining watcher gets no replacement until then, so one integration never
// has two watchers; finishWatcher schedules the sync that starts it. Callers
// that need the wait (organization deletion, lease loss) join the draining set
// themselves with stopWatchers.
func (h *Hub) syncWatchers(ctx context.Context) {
	h.reconcileUnconfirmedHolds(ctx)
	want, err := h.desiredWatchers(ctx)
	if err != nil {
		if ctx.Err() == nil {
			h.log.WarnContext(ctx, "agent_watchers_sync_failed", slog.Any("error", err))
		}
		return
	}
	h.mu.Lock()
	var stop []*watcher
	for id, w := range h.watchers {
		d, ok := want[id]
		if !ok || d.version != w.version || h.stopped[w.in.OrganizationID] > 0 {
			stop = append(stop, w)
			h.drainWatcher(w)
		}
	}
	var start []desired
	for id, d := range want {
		if _, ok := h.watchers[id]; ok || h.stopped[d.in.OrganizationID] > 0 {
			continue
		}
		if h.isDrainingLocked(d.in.OrganizationID, id) {
			continue
		}
		start = append(start, d)
	}
	h.mu.Unlock()
	for _, w := range stop {
		w.cancel()
		go func() {
			<-w.done
			h.log.InfoContext(ctx, "vendor_watch_stopped", slog.String("organization_id", w.in.OrganizationID), slog.String("agent_integration_id", w.in.ID),
				slog.String("vendor", VendorLabel(w.in.Vendor)))
		}()
	}
	for _, d := range start {
		v := h.vendors[d.in.Vendor]
		wctx, cancel := context.WithCancel(ctx)
		w := &watcher{in: d.in, version: d.version, cancel: cancel, done: make(chan struct{})}
		h.mu.Lock()
		if h.stopped[d.in.OrganizationID] > 0 {
			h.mu.Unlock()
			cancel()
			continue
		}
		h.watchers[d.in.ID] = w
		h.mu.Unlock()
		go func() {
			defer h.finishWatcher(w)
			h.watch(wctx, ctx, v, d)
		}()
	}
}

func (h *Hub) watch(ctx, leaseContext context.Context, v Vendor, d desired) {
	in := d.in
	log := h.log.With(slog.String("organization_id", in.OrganizationID), slog.String("agent_integration_id", in.ID), slog.String("vendor", VendorLabel(in.Vendor)))
	log.InfoContext(ctx, "vendor_watch_started")
	v.Watch(ctx, &Watch{h: h, v: v, leaseContext: leaseContext, In: in, Logger: log, OwnSandLinkID: d.linkID})
}

// Run reconnects an integration's watch sessions until ctx ends. A nil
// result means a scheduled end and starts the next session immediately.
// An error counts as a reconnect and applies jittered exponential backoff.
func (w *Watch) Run(ctx context.Context, session func() error) {
	timing := w.h.timing
	b := backoff.Backoff{Min: timing.BackoffMin, Max: timing.BackoffMax}
	for ctx.Err() == nil {
		began := time.Now()
		err := session()
		if ctx.Err() != nil {
			return
		}
		if time.Since(began) > timing.BackoffMax {
			b.Reset()
		}
		if err == nil {
			w.Logger.InfoContext(ctx, "vendor_watch_reconnect", slog.String("cause", "scheduled"))
			b.Reset()
			continue
		}
		delay := b.Next()
		if rs, ok := w.v.(Restarter); ok {
			rs.Restarted(ctx, w.Logger, delay, err)
		} else {
			w.h.engine.Metrics().VendorWatchReconnect(VendorLabel(w.In.Vendor))
			w.Logger.WarnContext(ctx, "vendor_watch_reconnect", slog.String("cause", "error"), slog.Duration("backoff", delay), slog.Any("error", err))
		}
		if backoff.Sleep(ctx, delay) != nil {
			return
		}
	}
}

// pollRound runs one kind of claim poller work in a tracked goroutine with at
// most one round in flight. The zero value is ready to use.
type pollRound struct {
	mu sync.Mutex
	// done is the done channel of the latest round; it is guarded by mu.
	done chan struct{}
}

// start runs fn in a goroutine unless a round is already in flight, and
// returns the channel that closes when the in-flight round ends. While a
// previous round is still running (for example, blocked in a vendor call),
// start returns that round's channel and starts no new round.
func (r *pollRound) start(fn func()) <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done != nil {
		select {
		case <-r.done:
		default:
			return r.done
		}
	}
	done := make(chan struct{})
	r.done = done
	go func() {
		defer close(done)
		fn()
	}()
	return done
}

// pollRounds are the done channels of the background rounds that a poll
// started or found in flight.
type pollRounds []<-chan struct{}

// wait blocks until every round has ended.
func (r pollRounds) wait() {
	for _, done := range r {
		<-done
	}
}

// runPoller is the agent_claims lease component: every PollInterval it
// reconciles admissions, releases unused claims and claims of ended requests,
// and checks whether STARTING requests took their sessions. The admission
// reconciliation and the release of ended claims each run in their own
// tracked goroutine, so a slow vendor observation or release does not delay
// the startup checks past the poll interval.
func (h *Hub) runPoller(ctx context.Context) error {
	if h.timing.DisableClaimPolling {
		// Test seam: the fixture runs every round through Hub.Poll.
		<-ctx.Done()
		return ctx.Err()
	}
	t := time.NewTicker(h.timing.PollInterval)
	defer t.Stop()
	for {
		rounds := h.poll(ctx)
		select {
		case <-ctx.Done():
			// Lease cancellation stops the round work (its context is
			// derived from ctx); wait for it so that no goroutine outlives
			// the component.
			rounds.wait()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// Poll runs one full round of the claim poller for tests: it returns after
// the admission reconciliation and the release of ended claims have finished
// too. When ctx ends first, Poll returns without waiting for those rounds. A
// round that the background poller started keeps its own context, so a test
// that stops waiting at its deadline does not cancel it; a round that this
// call started ends with ctx.
func (h *Hub) Poll(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.poll(ctx).wait()
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// poll runs one poller round. The startup checks complete before it returns;
// the returned rounds close when the admission reconciliation and the release
// of ended claims end. At most one round of each kind is in flight: while a
// previous round is still running (for example, blocked in a vendor call),
// poll returns that round's channel and starts no new one.
func (h *Hub) poll(ctx context.Context) pollRounds {
	rounds := pollRounds{
		h.admissionRound.start(func() { h.reconcileAdmissions(ctx) }),
		h.releaseRound.start(func() { h.releaseEnded(ctx) }),
	}
	h.checkStarting(ctx)
	return rounds
}

func (h *Hub) releaseEnded(ctx context.Context) {
	ended, err := h.heldClaims(ctx, bestEffortClaimLookup, "NOT (r.state = ANY($1))", work.OpenRequestStates())
	if err != nil {
		if ctx.Err() == nil {
			h.log.WarnContext(ctx, "agent_claims_poll_failed", slog.Any("error", err))
		}
		return
	}
	for _, hc := range ended {
		if _, err := h.releaseClaim(ctx, hc.claim, hc.req); err != nil && ctx.Err() == nil {
			h.log.WarnContext(ctx, "agent_claim_release_failed", slog.String("organization_id", hc.claim.OrganizationID), slog.String("request_id", hc.claim.RequestID),
				slog.Any("error", err))
		}
	}
}

func (h *Hub) checkStarting(ctx context.Context) {
	starting, err := h.heldClaims(ctx, bestEffortClaimLookup, `r.state = $1 AND EXISTS (SELECT 1 FROM runners n WHERE n.request_id = r.request_id AND n.state = $2)`,
		int16(sandrunv1.RequestState_REQUEST_STATE_STARTING), int16(sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK))
	if err != nil {
		if ctx.Err() == nil {
			h.log.WarnContext(ctx, "agent_starting_claims_poll_failed", slog.Any("error", err))
		}
		return
	}
	byIntegration := map[string][]heldClaim{}
	for _, hc := range starting {
		byIntegration[hc.claim.IntegrationID] = append(byIntegration[hc.claim.IntegrationID], hc)
	}
	for id, list := range byIntegration {
		c0 := list[0].claim
		in, err := h.integrations.Get(ctx, h.svc.DB.Pool, c0.OrganizationID, id)
		if err != nil {
			if ctx.Err() == nil {
				h.log.WarnContext(ctx, "agent_starting_integration_load_failed", slog.String("organization_id", c0.OrganizationID),
					slog.String("agent_integration_id", id), slog.Any("error", err))
			}
			continue
		}
		v := h.vendors[in.Vendor]
		claims := make([]*Claim, len(list))
		reqs := map[string]*work.Request{}
		for i, hc := range list {
			claims[i] = hc.claim
			reqs[hc.claim.RequestID] = hc.req
		}
		// A failed check of some claims does not discard the claims that the
		// vendor confirmed: CheckStarted reports each confirmation as it is made.
		// Each confirmation marks its runner BUSY at once, so a stalled or
		// failed lookup of a later claim leaves the earlier transition intact.
		err = v.CheckStarted(ctx, in, claims, func(reqID string) {
			if req := reqs[reqID]; req != nil {
				if err := h.markBusy(ctx, req); err != nil {
					h.log.WarnContext(ctx, "runner_update_failed", slog.String("request_id", reqID), slog.Any("error", err))
				}
			}
		})
		if err != nil && ctx.Err() == nil {
			h.log.WarnContext(ctx, "agent_session_check_failed", slog.String("organization_id", in.OrganizationID), slog.String("agent_integration_id", in.ID), slog.Any("error", err))
		}
	}
}
