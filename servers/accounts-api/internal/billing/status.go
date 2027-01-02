// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/stableid"
)

// Billing status rules (docs/protos-accounts-api-contract.md, Billing
// status):
//
//   - A billing account is in good standing while its subscription is ACTIVE,
//     its balance is greater than zero, and no recorded purchase has an open
//     payment dispute. billing_accounts.nonpayment_since records the start of
//     the uninterrupted non-payment otherwise.
//   - A current link is ALLOWED in good standing. Otherwise it is BLOCKED
//     from blocked_since, the later of nonpayment_since and the link time,
//     and SUSPENDED from suspend_time, blocked_since plus 3 days, except when
//     an open dispute on a recorded purchase or non-payment with an unreversed
//     chargeback on a recorded purchase applies, in which case suspend_time
//     equals blocked_since and the link transitions to SUSPENDED immediately.
//     A new link also starts no earlier than its decision time, and a recorded
//     block keeps its start and never pushes its suspension deadline later
//     until recovery.
//   - SyncStatuses recomputes the status of every current link of a billing
//     account. Every change of the balance or the subscription calls it in
//     the transaction of the change, and the worker calls it when a
//     suspension is due. A change of any status field takes the next
//     sequence of the service.

// SuspendAfter is the time from the start of a block to the suspension.
const SuspendAfter = 72 * time.Hour

// LinkStatus is the stored billing status of a link. The values never
// change.
type LinkStatus string

const (
	StatusAllowed   LinkStatus = "allowed"
	StatusBlocked   LinkStatus = "blocked"
	StatusSuspended LinkStatus = "suspended"
)

// Proto returns the protobuf value.
func (s LinkStatus) Proto() accountsv1.BillingStatus {
	switch s {
	case StatusAllowed:
		return accountsv1.BillingStatus_BILLING_STATUS_ALLOWED
	case StatusBlocked:
		return accountsv1.BillingStatus_BILLING_STATUS_BLOCKED
	case StatusSuspended:
		return accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED
	default:
		return accountsv1.BillingStatus_BILLING_STATUS_UNSPECIFIED
	}
}

// StatusReason says why a link is BLOCKED or SUSPENDED, as stored.
type StatusReason string

const (
	ReasonNone                 StatusReason = "none"
	ReasonNoActiveSubscription StatusReason = "no_active_subscription"
	ReasonNonPositiveBalance   StatusReason = "non_positive_balance"
)

// Proto returns the protobuf value.
func (r StatusReason) Proto() accountsv1.BillingStatusReason {
	switch r {
	case ReasonNone:
		return accountsv1.BillingStatusReason_BILLING_STATUS_REASON_NONE
	case ReasonNoActiveSubscription:
		return accountsv1.BillingStatusReason_BILLING_STATUS_REASON_NO_ACTIVE_SUBSCRIPTION
	case ReasonNonPositiveBalance:
		return accountsv1.BillingStatusReason_BILLING_STATUS_REASON_NON_POSITIVE_BALANCE
	default:
		return accountsv1.BillingStatusReason_BILLING_STATUS_REASON_UNSPECIFIED
	}
}

// OrganizationStatus is the billing status of a current link.
type OrganizationStatus struct {
	LinkID              string
	Service             string
	OrganizationID      string
	OrganizationName    string
	OrganizationSlug    string
	BillingAccountID    string
	LinkTime            time.Time
	Status              LinkStatus
	Reason              StatusReason
	BlockedSince        *time.Time
	SuspendTime         *time.Time
	Sequence            int64
	LastAllowedSequence int64
}

// Proto returns the protobuf message.
func (o OrganizationStatus) Proto() *accountsv1.OrganizationBillingStatus {
	service, _ := stableid.ServiceFromKey(o.Service)
	out := &accountsv1.OrganizationBillingStatus{
		Service:             service,
		OrganizationId:      o.OrganizationID,
		BillingAccountId:    o.BillingAccountID,
		Status:              o.Status.Proto(),
		Reason:              o.Reason.Proto(),
		Sequence:            o.Sequence,
		LastAllowedSequence: o.LastAllowedSequence,
	}
	if o.BlockedSince != nil {
		out.BlockedSince = timestamppb.New(*o.BlockedSince)
	}
	if o.SuspendTime != nil {
		out.SuspendTime = timestamppb.New(*o.SuspendTime)
	}
	return out
}

// statusColumns are the columns that scanStatus reads, from organization_links
// as l.
const statusColumns = `l.organization_link_id::text, l.service, l.organization_id, l.organization_name,
	l.billing_account_id::text, l.link_time, COALESCE(l.billing_status, ''), COALESCE(l.status_reason, ''),
	l.blocked_since, l.suspend_time, COALESCE(l.status_sequence, 0), l.last_allowed_sequence`

func scanStatus(row pgx.Row, extra ...any) (OrganizationStatus, error) {
	var o OrganizationStatus
	var status, reason string
	dest := []any{&o.LinkID, &o.Service, &o.OrganizationID, &o.OrganizationName, &o.BillingAccountID, &o.LinkTime,
		&status, &reason, &o.BlockedSince, &o.SuspendTime, &o.Sequence, &o.LastAllowedSequence}
	err := row.Scan(append(dest, extra...)...)
	o.Status, o.Reason = LinkStatus(status), StatusReason(reason)
	return o, err
}

func collectStatuses(rows pgx.Rows) ([]OrganizationStatus, error) {
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (OrganizationStatus, error) { return scanStatus(row) })
}

// SuspensionCause identifies why a link transitions directly to SUSPENDED
// without the 3-day grace period, when applicable.
type SuspensionCause string

const (
	SuspensionCauseNone                 SuspensionCause = ""
	SuspensionCauseOpenDispute          SuspensionCause = "open_dispute"
	SuspensionCauseUnreversedChargeback SuspensionCause = "unreversed_chargeback"
)

// standing is the payment state of a billing account.
type standing struct {
	Good             bool
	Reason           StatusReason
	ImmediateSuspend bool
	SuspensionCause  SuspensionCause
}

// evaluateStanding requires an active subscription with no effective
// cancellation, a positive balance, and no open payment dispute on a recorded
// purchase. An inactive subscription takes precedence over balance. An open
// dispute on a recorded purchase, or non-payment with an unreversed chargeback
// on a recorded purchase, suspends immediately without the grace period.
func evaluateStanding(sub Subscription, balance int64, now time.Time, openDispute, unreversedChargeback bool) standing {
	inactive := sub.Status != SubscriptionActive || sub.cancellationDue(now)
	if openDispute {
		reason := ReasonNonPositiveBalance
		if inactive {
			reason = ReasonNoActiveSubscription
		}
		return standing{Reason: reason, ImmediateSuspend: true, SuspensionCause: SuspensionCauseOpenDispute}
	}
	var cause SuspensionCause
	if unreversedChargeback {
		cause = SuspensionCauseUnreversedChargeback
	}
	switch {
	case inactive:
		return standing{Reason: ReasonNoActiveSubscription, ImmediateSuspend: unreversedChargeback, SuspensionCause: cause}
	case balance <= 0:
		return standing{Reason: ReasonNonPositiveBalance, ImmediateSuspend: unreversedChargeback, SuspensionCause: cause}
	default:
		return standing{Good: true, Reason: ReasonNone}
	}
}

// desiredStatus returns the status of a link whose block cannot start before
// earliest (see blockStartFloor), for a billing account in st whose
// non-payment started at nonpaymentSince (unused in good standing), at now.
// When recordedSuspend is non-nil (an existing non-payment period on the link),
// the suspension deadline never moves later until the link recovers to ALLOWED.
func desiredStatus(st standing, nonpaymentSince, earliest time.Time, recordedSuspend *time.Time, now time.Time) (LinkStatus, StatusReason, *time.Time, *time.Time) {
	if st.Good {
		return StatusAllowed, ReasonNone, nil, nil
	}
	since := nonpaymentSince
	if earliest.After(since) {
		since = earliest
	}
	suspend := since.Add(SuspendAfter)
	if st.ImmediateSuspend {
		suspend = since
	}
	if recordedSuspend != nil && recordedSuspend.Before(suspend) {
		suspend = *recordedSuspend
		if suspend.Before(since) {
			suspend = since
		}
	}
	status := StatusBlocked
	if !now.Before(suspend) {
		status = StatusSuspended
	}
	return status, st.Reason, &since, &suspend
}

// blockStartFloor returns the earliest time at which a block of the link can
// start, for a recomputation at the decision time now. It is the link time,
// with two exceptions. A link that has no status yet is new: its link time is
// one clock sample, which can be behind the decisions already recorded for the
// account, so its block starts no earlier than now and it gets the whole grace
// period. A recorded block keeps its start, so that a later recomputation does
// not move it back to such a link time and suspend the link early.
func blockStartFloor(link OrganizationStatus, now time.Time) time.Time {
	earliest := link.LinkTime
	if link.Status == "" && now.After(earliest) {
		earliest = now
	}
	if link.BlockedSince != nil && link.BlockedSince.After(earliest) {
		earliest = *link.BlockedSince
	}
	return earliest
}

// decisionTime returns now, raised to the latest recorded decision of the
// billing account: its non-payment start and the last status update of its
// current links. Standing that does not depend on time (an active
// subscription with a positive balance) still recovers at any decision time.
func decisionTime(now time.Time, recorded ...*time.Time) time.Time {
	for _, t := range recorded {
		if t != nil && t.After(now) {
			now = *t
		}
	}
	return now
}

// lockedDecisionTime returns now raised to the decisions already recorded for
// the billing account (see decisionTime). The caller holds the billing account
// lock, so the recorded decisions cannot move while the caller uses the
// result. A mutation that samples its clock before it waits for the lock calls
// this after the lock, so one durable decision time serves its grant expiry,
// its ledger entries and the status recomputation.
func lockedDecisionTime(ctx context.Context, tx pgx.Tx, accountID string, now time.Time) (time.Time, error) {
	var nonpayment, recorded *time.Time
	if err := tx.QueryRow(ctx, `SELECT a.nonpayment_since,
			(SELECT MAX(l.status_update_time) FROM organization_links l
				WHERE l.billing_account_id = a.billing_account_id AND l.unlink_time IS NULL)
		FROM billing_accounts a WHERE a.billing_account_id = $1`, accountID).Scan(&nonpayment, &recorded); err != nil {
		return time.Time{}, err
	}
	return decisionTime(now, nonpayment, recorded), nil
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// nextSequence returns the next status sequence of the service. The row lock
// is held until the transaction ends, so sequences commit in order. Callers
// hold their billing account lock first and take sequences in service
// order, so the lock order is always billing account, then sequences.
func nextSequence(ctx context.Context, tx pgx.Tx, service string) (int64, error) {
	var seq int64
	err := tx.QueryRow(ctx, `INSERT INTO billing_status_sequences (service, last_sequence) VALUES ($1, 1)
		ON CONFLICT (service) DO UPDATE SET last_sequence = billing_status_sequences.last_sequence + 1
		RETURNING last_sequence`, service).Scan(&seq)
	return seq, err
}

// SyncStatuses recomputes the billing status of every current link of the
// billing account in tx. The caller holds the billing account lock (a
// SELECT ... FOR UPDATE of the billing account row in tx). A deleted billing
// account has no current links and is left unchanged. The transaction owner
// flushes observations only after a successful commit.
func (s *Service) SyncStatuses(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID string) error {
	return s.syncStatuses(ctx, tx, observations, accountID, s.timestamp())
}

// SyncStatusesAt is SyncStatuses at the given time. A caller that records an
// event in the same transaction, such as a new link, passes the time it
// recorded for the event, so that a non-payment that starts with that event
// starts at the recorded time and not at a later clock read.
func (s *Service) SyncStatusesAt(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID string, now time.Time) error {
	return s.syncStatuses(ctx, tx, observations, accountID, now)
}

func (s *Service) syncStatuses(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID string, now time.Time) error {
	var balance, due int64
	var deleted bool
	var nonpayment, recorded *time.Time
	err := tx.QueryRow(ctx, `SELECT a.balance_usd_micros, a.delete_time IS NOT NULL, a.nonpayment_since,
			(SELECT MAX(l.status_update_time) FROM organization_links l
				WHERE l.billing_account_id = a.billing_account_id AND l.unlink_time IS NULL)
		FROM billing_accounts a WHERE a.billing_account_id = $1 FOR UPDATE OF a`, accountID).Scan(&balance, &deleted, &nonpayment, &recorded)
	if errors.Is(err, pgx.ErrNoRows) {
		return errAccountMissing
	}
	if err != nil || deleted {
		return err
	}
	// The decision time never goes back before a decision that is already
	// recorded for the account, so a lower clock sample (a slower instance or
	// a backward wall-clock step) cannot undo a recorded suspension or
	// deadline-triggered change for unchanged billing state.
	now = decisionTime(now, nonpayment, recorded)
	if err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(remaining_usd_micros), 0) FROM credit_grants g
		WHERE g.billing_account_id = $1 AND g.remaining_usd_micros > 0 AND g.expire_time <= $2`, accountID, now).Scan(&due); err != nil {
		return err
	}
	sub, err := LoadSubscription(ctx, tx, accountID, false)
	if err != nil {
		return err
	}
	// Credit of grants that expired but that the worker has not removed yet
	// does not count, like in GetBalance.
	openDispute, err := hasOpenDispute(ctx, tx, accountID)
	if err != nil {
		return err
	}
	unreversedChargeback, err := hasUnreversedChargeback(ctx, tx, accountID)
	if err != nil {
		return err
	}
	st := evaluateStanding(sub, balance-due, now, openDispute, unreversedChargeback)
	switch {
	case st.Good && nonpayment != nil:
		nonpayment = nil
		if _, err := tx.Exec(ctx, `UPDATE billing_accounts SET nonpayment_since = NULL WHERE billing_account_id = $1`, accountID); err != nil {
			return err
		}
	case !st.Good && nonpayment == nil:
		nonpayment = &now
		if _, err := tx.Exec(ctx, `UPDATE billing_accounts SET nonpayment_since = $2 WHERE billing_account_id = $1`, accountID, now); err != nil {
			return err
		}
	}
	since := now
	if nonpayment != nil {
		since = *nonpayment
	}
	rows, err := tx.Query(ctx, `SELECT `+statusColumns+` FROM organization_links l
		WHERE l.billing_account_id = $1 AND l.unlink_time IS NULL
		ORDER BY l.service, l.organization_id FOR UPDATE`, accountID)
	if err != nil {
		return err
	}
	links, err := collectStatuses(rows)
	if err != nil {
		return err
	}
	for _, cur := range links {
		var recordedSuspend *time.Time
		if cur.Status == StatusBlocked || cur.Status == StatusSuspended {
			recordedSuspend = cur.SuspendTime
		}
		status, reason, blocked, suspend := desiredStatus(st, since, blockStartFloor(cur, now), recordedSuspend, now)
		if cur.Status == status && cur.Reason == reason && sameTime(cur.BlockedSince, blocked) && sameTime(cur.SuspendTime, suspend) {
			continue
		}
		seq, err := nextSequence(ctx, tx, cur.Service)
		if err != nil {
			return err
		}
		lastAllowed := cur.LastAllowedSequence
		if status == StatusAllowed && (cur.Status == StatusBlocked || cur.Status == StatusSuspended) {
			lastAllowed = seq
		}
		if _, err := tx.Exec(ctx, `UPDATE organization_links SET billing_status = $2, status_reason = $3, blocked_since = $4,
				suspend_time = $5, status_sequence = $6, status_update_time = $7, last_allowed_sequence = $8
			WHERE organization_link_id = $1`, cur.LinkID, string(status), string(reason), blocked, suspend, seq, now, lastAllowed); err != nil {
			return err
		}
		if cur.Status == StatusBlocked && status == StatusSuspended {
			observations.dueSuspension = true
		}
		next := cur
		next.Status, next.Reason, next.BlockedSince, next.SuspendTime, next.Sequence = status, reason, blocked, suspend, seq
		next.LastAllowedSequence = lastAllowed
		if err := s.queueStatusNotification(ctx, tx, observations, cur.Status, next, st.SuspensionCause, now); err != nil {
			return err
		}
		observations.pending = append(observations.pending, func() {
			s.observeStatusChange(ctx, cur.Status, next, st.ImmediateSuspend, st.SuspensionCause)
		})
	}
	return nil
}

func (s *Service) observeStatusChange(ctx context.Context, from LinkStatus, to OrganizationStatus, immediateSuspend bool, cause SuspensionCause) {
	attrs := []slog.Attr{
		slog.String("billing_account_id", to.BillingAccountID),
		slog.String("service", to.Service),
		slog.String("organization_id", to.OrganizationID),
		slog.String("from", string(from)),
		slog.String("to", string(to.Status)),
		slog.String("reason", string(to.Reason)),
		slog.Int64("sequence", to.Sequence),
	}
	if to.BlockedSince != nil {
		attrs = append(attrs, slog.Time("blocked_since", *to.BlockedSince), slog.Time("suspend_time", *to.SuspendTime))
	}
	if immediateSuspend {
		attrs = append(attrs, slog.Bool("immediate_suspend", true))
	}
	if cause != SuspensionCauseNone {
		attrs = append(attrs, slog.String("suspension_cause", string(cause)))
	}
	msg := "billing_status_changed"
	switch {
	case to.Status == StatusBlocked && from != StatusBlocked:
		msg = "billing_organization_blocked"
	case to.Status == StatusSuspended && from != StatusSuspended:
		msg = "billing_organization_suspended"
	case to.Status == StatusAllowed && from != StatusAllowed && from != "":
		msg = "billing_organization_resumed"
	}
	s.logger.LogAttrs(ctx, slog.LevelInfo, msg, attrs...)
	if from != to.Status {
		s.metrics.StatusChange(string(to.Status))
	}
}

// organizationNoticeKey returns the deduplication key of a blocked or
// suspended notice: the kind, the link, the block start in Unix microseconds
// and the latest recovery sequence (zero for the first block).
//
// The decision time never goes back (see decisionTime), so a block that starts
// after a recovery at a lower clock sample can have the block start of the
// earlier block. The recovery sequence tells the two block periods apart. It is
// unchanged by a retry of one transition and changes with every recovery.
func organizationNoticeKey(kind NotificationKind, linkID string, blockStart time.Time, lastAllowedSequence int64) string {
	return fmt.Sprintf("%s/%s/%d/%d", kind, linkID, blockStart.UnixMicro(), lastAllowedSequence)
}

// queueStatusNotification deduplicates blocked and suspended emails by link
// and block period (see organizationNoticeKey).
func (s *Service) queueStatusNotification(ctx context.Context, tx pgx.Tx, observations *TxObservations, from LinkStatus, to OrganizationStatus, cause SuspensionCause, now time.Time) error {
	if to.Status == from || to.BlockedSince == nil {
		return nil
	}
	kind := NotifyOrganizationBlocked
	if to.Status == StatusSuspended {
		kind = NotifyOrganizationSuspended
	}
	details := map[string]string{
		notifyDetailService:          to.Service,
		notifyDetailOrganizationID:   to.OrganizationID,
		notifyDetailOrganizationName: to.OrganizationName,
		notifyDetailReason:           string(to.Reason),
		notifyDetailSuspendTime:      to.SuspendTime.UTC().Format(time.RFC3339Nano),
	}
	if to.Status == StatusSuspended && cause != SuspensionCauseNone {
		details[notifyDetailSuspensionCause] = string(cause)
	}
	key := organizationNoticeKey(kind, to.LinkID, *to.BlockedSince, to.LastAllowedSequence)
	return s.enqueue(ctx, tx, observations, to.BillingAccountID, kind, key, details, now)
}

// SyncAccount recomputes the statuses of one billing account in its own
// transaction.
func (s *Service) SyncAccount(ctx context.Context, accountID string) error {
	return s.syncAccountAt(ctx, accountID, time.Time{})
}

// syncAccountAt is SyncAccount for a caller that selected the account because
// a deadline was due at the time observed, a clock sample that the caller took
// before it waited for the account lock. The decision time is the later of the
// observed time and a new clock sample, so a clock that moved backward between
// the selection and this transaction (a slower instance or a wall-clock step)
// cannot discard the deadline that the caller already saw. The standing is
// still evaluated under the account lock at that time, so an account that
// recovered before the lock is allowed. A zero observed time takes the new
// sample only.
func (s *Service) syncAccountAt(ctx context.Context, accountID string, observed time.Time) error {
	return s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
		acct, err := lockAccount(ctx, tx, accountID)
		if err != nil {
			return err
		}
		now := s.timestamp()
		if observed.After(now) {
			now = observed
		}
		return s.syncStatuses(ctx, tx, observations, acct.ID, now)
	})
}

// SuspendFilter selects the links of SuspendDue. Empty fields select all.
type SuspendFilter struct {
	Service           string
	BillingAccountIDs []string
}

// statusRefreshBatchSize is the maximum number of accounts selected at once.
const statusRefreshBatchSize = 100

// SuspendDue records the suspension of every BLOCKED link whose suspension
// time has passed: it recomputes the statuses of their billing accounts.
// The worker calls it for every link; reads call it for the links they
// return, so a status is never reported BLOCKED after its suspension time.
//
// The due billing accounts are selected in batches of statusRefreshBatchSize in
// billing account ID order, after the last account of the previous batch.
// The cursor only moves forward, so the loop ends after at most one pass
// over the accounts even when an account stays due after its recomputation.
// A call without due links runs one query and recomputes nothing.
//
// Each account is recomputed in its own committed transaction, so a later
// failure leaves the earlier recomputations in place and the next sweep no
// longer selects their links. The sweep therefore logs billing_suspend_due on
// every exit that recomputed at least one account. The attribute complete is
// false when the sweep returns an error, which is returned to the caller
// unchanged; the log carries no error text or account ID.
func (s *Service) SuspendDue(ctx context.Context, f SuspendFilter) (err error) {
	now := s.timestamp()
	var after *string
	processed, batches := 0, 0
	defer func() {
		if processed == 0 {
			return
		}
		level := slog.LevelInfo
		if err != nil {
			level = slog.LevelWarn
		}
		s.logger.LogAttrs(ctx, level, "billing_suspend_due",
			slog.String("service", f.Service),
			slog.Int("filtered_accounts", len(f.BillingAccountIDs)),
			slog.Int("accounts", processed),
			slog.Int("batches", batches),
			slog.Bool("complete", err == nil))
	}()
	for {
		// ORDER BY must name the uuid column of the CTE: an unqualified
		// billing_account_id resolves to the ::text output column, which sorts
		// by the database collation while the cursor compares uuid values.
		rows, err := s.db.Pool.Query(ctx, `WITH scoped_links AS NOT MATERIALIZED (
			SELECT l.billing_account_id, l.billing_status, l.suspend_time
			FROM organization_links l
			WHERE l.unlink_time IS NULL
				AND ($2 = '' OR l.service = $2)
				AND (cardinality($3::uuid[]) = 0 OR l.billing_account_id = ANY($3::uuid[]))
				AND ($4::uuid IS NULL OR l.billing_account_id > $4::uuid)
		), due AS (
			SELECT l.billing_account_id
			FROM scoped_links l
			WHERE l.billing_status = 'blocked' AND l.suspend_time <= $1
			UNION
			SELECT g.billing_account_id
			FROM payment_disputes d
			JOIN credit_grants g ON g.paddle_transaction_id = d.order_id
			JOIN billing_accounts a ON a.billing_account_id = g.billing_account_id
			WHERE a.delete_time IS NULL AND d.open AND g.account_match = $6
				AND EXISTS (SELECT 1 FROM scoped_links l
					WHERE l.billing_account_id = g.billing_account_id
						AND COALESCE(l.billing_status, '') <> 'suspended')
			UNION
			SELECT l.billing_account_id
			FROM scoped_links l
			JOIN billing_accounts a ON a.billing_account_id = l.billing_account_id
			WHERE a.delete_time IS NULL AND l.billing_status = 'blocked'
				AND EXISTS (SELECT 1 FROM credit_grants g
					WHERE g.billing_account_id = l.billing_account_id AND g.account_match = $6
						AND `+chargebackExposureSQL("g.credit_grant_id")+` > 0)
		)
		SELECT billing_account_id::text FROM due ORDER BY due.billing_account_id LIMIT $5`,
			now, f.Service, nonNilIDs(f.BillingAccountIDs), after, statusRefreshBatchSize, grantMatchRecorded)
		if err != nil {
			return err
		}
		accounts, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		batches++
		for _, id := range accounts {
			// The deadline was due at now, the sample that selected the
			// account, whatever the clock reads once the account is locked.
			if err := s.syncAccountAt(ctx, id, now); err != nil {
				return err
			}
			processed++
		}
		if len(accounts) < statusRefreshBatchSize {
			break
		}
		after = &accounts[len(accounts)-1]
	}
	return nil
}

// refreshStanding records changes due to expired credit or a confirmed
// cancellation. A nil organizationIDs selects all organizations in scope.
// Each candidate is recomputed under its account lock.
func (s *Service) refreshStanding(ctx context.Context, service string, organizationIDs []string, accountID *string) error {
	var after *string
	for {
		at := s.timestamp()
		accounts, err := s.standingCandidates(ctx, at, service, organizationIDs, accountID, nil, after, statusRefreshBatchSize)
		if err != nil {
			return err
		}
		for _, id := range accounts {
			// The expiry or cancellation was due at at, the sample that
			// selected the account.
			if err := s.syncAccountAt(ctx, id, at); err != nil {
				return err
			}
		}
		if len(accounts) == 0 && after == nil {
			return nil
		}
		if len(accounts) < statusRefreshBatchSize {
			// A deadline can pass while the sweep waits for a lock. Check
			// the scope again, including accounts behind the batch cursor.
			after = nil
			continue
		}
		after = &accounts[len(accounts)-1]
	}
}

// standingCandidates returns up to limit billing accounts, ordered by ID and
// after the cursor, whose expired credit, confirmed cancellation, open
// recorded payment dispute, or unreversed recorded chargeback (on a blocked
// link) requires a standing refresh at the time at for a link in scope. A nil
// organizationIDs, an empty service and a nil accountID leave that part of the
// scope open. A nil accountIDs selects every account; otherwise only the
// listed accounts can match.
func (s *Service) standingCandidates(ctx context.Context, at time.Time, service string, organizationIDs []string, accountID *string, accountIDs []string, after *string, limit int) ([]string, error) {
	// Match cancellationDue and ignore a zero end stored by older writes.
	rows, err := s.db.Pool.Query(ctx, `WITH scoped_links AS NOT MATERIALIZED (
		SELECT l.billing_account_id, l.billing_status, l.status_reason
		FROM organization_links l
		WHERE l.unlink_time IS NULL
			AND ($2::uuid IS NULL OR l.billing_account_id = $2)
			AND ($3::uuid IS NULL OR l.billing_account_id > $3)
			AND ($4 = '' OR l.service = $4)
			AND ($5::text[] IS NULL OR l.organization_id = ANY($5))
			AND ($7::uuid[] IS NULL OR l.billing_account_id = ANY($7))
	), candidates AS (
		SELECT g.billing_account_id
		FROM credit_grants g JOIN billing_accounts a USING (billing_account_id)
		WHERE a.delete_time IS NULL AND g.remaining_usd_micros > 0 AND g.expire_time <= $1
			AND EXISTS (SELECT 1 FROM scoped_links l
				WHERE l.billing_account_id = g.billing_account_id AND l.billing_status = 'allowed')
		GROUP BY g.billing_account_id, a.balance_usd_micros
		HAVING SUM(g.remaining_usd_micros) >= a.balance_usd_micros
		UNION
		SELECT sub.billing_account_id
		FROM subscriptions sub JOIN billing_accounts a USING (billing_account_id)
		WHERE a.delete_time IS NULL AND sub.status = 'active' AND sub.cancel_at_period_end
			AND NULLIF(sub.paddle_subscription_id, '') IS NOT NULL
			AND sub.current_period_end <> TIMESTAMPTZ '0001-01-01 00:00:00+00'
			AND sub.current_period_end <= $1
			AND EXISTS (SELECT 1 FROM scoped_links l
				WHERE l.billing_account_id = sub.billing_account_id AND l.status_reason <> 'no_active_subscription')
		UNION
		SELECT g.billing_account_id
		FROM payment_disputes d
		JOIN credit_grants g ON g.paddle_transaction_id = d.order_id
		JOIN billing_accounts a ON a.billing_account_id = g.billing_account_id
		WHERE a.delete_time IS NULL AND d.open AND g.account_match = $8
			AND EXISTS (SELECT 1 FROM scoped_links l
				WHERE l.billing_account_id = g.billing_account_id
					AND COALESCE(l.billing_status, '') <> 'suspended')
		UNION
		SELECT l.billing_account_id
		FROM scoped_links l
		JOIN billing_accounts a ON a.billing_account_id = l.billing_account_id
		WHERE a.delete_time IS NULL AND l.billing_status = 'blocked'
			AND EXISTS (SELECT 1 FROM credit_grants g
				WHERE g.billing_account_id = l.billing_account_id AND g.account_match = $8
					AND `+chargebackExposureSQL("g.credit_grant_id")+` > 0)
	)
	SELECT billing_account_id::text FROM candidates ORDER BY candidates.billing_account_id LIMIT $6`,
		at, accountID, after, service, organizationIDs, limit, accountIDs, grantMatchRecorded)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// dueAccount is a billing account that needs a recomputation because a
// deadline was due at the time At, the clock sample of the check that found it.
type dueAccount struct {
	ID string
	At time.Time
}

// pageDue reports what must happen before a page of statuses is final at one
// decision time after the page was selected. It returns the billing accounts
// that need a recomputation: suspensions of the page past their deadline,
// plus expired credit or confirmed cancellations that no sweep recorded yet.
// Every returned account carries the one clock sample of the check, which the
// recomputation takes as its lower bound (see syncAccountAt).
// The standing check covers the accounts of the page, or every link of the
// service when wholeService is set, because a link behind a cursor can move
// into the page with a new sequence.
//
// reread is true when a captured row no longer matches its persisted row,
// because a concurrent transaction committed a change (or an unlink) after
// the page was selected. The standing check cannot see such a row: it only
// selects accounts whose persisted links still look stale, and a link that a
// concurrent refresh already corrected looks current. The caller must read
// the same page again, with the same cursor and limit, so that it never
// returns the copy captured before the deadline.
func (s *Service) pageDue(ctx context.Context, service string, statuses []OrganizationStatus, wholeService bool) (due []dueAccount, reread bool, err error) {
	now := s.timestamp()
	due = s.dueAccounts(statuses, now)
	var ids []string
	limit := statusRefreshBatchSize
	if !wholeService {
		if len(statuses) == 0 {
			return due, false, nil
		}
		ids = make([]string, 0, len(statuses))
		seen := map[string]bool{}
		for _, o := range statuses {
			if !seen[o.BillingAccountID] {
				seen[o.BillingAccountID] = true
				ids = append(ids, o.BillingAccountID)
			}
		}
		// The page is bounded by the caller's limit, so one query covers it.
		limit = len(ids)
	}
	standing, err := s.standingCandidates(ctx, now, service, nil, nil, ids, nil, limit)
	if err != nil {
		return nil, false, err
	}
	have := map[string]bool{}
	for _, d := range due {
		have[d.ID] = true
	}
	for _, id := range standing {
		if !have[id] {
			due = append(due, dueAccount{ID: id, At: now})
		}
	}
	// The statement above and this one each take their own snapshot, so the
	// comparison also sees a change that committed while they ran.
	reread, err = pageChanged(ctx, s.db.Pool, statuses)
	if err != nil {
		return nil, false, err
	}
	return due, reread, nil
}

// pageChanged reports whether any link of statuses has a persisted status
// sequence other than the captured one, or is no longer a current link.
func pageChanged(ctx context.Context, q db.Querier, statuses []OrganizationStatus) (bool, error) {
	if len(statuses) == 0 {
		return false, nil
	}
	linkIDs := make([]string, len(statuses))
	sequences := make([]int64, len(statuses))
	for i, o := range statuses {
		linkIDs[i], sequences[i] = o.LinkID, o.Sequence
	}
	var changed bool
	err := q.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM unnest($1::uuid[], $2::bigint[]) AS c(link_id, sequence)
		LEFT JOIN organization_links l
			ON l.organization_link_id = c.link_id AND l.unlink_time IS NULL
		WHERE l.organization_link_id IS NULL OR COALESCE(l.status_sequence, 0) <> c.sequence)`,
		linkIDs, sequences).Scan(&changed)
	return changed, err
}

func nonNilIDs(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}

// CurrentStatus returns the status of the current link of the organization,
// or false when it has no link.
func CurrentStatus(ctx context.Context, q db.Querier, service, organizationID string) (OrganizationStatus, bool, error) {
	o, err := scanStatus(q.QueryRow(ctx, `SELECT `+statusColumns+` FROM organization_links l
		WHERE l.service = $1 AND l.organization_id = $2 AND l.unlink_time IS NULL`, service, organizationID))
	if errors.Is(err, pgx.ErrNoRows) {
		return OrganizationStatus{}, false, nil
	}
	return o, err == nil, err
}

// CurrentStatuses returns the statuses of the current links of the
// organizations of the service, ordered by organization ID. Organizations
// without a link are left out. Standing changes and due suspensions are recorded first.
func (s *Service) CurrentStatuses(ctx context.Context, service string, organizationIDs []string) ([]OrganizationStatus, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := s.refreshStanding(ctx, service, nonNilIDs(organizationIDs), nil); err != nil {
			return nil, err
		}
		rows, err := s.db.Pool.Query(ctx, `SELECT `+statusColumns+` FROM organization_links l
			WHERE l.service = $1 AND l.organization_id = ANY($2::text[]) AND l.unlink_time IS NULL
			ORDER BY l.organization_id COLLATE "C"`, service, nonNilIDs(organizationIDs))
		if err != nil {
			return nil, err
		}
		statuses, err := collectStatuses(rows)
		if err != nil {
			return nil, err
		}

		// Another link can become due while the sweep waits for an account
		// lock. Reread the same scope and check the deadlines again.
		due, reread, err := s.pageDue(ctx, service, statuses, false)
		if err != nil {
			return nil, err
		}
		if len(due) == 0 && !reread {
			return statuses, nil
		}
		for _, d := range due {
			if err := s.syncAccountAt(ctx, d.ID, d.At); err != nil {
				return nil, err
			}
		}
	}
}

// dueAccounts returns the billing accounts of statuses that are BLOCKED past
// their suspension time at now.
func (s *Service) dueAccounts(statuses []OrganizationStatus, now time.Time) []dueAccount {
	seen := map[string]bool{}
	var out []dueAccount
	for _, o := range statuses {
		if o.Status == StatusBlocked && o.SuspendTime != nil && !now.Before(*o.SuspendTime) && !seen[o.BillingAccountID] {
			seen[o.BillingAccountID] = true
			out = append(out, dueAccount{ID: o.BillingAccountID, At: now})
		}
	}
	return out
}

// OrganizationBillingSnapshot holds the account name, usable balance,
// persisted link status, and organization usage for the current UTC month.
type OrganizationBillingSnapshot struct {
	AccountName string
	Balance     int64
	Status      OrganizationStatus
	MonthStart  time.Time
	Usage       map[string]MeterUsage
}

// ReadOrganizationBilling reads the account, current link status and monthly
// organization usage under the billing account and organization locks. It
// records due standing changes and suspensions in the same transaction.
func (s *Service) ReadOrganizationBilling(ctx context.Context, service, organizationID string) (OrganizationBillingSnapshot, bool, error) {
	for {
		var snapshot OrganizationBillingSnapshot
		var found, retry bool
		err := s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
			candidate, ok, err := CurrentStatus(ctx, tx, service, organizationID)
			if err != nil || !ok {
				return err
			}
			account, err := lockAccount(ctx, tx, candidate.BillingAccountID)
			if err != nil {
				return err
			}

			// Link changes lock the account first. Recheck after the wait and
			// release the old account lock before trying a different account.
			status, ok, err := CurrentStatus(ctx, tx, service, organizationID)
			if err != nil || !ok {
				return err
			}
			if status.BillingAccountID != account.ID {
				retry = true
				return nil
			}

			// The rollup also includes reports that do not lock this account.
			// Hold the organization lock through the read to cover those reports.
			if err := LockOrganization(ctx, tx, service, organizationID); err != nil {
				return err
			}
			// One decision time serves the balance, the standing, the
			// suspension check and the UTC month. It is floored at the
			// decisions already recorded for the account, like in
			// syncStatuses, so a lower clock sample returns what the later
			// committed decision returned.
			now, err := lockedDecisionTime(ctx, tx, account.ID, s.timestamp())
			if err != nil {
				return err
			}
			balance, _, err := Balance(ctx, tx, account.ID, now)
			if err != nil {
				return err
			}
			sub, err := LoadSubscription(ctx, tx, account.ID, false)
			if err != nil {
				return err
			}
			openDispute, err := hasOpenDispute(ctx, tx, account.ID)
			if err != nil {
				return err
			}
			unreversedChargeback, err := hasUnreversedChargeback(ctx, tx, account.ID)
			if err != nil {
				return err
			}
			st := evaluateStanding(sub, balance, now, openDispute, unreversedChargeback)
			standingChanged := status.Reason != st.Reason || (st.ImmediateSuspend && status.Status != StatusSuspended)
			suspendDue := status.Status == StatusBlocked && status.SuspendTime != nil && !now.Before(*status.SuspendTime)
			if standingChanged || suspendDue {
				if err := s.syncStatuses(ctx, tx, observations, account.ID, now); err != nil {
					return err
				}
				status, ok, err = CurrentStatus(ctx, tx, service, organizationID)
				if err != nil || !ok {
					return err
				}
			}
			monthStart := MonthStart(now)
			usage, err := organizationMonthUsage(ctx, tx, service, organizationID, monthStart, monthStart.AddDate(0, 1, 0))
			if err != nil {
				return err
			}
			snapshot = OrganizationBillingSnapshot{
				AccountName: account.Name,
				Balance:     balance,
				Status:      status,
				MonthStart:  monthStart,
				Usage:       usage,
			}
			found = true
			return nil
		})
		if err != nil {
			return OrganizationBillingSnapshot{}, false, err
		}
		if !retry {
			return snapshot, found, nil
		}
	}
}

// ListStatusChanges returns up to limit current statuses of the service with
// a sequence greater than after, in sequence order. Standing changes and due
// suspensions of the service are recorded first.
func (s *Service) ListStatusChanges(ctx context.Context, service string, after int64, limit int) ([]OrganizationStatus, error) {
	if err := s.SuspendDue(ctx, SuspendFilter{Service: service}); err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// A link with stale standing can be behind the cursor. Refresh the
		// service before selecting the page so its new sequence is visible.
		if err := s.refreshStanding(ctx, service, nil, nil); err != nil {
			return nil, err
		}
		rows, err := s.db.Pool.Query(ctx, `SELECT `+statusColumns+` FROM organization_links l
			WHERE l.service = $1 AND l.unlink_time IS NULL AND l.status_sequence > $2
			ORDER BY l.status_sequence LIMIT $3`, service, after, limit)
		if err != nil {
			return nil, err
		}
		statuses, err := collectStatuses(rows)
		if err != nil {
			return nil, err
		}

		// Deadlines can pass during the sweep or a previous recomputation.
		// Read the same page again after syncing because new sequences can
		// move links out of the page and make room for other links.
		due, reread, err := s.pageDue(ctx, service, statuses, true)
		if err != nil {
			return nil, err
		}
		if len(due) == 0 && !reread {
			return statuses, nil
		}
		for _, d := range due {
			if err := s.syncAccountAt(ctx, d.ID, d.At); err != nil {
				return nil, err
			}
		}
	}
}

// RefreshStatusMetrics sets the number of linked organizations for each
// status.
func (s *Service) RefreshStatusMetrics(ctx context.Context) error {
	if s.metrics == nil {
		return nil
	}
	rows, err := s.db.Pool.Query(ctx, `SELECT billing_status, count(*) FROM organization_links
		WHERE unlink_time IS NULL AND billing_status IS NOT NULL GROUP BY billing_status`)
	if err != nil {
		return err
	}
	type count struct {
		Status string
		N      int64
	}
	counts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[count])
	if err != nil {
		return err
	}
	byStatus := map[string]int64{string(StatusAllowed): 0, string(StatusBlocked): 0, string(StatusSuspended): 0}
	for _, c := range counts {
		byStatus[c.Status] = c.N
	}
	for status, n := range byStatus {
		s.metrics.LinkedOrganizations(status, n)
	}
	return nil
}

// LockAccount locks the billing account row for tx, as every change of a
// billing account does first.
func LockAccount(ctx context.Context, tx pgx.Tx, accountID string) error {
	_, err := lockAccount(ctx, tx, accountID)
	return err
}

// SnapshotCheck runs inside the read-only snapshot transaction that reads a
// page, before the page statement, and fails the read with its error.
type SnapshotCheck func(ctx context.Context, tx pgx.Tx) error

// LinkedOrganizations records standing changes and due suspensions for the billing
// account and returns up to limit current links in link order (link time, then link ID).
// When after is true, the page starts after (afterTime, afterID).
//
// The page that is returned is read in one read-only Repeatable Read
// snapshot (see db.DB.InReadSnapshot). When check is not nil, it runs first in
// that same snapshot, so a caller can decide access and read the page from one
// database state: a commit between the two cannot pair the access of one state
// with the rows of another. A check error is returned unchanged. The status
// refresh before the read and the comparison after it (see pageDue) stay
// outside the snapshot, as they write or must see the latest commits; a page
// that they find stale is read again, with the check, in a new snapshot.
func (s *Service) LinkedOrganizations(ctx context.Context, accountID string, afterTime time.Time, afterID string, after bool, limit int, check SnapshotCheck) ([]OrganizationStatus, error) {
	if err := s.SuspendDue(ctx, SuspendFilter{BillingAccountIDs: []string{accountID}}); err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := s.refreshStanding(ctx, "", nil, &accountID); err != nil {
			return nil, err
		}
		var statuses []OrganizationStatus
		err := s.db.InReadSnapshot(ctx, func(tx pgx.Tx) error {
			if check != nil {
				if err := check(ctx, tx); err != nil {
					return err
				}
			}
			// Legacy organization IDs can be arbitrary text. Only canonical
			// directory IDs can resolve to a slug.
			rows, err := tx.Query(ctx, `SELECT `+statusColumns+`, COALESCE(o.slug, '')
				FROM organization_links l
				LEFT JOIN organizations o ON o.organization_id = CASE
					WHEN l.organization_id ~ '^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$'
					THEN l.organization_id::uuid END
				WHERE l.billing_account_id = $1 AND l.unlink_time IS NULL
					AND ($2 = false OR (l.link_time, l.organization_link_id) > ($3, $4::uuid))
				ORDER BY l.link_time, l.organization_link_id LIMIT $5`, accountID, after, afterTime, afterID, limit)
			if err != nil {
				return err
			}
			statuses, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (OrganizationStatus, error) {
				var slug string
				status, err := scanStatus(row, &slug)
				status.OrganizationSlug = slug
				return status, err
			})
			return err
		})
		if err != nil {
			return nil, err
		}

		// A deadline can pass while the sweep or the page query waits.
		// After recomputing, read the same page for the persisted statuses and sequences.
		due, reread, err := s.pageDue(ctx, "", statuses, false)
		if err != nil {
			return nil, err
		}
		if len(due) == 0 && !reread {
			return statuses, nil
		}
		for _, d := range due {
			if err := s.syncAccountAt(ctx, d.ID, d.At); err != nil {
				return nil, err
			}
		}
	}
}
