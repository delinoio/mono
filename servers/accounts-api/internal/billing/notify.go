// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
)

// Notification delivery limits.
const (
	// notificationMaxAttempts is the number of delivery attempts before a
	// notification is abandoned.
	notificationMaxAttempts = 10
	// notificationMaxBackoff bounds the wait between attempts.
	notificationMaxBackoff = time.Hour
	// notificationLease is how long a claimed notification stays hidden from
	// the other workers. It exceeds workerRunTimeout, so a live pass keeps its
	// lease; a pass that crashed releases the notification when the lease
	// ends.
	notificationLease = 5 * time.Minute
	// notificationDeferDelay is the wait of a notification whose pass ended
	// early, before its next attempt.
	notificationDeferDelay = time.Minute
	// notificationSettleTimeout bounds each write that records the result of a
	// send or a pass after the pass context ended.
	notificationSettleTimeout = 10 * time.Second
)

// enqueue records a notification in tx. The deduplication key prevents a
// retried event from queuing another notification. The enqueue log and delivery
// follow commit.
func (s *Service) enqueue(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID string, kind NotificationKind, key string, details map[string]string, now time.Time) error {
	id, err := newID()
	if err != nil {
		return err
	}
	body, err := json.Marshal(details)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO billing_notifications (notification_id, billing_account_id, kind, dedup_key, details,
			create_time, next_attempt_time, expiry_next_attempt_time)
		VALUES ($1, $2, $3, $4, $5, $6,
			CASE WHEN $3 = 'credit_expiry' THEN 'infinity'::timestamptz ELSE $6 END,
			CASE WHEN $3 = 'credit_expiry' THEN $6::timestamptz END)
		ON CONFLICT (dedup_key) DO NOTHING`,
		id, accountID, string(kind), key, body, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		observations.pending = append(observations.pending, func() {
			s.logger.InfoContext(ctx, "billing_notification_queued",
				slog.String("billing_account_id", accountID),
				slog.String("kind", string(kind)),
				slog.String("notification_id", id))
		})
	}
	return nil
}

// notification is a queued notification.
type notification struct {
	ID                string
	BillingAccountID  string
	Kind              NotificationKind
	DedupKey          string
	Details           map[string]string
	Attempts          int
	SaveExpiryAmount  bool
	ResumeAfterUserID *string
}

// DeliverNotifications sends the due notifications. A notification is
// claimed in a short transaction that locks its row (SKIP LOCKED) and moves
// its next attempt time forward by notificationLease. The moved time is the lease:
// no other instance picks the notification before it, so several instances
// never deliver one notification at once, and the lease needs no row lock
// during the sends. Each send commits its own recipient row right after it,
// so a pass that ends early (the worker deadline, a shutdown or a crash)
// keeps the progress, and a retry sends only to recipients without a row.
// Resend keeps the idempotency key `<dedup key>/<user ID>` for 24 hours after
// it accepts a send. If the recipient row is missing, the worker still retries
// eligible recipients after the key expires and can send the email again.
func (s *Service) DeliverNotifications(ctx context.Context) error {
	for range 100 {
		n, ok, err := s.claimNotification(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		if err := s.deliver(ctx, n); err != nil {
			return err
		}
	}
	return nil
}

// claimNotification locks the next due notification and leases it. It
// reports false when none is due.
func (s *Service) claimNotification(ctx context.Context) (notification, bool, error) {
	var n notification
	found := false
	err := s.db.InTx(ctx, func(tx pgx.Tx) error {
		now := s.timestamp()
		var details []byte
		var kind string
		err := tx.QueryRow(ctx, `SELECT notification_id::text, billing_account_id::text, kind, dedup_key, details, attempts,
			expiry_next_attempt_time IS NOT NULL, resume_after_user_id
			FROM billing_notifications
			WHERE send_time IS NULL AND abandon_time IS NULL
				AND COALESCE(expiry_next_attempt_time, next_attempt_time) <= $1
			ORDER BY COALESCE(expiry_next_attempt_time, next_attempt_time) LIMIT 1 FOR UPDATE SKIP LOCKED`, now).Scan(
			&n.ID, &n.BillingAccountID, &kind, &n.DedupKey, &details, &n.Attempts, &n.SaveExpiryAmount, &n.ResumeAfterUserID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		n.Kind = NotificationKind(kind)
		if err := json.Unmarshal(details, &n.Details); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE billing_notifications SET
			next_attempt_time = CASE WHEN expiry_next_attempt_time IS NULL THEN $2 ELSE next_attempt_time END,
			expiry_next_attempt_time = CASE WHEN expiry_next_attempt_time IS NOT NULL THEN $2::timestamptz END
			WHERE notification_id = $1`,
			n.ID, now.Add(notificationLease)); err != nil {
			return err
		}
		found = true
		return nil
	})
	return n, found, err
}

// settle runs a write that records the outcome of work that already
// happened: a send that went out, or the result of a whole pass. It does not
// follow the cancellation of ctx, because an expired worker deadline must not
// discard that work, but it is bounded by notificationSettleTimeout.
func (s *Service) settle(ctx context.Context, fn func(ctx context.Context) error) error {
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), notificationSettleTimeout)
	defer cancel()
	return fn(settleCtx)
}

// deliver sends the leased notification n to every owner and admin that did
// not get it yet and records the result.
func (s *Service) deliver(ctx context.Context, n notification) error {
	var expiry time.Time
	var grantID string
	if n.Kind == NotifyCreditExpiry {
		var err error
		expiry, err = time.Parse(time.RFC3339Nano, n.Details[notifyDetailExpireTime])
		if err != nil {
			return s.abandonCreditExpiryNotice(ctx, n, "invalid_credit_expiry_time")
		}
		if !expiry.After(s.timestamp()) {
			return s.abandonCreditExpiryNotice(ctx, n, "credit_expired")
		}
		var ok bool
		grantID, ok = strings.CutPrefix(n.DedupKey, creditExpiryNotificationPrefix)
		if !ok || !uuidv7.Valid(grantID) {
			return s.abandonCreditExpiryNotice(ctx, n, "invalid_credit_grant_key")
		}
	}

	var name string
	var deleted bool
	if err := s.db.Pool.QueryRow(ctx, `SELECT name, delete_time IS NOT NULL FROM billing_accounts WHERE billing_account_id = $1`,
		n.BillingAccountID).Scan(&name, &deleted); err != nil {
		return s.interruptedOr(ctx, n, err)
	}
	if deleted {
		return s.abandonNotification(ctx, n)
	}
	if stop, err := s.checkTopUpFailure(ctx, n, nil); stop {
		return err
	}
	if stop, err := s.checkSubscriptionFailure(ctx, n, nil); stop {
		return err
	}
	if stop, err := s.checkOrganizationNotice(ctx, n, nil, nil, 0); stop {
		return err
	}
	// Sort IDs above the saved boundary first, then wrap to the remaining
	// pending IDs. The boundary need not be in the result set. Skip recipients
	// who already disabled billing and account notices in account_preferences.
	rows, err := s.db.Pool.Query(ctx, `SELECT m.user_id FROM billing_account_members m
		LEFT JOIN account_preferences p ON p.user_id = m.user_id
		WHERE m.billing_account_id = $1 AND m.role IN ('owner', 'admin')
			AND COALESCE(p.billing_and_account_notices_enabled, true)
			AND NOT EXISTS (SELECT 1 FROM billing_notification_deliveries d
				WHERE d.notification_id = $2 AND d.user_id = m.user_id)
		ORDER BY (m.user_id <= $3::text), m.user_id`, n.BillingAccountID, n.ID, n.ResumeAfterUserID)
	if err != nil {
		return s.interruptedOr(ctx, n, err)
	}
	recipients, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return s.interruptedOr(ctx, n, err)
	}
	if grantID != "" && len(recipients) == 0 {
		grant, err := s.readCreditExpiryGrant(ctx, n, grantID, expiry)
		if err != nil {
			if ctx.Err() != nil {
				return s.deferNotification(ctx, n, nil)
			}
			return s.settle(ctx, func(ctx context.Context) error {
				return s.finish(ctx, n, err, 0)
			})
		}
		if reason := grant.suppressionReason(s.timestamp()); reason != "" {
			return s.abandonCreditExpiryNotice(ctx, n, reason)
		}
	}

	lines := noticeLines(n)
	// A failure for one recipient does not stop the others: a recipient that
	// keeps failing must not keep later, independent recipients from getting
	// the email before the notification is abandoned. failed keeps the first
	// error for the retry bookkeeping and the log; every later error still
	// counts in the email metrics. A canceled or expired context stops the
	// loop, because every later call would fail the same way; the
	// notification is then deferred, not counted as a failed attempt.
	var failed error
	failedRecipients := 0
	var lastStarted *string
	for _, userID := range recipients {
		if ctx.Err() != nil {
			return s.deferNotification(ctx, n, lastStarted)
		}
		lastStarted = &userID
		user, lookupErr := s.directory.User(ctx, userID)
		// A profile lookup can cross the expiry even if it returns no email.
		if n.Kind == NotifyCreditExpiry && !expiry.After(s.timestamp()) {
			return s.abandonCreditExpiryNotice(ctx, n, "credit_expired")
		}
		var recipientErr error
		if lookupErr != nil && !errors.Is(lookupErr, directory.ErrUserNotFound) {
			recipientErr = fmt.Errorf("read recipient profile: %w", lookupErr)
		}
		recipientLines := lines
		recipientExpiry := expiry
		// grantRemaining is the committed remainder that this recipient's
		// grant read returned. The worker saves it only after the eligibility
		// check below, so a recipient that is skipped before any send keeps
		// no saved amount and gets the then-current remainder at its first
		// eligible send.
		var grantRemaining int64
		if grantID != "" {
			grant, err := s.readCreditExpiryGrant(ctx, n, grantID, expiry)
			if err == nil {
				if reason := grant.suppressionReason(s.timestamp()); reason != "" {
					return s.abandonCreditExpiryNotice(ctx, n, reason)
				}
				recipientExpiry = grant.expiry
				grantRemaining = grant.remaining
			}
			if recipientErr == nil {
				recipientErr = err
			}
		}
		// Only notices that the updated worker queued save an amount. A notice
		// queued by an older worker keeps its queued amount for all
		// recipients until it drains, because the older worker could have
		// called Resend before it recorded a receipt or retry.
		saveExpiryAmount := grantID != "" && n.SaveExpiryAmount && lookupErr == nil && user.PrimaryEmail != ""
		if recipientErr == nil {
			// Use the same committed snapshot for deletion, membership and
			// account notification opt-out preference. The statement holds no
			// lock across the provider call.
			var accountDeleted, eligible, noticesEnabled bool
			err := s.db.Pool.QueryRow(ctx, `SELECT a.delete_time IS NOT NULL, EXISTS (
				SELECT 1 FROM billing_account_members m
				WHERE m.billing_account_id = a.billing_account_id AND m.user_id = $2 AND m.role IN ('owner', 'admin')),
				COALESCE((SELECT p.billing_and_account_notices_enabled FROM account_preferences p WHERE p.user_id = $2), true)
				FROM billing_accounts a WHERE a.billing_account_id = $1`, n.BillingAccountID, userID).Scan(&accountDeleted, &eligible, &noticesEnabled)
			switch {
			case err != nil:
				recipientErr = fmt.Errorf("read recipient eligibility: %w", err)
			case accountDeleted:
				return s.abandonNotification(ctx, n)
			case !eligible:
				continue
			case !noticesEnabled:
				s.logger.InfoContext(ctx, "billing_notification_recipient_skipped",
					slog.String("billing_account_id", n.BillingAccountID),
					slog.String("kind", string(n.Kind)),
					slog.String("notification_id", n.ID),
					slog.String("reason", "notices_disabled"))
				continue
			}
		}
		if recipientErr == nil && saveExpiryAmount {
			// Commit the amount before the provider call. A retry after a
			// possibly accepted send reuses it with the same Resend key.
			var amount int64
			amount, recipientErr = s.saveCreditExpiryAmount(ctx, n.ID, userID, grantRemaining)
			if recipientErr == nil {
				recipientLines = creditExpiryLines(n.Details[notifyDetailExpireTime], formatCredits(amount))
			}
		}
		if recipientErr != nil {
			if ctx.Err() != nil {
				return s.deferNotification(ctx, n, lastStarted)
			}
			failedRecipients++
			if failed == nil {
				failed = recipientErr
			}
			continue
		}
		var payloadConflict bool
		if user.PrimaryEmail != "" {
			msg, err := email.NoticeMessage(email.Notice{
				Kind:               email.Kind(n.Kind),
				BillingAccountID:   n.BillingAccountID,
				BillingAccountName: name,
				To:                 user.PrimaryEmail,
				Link:               email.BillingAccountPath(s.webOrigin, n.BillingAccountID),
				Lines:              recipientLines,
				IdempotencyKey:     n.DedupKey + "/" + userID,
			})
			if err != nil {
				return err
			}
			if n.Kind == NotifyCreditExpiry && !recipientExpiry.After(s.timestamp()) {
				return s.abandonCreditExpiryNotice(ctx, n, "credit_expired")
			}
			if stop, err := s.checkOrganizationNotice(ctx, n, lastStarted, failed, failedRecipients); stop {
				return err
			}
			if stop, err := s.checkTopUpFailure(ctx, n, lastStarted); stop {
				return err
			}
			// Check the subscription after the eligibility read and the
			// message build, which are the last steps that can wait before
			// the send. A payment or replacement that commits during them
			// must still suppress this send.
			if stop, err := s.checkSubscriptionFailure(ctx, n, lastStarted); stop {
				return err
			}
			err = s.email.Send(ctx, msg)
			switch {
			case err == nil:
				s.metrics.Email(string(n.Kind), "sent")
			case errors.Is(err, email.ErrIdempotencyPayloadConflict):
				payloadConflict = true
			default:
				if ctx.Err() != nil {
					// The pass ended while the send was in flight, so the
					// outcome is unknown. The next attempt sends again with
					// the same idempotency key.
					return s.deferNotification(ctx, n, lastStarted)
				}
				s.metrics.Email(string(n.Kind), "failed")
				failedRecipients++
				if failed == nil {
					failed = err
				}
				continue
			}
		}
		// Record processed recipients immediately, including members without
		// a primary email and conflicts with a previously used key.
		if err := s.settle(ctx, func(ctx context.Context) error {
			_, err := s.db.Pool.Exec(ctx, `INSERT INTO billing_notification_deliveries (notification_id, user_id, send_time)
				VALUES ($1, $2, $3) ON CONFLICT (notification_id, user_id) DO NOTHING`, n.ID, userID, s.timestamp())
			return err
		}); err != nil {
			return err
		}
		if payloadConflict {
			s.logger.InfoContext(ctx, "billing_notification_recipient_skipped",
				slog.String("billing_account_id", n.BillingAccountID),
				slog.String("kind", string(n.Kind)),
				slog.String("notification_id", n.ID),
				slog.String("reason", "idempotency_payload_conflict"))
		}
	}
	// Recording the final recipient can outlast the delivery context.
	if failed != nil && ctx.Err() != nil {
		return s.deferNotification(ctx, n, lastStarted)
	}
	return s.settle(ctx, func(ctx context.Context) error {
		return s.finish(ctx, n, failed, failedRecipients)
	})
}

func (s *Service) abandonNotification(ctx context.Context, n notification) error {
	return s.settle(ctx, func(ctx context.Context) error {
		_, err := s.db.Pool.Exec(ctx, `UPDATE billing_notifications SET abandon_time = $2, resume_after_user_id = NULL
			WHERE notification_id = $1`, n.ID, s.timestamp())
		return err
	})
}

// checkOrganizationNotice confirms the block period at the start of a pass
// and immediately before a send. Recovery can still commit after the final
// read because the worker holds no lock across the provider call.
//
// A read failure ends the pass as a failed attempt. When earlier recipients
// already failed, failed and failedRecipients carry that outcome so the
// settlement keeps the first recipient failure and the failure count next to
// the read error.
func (s *Service) checkOrganizationNotice(ctx context.Context, n notification, lastStarted *string, failed error, failedRecipients int) (stop bool, err error) {
	if n.Kind != NotifyOrganizationBlocked && n.Kind != NotifyOrganizationSuspended {
		return false, nil
	}
	if ctx.Err() != nil {
		return true, s.deferNotification(ctx, n, lastStarted)
	}
	reason, err := s.organizationNoticeSuppressionReason(ctx, n)
	if ctx.Err() != nil {
		return true, s.deferNotification(ctx, n, lastStarted)
	}
	if err != nil {
		return true, s.settle(ctx, func(ctx context.Context) error {
			return s.finish(ctx, n, errors.Join(failed, err), failedRecipients)
		})
	}
	if reason == "" {
		return false, nil
	}
	if err := s.abandonNotification(ctx, n); err != nil {
		return true, err
	}
	s.logger.InfoContext(ctx, "billing_notification_suppressed",
		slog.String("billing_account_id", n.BillingAccountID),
		slog.String("kind", string(n.Kind)),
		slog.String("notification_id", n.ID),
		slog.String("reason", reason))
	return true, nil
}

func (s *Service) organizationNoticeSuppressionReason(ctx context.Context, n notification) (string, error) {
	linkID, blockStart, recovery, ok := parseOrganizationNoticeKey(n.Kind, n.DedupKey)
	if !ok {
		return "invalid_organization_notice_key", nil
	}

	var blockedSince time.Time
	var lastAllowed int64
	err := s.db.Pool.QueryRow(ctx, `SELECT blocked_since, last_allowed_sequence FROM organization_links
		WHERE organization_link_id = $1 AND billing_account_id = $2 AND unlink_time IS NULL
			AND billing_status IN ('blocked', 'suspended')`, linkID, n.BillingAccountID).Scan(&blockedSince, &lastAllowed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "organization_block_not_current", nil
	}
	if err != nil {
		return "", fmt.Errorf("read organization block period: %w", err)
	}
	if blockedSince.UnixMicro() != blockStart {
		return "organization_block_not_current", nil
	}
	// A block that follows a recovery of the link at a lower clock sample can
	// have the same block start as the earlier block, so the recovery sequence
	// identifies the block period together with the block start.
	if lastAllowed == recovery {
		return "", nil
	}
	if recovery != 0 {
		return "organization_block_not_current", nil
	}
	// A key without a sequence on a link that has recovered is either a notice
	// that an older version queued for this block (it wrote no sequence), or the
	// notice of an earlier block with the same block start. Only the second
	// kind has a successor: the notice of the current block exists under the key
	// with the sequence. Without that successor the notice is the current one.
	//
	// Workaround for pending notices that were queued before the recovery
	// sequence joined the key. Remove it once no deployment can still hold such
	// a pending notice, that is when every notice without a sequence on a
	// recovered link was sent or abandoned.
	successor := organizationNoticeKey(n.Kind, linkID, blockedSince, lastAllowed)
	var successorQueued bool
	if err := s.db.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM billing_notifications
		WHERE dedup_key = $1 AND billing_account_id = $2)`, successor, n.BillingAccountID).Scan(&successorQueued); err != nil {
		return "", fmt.Errorf("read organization notice of the current block: %w", err)
	}
	if successorQueued {
		return "organization_block_not_current", nil
	}
	return "", nil
}

// parseOrganizationNoticeKey reads the link ID, the block start in Unix
// microseconds and the recovery sequence (0 when the key has none) from the
// deduplication key of a blocked or suspended notice. It accepts only the
// canonical forms that organizationNoticeKey writes.
func parseOrganizationNoticeKey(kind NotificationKind, dedupKey string) (linkID string, blockStart, recovery int64, ok bool) {
	key, hasKind := strings.CutPrefix(dedupKey, string(kind)+"/")
	linkID, rest, hasStart := strings.Cut(key, "/")
	if !hasKind || !hasStart || !uuidv7.Valid(linkID) {
		return "", 0, 0, false
	}
	start, recoveryText, hasRecovery := strings.Cut(rest, "/")
	blockStart, err := strconv.ParseInt(start, 10, 64)
	if err != nil || strconv.FormatInt(blockStart, 10) != start {
		return "", 0, 0, false
	}
	if hasRecovery {
		recovery, err = strconv.ParseInt(recoveryText, 10, 64)
		// The key of a block without a recovery has no sequence, so a sequence
		// of 0 or a non-canonical number is invalid.
		if err != nil || recovery <= 0 || strconv.FormatInt(recovery, 10) != recoveryText {
			return "", 0, 0, false
		}
	}
	return linkID, blockStart, recovery, true
}

// abandonCreditExpiryNotice retires the notice and keeps prior recipient records.
func (s *Service) abandonCreditExpiryNotice(ctx context.Context, n notification, reason string) error {
	return s.settle(ctx, func(ctx context.Context) error {
		if _, err := s.db.Pool.Exec(ctx, `UPDATE billing_notifications SET abandon_time = $2 WHERE notification_id = $1`,
			n.ID, s.timestamp()); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "billing_notification_suppressed",
			slog.String("billing_account_id", n.BillingAccountID),
			slog.String("kind", string(n.Kind)),
			slog.String("notification_id", n.ID),
			slog.String("reason", reason))
		return nil
	})
}

// resumeCreditExpiryNotice makes the abandoned expiry notice of a grant due
// again after a chargeback reversal restored credit to the unexpired grant.
// The worker abandons a notice whose grant has no remaining credit, but the
// grant keeps its expiry notice time, so neither the expiry scanner nor the
// enqueue deduplication would queue the notice again.
//
// The notice keeps its row, deduplication key, recipient delivery records and
// saved amounts, so the Resend idempotency keys stay the same. A notice that
// reached any recipient is final and stays abandoned. A notice abandoned for
// an expired grant or a deleted account stays abandoned too, because the
// caller restores credit only to an unexpired grant of an active account. The
// caller holds the lock of the billing account and the grant.
func (s *Service) resumeCreditExpiryNotice(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID, grantID string, now time.Time) error {
	var id string
	err := tx.QueryRow(ctx, `UPDATE billing_notifications n
		SET abandon_time = NULL, attempts = 0, resume_after_user_id = NULL,
			details = n.details || jsonb_build_object($4::text, g.remaining_usd_micros::text),
			next_attempt_time = CASE WHEN n.expiry_next_attempt_time IS NULL THEN $3::timestamptz ELSE n.next_attempt_time END,
			expiry_next_attempt_time = CASE WHEN n.expiry_next_attempt_time IS NOT NULL THEN $3::timestamptz END
		FROM credit_grants g
		WHERE n.dedup_key = $1 AND n.billing_account_id = $2 AND n.kind = $5
			AND n.abandon_time IS NOT NULL AND n.send_time IS NULL
			AND g.credit_grant_id = $6::uuid AND g.billing_account_id = n.billing_account_id
			AND g.remaining_usd_micros > 0 AND g.expire_time > $3::timestamptz
			AND NOT EXISTS (SELECT 1 FROM billing_notification_deliveries d WHERE d.notification_id = n.notification_id)
		RETURNING n.notification_id::text`,
		creditExpiryNotificationPrefix+grantID, accountID, now, notifyDetailAmount, string(NotifyCreditExpiry), grantID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resume credit expiry notice: %w", err)
	}
	observations.pending = append(observations.pending, func() {
		s.logger.InfoContext(ctx, "billing_notification_resumed",
			slog.String("billing_account_id", accountID),
			slog.String("kind", string(NotifyCreditExpiry)),
			slog.String("notification_id", id),
			slog.String("credit_grant_id", grantID))
	})
	return nil
}

// topUpNotificationPrefix is the deduplication key prefix of a top-up failure
// notification; the top-up ID follows it.
const topUpNotificationPrefix = "payment_failed/top_up/"

// notifyDetailAwaitingPaymentOutcome marks a legacy notice suppressed while
// a timed-out manual top-up awaits verification. Remove this marker and the
// reactivation path once any remaining notices from older releases can no
// longer receive a late payment-failure webhook.
const notifyDetailAwaitingPaymentOutcome = "awaiting_payment_outcome"

func (s *Service) enqueueTopUpFailure(ctx context.Context, tx pgx.Tx, observations *TxObservations, t topUp, reason FailureReason, now time.Time) error {
	return s.enqueue(ctx, tx, observations, t.BillingAccountID, NotifyPaymentFailed, topUpNotificationPrefix+t.ID, map[string]string{
		notifyDetailPaymentScope: notifyScopeTopUp,
		notifyDetailTopUpID:      t.ID,
		notifyDetailTopUpKind:    string(t.Kind),
		notifyDetailAmount:       fmt.Sprint(t.Amount),
		notifyDetailReason:       string(reason),
	}, now)
}

// notifyVerifiedTopUpFailure resumes a suppressed notice for a timed-out
// manual top-up or queues its first notice. Preserve existing deliveries and
// the Resend idempotency keys. The caller holds the top-up row lock.
func (s *Service) notifyVerifiedTopUpFailure(ctx context.Context, tx pgx.Tx, observations *TxObservations, t topUp, now time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE billing_notifications
		SET abandon_time = NULL, next_attempt_time = $2, details = details - $3::text
		WHERE dedup_key = $1 AND abandon_time IS NOT NULL AND send_time IS NULL AND details ? $3::text`,
		topUpNotificationPrefix+t.ID, now, notifyDetailAwaitingPaymentOutcome)
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	return s.enqueueTopUpFailure(ctx, tx, observations, t, FailurePaymentFailed, now)
}

// topUpNotificationID returns the ID of the top-up that a payment-failed
// top-up notification reports, or "" for any other notification. A
// notification queued before the details carried the ID has it only in its
// deduplication key.
//
// Workaround scope: the deduplication key fallback exists for rows that are
// already queued. Remove it once no queued row without notifyDetailTopUpID
// can exist (all such rows are sent or abandoned after a release that writes
// the detail).
func topUpNotificationID(n notification) string {
	if n.Kind != NotifyPaymentFailed || n.Details[notifyDetailPaymentScope] != notifyScopeTopUp {
		return ""
	}
	if id := n.Details[notifyDetailTopUpID]; id != "" {
		return id
	}
	return strings.TrimPrefix(n.DedupKey, topUpNotificationPrefix)
}

// checkTopUpFailure stops delivery for a completed top-up or an unresolved
// manual timeout. Lock an unresolved row until the suppression is recorded
// so a concurrent failure webhook can reactivate the notice in order.
// The check releases the lock before any email call.
func (s *Service) checkTopUpFailure(ctx context.Context, n notification, lastStarted *string) (bool, error) {
	id := topUpNotificationID(n)
	if !uuidv7.Valid(id) {
		return false, nil
	}
	var completed bool
	err := s.db.Pool.QueryRow(ctx, `WITH suppressed_top_up AS (
			SELECT status = 'completed' AS completed FROM top_ups
			WHERE top_up_id = $1::uuid AND billing_account_id = $2
				AND (status = 'completed' OR (kind = 'manual' AND status = 'failed' AND failure_reason = 'timed_out'))
			FOR SHARE
		)
		UPDATE billing_notifications n
		SET abandon_time = $4, resume_after_user_id = NULL,
			details = CASE WHEN completed THEN n.details
				ELSE n.details || jsonb_build_object($5::text, 'true'::text) END
		FROM suppressed_top_up
		WHERE n.notification_id = $3
		RETURNING completed`, id, n.BillingAccountID, n.ID, s.timestamp(), notifyDetailAwaitingPaymentOutcome).Scan(&completed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return true, s.deferNotification(ctx, n, lastStarted)
		}
		return true, err
	}
	reason := "top_up_payment_unresolved"
	if completed {
		reason = "top_up_completed"
	}
	s.logger.InfoContext(ctx, "billing_notification_suppressed",
		slog.String("billing_account_id", n.BillingAccountID),
		slog.String("kind", string(n.Kind)),
		slog.String("notification_id", n.ID),
		slog.String("top_up_id", id),
		slog.String("reason", reason))
	return true, nil
}

// The transaction ID follows this prefix, including in notices queued
// before the details carried the subscription ID.
const subscriptionFailureNotificationPrefix = "payment_failed/subscription/"

// checkSubscriptionFailure stops delivery after a committed payment, a
// subscription change, or a read error. Payment or replacement can still
// commit between the final check and the send, which holds no database lock.
func (s *Service) checkSubscriptionFailure(ctx context.Context, n notification, lastStarted *string) (stop bool, err error) {
	if n.Kind != NotifyPaymentFailed || n.Details[notifyDetailPaymentScope] != notifyScopeSubscription {
		return false, nil
	}
	reason, err := s.subscriptionFailureSuppressionReason(ctx, n)
	if err != nil {
		if ctx.Err() != nil {
			return true, s.deferNotification(ctx, n, lastStarted)
		}
		return true, err
	}
	if reason == "" {
		return false, nil
	}
	return true, s.settle(ctx, func(ctx context.Context) error {
		if _, err := s.db.Pool.Exec(ctx, `UPDATE billing_notifications SET abandon_time = $2, resume_after_user_id = NULL
			WHERE notification_id = $1`, n.ID, s.timestamp()); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "billing_notification_suppressed",
			slog.String("billing_account_id", n.BillingAccountID),
			slog.String("kind", string(n.Kind)),
			slog.String("notification_id", n.ID),
			slog.String("paddle_subscription_id", n.Details[notifyDetailSubscriptionID]),
			slog.String("reason", reason))
		return nil
	})
}

func (s *Service) subscriptionFailureSuppressionReason(ctx context.Context, n notification) (string, error) {
	var reason string
	// Legacy notices lack the original subscription ID. Their transaction
	// IDs identify a payment but cannot reliably identify its subscription.
	if subscriptionID, ok := n.Details[notifyDetailSubscriptionID]; ok {
		sub, err := LoadSubscription(ctx, s.db.Pool, n.BillingAccountID, false)
		if err != nil {
			return "", fmt.Errorf("read current subscription: %w", err)
		}
		if subscriptionID == "" || sub.PaddleSubscriptionID != subscriptionID {
			reason = "subscription_not_current"
		}
	}
	if transactionID, ok := strings.CutPrefix(n.DedupKey, subscriptionFailureNotificationPrefix); ok && transactionID != "" {
		completed, err := hasSubscriptionPaymentCompleted(ctx, s.db.Pool, n.BillingAccountID, transactionID)
		if err != nil {
			return "", fmt.Errorf("read subscription payment completion: %w", err)
		}
		if completed {
			return "subscription_payment_completed", nil
		}
	}
	return reason, nil
}

// interruptedOr defers n when err is the effect of a pass context that ended,
// and returns err otherwise.
func (s *Service) interruptedOr(ctx context.Context, n notification, err error) error {
	if ctx.Err() != nil {
		return s.deferNotification(ctx, n, nil)
	}
	return err
}

// deferNotification ends the pass of an interrupted notification. The
// recipients that are not recorded stay pending, the attempt count stays as
// it is, and the notification waits notificationDeferDelay, so that a
// notification that became due meanwhile runs first and the same one does
// not block the queue. A delivery deadline saves the last recipient that
// started, if any, so the next pass can reach later recipients. It returns
// the error of ctx.
func (s *Service) deferNotification(ctx context.Context, n notification, lastStarted *string) error {
	if ctx.Err() != context.DeadlineExceeded {
		lastStarted = nil
	}
	err := s.settle(ctx, func(ctx context.Context) error {
		_, err := s.db.Pool.Exec(ctx, `UPDATE billing_notifications SET
			next_attempt_time = CASE WHEN expiry_next_attempt_time IS NULL THEN $2 ELSE next_attempt_time END,
			resume_after_user_id = COALESCE($3, resume_after_user_id),
			expiry_next_attempt_time = CASE WHEN expiry_next_attempt_time IS NOT NULL THEN $2::timestamptz END
			WHERE notification_id = $1`,
			n.ID, s.timestamp().Add(notificationDeferDelay), lastStarted)
		return err
	})
	s.logger.WarnContext(ctx, "billing_notification_deferred",
		slog.String("billing_account_id", n.BillingAccountID),
		slog.String("kind", string(n.Kind)),
		slog.String("notification_id", n.ID),
		slog.Any("error", err))
	if err != nil {
		return err
	}
	return ctx.Err()
}

// finish records the result of a pass that reached every recipient: sent, or
// failed for failedRecipients of them with the first error failed.
func (s *Service) finish(ctx context.Context, n notification, failed error, failedRecipients int) error {
	now := s.timestamp()
	if failed == nil {
		_, err := s.db.Pool.Exec(ctx, `UPDATE billing_notifications SET send_time = $2, attempts = attempts + 1, resume_after_user_id = NULL
			WHERE notification_id = $1`, n.ID, now)
		if err == nil {
			s.logger.InfoContext(ctx, "billing_notification_sent",
				slog.String("billing_account_id", n.BillingAccountID),
				slog.String("kind", string(n.Kind)),
				slog.String("notification_id", n.ID))
		}
		return err
	}
	attempts := n.Attempts + 1
	backoff := min(time.Minute<<min(attempts-1, 10), notificationMaxBackoff)
	var abandon *time.Time
	if attempts >= notificationMaxAttempts {
		abandon = &now
	}
	// Settle first and log the persisted state: a failed settlement leaves the
	// attempt count and the claim eligibility unchanged, so the record must
	// not claim an abandonment that the row does not have.
	_, err := s.db.Pool.Exec(ctx, `UPDATE billing_notifications SET attempts = $2, abandon_time = $4, resume_after_user_id = NULL,
		next_attempt_time = CASE WHEN expiry_next_attempt_time IS NULL THEN $3 ELSE next_attempt_time END,
		expiry_next_attempt_time = CASE WHEN expiry_next_attempt_time IS NOT NULL THEN $3::timestamptz END
		WHERE notification_id = $1`, n.ID, attempts, now.Add(backoff), abandon)
	loggedAttempts, abandoned := attempts, abandon != nil
	if err != nil {
		loggedAttempts, abandoned = n.Attempts, false
	}
	attrs := []any{
		slog.String("billing_account_id", n.BillingAccountID),
		slog.String("kind", string(n.Kind)),
		slog.String("notification_id", n.ID),
		slog.Int("attempts", loggedAttempts),
		slog.Bool("abandoned", abandoned),
		slog.Int("failed_recipients", failedRecipients),
		slog.Any("error", failed),
	}
	if err != nil {
		attrs = append(attrs, slog.Any("settlement_error", err))
	}
	s.logger.WarnContext(ctx, "billing_notification_failed", attrs...)
	return err
}

// noticeLines renders the body sentences of a notification from its
// details.
func noticeLines(n notification) []string {
	amount := func(key string) string {
		v, err := strconv.ParseInt(n.Details[key], 10, 64)
		if err != nil {
			return "an unknown amount"
		}
		if n.Kind == NotifyPaymentFailed {
			return FormatUSD(v)
		}
		return formatCredits(v)
	}
	switch n.Kind {
	case NotifyPaymentFailed:
		if n.Details[notifyDetailPaymentScope] == notifyScopeSubscription {
			return []string{
				"The payment for your $10 monthly Delino subscription failed.",
				"Paddle will retry the payment. To keep the subscription active, update the payment method in the customer portal linked in the emails from Paddle.",
			}
		}
		what := "A top-up"
		if n.Details[notifyDetailTopUpKind] == string(TopUpAuto) {
			what = "An automatic top-up"
		}
		return []string{
			fmt.Sprintf("%s of %s failed, and no credit was added.", what, amount(notifyDetailAmount)),
			"Check the subscription's payment method.",
		}
	case NotifyAutoTopUpDisabled:
		return []string{
			"Delino turned off automatic top-up after 2 consecutive failures.",
			"Check the subscription's payment method. If automatic top-up is still off, turn it on again.",
		}
	case NotifyLowBalance:
		return []string{
			// The email can arrive after the balance changed, so the lines
			// describe the recorded event and do not claim the current balance.
			fmt.Sprintf("Your recorded balance fell to %s, below the alert threshold of %s.", amount(notifyDetailBalance), amount(notifyDetailThreshold)),
			"Check your current balance and add credit with a top-up if you still need it.",
		}
	case NotifyCreditExpiry:
		return creditExpiryLines(n.Details[notifyDetailExpireTime], amount(notifyDetailAmount))
	case NotifyOrganizationBlocked, NotifyOrganizationSuspended:
		return organizationLines(n)
	default:
		return nil
	}
}

// organizationLines renders the blocked and suspended emails. The
// organization name comes from the calling service. It appears literally
// between plain double quotes, without Go escaping, so quotes and backslashes
// read as typed; html/template escapes markup characters in the HTML body.
func organizationLines(n notification) []string {
	org := fmt.Sprintf("The %s organization", ServiceDisplayName(n.Details[notifyDetailService]))
	if name := n.Details[notifyDetailOrganizationName]; name != "" {
		org += ` "` + name + `"`
	}
	org += fmt.Sprintf(" (%s)", n.Details[notifyDetailOrganizationID])
	cause := "the billing account had no active subscription"
	if n.Details[notifyDetailReason] == string(ReasonNonPositiveBalance) {
		cause = "the billing account's credit balance was 0 credits or less"
	}
	if n.Kind == NotifyOrganizationSuspended {
		return []string{
			fmt.Sprintf("%s was suspended after 3 days of non-payment.", org),
			fmt.Sprintf("At the time of suspension, %s.", cause),
			"If the suspension is still active, check the subscription and credit balance to restore access.",
		}
	}
	suspend := n.Details[notifyDetailSuspendTime]
	if t, err := time.Parse(time.RFC3339Nano, suspend); err == nil {
		suspend = t.UTC().Format("January 2, 2006 15:04 UTC")
	}
	return []string{
		fmt.Sprintf("%s was blocked because %s.", org, cause),
		fmt.Sprintf("At the time of the block, suspension was scheduled for %s unless the billing account had an active subscription and a positive credit balance by then.", suspend),
	}
}

const creditExpiryNotificationPrefix = "credit_expiry/"

type creditExpiryGrant struct {
	remaining int64
	expiry    time.Time
}

func (g creditExpiryGrant) suppressionReason(now time.Time) string {
	if !g.expiry.After(now) {
		return "credit_expired"
	}
	if g.remaining <= 0 {
		return "no_remaining_credit"
	}
	return ""
}

// readCreditExpiryGrant reads committed credit without locking the grant
// during the send. Apply the earlier of the grant and notification deadlines.
func (s *Service) readCreditExpiryGrant(ctx context.Context, n notification, grantID string, queuedExpiry time.Time) (creditExpiryGrant, error) {
	var grant creditExpiryGrant
	err := s.db.Pool.QueryRow(ctx, `SELECT remaining_usd_micros, expire_time FROM credit_grants
		WHERE credit_grant_id = $1 AND billing_account_id = $2`, grantID, n.BillingAccountID).Scan(&grant.remaining, &grant.expiry)
	if errors.Is(err, pgx.ErrNoRows) {
		return creditExpiryGrant{expiry: queuedExpiry}, nil
	}
	if err != nil {
		return creditExpiryGrant{}, fmt.Errorf("read credit expiry grant: %w", err)
	}
	if queuedExpiry.Before(grant.expiry) {
		grant.expiry = queuedExpiry
	}
	return grant, nil
}

// saveCreditExpiryAmount commits the amount before the provider call and
// returns the original amount if a previous attempt used this recipient key.
func (s *Service) saveCreditExpiryAmount(ctx context.Context, notificationID, userID string, remaining int64) (int64, error) {
	var amount int64
	err := s.db.Pool.QueryRow(ctx, `INSERT INTO billing_notification_expiry_amounts AS saved (notification_id, user_id, amount_usd_micros)
		VALUES ($1, $2, $3) ON CONFLICT (notification_id, user_id)
		DO UPDATE SET amount_usd_micros = saved.amount_usd_micros RETURNING amount_usd_micros`,
		notificationID, userID, remaining).Scan(&amount)
	if err != nil {
		return 0, fmt.Errorf("save credit expiry amount: %w", err)
	}
	return amount, nil
}

func creditExpiryLines(expires, amount string) []string {
	if t, err := time.Parse(time.RFC3339Nano, expires); err == nil {
		expires = t.UTC().Format("January 2, 2006 15:04 UTC")
	}
	return []string{
		fmt.Sprintf("Expiring balance: %s on %s.", amount, expires),
		"Unused credit is removed from your balance when it expires.",
	}
}

// QueueExpiryNotices queues the email for grants that expire within 7 days
// and still have credit.
func (s *Service) QueueExpiryNotices(ctx context.Context) error {
	now := s.timestamp()
	rows, err := s.db.Pool.Query(ctx, `SELECT credit_grant_id::text, billing_account_id::text FROM credit_grants
		WHERE remaining_usd_micros > 0 AND expiry_notice_time IS NULL AND expire_time > $1 AND expire_time <= $2
		ORDER BY expire_time LIMIT 100`, now, now.Add(ExpiryNoticeLead))
	if err != nil {
		return err
	}
	type ref struct{ GrantID, AccountID string }
	refs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ref])
	if err != nil {
		return err
	}
	for _, r := range refs {
		err := s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
			acct, err := lockAccount(ctx, tx, r.AccountID)
			if err != nil {
				return err
			}
			var remaining int64
			var expire time.Time
			var noticed *time.Time
			if err := tx.QueryRow(ctx, `SELECT remaining_usd_micros, expire_time, expiry_notice_time FROM credit_grants
				WHERE credit_grant_id = $1 FOR UPDATE`, r.GrantID).Scan(&remaining, &expire, &noticed); err != nil {
				return err
			}
			if noticed != nil {
				return nil
			}
			// The lock waits above can cross the expiry. Read a fresh time
			// under the locks. Leave an expired grant unmarked and queue no
			// notice. ExpireGrants removes the expired credit.
			fresh := s.timestamp()
			if !expire.After(fresh) {
				return nil
			}
			// Credit consumed while the job waited for the locks leaves the
			// grant unmarked, so credit that a chargeback reversal restores
			// before the expiry still gets its reminder.
			if remaining <= 0 {
				return nil
			}
			// A deleted account never gets credit back: mark the grant and
			// queue no notice.
			if _, err := tx.Exec(ctx, `UPDATE credit_grants SET expiry_notice_time = $2 WHERE credit_grant_id = $1`,
				r.GrantID, fresh); err != nil {
				return err
			}
			if acct.Deleted {
				return nil
			}
			return s.enqueue(ctx, tx, observations, acct.ID, NotifyCreditExpiry, creditExpiryNotificationPrefix+r.GrantID, map[string]string{
				notifyDetailAmount:     fmt.Sprint(remaining),
				notifyDetailExpireTime: expire.UTC().Format(time.RFC3339Nano),
			}, fresh)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// ExpireGrants removes the credit of expired grants with EXPIRY entries.
func (s *Service) ExpireGrants(ctx context.Context) error {
	candidateCutoff := s.timestamp()
	rows, err := s.db.Pool.Query(ctx, `SELECT DISTINCT billing_account_id::text FROM credit_grants
		WHERE remaining_usd_micros > 0 AND expire_time <= $1 LIMIT 100`, candidateCutoff)
	if err != nil {
		return err
	}
	accounts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, accountID := range accounts {
		err := s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
			acct, err := lockAccount(ctx, tx, accountID)
			if err != nil {
				return err
			}
			now := s.timestamp()
			before := acct.Balance
			if err := s.expireDue(ctx, tx, observations, acct, now); err != nil {
				return err
			}
			if _, err := s.afterDecrease(ctx, tx, observations, acct, before, now, false); err != nil {
				return err
			}
			return s.syncStatuses(ctx, tx, observations, acct.ID, now)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
