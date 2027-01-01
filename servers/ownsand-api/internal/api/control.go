// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
)

// Control runs the lease holder's background work: the control event
// processor, the offline sweep, the R2 clean-up worker and the export
// verifier.
type Control struct {
	S *Service
	// ExportVerifyTicks overrides the verifier ticker for tests. Set it
	// before Run. A nil channel uses the default ticker.
	ExportVerifyTicks <-chan time.Time

	kick chan struct{}

	// noExportVerifyStore logs once that the verifier has no object store.
	noExportVerifyStore sync.Once

	mu sync.Mutex
	// cursor is the last processed control event; -1 means unset.
	cursor int64
	// cursorGen changes when acquisition starts or the lease is lost.
	// Reads and event batches use it to detect a change of lease period.
	cursorGen uint64
	// firstChannelGen is the first generation this period can register.
	firstChannelGen uint64
	// retryBaseline allows polling to establish the baseline after the
	// acquisition read has failed in this lease period.
	retryBaseline bool
	// deferredDeletes also marks channels applying their first report, even
	// when they have no queued deletes yet. mu guards the handoff to ready.
	deferredDeletes map[*hub.Conn][]events.Event

	// Seams of the event processor. NewControl sets them to the database
	// functions; tests replace them to interleave lease transitions with a
	// batch deterministically.
	latestID   func(ctx context.Context) (int64, error)
	readEvents func(ctx context.Context, after int64, limit int) ([]events.Event, error)
	// handleEvent delivers one event. A non-nil error means the event could
	// not be handled for a transient reason and must be delivered again:
	// processEvents stops the batch at that event and the next poll reads
	// from it. A nil return means the event is done or deliberately skipped.
	handleEvent func(ctx context.Context, e events.Event, channels channelGenerations) error
	// loadDeleteTarget reads the sandbox of a delete event. NewControl sets
	// it to loadSandbox on the pool; tests replace it to fail the lookup.
	loadDeleteTarget func(ctx context.Context, orgID, sandboxID string) (*sandboxRow, error)
}

// NewControl returns the background worker of s and installs s.Notify.
func NewControl(s *Service) *Control {
	c := &Control{S: s, kick: make(chan struct{}, 1), cursor: -1}
	c.latestID = func(ctx context.Context) (int64, error) { return events.LatestID(ctx, s.DB.Pool) }
	c.readEvents = func(ctx context.Context, after int64, limit int) ([]events.Event, error) {
		return events.After(ctx, s.DB.Pool, after, limit)
	}
	c.handleEvent = c.handle
	c.loadDeleteTarget = func(ctx context.Context, orgID, sandboxID string) (*sandboxRow, error) {
		return loadSandbox(ctx, s.DB.Pool, orgID, sandboxID, false)
	}
	s.control = c
	s.Notify = c.Kick
	s.BaselineReady = c.baselineReady
	return c
}

// baselineReady reports whether the cursor of the current lease period is
// set. Agent channel admission requires it (Service.BaselineReady): the
// baseline then precedes everything that a channel reads, so a control event
// that commits after a channel observed the device state or limits is after
// the baseline and the event processor delivers it. LeaseLost clears the
// cursor, so a later lease period starts without a baseline again. The
// check takes only c.mu, and no code path takes the lease lock while it
// holds c.mu, so it is safe inside Lease.WhileHeld.
func (c *Control) baselineReady() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cursor >= 0
}

// Kick asks the event processor to poll now.
func (c *Control) Kick() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// LeaseAcquired starts the event processor at the newest event: events
// older than the lease belong to channels of the previous holder, and the
// state reports of reconnecting agents trigger pending deletes again. The
// lease cancels ctx at the confirmed expiry of the ownership period, so the
// database read cannot delay the loss transition; a failed read leaves the
// cursor unset and the event processor repeats it while the lease is held.
// The lease is already held while this runs, but agent channels are refused
// until the cursor is stored (baselineReady), so no channel is admitted
// before the baseline.
func (c *Control) LeaseAcquired(ctx context.Context) {
	c.mu.Lock()
	c.cursorGen++
	gen := c.cursorGen
	c.firstChannelGen = c.S.Hub.LastGeneration() + 1
	c.cursor = -1
	c.retryBaseline = false
	c.deferredDeletes = nil
	c.mu.Unlock()

	id, err := c.readBaseline(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cursorGen != gen {
		return
	}
	if err != nil {
		c.retryBaseline = true
		return
	}
	c.cursor = id
}

func (c *Control) readBaseline(ctx context.Context) (int64, error) {
	c.mu.Lock()
	latestID := c.latestID
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	id, err := latestID(ctx)
	if err != nil {
		c.S.Logger.Warn("control_event_cursor_failed", slog.Any("error", err))
	}
	return id, err
}

// initCursor retries a failed acquisition read. It can publish a baseline
// only for the lease period that allowed the retry. If the read fails,
// the next poll can retry again while the lease is held.
func (c *Control) initCursor(ctx context.Context, gen uint64) {
	id, err := c.readBaseline(ctx)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cursorGen != gen || c.cursor >= 0 || !c.retryBaseline {
		c.S.Logger.Info("control_event_batch_superseded", slog.Int64("cursor", c.cursor))
		return
	}
	c.cursor = id
	c.retryBaseline = false
}

// ProcessedCursor returns the delivery ID of the last control event that this
// instance processed as the lease holder. ok is false when the cursor is
// unset: LeaseLost clears it, so an instance that is not the lease holder
// reports false, and so does a holder whose cursor read failed. The janitor
// deletes control events only up to this cursor, so an event that no lease
// holder has processed is never deleted by its age. A cursor that outlives
// the lease by the moment before LeaseLost runs only covers events that this
// instance processed, so the janitor cannot delete an unprocessed event then
// either.
func (c *Control) ProcessedCursor() (id int64, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cursor, c.cursor >= 0
}

// LeaseLost closes every agent channel; agents reconnect to the new holder.
func (c *Control) LeaseLost() {
	c.mu.Lock()
	c.cursor = -1
	c.retryBaseline = false
	c.cursorGen++
	c.deferredDeletes = nil
	c.mu.Unlock()
	c.S.Hub.CloseAll(errLeaseLost)
}

var errLeaseLost = leaseLostError{}

type leaseLostError struct{}

func (leaseLostError) Error() string { return "the instance released the lease" }

// Run runs the workers until ctx ends.
func (c *Control) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(4)
	go func() { defer wg.Done(); c.runEvents(ctx) }()
	go func() { defer wg.Done(); c.runOfflineSweep(ctx) }()
	go func() { defer wg.Done(); c.runCleanup(ctx) }()
	go func() { defer wg.Done(); c.runExportVerifier(ctx) }()
	wg.Wait()
}

func (c *Control) runEvents(ctx context.Context) {
	t := time.NewTicker(c.S.Timing.EventPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-c.kick:
		}
		c.processEvents(ctx)
	}
}

// processEvents delivers the events after the cursor. It retries baseline
// initialization only after the acquisition read fails. The cursor belongs to
// the lease period in which the batch started: when LeaseLost or
// LeaseAcquired runs while the batch is in flight, the batch stops before
// its next read, its next delivery and its cursor store, so it neither
// delivers an event of a newer period nor replaces the cursor that
// LeaseAcquired stored. Deliveries that already returned are not undone.
//
// When handleEvent returns an error for an event, the batch stops at that
// event: the cursor is stored up to the event before it (under the same
// generation check) and the next poll reads again from the failed event, so
// the events before it are not delivered twice and the events after it wait
// until it is handled. A failure that never clears therefore holds back the
// later events and the janitor's cleanup (it deletes only up to the cursor)
// for as long as it lasts; there is no retry bound.
func (c *Control) processEvents(ctx context.Context) {
	if c.S.Lease == nil {
		return
	}
	var (
		period        *lease.Period
		cursor        int64
		gen           uint64
		retryBaseline bool
	)
	if !c.S.Lease.WhileHeld(func(held *lease.Period) {
		c.mu.Lock()
		defer c.mu.Unlock()
		period = held
		cursor, gen, retryBaseline = c.cursor, c.cursorGen, c.retryBaseline
	}) {
		return
	}
	if period != nil {
		var cancel context.CancelFunc
		ctx, cancel = period.ContextUntilLoss(ctx)
		defer cancel()
	}
	if cursor < 0 {
		if retryBaseline {
			c.initCursor(ctx, gen)
		}
		return
	}
	for {
		c.drainDeferredDeletes(ctx, period, gen)
		if ctx.Err() != nil || !c.cursorCurrent(gen) {
			return
		}
		batch, err := c.readEvents(ctx, cursor, 500)
		if err != nil {
			if ctx.Err() == nil {
				c.S.Logger.Warn("control_events_read_failed", slog.Any("error", err))
			}
			return
		}
		for _, e := range batch {
			channels, admitted := c.admitEvent(period, gen)
			if !admitted {
				c.S.Logger.Info("control_event_batch_superseded", slog.Int64("cursor", cursor))
				return
			}
			if ctx.Err() != nil {
				c.storeCursor(gen, cursor)
				return
			}
			if err := c.handleEvent(ctx, e, channels); err != nil {
				// The cursor stays at the event before e, so the next poll
				// delivers e again. A canceled context is a shutdown, not a
				// failure of the event.
				if ctx.Err() == nil {
					c.S.Logger.Warn("control_event_retry",
						slog.Int64("event_id", e.ID),
						slog.Int("kind", int(e.Kind)),
						slog.String("sandbox_id", e.SandboxID),
						slog.String("device_id", e.DeviceID),
						slog.Any("error", err))
				}
				c.storeCursor(gen, cursor)
				return
			}
			cursor = e.ID
		}
		if !c.storeCursor(gen, cursor) {
			return
		}
		if len(batch) < 500 {
			return
		}
	}
}

// storeCursor stores cursor as the processed cursor when no lease transition
// ran since the batch copied generation gen, and reports whether it did.
func (c *Control) storeCursor(gen uint64, cursor int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cursorGen != gen {
		c.S.Logger.Info("control_event_batch_superseded", slog.Int64("cursor", cursor))
		return false
	}
	c.cursor = cursor
	return true
}

func (c *Control) cursorCurrent(gen uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cursorGen == gen
}

// channelGenerations identifies the channels registered in a lease period by
// the time an event was admitted. Data path records use the same generations.
type channelGenerations struct {
	first, last uint64
	// period is the ownership period that admitted the event. A delivery that
	// can outlive its admission (a delete after a database lookup or a wait
	// for queue space) publishes only while this period still holds the
	// confirmed lease. Nil publishes without that check; only tests that
	// build their own generations leave it unset.
	period *lease.Period
}

func (g channelGenerations) contains(generation uint64) bool {
	return g.first <= generation && generation <= g.last
}

func (g channelGenerations) includes(conn *hub.Conn) bool {
	return conn != nil && g.contains(conn.Generation)
}

// admitEvent checks ownership and the cursor generation before capturing the
// channel range. Channel registration uses the same ownership lock. A later
// channel reads state after the event committed, so it reconciles that state
// without this delivery.
func (c *Control) admitEvent(period *lease.Period, gen uint64) (channels channelGenerations, admitted bool) {
	c.S.Lease.WhileHeld(func(held *lease.Period) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if held == period && c.cursorGen == gen {
			channels = channelGenerations{first: c.firstChannelGen, last: c.S.Hub.LastGeneration(), period: held}
			admitted = true
		}
	})
	return channels, admitted
}

// handle delivers one control event. It returns an error only for a failure
// that a later attempt can recover from (see Control.handleEvent); every
// other outcome, including a skipped event, returns nil.
func (c *Control) handle(ctx context.Context, e events.Event, channels channelGenerations) error {
	s := c.S
	switch e.Kind {
	case events.KindDeviceConfigChanged:
		if conn := s.Hub.Get(e.DeviceID); channels.includes(conn) {
			_ = s.sendConfiguration(ctx, conn)
		}
	case events.KindAgentPolicyChanged, events.KindAgentReleasesChanged:
		for _, conn := range s.Hub.All() {
			if e.Kind == events.KindAgentPolicyChanged && conn.OrganizationID != e.OrganizationID {
				continue
			}
			if !channels.includes(conn) || s.Hub.Live(conn.DeviceID) != conn {
				continue
			}
			// The channel reads the latest state and retries on heartbeat.
			// Signaling lets the cursor advance while evaluation is busy.
			conn.RequestUpdateEvaluation(hub.UpdateEvaluationRequired)
		}
	case events.KindSandboxDeleteRequested, events.KindSnapshotDeleted:
		conn := s.Hub.Get(e.DeviceID)
		if channels.includes(conn) && c.readyForDelete(conn, e) {
			return c.deliverDelete(ctx, conn, channels.period, e)
		}
	case events.KindDeviceRemoved:
		if s.DataPath != nil {
			s.DataPath.HandleEvent(ctx, e, channels)
		}
		conn := s.Hub.Get(e.DeviceID)
		if !channels.includes(conn) {
			return nil
		}
		// The clean-up command goes out first; the nil envelope makes the
		// writer close the channel after it. A heartbeat or state report
		// that saw the removal first has already done this once.
		s.cleanUpRemovedDevice(ctx, conn)
	}
	if s.DataPath != nil {
		switch e.Kind {
		case events.KindAPIKeyRevoked, events.KindMembershipEnded, events.KindSandboxDeleted, events.KindOrganizationDeleted:
			s.DataPath.HandleEvent(ctx, e, channels)
		}
	}
	return nil
}

// beginInitialReport publishes that the first report is about to read
// inventory. A delete skipped before this point is already committed and
// visible to the report.
func (c *Control) beginInitialReport(conn *hub.Conn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cursor < 0 || conn.Generation < c.firstChannelGen || conn.Context().Err() != nil {
		return
	}
	if c.deferredDeletes == nil {
		c.deferredDeletes = make(map[*hub.Conn][]events.Event)
	}
	c.deferredDeletes[conn] = nil
}

// readyForDelete either admits immediate delivery or leaves the event with
// the channel applying its first report. Both decisions use the same lock
// as the readiness transition.
func (c *Control) readyForDelete(conn *hub.Conn, e events.Event) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if conn.Reconciled() {
		return true
	}
	if pending, applying := c.deferredDeletes[conn]; applying {
		c.deferredDeletes[conn] = append(pending, e)
	}
	return false
}

// finishInitialReport publishes readiness after the acknowledgement enters
// the outbound queue. The report handler sends the deletes it found, so only
// other deferred deletes need to go through the worker.
func (c *Control) finishInitialReport(conn *hub.Conn, res reconcileResult) {
	sandboxes := make(map[string]struct{}, len(res.deletes))
	for _, d := range res.deletes {
		sandboxes[d.sandboxID] = struct{}{}
	}
	snapshots := make(map[string]struct{}, len(res.snapshotDeletes))
	for _, id := range res.snapshotDeletes {
		snapshots[id] = struct{}{}
	}

	c.mu.Lock()
	pending := slices.DeleteFunc(c.deferredDeletes[conn], func(e events.Event) bool {
		if e.Kind == events.KindSandboxDeleteRequested {
			_, covered := sandboxes[e.SandboxID]
			return covered
		}
		_, covered := snapshots[e.SnapshotID]
		return covered
	})
	if len(pending) == 0 {
		delete(c.deferredDeletes, conn)
	} else {
		c.deferredDeletes[conn] = pending
	}
	conn.SetReconciled()
	c.mu.Unlock()

	if len(pending) != 0 {
		c.Kick()
	}
}

// drainDeferredDeletes claims each ready queue when it visits the channel,
// so an interrupted pass leaves the unvisited queues pending. A failed
// lookup stays pending on its original channel while the cursor and other
// deferred deletes can advance. Each delivery needs the same admission as an
// ordinary event: the captured lease period must still hold the confirmed
// lease and the cursor generation must be unchanged. The context alone is not
// enough, because it ends only when the loss callback runs, which can be after
// the confirmed deadline.
func (c *Control) drainDeferredDeletes(ctx context.Context, period *lease.Period, gen uint64) {
	if ctx.Err() != nil {
		return
	}
	if _, admitted := c.admitEvent(period, gen); !admitted {
		return
	}
	c.mu.Lock()
	var ready []*hub.Conn
	if c.cursorGen == gen {
		for conn := range c.deferredDeletes {
			switch {
			case c.S.Hub.Get(conn.DeviceID) != conn:
				delete(c.deferredDeletes, conn)
			case conn.Reconciled():
				ready = append(ready, conn)
			}
		}
	}
	c.mu.Unlock()

	for _, conn := range ready {
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		if c.cursorGen != gen {
			c.mu.Unlock()
			return
		}
		pending := c.deferredDeletes[conn]
		delete(c.deferredDeletes, conn)
		c.mu.Unlock()

		retry := pending[:0]
		for i, e := range pending {
			if _, admitted := c.admitEvent(period, gen); !admitted || ctx.Err() != nil {
				// Keep the undelivered deletes for a later pass of this
				// period; a new generation discards them with the channel.
				c.requeueDeferred(conn, gen, append(retry, pending[i:]...))
				return
			}
			if c.S.Hub.Get(conn.DeviceID) != conn {
				break
			}
			if err := c.deliverDelete(ctx, conn, period, e); err != nil {
				// A canceled period (lease loss or shutdown) stops the batch
				// silently; the next iteration returns on ctx.Err().
				if ctx.Err() == nil {
					c.S.Logger.WarnContext(ctx, "control_deferred_delete_retry",
						slog.Int64("event_id", e.ID), slog.String("sandbox_id", e.SandboxID),
						slog.String("device_id", e.DeviceID), slog.Any("error", err))
				}
				retry = append(retry, e)
			}
		}
		if len(retry) != 0 {
			clear(pending[len(retry):])
			c.requeueDeferred(conn, gen, retry)
		}
	}
}

// requeueDeferred puts pending ahead of any deletes queued since the claim.
// It keeps the deletes only while the generation and channel are current.
func (c *Control) requeueDeferred(conn *hub.Conn, gen uint64, pending []events.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cursorGen == gen && c.S.Hub.Get(conn.DeviceID) == conn {
		c.deferredDeletes[conn] = append(pending, c.deferredDeletes[conn]...)
	}
}

// errDeleteLeaseEnded reports a deferred delete that was not published
// because its ownership period no longer holds the confirmed lease.
var errDeleteLeaseEnded = errors.New("the lease period of the delete delivery ended")

// deliverDelete sends one delete command. period is the ownership period that
// admitted the delivery. Admission precedes the target lookup and the wait for
// queue space, and either can cross the confirmed lease deadline before the
// loss callback runs, so the publication checks the period again and returns
// errDeleteLeaseEnded instead of queueing a command on the channel of an
// instance that no longer owns it. The delete stays durable
// (delete_pending, or the snapshot record's absence), and the next holder
// sends it when the device's state report lists it.
func (c *Control) deliverDelete(ctx context.Context, conn *hub.Conn, period *lease.Period, e events.Event) error {
	if e.Kind == events.KindSnapshotDeleted {
		return c.publishDelete(ctx, conn, period, func() (commandInfo, *ownsandv1.AgentCommand) {
			return deleteSnapshotCommand(e.OrganizationID, e.SnapshotID)
		})
	}
	c.mu.Lock()
	load := c.loadDeleteTarget
	c.mu.Unlock()
	// Each lookup has its own deadline below the period context, so a
	// stalled lookup returns an error and takes the retry path instead of
	// blocking the single event worker until the lease ends.
	lookupCtx, cancel := context.WithTimeout(ctx, c.S.deleteLookupTimeout())
	sb, err := load(lookupCtx, e.OrganizationID, e.SandboxID)
	cancel()
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			// The row is gone and the delete is obsolete.
			return nil
		}
		return err
	}
	if !isTerminal(sb.AgentState) && sb.DeletePending {
		return c.publishDelete(ctx, conn, period, func() (commandInfo, *ownsandv1.AgentCommand) {
			return deleteSandboxCommand(e.OrganizationID, pendingDelete{sandboxID: sb.ID, reason: sb.DeleteEndReason})
		})
	}
	return nil
}

// publishDelete queues the command that build returns, fenced by period (see
// deliverDelete). Any other send failure is only logged, like sendDelete.
func (c *Control) publishDelete(ctx context.Context, conn *hub.Conn, period *lease.Period, build func() (commandInfo, *ownsandv1.AgentCommand)) error {
	info, cmd := build()
	var err error
	if period == nil {
		_, err = c.S.sendCommand(ctx, conn, info, cmd)
	} else {
		_, err = c.S.sendPeriodCommand(ctx, conn, period, info, cmd, errDeleteLeaseEnded)
	}
	if errors.Is(err, errDeleteLeaseEnded) {
		c.S.Logger.InfoContext(ctx, "control_delete_not_published_lease_ended",
			slog.String("device_id", conn.DeviceID), slog.String("sandbox_id", info.sandboxID), slog.String("snapshot_id", info.snapshotID))
		return err
	}
	c.S.logDeleteSendFailure(ctx, conn, err)
	return nil
}

// expireCommands removes the command records whose channel closed longer
// ago than the command grace period. It changes no durable state and
// synthesizes no command failure: the result of an expired command was lost,
// and the agent's next state report reconciles the sandbox as usual.
func (s *Service) expireCommands(ctx context.Context) {
	if n := s.commands.expire(s.commandRetentionNow(), s.commandGrace()); n > 0 {
		s.Logger.InfoContext(ctx, "agent_commands_expired", slog.Int("commands", n), slog.Duration("grace", s.commandGrace()))
	}
}

// runOfflineSweep marks devices offline that are ONLINE in the database
// but have no channel on the lease holder and were not heard from for the
// heartbeat timeout (for example after a lease handover or a crash).
func (c *Control) runOfflineSweep(ctx context.Context) {
	t := time.NewTicker(c.S.Timing.OfflineSweep)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		// The sweep also drops the expired command records. It runs without
		// the lease: a record outlives the lease only when its channel closed
		// at the lease release, and it must expire then too.
		c.S.expireCommands(ctx)
		// Sessions and pending revocations are bound to channels of this
		// instance. Sweep them even when it no longer holds the lease.
		if c.S.DataPath != nil {
			c.S.DataPath.SweepExpired(ctx)
		}
		c.sweepOfflineDevices(ctx)
	}
}

func (c *Control) sweepOfflineDevices(parent context.Context) {
	s := c.S
	if s.Lease == nil {
		return
	}
	var period *lease.Period
	s.Lease.WhileHeld(func(held *lease.Period) { period = held })
	if period == nil {
		return
	}
	ctx, cancel := period.Context(parent)
	defer cancel()
	if ctx.Err() != nil {
		return
	}

	online := int16(ownsandv1.DeviceState_DEVICE_STATE_ONLINE)
	offline := int16(ownsandv1.DeviceState_DEVICE_STATE_OFFLINE)
	const eligible = `state = $1 AND (last_seen_time IS NULL OR last_seen_time < $2)
		AND NOT (device_id::text = ANY($3))`
	// snapshot reads the live channel set and the staleness cutoff. An empty
	// array excludes no device; pgx encodes a nil slice as NULL.
	snapshot := func() ([]string, time.Time) {
		live := []string{}
		for _, conn := range s.Hub.All() {
			live = append(live, conn.DeviceID)
		}
		return live, s.now().Add(-s.Timing.HeartbeatTimeout)
	}
	live, cutoff := snapshot()

	var updated, reconnecting []string
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		// Take device locks in ID order before sharing the lease lock, so
		// lease release and takeover can proceed while a device row is busy.
		rows, err := tx.Query(ctx, `SELECT device_id::text FROM devices WHERE `+eligible+`
			ORDER BY devices.device_id FOR UPDATE`, online, cutoff, live)
		if err != nil {
			return err
		}
		locked, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil || len(locked) == 0 {
			return err
		}

		expiry, err := period.LockRow(ctx, tx)
		if err != nil || expiry.IsZero() {
			return err
		}
		// Hold the hub fences of the locked devices from the final snapshot
		// to the end of the write, so that no channel registers between the
		// two (a registration waits for the fence). Waiting for the locks can
		// take long enough for a device to reconnect, and the wall clock can
		// step back meanwhile. Read the live channel set and the cutoff
		// again, so a device whose new channel registered after the first
		// snapshot is not set offline by the stale predicate. Registration
		// precedes the reconcile that refreshes the row, so the channel set
		// covers a reconcile still waiting on the device lock held here.
		// Check the database clock after both locks. Keep the lease row
		// locked until commit so another holder cannot take over mid-write.
		return s.Hub.HoldDevices(locked, func(connected func(string) bool) error {
			live, cutoff = snapshot()
			rows, err := tx.Query(ctx, `UPDATE devices SET state = $4 WHERE `+eligible+`
				AND device_id = ANY($5::text[]::uuid[])
				AND (SELECT clock_timestamp() < $6::timestamptz)
				RETURNING device_id::text`, online, cutoff, live, offline, locked, expiry)
			if err != nil {
				return err
			}
			written, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			// A channel that asked to register while the update ran waits for
			// its fence and is not in the snapshot. The device is reconnecting,
			// so undo the write instead of reporting it offline until the
			// first state report of the new channel.
			updated, reconnecting = updated[:0], reconnecting[:0]
			for _, id := range written {
				if connected(id) {
					reconnecting = append(reconnecting, id)
				} else {
					updated = append(updated, id)
				}
			}
			if len(reconnecting) == 0 {
				return nil
			}
			_, err = tx.Exec(ctx, `UPDATE devices SET state = $1 WHERE state = $2
				AND device_id = ANY($3::text[]::uuid[])`, online, offline, reconnecting)
			return err
		})
	})
	if err != nil {
		if !errors.Is(err, ctx.Err()) {
			s.Logger.WarnContext(parent, "offline_sweep_failed", slog.Any("error", err))
		}
		return
	}
	for _, id := range updated {
		s.Logger.InfoContext(parent, "device_offline", slog.String("device_id", id), slog.String("cause", "not heard from"))
	}
	for _, id := range reconnecting {
		s.Logger.InfoContext(parent, "offline_sweep_device_reconnecting", slog.String("device_id", id), slog.String("reason", "a channel registered during the offline sweep"))
	}
}

const (
	cleanupBackoffMax    = time.Hour
	cleanupClaimDuration = 10 * time.Minute
	cleanupDeleteTimeout = 9 * time.Minute
)

// runCleanup runs the R2 clean-up jobs: the first sweep at once, the final
// sweep after every signed upload URL for the prefix expired, retrying
// failures with exponential backoff and logging each failure.
func (c *Control) runCleanup(ctx context.Context) {
	t := time.NewTicker(c.S.Timing.CleanupPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if c.S.Objects != nil {
			c.RunCleanupOnce(ctx)
		}
	}
}

// uploadExpiryRetention is how long the record of an issued upload URL expiry
// outlives the expiry. A clean-up job needs the record only while the expiry
// is later than the job's own deadline, which the clock of its process
// computes; the margin covers a wall clock step of that size between signing
// and the deletion that records the job. A record that survives its
// snapshot is pruned here, so no deletion path has to remove it.
const uploadExpiryRetention = 24 * time.Hour

// pruneUploadExpiries deletes the records of upload URL expiries that ended
// more than uploadExpiryRetention ago.
func (c *Control) pruneUploadExpiries(ctx context.Context) {
	s := c.S
	if _, err := s.DB.Pool.Exec(ctx, "DELETE FROM snapshot_upload_expiries WHERE expire_time < $1", s.now().Add(-uploadExpiryRetention)); err != nil && ctx.Err() == nil {
		s.Logger.Warn("upload_expiry_prune_failed", slog.Any("error", err))
	}
}

// RunCleanupOnce processes the due clean-up jobs once.
func (c *Control) RunCleanupOnce(ctx context.Context) {
	s := c.S
	c.pruneUploadExpiries(ctx)
	// Give other due jobs a turn after a partial sweep or a database failure.
	// Use a non-nil slice so pgx sends an empty array instead of SQL NULL.
	skippedJobIDs := []string{}
	for {
		job, err := c.claimCleanupJob(ctx, skippedJobIDs)
		if err == nil && job.id == "" {
			return
		}
		var partial bool
		if err == nil {
			deleteCtx, cancel := context.WithDeadline(ctx, job.deleteDeadline)
			deleted, deleteErr := s.Objects.DeletePrefix(deleteCtx, job.prefix)
			sweepTimedOut := deleteCtx.Err() == context.DeadlineExceeded && errors.Is(deleteErr, context.DeadlineExceeded)
			cancel()
			if ctx.Err() != nil {
				return
			}

			partial = deleted > 0 && (sweepTimedOut || errors.Is(deleteErr, objectstore.ErrSweepBudget))
			var completed bool
			completed, err = c.settleCleanupJob(ctx, job, deleteErr, partial)
			if err == nil && completed {
				s.Logger.Info("r2_cleanup_completed", slog.String("job_id", job.id))
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.Logger.Warn("r2_cleanup_job_failed", slog.String("job_id", job.id), slog.Any("error", err))
			if job.id == "" {
				return
			}
		}
		if partial || err != nil {
			skippedJobIDs = append(skippedJobIDs, job.id)
		}
	}
}

type cleanupJob struct {
	id             string
	prefix         string
	firstDone      bool
	finalAfter     time.Time
	attempts       int
	dueAt          time.Time
	claimedUntil   time.Time
	startedAt      time.Time
	deleteDeadline time.Time
}

func (c *Control) claimCleanupJob(ctx context.Context, skippedJobIDs []string) (cleanupJob, error) {
	s := c.S
	var job cleanupJob
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		// Start the deletion budget before writing the claim so a slow commit
		// cannot extend R2 requests past the claim's expiration.
		job.deleteDeadline = time.Now().Add(cleanupDeleteTimeout)
		job.startedAt = s.now()
		err := tx.QueryRow(ctx, `SELECT job_id::text, prefix, first_sweep_done, final_sweep_after, attempts, next_attempt_time FROM r2_cleanup_jobs
			WHERE next_attempt_time <= $1 AND NOT (job_id::text = ANY($2::text[])) ORDER BY next_attempt_time LIMIT 1 FOR UPDATE SKIP LOCKED`, job.startedAt, skippedJobIDs).
			Scan(&job.id, &job.prefix, &job.firstDone, &job.finalAfter, &job.attempts, &job.dueAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// Read back the stored timestamp to match PostgreSQL's precision at settlement.
		return tx.QueryRow(ctx, `UPDATE r2_cleanup_jobs SET next_attempt_time = $2 WHERE job_id = $1
			RETURNING next_attempt_time`, job.id, job.startedAt.Add(cleanupClaimDuration)).Scan(&job.claimedUntil)
	})
	return job, err
}

func (c *Control) settleCleanupJob(ctx context.Context, job cleanupJob, deleteErr error, partial bool) (bool, error) {
	s := c.S
	var completed bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		// Match the claim timestamp in every write. An expired claim can be
		// replaced while the previous worker is still trying to settle it.
		if deleteErr == nil && job.firstDone && !job.startedAt.Before(job.finalAfter) {
			tag, err := tx.Exec(ctx, "DELETE FROM r2_cleanup_jobs WHERE job_id = $1 AND next_attempt_time = $2", job.id, job.claimedUntil)
			completed = tag.RowsAffected() != 0
			return err
		}

		next := s.now()
		switch {
		case deleteErr == nil:
			job.firstDone = true
			job.attempts = 0
			if next.Before(job.finalAfter) {
				next = job.finalAfter
			}
		case !partial:
			job.attempts++
			backoff := min(time.Duration(1<<min(job.attempts, 12))*time.Second, cleanupBackoffMax)
			s.Logger.Warn("r2_cleanup_failed", slog.String("job_id", job.id), slog.Int("attempts", job.attempts), slog.Any("error", deleteErr))
			next = next.Add(backoff)
		}
		// A reclaim reads the expired claim timestamp as its due time. Advance
		// that value at Postgres precision so a stale worker cannot match it again.
		if earliest := job.dueAt.Add(time.Microsecond); next.Before(earliest) {
			next = earliest
		}
		_, err := tx.Exec(ctx, `UPDATE r2_cleanup_jobs SET first_sweep_done = $3, attempts = $4, next_attempt_time = $5
			WHERE job_id = $1 AND next_attempt_time = $2`, job.id, job.claimedUntil, job.firstDone, job.attempts, next)
		return err
	})
	return completed, err
}
