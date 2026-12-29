// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// DefaultBillingEnforceInterval is the interval of the suspension worker.
const DefaultBillingEnforceInterval = 10 * time.Second

// billingEnforceParallel bounds the commands in flight across all passes.
const billingEnforceParallel = 8

// billingEnforceOrgParallel caps the share of one organization.
const billingEnforceOrgParallel = 4

// BillingEnforcer is the suspension worker
// (docs/servers-ownsand-api-foundation.md#suspension-and-resume). On the
// lease holder it pauses every RUNNING sandbox of a SUSPENDED organization
// through the PauseSandbox path and marks it as paused by billing, and after
// Delino Accounts confirmed the recovery (ALLOWED) it resumes only the
// marked sandboxes that are still PAUSED. The mark is durable billing pause
// ownership: it stays after the resume and while the sandbox is RUNNING,
// until a caller's PauseSandbox takes the ownership or the sandbox ends (see
// resume). It acts only on confirmed statuses: the fail-open rule of stale
// statuses never pauses or resumes a sandbox. Every pass is idempotent and
// restart-safe, because the mark is persisted; a pause or resume that fails
// (for example because the device is offline) is retried by a later pass.
type BillingEnforcer struct {
	s        *Service
	interval time.Duration
	kick     chan struct{}
	commands sync.WaitGroup
}

// NewBillingEnforcer returns the suspension worker; a zero interval selects
// DefaultBillingEnforceInterval.
func NewBillingEnforcer(s *Service, interval time.Duration) *BillingEnforcer {
	if interval <= 0 {
		interval = DefaultBillingEnforceInterval
	}
	return &BillingEnforcer{s: s, interval: interval, kick: make(chan struct{}, 1)}
}

// Kick runs a pass soon, for example after a status change.
func (e *BillingEnforcer) Kick() {
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

// Run selects targets on the lease holder and dispatches them across passes.
// It waits for started work to return before shutdown.
func (e *BillingEnforcer) Run(ctx context.Context) {
	if e.s.Lease == nil || e.s.Billing == nil {
		return
	}
	e.s.initOrderSlots()
	// A silent organization must leave ordering slots available as well as
	// dispatcher slots. For the default shared pool, this means one of two.
	perOrg := min(billingEnforceOrgParallel, max(1, cap(e.s.orderSlots.sem)/2))
	d := newBillingDispatcher(billingEnforceParallel, perOrg, &e.commands)
	defer e.commands.Wait()

	var period *lease.Period
	var periodCtx context.Context
	var cancelPeriod context.CancelFunc
	var lost <-chan struct{}
	endPeriod := func() {
		if period != nil {
			cancelPeriod()
			period, lost = nil, nil
			d.dropQueued()
		}
	}
	defer endPeriod()
	dispatch := func() {
		if period != nil && d.dispatch(periodCtx, func() error { return e.s.checkBillingPeriod(periodCtx, period) }) != nil {
			endPeriod()
		}
	}
	selectAndDispatch := func(sandboxID string) {
		if period == nil {
			return
		}
		work, err := e.selectBillingWork(periodCtx, period, sandboxID, nil)
		if err == nil {
			d.enqueue(work)
		}
		dispatch()
	}

	t := time.NewTicker(e.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-lost:
			endPeriod()
			continue
		case work := <-d.done:
			if reselect := d.complete(work); reselect != nil && reselect == period {
				selectAndDispatch(work.sandbox)
			} else {
				dispatch()
			}
			continue
		case <-t.C:
		case <-e.kick:
		}
		var held *lease.Period
		e.s.Lease.WhileHeld(func(current *lease.Period) { held = current })
		if held != period {
			endPeriod()
			if held != nil {
				period = held
				periodCtx, cancelPeriod = period.ContextUntilLoss(ctx)
				lost = periodCtx.Done()
			}
		}
		selectAndDispatch("")
	}
}

// errBillingStale is returned by the send hook of a pause or resume that an
// organization's billing phase made obsolete between the selection of the
// target and the moment the command is sent. The worker drops such work
// quietly.
var errBillingStale = errors.New("the billing phase no longer qualifies the sandbox")

// pausingPhaseSQL returns the SQL condition that an organization_billing row
// (alias b) is in a pausing phase: SUSPENDED, or BLOCKED for at least
// billing.SuspendAfter (the cutoff placeholder holds now minus SuspendAfter).
// The target query of a pass and the recheck right before a pause use this
// one condition, so they cannot disagree. The phase values are constants, not
// input.
func pausingPhaseSQL(cutoffPlaceholder string) string {
	return fmt.Sprintf("(b.phase = %d OR (b.phase = %d AND b.blocked_since <= %s))",
		int16(billing.PhaseSuspended), int16(billing.PhaseBlocked), cutoffPlaceholder)
}

// allowedPhaseSQL is the condition that an organization_billing row (alias
// b) is ALLOWED, shared by the resume target query and the rechecks.
var allowedPhaseSQL = fmt.Sprintf("b.phase = %d", int16(billing.PhaseAllowed))

// billingTarget is a sandbox that a pass pauses or resumes.
type billingTarget struct {
	orgID, sandboxID, deviceID string
	state                      ownsandv1.SandboxState
	phase                      ownsandv1.BillingPhase
	deletePending              bool
	callerPausePending         bool
	billingResumePending       bool
}

func (e *BillingEnforcer) selectBillingWork(ctx context.Context, period *lease.Period, sandboxID string, observeTargets func(pause, resume []billingTarget)) ([]billingWork, error) {
	s := e.s
	if s.Billing == nil {
		return nil, nil
	}
	if err := s.checkBillingPeriod(ctx, period); err != nil {
		return nil, err
	}
	now := s.now()
	suspendedSince := now.Add(-billing.SuspendAfter)
	pause, err := e.targets(ctx, sandboxID, `s.agent_state = $1 AND NOT s.delete_pending AND s.caller_pause_command_id IS NULL
		AND `+pausingPhaseSQL("$2"),
		int16(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING), suspendedSince)
	if err != nil {
		if ctx.Err() == nil {
			s.Logger.WarnContext(ctx, "billing_enforcement_failed", slog.Any("error", err))
		}
		return nil, err
	}
	if err := s.checkBillingPeriod(ctx, period); err != nil {
		return nil, err
	}
	resume, err := e.targets(ctx, sandboxID, `s.billing_resume_command_id IS NOT NULL OR s.caller_pause_command_id IS NOT NULL
		OR (s.paused_by_billing AND `+allowedPhaseSQL+")")
	if err != nil {
		if ctx.Err() == nil {
			s.Logger.WarnContext(ctx, "billing_enforcement_failed", slog.Any("error", err))
		}
		return nil, err
	}
	if observeTargets != nil {
		observeTargets(pause, resume)
	}
	work := make([]billingWork, 0, len(pause)+len(resume))
	pauses := make(map[string]int, len(pause))
	for _, target := range pause {
		// The resume selection owns the pending resume marker. It does not
		// change whether the pause target needs work.
		target.billingResumePending = false
		pauses[target.sandboxID] = len(work)
		work = append(work, billingWork{
			org: target.orgID, sandbox: target.sandboxID,
			selection: billingSelection{period: period, pause: target},
			run:       func() { e.pause(ctx, period, target) },
		})
	}
	for _, target := range resume {
		if i, ok := pauses[target.sandboxID]; ok {
			// A sandbox can need both a fence for an unresolved command and
			// a pause. Run both checks in one job so deduplication does not
			// suppress the fence. Each step still rechecks the current state.
			pause := work[i].run
			work[i].selection.resume = target
			work[i].run = func() {
				e.resume(ctx, period, target)
				pause()
			}
			continue
		}
		work = append(work, billingWork{
			org: target.orgID, sandbox: target.sandboxID,
			selection: billingSelection{period: period, resume: target},
			run:       func() { e.resume(ctx, period, target) },
		})
	}
	return work, nil
}

func (e *BillingEnforcer) targets(ctx context.Context, sandboxID, condition string, args ...any) ([]billingTarget, error) {
	query := `SELECT s.organization_id::text, s.sandbox_id::text, s.device_id::text, s.agent_state, b.phase, s.delete_pending,
			s.caller_pause_command_id IS NOT NULL, s.billing_resume_command_id IS NOT NULL
		FROM sandboxes s JOIN organization_billing b ON b.organization_id = s.organization_id
		WHERE (` + condition + `)`
	if sandboxID != "" {
		args = append(args, sandboxID)
		query += fmt.Sprintf(" AND s.sandbox_id = $%d", len(args))
	}
	rows, err := e.s.DB.Pool.Query(ctx, query+" ORDER BY s.organization_id, s.sandbox_id", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (billingTarget, error) {
		var t billingTarget
		var state, phase int16
		if err := row.Scan(&t.orgID, &t.sandboxID, &t.deviceID, &state, &phase, &t.deletePending, &t.callerPausePending, &t.billingResumePending); err != nil {
			return billingTarget{}, err
		}
		t.state = ownsandv1.SandboxState(state)
		t.phase = ownsandv1.BillingPhase(phase)
		return t, nil
	})
}

// pause marks the sandbox as paused by billing and pauses it. The mark is
// written first, so a pause that the agent applied is never left without
// its mark (a crash between the two would leave the sandbox paused after the
// recovery).
//
// The selection of the targets ran before this call, and the call can wait
// for a slot while the organization's status changes. The mark therefore
// applies only while the organization is still in a pausing phase, and the
// pause command is sent only after a second check of that phase (see
// pausingPhaseSQL). A recovery that commits after the last check is not
// suppressed; the next pass finds the sandbox marked, RUNNING and ALLOWED and
// leaves it alone (the mark stays, see resume), and a pause that already ran
// is resumed by the next pass.
//
// The mark and the command run under the sandbox ordering lock, so a caller's
// pause of the same sandbox is ordered before the mark or after the command:
// a caller pause that completed first leaves no stale mark on its sandbox
// (the mark applies only to a RUNNING sandbox) and billing sends no pause
// command for it: under the lock, the pause command goes out only for a
// RUNNING sandbox that the same step marked or that an earlier attempt of
// billing already marked (a retry). An unresolved caller pause keeps billing
// from setting the mark or sending another pause.
func (e *BillingEnforcer) pause(ctx context.Context, period *lease.Period, t billingTarget) {
	if e.s.checkBillingPeriod(ctx, period) != nil {
		return
	}
	err := e.s.withSandboxOrder(ctx, t.sandboxID, func(conn *pgx.Conn) error {
		if err := e.s.checkBillingPeriod(ctx, period); err != nil {
			return err
		}
		callerPause, _, err := pendingSandboxCommands(ctx, conn, t.orgID, t.sandboxID)
		if err != nil {
			return err
		}
		// A caller pause that took no ownership no longer blocks billing.
		callerPause, err = e.s.retireUnownedCallerPause(ctx, conn, t.sandboxID, callerPause)
		if err != nil || callerPause != "" {
			return err
		}
		e.pauseOrdered(ctx, period, t)
		return nil
	})
	if err != nil && e.s.checkBillingPeriod(ctx, period) == nil {
		e.s.Logger.WarnContext(ctx, "billing_sandbox_pause_failed", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.Any("error", err))
	}
}

func (e *BillingEnforcer) pauseOrdered(ctx context.Context, period *lease.Period, t billingTarget) {
	s := e.s
	cutoff := s.now().Add(-billing.SuspendAfter)
	var eligible, marked, retry bool
	err := s.withBillingWrite(ctx, s.DB.Pool, period, t.sandboxID, func(q db.Querier, expiry *time.Time) error {
		// The statement runs under the ordering lock, so it reads the current
		// state and ownership of the sandbox, not the state of the target
		// selection. The sandbox needs a pause only when it is RUNNING and
		// either this statement marks it or an earlier attempt of billing
		// already marked it (a retry). A RUNNING sandbox that is marked
		// before the statement is read from the snapshot of the statement,
		// which does not see its own UPDATE, so the two are disjoint.
		return q.QueryRow(ctx, `WITH eligible AS (
				SELECT 1 FROM organization_billing b WHERE b.organization_id = $1 AND `+pausingPhaseSQL("$4")+`
				AND ($5::timestamptz IS NULL OR clock_timestamp() < $5)
			), upd AS (
				UPDATE sandboxes SET paused_by_billing = true
				WHERE sandbox_id = $2 AND agent_state = $3 AND NOT paused_by_billing AND EXISTS (SELECT 1 FROM eligible)
				RETURNING 1
			)
			SELECT EXISTS (SELECT 1 FROM eligible), EXISTS (SELECT 1 FROM upd),
				EXISTS (SELECT 1 FROM sandboxes WHERE sandbox_id = $2 AND agent_state = $3 AND paused_by_billing)`,
			t.orgID, t.sandboxID, int16(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING), cutoff, expiry).Scan(&eligible, &marked, &retry)
	})
	if err != nil {
		if !errors.Is(err, errBillingStale) && s.checkBillingPeriod(ctx, period) == nil {
			s.Logger.WarnContext(ctx, "billing_sandbox_pause_failed", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.Any("error", err))
		}
		return
	}
	if !eligible {
		s.Logger.DebugContext(ctx, "billing_sandbox_pause_stale", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.String("device_id", t.deviceID))
		return
	}
	if !marked && !retry {
		// A caller's pause completed after the target selection (the sandbox
		// is no longer RUNNING and billing holds no mark of it), or the
		// sandbox ended. Another pause command would be an extra command for
		// a sandbox that billing does not own.
		s.Logger.DebugContext(ctx, "billing_sandbox_pause_stale", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.String("device_id", t.deviceID))
		return
	}
	if marked {
		s.Logger.InfoContext(ctx, "billing_sandbox_marked", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.String("device_id", t.deviceID))
	}
	if s.Hub.Live(t.deviceID) == nil {
		// The device is offline; a later pass pauses the sandbox after the
		// device reconnects.
		s.Logger.DebugContext(ctx, "billing_sandbox_pause_deferred", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.String("device_id", t.deviceID))
		return
	}
	sb, err := s.pauseOrResumeSandbox(ctx, t.orgID, t.sandboxID, true, pauseOrResumeHooks{billingPeriod: period, beforeSend: func() error {
		return e.recheck(ctx, `SELECT EXISTS (SELECT 1 FROM organization_billing b WHERE b.organization_id = $1 AND `+pausingPhaseSQL("$2")+`)`,
			t.orgID, s.now().Add(-billing.SuspendAfter))
	}})
	if s.checkBillingPeriod(ctx, period) != nil {
		return
	}
	if errors.Is(err, errBillingStale) {
		s.Logger.DebugContext(ctx, "billing_sandbox_pause_stale", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.String("device_id", t.deviceID))
		return
	}
	if errors.Is(err, errSandboxCommandUnconfirmed) {
		s.Logger.DebugContext(ctx, "billing_sandbox_pause_deferred", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.String("device_id", t.deviceID), slog.Any("error", err))
		return
	}
	if err != nil {
		s.Logger.WarnContext(ctx, "billing_sandbox_pause_failed", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID),
			slog.String("device_id", t.deviceID), slog.String("code", connect.CodeOf(err).String()), slog.String("error", err.Error()))
		return
	}
	state, _ := sb.shownState()
	if state != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		return
	}
	s.Logger.InfoContext(ctx, "billing_sandbox_paused", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID),
		slog.String("device_id", t.deviceID), slog.String("state", state.String()))
}

// recheck runs a one-row EXISTS query right before a command is sent and
// returns errBillingStale when it is false.
func (e *BillingEnforcer) recheck(ctx context.Context, sql string, args ...any) error {
	var ok bool
	if err := e.s.DB.Pool.QueryRow(ctx, sql, args...).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errBillingStale
	}
	return nil
}

// resume resumes a sandbox that billing paused, after a confirmed recovery.
//
// The mark is durable billing pause ownership. Billing keeps it for the rest
// of the sandbox's life, until a caller's PauseSandbox takes the ownership or
// the sandbox ends, and a recovery never clears it for a live sandbox. A
// pause command that billing sent can finish on the agent long after the
// API's wait for it (Timing.CommandWait) ended, after a later pass, a
// resume, a restart of the control plane or the loss of the command record
// (the agent does not cancel a command when its channel closes). The API has
// no record of the commands that are still running, and a RUNNING report
// does not prove that none is. A mark that was cleared on the evidence of a
// RUNNING sandbox or of a successful resume would leave such a late pause
// without an owner, and no recovery would resume it. The mark is cleared only
// for an ended sandbox (DELETED or FAILED), which no command can change any
// more. Automatic resumes are tracked separately from that mark.
//
// Rollout limit: the retention cannot restore a mark that an earlier
// version cleared. A PAUSED sandbox without a mark is indistinguishable from
// a caller's pause, so it is never inferred to belong to billing.
//
// The enforcer first fences an unresolved caller pause or automatic resume,
// even when billing is no longer ALLOWED or the device reports RUNNING.
// Otherwise, a marked PAUSED sandbox resumes only under confirmed ALLOWED
// status and when it has no pending delete.
//
// Like pause, it rechecks right before the command is sent (and before the
// mark of an ended sandbox is cleared) that the organization is still
// ALLOWED, because the target list can be older than a new suspension. The
// recheck also requires that the sandbox is still marked and PAUSED and has no
// pending delete. A caller's PauseSandbox removes the mark of its sandbox,
// so a target that a caller paused after the selection is dropped by that
// recheck.
func (e *BillingEnforcer) resume(ctx context.Context, period *lease.Period, t billingTarget) {
	s := e.s
	if s.checkBillingPeriod(ctx, period) != nil {
		return
	}
	fencePending := t.callerPausePending || t.billingResumePending
	if !fencePending && t.state != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		if isTerminal(t.state) {
			e.unmarkEnded(ctx, period, t)
		}
		// A live sandbox that is not PAUSED keeps its mark: a pause that was
		// sent earlier can still complete.
		return
	}
	if !fencePending && t.deletePending {
		// A pending delete ends the sandbox; keep the mark until then.
		return
	}
	channel := s.Hub.Live(t.deviceID)
	if channel == nil {
		s.Logger.DebugContext(ctx, "billing_sandbox_resume_deferred", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.String("device_id", t.deviceID))
		return
	}
	var sent, resumed bool
	err := s.withSandboxOrder(ctx, t.sandboxID, func(conn *pgx.Conn) error {
		if err := s.checkBillingPeriod(ctx, period); err != nil {
			return err
		}
		callerPause, billingResume, err := pendingSandboxCommands(ctx, conn, t.orgID, t.sandboxID)
		if err != nil {
			return err
		}
		billingResume, err = s.retireUndispatchedResume(ctx, conn, period, t, billingResume)
		if err != nil {
			return err
		}
		// A caller pause that never reached dispatch, or that the agent
		// rejected, needs no fence: its answer would be the VM state, which can
		// be this billing pause.
		callerPause, err = s.retireUnownedCallerPause(ctx, conn, t.sandboxID, callerPause)
		if err != nil {
			return err
		}
		if callerPause != "" {
			if channel.Value(pauseFenceSupportKey{}) == true {
				return s.sendSandboxFence(ctx, channel, period, t, callerPause)
			}
			return nil
		}
		if billingResume != "" {
			if channel.Value(resumeFenceSupportKey{}) == true {
				return s.sendSandboxFence(ctx, channel, period, t, billingResume)
			}
			return nil
		}
		// A fence or late result may have cleared the pending command since
		// selection. Recheck current eligibility before dispatching again.
		sb, err := s.pauseOrResumeSandbox(ctx, t.orgID, t.sandboxID, false, pauseOrResumeHooks{
			billingPeriod: period,
			enqueue: func(commandID string, send func() error) error {
				err := s.enqueueBillingResume(ctx, conn, period, t, commandID, send)
				sent = err == nil
				return err
			},
		})
		if err != nil {
			return err
		}
		resumed = sent && sb.AgentState == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
		return nil
	})
	if s.checkBillingPeriod(ctx, period) != nil {
		return
	}
	if errors.Is(err, errBillingStale) {
		s.Logger.DebugContext(ctx, "billing_sandbox_resume_stale", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.String("device_id", t.deviceID))
		return
	}
	if errors.Is(err, errSandboxCommandUnconfirmed) {
		s.Logger.DebugContext(ctx, "billing_sandbox_resume_deferred", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.String("device_id", t.deviceID), slog.Any("error", err))
		return
	}
	if err != nil {
		s.Logger.WarnContext(ctx, "billing_sandbox_resume_failed", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID),
			slog.String("device_id", t.deviceID), slog.String("code", connect.CodeOf(err).String()), slog.String("error", err.Error()))
		return
	}
	if resumed {
		s.Logger.InfoContext(ctx, "billing_sandbox_resumed", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.String("device_id", t.deviceID))
	}
}

// unmarkEnded clears the mark of an ended sandbox (see resume), after a
// confirmed recovery, and never sends a command. The write is idempotent
// and rechecks that the organization is still ALLOWED, because the target
// list can be older than a new suspension. Terminal states are absorbing, so
// the agent state of the target is still current.
func (e *BillingEnforcer) unmarkEnded(ctx context.Context, period *lease.Period, t billingTarget) {
	s := e.s
	var unmarked bool
	err := s.withBillingWrite(ctx, s.DB.Pool, period, t.sandboxID, func(q db.Querier, expiry *time.Time) error {
		tag, err := q.Exec(ctx, `UPDATE sandboxes SET paused_by_billing = false
			WHERE sandbox_id = $1 AND paused_by_billing AND agent_state IN ($2, $3)
			AND EXISTS (SELECT 1 FROM organization_billing b WHERE b.organization_id = sandboxes.organization_id AND `+allowedPhaseSQL+`)
			AND ($4::timestamptz IS NULL OR clock_timestamp() < $4)`,
			t.sandboxID, int16(ownsandv1.SandboxState_SANDBOX_STATE_DELETED), int16(ownsandv1.SandboxState_SANDBOX_STATE_FAILED), expiry)
		unmarked = tag.RowsAffected() != 0
		return err
	})
	if err != nil && !errors.Is(err, errBillingStale) {
		if s.checkBillingPeriod(ctx, period) == nil {
			s.Logger.WarnContext(ctx, "billing_sandbox_resume_failed", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID), slog.Any("error", err))
		}
		return
	}
	if !unmarked {
		// The organization was suspended again, or the sandbox was unmarked,
		// after the target selection.
		s.Logger.DebugContext(ctx, "billing_sandbox_resume_stale", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID))
		return
	}
	s.Logger.InfoContext(ctx, "billing_sandbox_unmarked", slog.String("organization_id", t.orgID), slog.String("sandbox_id", t.sandboxID),
		slog.String("state", t.state.String()))
}
