// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// staleLogInterval bounds the billing_status_stale warnings to one per
// organization and interval.
const staleLogInterval = 10 * time.Minute

// unlinkCallTimeout bounds one UnlinkOrganization call of a pending unlink.
const unlinkCallTimeout = 10 * time.Second

// StatusTiming holds the intervals of the status worker; tests change them.
type StatusTiming struct {
	// Poll is the interval of the ListBillingStatusChanges poll (1 minute).
	Poll time.Duration
	// Tick is the interval at which the lease holder records time-based
	// suspensions and retries pending unlinks, and every instance refreshes
	// the phase metrics (10 seconds).
	Tick time.Duration
	// UnlinkBackoffMin and UnlinkBackoffMax bound the retry delay of a
	// pending unlink (1 second to 5 minutes).
	UnlinkBackoffMin time.Duration
	UnlinkBackoffMax time.Duration
}

// DefaultStatusTiming returns the recorded intervals.
func DefaultStatusTiming() StatusTiming {
	return StatusTiming{Poll: PollInterval, Tick: 10 * time.Second, UnlinkBackoffMin: time.Second, UnlinkBackoffMax: 5 * time.Minute}
}

// StatusOptions configures Statuses.
type StatusOptions struct {
	DB     *db.DB
	Logger *slog.Logger
	// Now is the clock of the status rules; nil selects time.Now.
	Now func() time.Time
	// Ownership samples the lease epoch and held state together. A nil
	// function means the instance always holds the same lease period.
	Ownership func() (epoch uint64, held bool)
	// WhileHeld captures the lease period for a presence scan.
	WhileHeld func(func(*lease.Period)) bool
	// Client is the Delino Accounts UsageService client. Without it, the
	// poll and the pending unlinks stay idle, and the RPCs that need
	// Delino Accounts fail with unavailable.
	Client accountsv1connect.UsageServiceClient
	// WriteOwnerUnlinks allows creation of durable owner unlink intents.
	// All instances read and retry existing intents during rollout.
	WriteOwnerUnlinks bool
	// Metrics provides the meter of the status metrics; nil records none.
	Metrics metric.MeterProvider
	// Timing overrides DefaultStatusTiming.
	Timing *StatusTiming
	// ManualLinkPresence leaves link presence scans to the caller: Run does
	// not start the background scan, not even the one at worker start
	// (tests). Production leaves it false.
	ManualLinkPresence bool
	// ManualPoll leaves status polls to the caller: Run does not start the
	// poll loop, so neither the first poll on a held lease nor an interval
	// or KickPoll poll happens. Poll stays callable. Run still records due
	// suspensions, retries unlinks and refreshes metrics (tests). Production
	// leaves it false.
	ManualPoll bool
	// ManualUnlinkRetry leaves pending unlink retries to the caller: Run
	// starts no automatic retry batch, not even the one in its first
	// iteration on a held lease, so a fixture that stages an expired attempt
	// or a due unlink decides which RPC or explicit RetryPendingUnlinks
	// call sends it first (tests). Production leaves it false.
	ManualUnlinkRetry bool
}

// Statuses is the billing status cache of the control plane
// (docs/servers-ownsand-api-foundation.md#billing-status-cache). It applies
// the statuses of usage report responses (it is the StatusSink of
// Metering), polls changed statuses on the lease holder, records time-based
// suspensions and retries the unlinks that Delino Accounts has not
// confirmed yet. Gated RPCs read only the cache.
type Statuses struct {
	db        *db.DB
	logger    *slog.Logger
	now       func() time.Time
	ownership func() (epoch uint64, held bool)
	client    accountsv1connect.UsageServiceClient
	timing    StatusTiming
	metrics   *statusMetrics

	writeOwnerUnlinks bool
	whileHeld         func(func(*lease.Period)) bool
	manualPresence    bool
	manualPoll        bool
	manualUnlinkRetry bool

	pollMu sync.Mutex
	kick   chan struct{}

	presenceMu    sync.Mutex
	presenceAfter string

	hookMu   sync.Mutex
	onChange []func()

	staleMu     sync.Mutex
	staleLogged map[string]time.Time

	// run holds the clock and timer for the poll scheduler.
	run runSeams
}

// runSeams let tests control the poll schedule without wall-clock waits.
type runSeams struct {
	now      func() time.Time
	newTimer func(time.Duration) workerTimer
}

// NewStatuses returns the status cache for opts.
func NewStatuses(opts StatusOptions) *Statuses {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Ownership == nil {
		opts.Ownership = func() (uint64, bool) { return 0, true }
	}
	timing := DefaultStatusTiming()
	if opts.Timing != nil {
		timing = *opts.Timing
	}
	return &Statuses{
		db: opts.DB, logger: opts.Logger, now: opts.Now, ownership: opts.Ownership, client: opts.Client, timing: timing,
		metrics: newStatusMetrics(opts.Metrics), kick: make(chan struct{}, 1), staleLogged: map[string]time.Time{},
		writeOwnerUnlinks: opts.WriteOwnerUnlinks, whileHeld: opts.WhileHeld, manualPresence: opts.ManualLinkPresence, manualPoll: opts.ManualPoll,
		manualUnlinkRetry: opts.ManualUnlinkRetry,
		run:               runSeams{now: time.Now, newTimer: newWorkerTimer},
	}
}

// Client returns the Delino Accounts client, or nil when none is configured.
func (s *Statuses) Client() accountsv1connect.UsageServiceClient { return s.client }

// OnChange registers fn to run after a status change committed, for example
// to start the suspension worker at once.
func (s *Statuses) OnChange(fn func()) {
	s.hookMu.Lock()
	s.onChange = append(s.onChange, fn)
	s.hookMu.Unlock()
}

// Committed logs changes that committed and runs the change hooks.
func (s *Statuses) Committed(ctx context.Context, changes ...Change) {
	changed := false
	for _, c := range changes {
		if c.OrganizationID == "" || !c.Changed() {
			continue
		}
		changed = true
		LogChange(ctx, s.logger, c)
	}
	if !changed {
		return
	}
	s.hookMu.Lock()
	hooks := append([]func(){}, s.onChange...)
	s.hookMu.Unlock()
	for _, fn := range hooks {
		fn()
	}
}

// ErrOrganizationNotFound is returned by Load and Enforced when neither the
// status row nor the organization row exists: the organization was deleted
// after the caller's authorization read its membership.
var ErrOrganizationNotFound = errors.New("organization not found")

// Load returns the cached status of an existing organization. An
// organization without a row (none is expected) is treated as unlinked and
// blocked from now. When the organization row is missing too, it returns
// ErrOrganizationNotFound.
//
// Gated RPCs authorize and then call Load in separate statements without an
// organization lock, so under READ COMMITTED an organization deletion can
// commit between the two. The deletion removes the status row with the
// organization, and the caller must report not_found as for a deletion
// that committed before the authorization, not a missing billing account.
func (s *Statuses) Load(ctx context.Context, q db.Querier, orgID string) (Status, error) {
	st, ok, err := LoadStatus(ctx, q, orgID, false)
	if err != nil {
		return Status{}, err
	}
	if !ok {
		var exists bool
		if err := q.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM organizations WHERE organization_id = $1)", orgID).Scan(&exists); err != nil {
			return Status{}, err
		}
		if !exists {
			return Status{}, ErrOrganizationNotFound
		}
		now := s.now()
		s.logger.ErrorContext(ctx, "billing_status_missing", slog.String("organization_id", orgID))
		return unlinkedStatus(orgID, now, 0, now), nil
	}
	return st, nil
}

// Enforced returns the cached status of the organization and the phase that
// the RPC gates apply now. It logs billing_status_stale (at most once per
// organization every 10 minutes) while the status is stale.
func (s *Statuses) Enforced(ctx context.Context, q db.Querier, orgID string) (Status, ownsandv1.BillingPhase, error) {
	st, err := s.Load(ctx, q, orgID)
	if err != nil {
		return Status{}, 0, err
	}
	now := s.now()
	if st.Stale(now) {
		s.warnStale(ctx, st, now)
	}
	return st, st.Enforced(now), nil
}

func (s *Statuses) warnStale(ctx context.Context, st Status, now time.Time) {
	s.staleMu.Lock()
	last, ok := s.staleLogged[st.OrganizationID]
	if ok && now.Sub(last) < staleLogInterval && !now.Before(last) {
		s.staleMu.Unlock()
		return
	}
	s.staleLogged[st.OrganizationID] = now
	if len(s.staleLogged) > 10000 {
		for id, t := range s.staleLogged {
			if now.Sub(t) >= staleLogInterval {
				delete(s.staleLogged, id)
			}
		}
	}
	s.staleMu.Unlock()
	attrs := []slog.Attr{slog.String("organization_id", st.OrganizationID), slog.String("billing_account_id", st.BillingAccountID),
		slog.String("cached_phase", PhaseName(st.Confirmed(now)))}
	if st.SyncTime != nil {
		attrs = append(attrs, slog.Time("status_sync_time", *st.SyncTime))
	}
	s.logger.LogAttrs(ctx, slog.LevelWarn, "billing_status_stale", attrs...)
}

// ApplyReportStatuses applies the statuses of an accepted ReportUsage
// response.
func (s *Statuses) ApplyReportStatuses(ctx context.Context, statuses []*accountsv1.OrganizationBillingStatus) {
	for _, r := range statuses {
		if _, err := s.applyRemote(ctx, r, SourceReport); err != nil {
			s.logger.WarnContext(ctx, "billing_status_apply_failed", slog.String("organization_id", r.GetOrganizationId()),
				slog.String("source", SourceReport), slog.Any("error", err))
		}
	}
}

func (s *Statuses) applyRemote(ctx context.Context, r *accountsv1.OrganizationBillingStatus, source string) (bool, error) {
	var change Change
	var deferred bool
	err := s.db.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		change, deferred, err = applyRemoteTx(ctx, tx, r, source, s.now())
		return err
	})
	if err != nil {
		return false, err
	}
	s.Committed(ctx, change)
	return deferred, nil
}

// pageCursor returns the next_sequence that a valid page must carry: the
// highest returned sequence, or after for an empty page.
func pageCursor(after int64, statuses []*accountsv1.OrganizationBillingStatus) int64 {
	highest := after
	for i, r := range statuses {
		if i == 0 || r.GetSequence() > highest {
			highest = r.GetSequence()
		}
	}
	return highest
}

// Poll reads the statuses after the stored cursor and checkpoints the
// results it handles. A status for a first link that can still finalize
// ends the pass.
// Only a complete pass refreshes the sync time of every linked organization.
// The feed omits closed links, which the presence scan checks separately.
func (s *Statuses) Poll(ctx context.Context) error {
	if s.client == nil {
		return ErrReportingDisabled
	}
	s.pollMu.Lock()
	defer s.pollMu.Unlock()
	start := s.now()
	var after int64
	if err := s.db.Pool.QueryRow(ctx, "SELECT after_sequence FROM billing_status_cursor WHERE singleton").Scan(&after); err != nil {
		s.logger.WarnContext(ctx, "billing_status_poll_failed", slog.String("code", "internal"), slog.Any("error", err))
		return err
	}
	handled := 0
	for {
		resp, err := s.client.ListBillingStatusChanges(ctx, connect.NewRequest(&accountsv1.ListBillingStatusChangesRequest{
			Service: ServiceID, AfterSequence: after, PageSize: StatusPageSize,
		}))
		if err == nil && len(resp.Msg.GetStatuses()) > 0 && resp.Msg.GetNextSequence() <= after {
			err = connect.NewError(connect.CodeDataLoss, fmt.Errorf("billing status page returned next sequence %d after %d", resp.Msg.GetNextSequence(), after))
		}
		if err == nil {
			// The contract sets next_sequence to the highest returned sequence,
			// or to after_sequence on an empty page. A cursor beyond the page
			// would skip statuses for good, so the page is rejected before any
			// status is applied or the cursor and poll time move.
			if want := pageCursor(after, resp.Msg.GetStatuses()); resp.Msg.GetNextSequence() != want {
				err = connect.NewError(connect.CodeDataLoss, fmt.Errorf("billing status page returned next sequence %d, want %d after %d",
					resp.Msg.GetNextSequence(), want, after))
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return err
			}
			code := connect.CodeOf(err).String()
			add(s.metrics.pollFailures, attribute.String("code", code))
			s.logger.WarnContext(ctx, "billing_status_poll_failed", slog.String("code", code), slog.Int64("after_sequence", after), slog.Any("error", err))
			return err
		}
		var deferredStatus *accountsv1.OrganizationBillingStatus
		next := after
		for _, r := range resp.Msg.GetStatuses() {
			deferred, err := s.applyRemote(ctx, r, SourcePoll)
			if err != nil {
				s.logger.WarnContext(ctx, "billing_status_apply_failed", slog.String("organization_id", r.GetOrganizationId()),
					slog.String("source", SourcePoll), slog.Any("error", err))
				return err
			}
			if deferred {
				deferredStatus = r
				break
			}
			next = r.GetSequence()
			handled++
		}
		if deferredStatus == nil {
			next = resp.Msg.GetNextSequence()
		}
		if next > after {
			if _, err := s.db.Pool.Exec(ctx, "UPDATE billing_status_cursor SET after_sequence = $1 WHERE singleton AND after_sequence < $1", next); err != nil {
				return err
			}
			after = next
		}
		if deferredStatus != nil {
			s.logger.DebugContext(ctx, "billing_status_poll_deferred",
				slog.String("organization_id", deferredStatus.GetOrganizationId()),
				slog.Int64("sequence", deferredStatus.GetSequence()), slog.Int64("after_sequence", after))
			return nil
		}
		if len(resp.Msg.GetStatuses()) < StatusPageSize {
			break
		}
	}
	if _, err := s.db.Pool.Exec(ctx, `UPDATE organization_billing SET status_sync_time = $1
		WHERE billing_account_id IS NOT NULL AND (status_sync_time IS NULL OR status_sync_time < $1)`, start); err != nil {
		return err
	}
	if _, err := s.db.Pool.Exec(ctx, `UPDATE billing_status_cursor SET poll_time = $1
		WHERE singleton AND (poll_time IS NULL OR poll_time < $1)`, start); err != nil {
		return err
	}
	s.logger.DebugContext(ctx, "billing_status_polled", slog.Int("statuses", handled), slog.Int64("after_sequence", after))
	return nil
}

// Advance records the suspensions that the passing of time caused: a
// BLOCKED organization whose block started 3 days ago becomes SUSPENDED.
// The gates and the suspension worker compute the same phase from the block
// start, so Advance only makes the stored phase, the logs and the metrics
// follow.
func (s *Statuses) Advance(ctx context.Context) error {
	now := s.now()
	var changes []Change
	err := s.db.InTx(ctx, func(tx pgx.Tx) error {
		changes = nil
		rows, err := tx.Query(ctx, statusSelect+" WHERE phase = $1 AND blocked_since <= $2 FOR UPDATE SKIP LOCKED",
			int16(PhaseBlocked), now.Add(-SuspendAfter))
		if err != nil {
			return err
		}
		due, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Status, error) {
			return scanStatus(row)
		})
		if err != nil {
			return err
		}
		for _, st := range due {
			next := st
			next.Phase = PhaseSuspended
			if err := writeStatus(ctx, tx, next, now, nil); err != nil {
				return err
			}
			changes = append(changes, Change{OrganizationID: st.OrganizationID, BillingAccountID: st.BillingAccountID, From: PhaseBlocked, To: PhaseSuspended,
				Linked: st.Linked(), BlockedSince: st.BlockedSince, Source: SourceTime})
		}
		return nil
	})
	if err != nil {
		s.logger.WarnContext(ctx, "billing_status_advance_failed", slog.Any("error", err))
		return err
	}
	s.Committed(ctx, changes...)
	return nil
}

// UnlinkPending sends UnlinkOrganization for the pending unlink of the
// organization, if it has one that is due, and deletes it after
// Delino Accounts accepted it. An owner intent also clears the cached link
// at commit. Other pending rows come from TransferOwnership,
// DeleteOrganization or a link attempt with an unknown outcome.
// It takes the organization row lock in the mode
// that LinkBillingAccount takes, so a pending unlink never removes a link
// that the new owner made after it. A link attempt whose call can still be
// running is left alone.
//
// The cleanup path then locks the pending unlink row, which also serializes
// retries after the organization is deleted. It reads the clock after the
// pending row lock so it checks the latest retry time and unlink guards.
func (s *Statuses) UnlinkPending(ctx context.Context, orgID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.client == nil {
		return ErrReportingDisabled
	}
	var change Change
	err := s.db.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR NO KEY UPDATE", orgID); err != nil {
			return err
		}
		op, err := loadOwnerUnlink(ctx, tx, orgID)
		if err != nil {
			return err
		}
		if op.id != "" {
			if op.nextAttempt.After(s.now()) {
				return nil
			}
			_, change, err = s.resolveOwnerUnlink(ctx, tx, orgID, op, "")
		} else {
			var nextAttempt time.Time
			err = tx.QueryRow(ctx, "SELECT next_attempt_time FROM billing_pending_unlinks WHERE organization_id = $1 FOR UPDATE", orgID).Scan(&nextAttempt)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			now := s.now()
			if nextAttempt.After(now) {
				return nil
			}
			err = s.UnlinkPendingTx(ctx, tx, orgID, now)
		}
		if errors.Is(err, ErrUnlinkFailed) || errors.Is(err, ErrLinkInProgress) {
			// Commit the retry schedule after a failed call. A guarded call
			// leaves the row untouched.
			return nil
		}
		return err
	})
	if err == nil {
		s.Committed(ctx, change)
	}
	return err
}

// ConfirmUnlinkedTx makes sure that Delino Accounts has no link for the
// organization when the organization has no local link: it sends the pending
// unlink of the organization, or, when there is none, an UnlinkOrganization
// call that is idempotent on Delino Accounts. A cached link or a link
// attempt record is not a precondition, because Delino Accounts can hold a
// link that left no local trace. It records a pending unlink without a
// billing account first and lets UnlinkPendingTx send and delete it, so it
// has the errors, the locking rules and the ordering of UnlinkPendingTx.
// On ErrUnlinkFailed, the caller commits the retry state for an existing
// row. A row created solely to confirm absence is discarded on failure.
// tx must hold the organization row lock.
func (s *Statuses) ConfirmUnlinkedTx(ctx context.Context, tx pgx.Tx, orgID string, now time.Time) error {
	if s.client == nil {
		return ErrReportingDisabled
	}
	tag, err := tx.Exec(ctx, `INSERT INTO billing_pending_unlinks (organization_id, create_time, attempts, next_attempt_time)
		VALUES ($1, $2, 0, $2) ON CONFLICT (organization_id) DO NOTHING`, orgID, now)
	if err != nil {
		return err
	}
	err = s.UnlinkPendingTx(ctx, tx, orgID, now)
	if errors.Is(err, ErrUnlinkFailed) && tag.RowsAffected() == 1 {
		if _, deleteErr := tx.Exec(ctx, "DELETE FROM billing_pending_unlinks WHERE organization_id = $1", orgID); deleteErr != nil {
			return deleteErr
		}
	}
	return err
}

// ErrUnlinkFailed marks a failed UnlinkOrganization call whose retry is
// recorded.
var ErrUnlinkFailed = errors.New("billing: UnlinkOrganization failed")

// UnlinkPendingTx sends the pending unlink of the organization in tx, which
// must hold the organization row lock (FOR NO KEY UPDATE or stronger) when
// the organization exists. It deletes the pending row after Delino Accounts
// accepted the unlink. It clears any expired link attempt before sending.
// When the call fails, it records the next attempt time in tx (the time of
// the failure plus the back-off of the attempt) and returns an error that
// wraps the Connect error and ErrUnlinkFailed. The caller commits that
// transaction to retain the takeover and retry schedule. It
// sends nothing, leaves the row intact and returns ErrLinkInProgress while
// the row is a link attempt whose LinkOrganization call can still be running
// (link_call_deadline) or a pending unlink that a takeover of such an
// attempt guards until the call can no longer run (unlink_not_before). Every
// caller, the retry of the lease holder and the synchronous link and unlink
// RPCs alike, therefore honours the same guard.
func (s *Statuses) UnlinkPendingTx(ctx context.Context, tx pgx.Tx, orgID string, now time.Time) error {
	var account string
	var attempts int
	var linkAttempt bool
	var running, guard *time.Time
	err := tx.QueryRow(ctx, `SELECT COALESCE(billing_account_id::text, ''), attempts, link_attempt_id IS NOT NULL,
		link_call_deadline, unlink_not_before FROM billing_pending_unlinks WHERE organization_id = $1 FOR UPDATE`, orgID).
		Scan(&account, &attempts, &linkAttempt, &running, &guard)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if (running != nil && running.After(now)) || (guard != nil && guard.After(now)) {
		return ErrLinkInProgress
	}
	if linkAttempt {
		// Cleanup owns the row once the guards pass. Clear the attempt ID
		// so neither a late completion nor a status poll treats it as live.
		if _, err := tx.Exec(ctx, `UPDATE billing_pending_unlinks SET link_attempt_id = NULL, link_call_deadline = NULL
			WHERE organization_id = $1`, orgID); err != nil {
			return err
		}
	}
	if cerr := s.callUnlink(ctx, orgID); cerr != nil {
		if errors.Is(cerr, ErrReportingDisabled) {
			return cerr
		}
		// The back-off starts when the call failed, not at the caller's
		// earlier reading of the clock: the wait for the organization lock
		// and the call itself must not consume the delay.
		next := s.now().Add(s.unlinkBackoff(attempts + 1))
		if _, err := tx.Exec(ctx, "UPDATE billing_pending_unlinks SET attempts = attempts + 1, next_attempt_time = $2 WHERE organization_id = $1", orgID, next); err != nil {
			return err
		}
		s.logUnlinkFailure(ctx, orgID, account, attempts+1, next, cerr)
		return errors.Join(ErrUnlinkFailed, cerr)
	}
	if _, err := tx.Exec(ctx, "DELETE FROM billing_pending_unlinks WHERE organization_id = $1", orgID); err != nil {
		return err
	}
	s.logger.InfoContext(ctx, "billing_unlink_confirmed", slog.String("organization_id", orgID), slog.String("billing_account_id", account), slog.Int("attempt", attempts+1))
	return nil
}

// callUnlink bounds the upstream call used by the cleanup and owner paths.
func (s *Statuses) callUnlink(ctx context.Context, orgID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.client == nil {
		return ErrReportingDisabled
	}
	cctx, cancel := context.WithTimeout(ctx, unlinkCallTimeout)
	defer cancel()
	_, err := s.client.UnlinkOrganization(cctx, connect.NewRequest(&accountsv1.UnlinkOrganizationRequest{Service: ServiceID, OrganizationId: orgID}))
	return err
}

func (s *Statuses) logUnlinkFailure(ctx context.Context, orgID, accountID string, attempt int, next time.Time, err error) {
	s.logger.WarnContext(ctx, "billing_unlink_failed", slog.String("organization_id", orgID), slog.String("billing_account_id", accountID),
		slog.Int("attempt", attempt), slog.String("code", connect.CodeOf(err).String()), slog.Any("error", err), slog.Time("next_attempt_time", next))
}

// unlinkBackoff returns the retry delay after the attempt-th failure.
func (s *Statuses) unlinkBackoff(attempt int) time.Duration {
	d := s.timing.UnlinkBackoffMin
	for i := 1; i < attempt && d < s.timing.UnlinkBackoffMax; i++ {
		d *= 2
	}
	return min(d, s.timing.UnlinkBackoffMax)
}

// RetryPendingUnlinks sends every pending unlink that is due, oldest
// next_attempt_time first, one at a time. A batch works within the lease
// period (the lease epoch) that it captures when it starts. It selects and
// sends rows only while this instance holds the lease in that same period,
// and a row in progress finishes. When the lease is lost, or lost and
// reacquired in a new period, the batch returns before the next row, so it
// does not keep sending from a stale row list: the rows that it did not reach
// stay due, and the next batch in the current period selects them. When the
// due rows cannot be loaded, it logs billing_unlink_retry_load_failed unless
// ctx ended, because Run discards the returned error.
func (s *Statuses) RetryPendingUnlinks(ctx context.Context) error {
	if s.client == nil {
		return ErrReportingDisabled
	}
	epoch, held := s.ownership()
	if !held {
		return nil
	}
	rows, err := s.db.Pool.Query(ctx, `SELECT organization_id::text FROM (
		SELECT organization_id, next_attempt_time FROM billing_pending_unlinks p
		WHERE next_attempt_time <= $1 AND NOT EXISTS (SELECT 1 FROM billing_owner_unlinks u WHERE u.organization_id = p.organization_id)
		UNION ALL
		SELECT organization_id, next_attempt_time FROM billing_owner_unlinks WHERE next_attempt_time <= $1
	) due ORDER BY next_attempt_time, organization_id LIMIT 100`, s.now())
	if err != nil {
		s.logUnlinkLoadFailure(ctx, "query", err)
		return err
	}
	orgs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		s.logUnlinkLoadFailure(ctx, "collect", err)
		return err
	}
	for _, orgID := range orgs {
		if current, held := s.ownership(); !held || current != epoch {
			return nil
		}
		if err := s.UnlinkPending(ctx, orgID); err != nil {
			if ctx.Err() != nil {
				return err
			}
			s.logger.WarnContext(ctx, "billing_unlink_retry_failed", slog.String("organization_id", orgID), slog.Any("error", err))
		}
	}
	return nil
}

// logUnlinkLoadFailure reports a retry batch that could not load its due rows.
// A canceled ctx is a shutdown, not a failure.
func (s *Statuses) logUnlinkLoadFailure(ctx context.Context, operation string, err error) {
	if ctx.Err() != nil {
		return
	}
	s.logger.WarnContext(ctx, "billing_unlink_retry_load_failed", slog.String("operation", operation), slog.Any("error", err))
}

// RefreshMetrics updates the number of organizations in each confirmed
// phase and the number of pending unlinks.
func (s *Statuses) RefreshMetrics(ctx context.Context) error {
	rows, err := s.db.Pool.Query(ctx, `SELECT CASE WHEN phase = $1 AND blocked_since <= $2 THEN $3 ELSE phase END AS p, count(*)
		FROM organization_billing GROUP BY p`, int16(PhaseBlocked), s.now().Add(-SuspendAfter), int16(PhaseSuspended))
	if err != nil {
		return err
	}
	counts := map[ownsandv1.BillingPhase]int64{}
	for rows.Next() {
		var phase int16
		var n int64
		if err := rows.Scan(&phase, &n); err != nil {
			rows.Close()
			return err
		}
		counts[ownsandv1.BillingPhase(phase)] += n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range []ownsandv1.BillingPhase{PhaseAllowed, PhaseBlocked, PhaseSuspended} {
		s.metrics.organizations.Record(ctx, counts[p], metric.WithAttributes(attribute.String("phase", PhaseName(p))))
	}
	var pending int64
	if err := s.db.Pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM billing_pending_unlinks) + (SELECT count(*) FROM billing_owner_unlinks)").Scan(&pending); err != nil {
		return err
	}
	s.metrics.pendingUnlinks.Record(ctx, pending)
	return nil
}

// Run runs the status worker until ctx ends. The lease holder polls at the
// first opportunity in each lease period and at each Poll interval
// measured from the previous poll's start. Every Tick, it records due
// suspensions and starts due unlink retries when no retry batch is active.
// Every instance refreshes metrics. Polls, link presence checks and unlink
// retries run independently of maintenance. Run waits for them on shutdown.
// With ManualUnlinkRetry, Run starts no unlink retry batch.
func (s *Statuses) Run(ctx context.Context) {
	if s.client == nil {
		s.logger.Warn("billing_status_sync_disabled",
			slog.String("detail", "LOGTO_TOKEN_ENDPOINT, ACCOUNTS_M2M_CLIENT_ID and ACCOUNTS_M2M_CLIENT_SECRET are unset; billing statuses are not polled and billing links cannot change"))
	}
	t := time.NewTicker(s.timing.Tick)
	defer t.Stop()
	var workers sync.WaitGroup
	defer workers.Wait()
	if s.client != nil {
		if !s.manualPoll {
			workers.Go(func() { s.runPolls(ctx) })
		}
		if !s.manualPresence {
			workers.Go(func() { s.runLinkPresence(ctx) })
		}
	}
	var retrying atomic.Bool
	for ctx.Err() == nil {
		if _, held := s.ownership(); held {
			// A tick that finds the previous retry batch still running
			// leaves due rows for the next batch.
			if s.client != nil && !s.manualUnlinkRetry && retrying.CompareAndSwap(false, true) {
				workers.Go(func() {
					defer retrying.Store(false)
					_ = s.RetryPendingUnlinks(ctx)
				})
			}
			_ = s.Advance(ctx)
		}
		_ = s.RefreshMetrics(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Statuses) runPolls(ctx context.Context) {
	timer := s.run.newTimer(s.timing.Tick)
	defer timer.Stop()

	var lastStart time.Time
	var lastEpoch uint64
	var requested bool
	for ctx.Err() == nil {
		// A kick queued while the worker was polling or waking on the timer
		// counts toward the next eligible poll.
		select {
		case <-s.kick:
			requested = true
		default:
		}
		// Check for a new lease epoch at least every Tick while idle.
		wait := s.timing.Tick
		if epoch, held := s.ownership(); held && ctx.Err() == nil {
			now := s.run.now()
			untilPoll := lastStart.Add(s.timing.Poll).Sub(now)
			if requested || lastStart.IsZero() || epoch != lastEpoch || untilPoll <= 0 {
				requested = false
				lastStart, lastEpoch = now, epoch
				// Failures keep the same cadence. Poll logs them.
				_ = s.Poll(ctx)
				continue
			}
			wait = min(wait, untilPoll)
		}

		timer.Reset(wait)
		select {
		case <-ctx.Done():
			return
		case <-timer.C():
		case <-s.kick:
			requested = true
		}
	}
}

// KickPoll requests a poll as soon as the worker is idle and holds the lease.
func (s *Statuses) KickPoll() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// statusMetrics are the OpenTelemetry metrics of the status cache. Their
// labels never contain organization, user or billing account IDs.
type statusMetrics struct {
	organizations  metric.Int64Gauge
	pollFailures   metric.Int64Counter
	pendingUnlinks metric.Int64Gauge
}

func newStatusMetrics(provider metric.MeterProvider) *statusMetrics {
	m := meter(provider)
	return &statusMetrics{
		organizations:  int64Gauge(m, "ownsand_billing_organizations", "Organizations in each confirmed billing phase (allowed, blocked or suspended)."),
		pollFailures:   int64Counter(m, "ownsand_billing_status_poll_failures", "Failed ListBillingStatusChanges requests, by Connect code."),
		pendingUnlinks: int64Gauge(m, "ownsand_billing_pending_unlinks", "Billing links that were removed locally, or link attempts with an unknown outcome, that Delino Accounts has not confirmed yet."),
	}
}
