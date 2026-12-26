// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	subscriptionCancellationBatch   = 100
	subscriptionCancellationTimeout = 5 * time.Second
	// subscriptionCancellationBudget bounds the time that one worker pass
	// lists candidates and starts new cancellation attempts. A started attempt
	// can end after the budget, by at most subscriptionCancellationTimeout.
	// The budget leaves most of workerRunTimeout to the later tasks of the
	// pass.
	subscriptionCancellationBudget = 20 * time.Second
	// subscriptionCancellationPassShare caps the budget of a pass whose
	// context has a deadline at this part of the time that remains.
	subscriptionCancellationPassShare = 4
)

// reconcilePendingSubscriptionCancellations finds checkouts bound by a writer
// that did not consume the early cancellation. The original event has already
// been acknowledged, so repair does not depend on redelivery.
//
// A pass starts candidate-list queries and new attempts only while its budget
// lasts, and each query ends with the budget, so a slow scan or a prefix of
// candidates that are slow to lock cannot use the whole pass of the worker.
// The service keeps the ID of the last attempted candidate. The next pass
// continues after it and wraps to the start of the table, so every pass tries
// each candidate at most once, later candidates get their turn, and an
// earlier candidate that failed stays stored and is tried again after the wrap.
func (s *Service) reconcilePendingSubscriptionCancellations(ctx context.Context) error {
	select {
	case s.subscriptionCancellationRun <- struct{}{}:
		defer func() { <-s.subscriptionCancellationRun }()
	case <-ctx.Done():
		return ctx.Err()
	}
	budget := s.subscriptionCancellationBudget
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/subscriptionCancellationPassShare)
	}
	started := s.elapsed()
	startCursor := s.subscriptionCancellationCursor

	var firstErr error
	attempted, failed := 0, 0
	budgetSpent := func(spent time.Duration) error {
		s.logger.WarnContext(ctx, "billing_subscription_cancellation_budget_spent",
			slog.Int64("elapsed_ms", spent.Milliseconds()), slog.Int64("budget_ms", budget.Milliseconds()),
			slog.Int("attempted", attempted), slog.Int("failed", failed))
		return cancellationPassError(firstErr, failed, nil)
	}
	// The first scan continues after the cursor; the second wraps to the
	// candidates up to the cursor, which the previous pass tried first.
	for _, wrap := range []bool{false, true} {
		if wrap && startCursor == nil {
			break
		}
		after := ""
		if !wrap && startCursor != nil {
			after = *startCursor
		}
		for {
			if err := ctx.Err(); err != nil {
				return cancellationPassError(firstErr, failed, err)
			}
			spent := s.elapsed().Sub(started)
			if spent >= budget {
				return budgetSpent(spent)
			}
			// The query gets the rest of the budget for the connection, the
			// statement and the rows.
			scanCtx, cancel := context.WithTimeoutCause(ctx, budget-spent, errSubscriptionCancellationBudgetSpent)
			ids, err := s.pendingSubscriptionCancellations(scanCtx, after, wrap, startCursor)
			scanCause := context.Cause(scanCtx)
			cancel()
			if err != nil {
				if ctx.Err() == nil && scanCause == errSubscriptionCancellationBudgetSpent &&
					errors.Is(err, context.DeadlineExceeded) {
					return budgetSpent(s.elapsed().Sub(started))
				}
				return cancellationPassError(firstErr, failed, err)
			}
			for _, id := range ids {
				if err := ctx.Err(); err != nil {
					return cancellationPassError(firstErr, failed, err)
				}
				if spent := s.elapsed().Sub(started); spent >= budget {
					return budgetSpent(spent)
				}
				attempted++
				err := s.reconcileBoundSubscriptionCancellation(ctx, id)
				if ctxErr := ctx.Err(); ctxErr != nil {
					// The worker stopped this attempt, so it did not
					// reach a result: the next pass starts at this row.
					return cancellationPassError(firstErr, failed, ctxErr)
				}
				cursor := id
				s.subscriptionCancellationCursor = &cursor
				if err != nil {
					failed++
					if firstErr == nil {
						firstErr = fmt.Errorf("reconcile pending cancellation of subscription %s: %w", id, err)
					}
				}
			}
			if len(ids) < subscriptionCancellationBatch {
				break
			}
			after = ids[len(ids)-1]
		}
	}
	return cancellationPassError(firstErr, failed, nil)
}

var errSubscriptionCancellationBudgetSpent = errors.New("subscription cancellation budget spent")

// subscriptionCancellationFailures reports the failed candidates of a pass.
// The worker reads the type to log them also when the error matches a context
// error: cause can be the worker stop, and first can be the timeout of one
// attempt.
type subscriptionCancellationFailures struct {
	failed int
	first  error
	// cause is the error that ended the pass early, or nil.
	cause error
}

func (e *subscriptionCancellationFailures) Error() string {
	msg := fmt.Sprintf("%d pending subscription cancellations failed: %v", e.failed, e.first)
	if e.cause != nil {
		msg += fmt.Sprintf("; the pass ended early: %v", e.cause)
	}
	return msg
}

func (e *subscriptionCancellationFailures) Unwrap() []error { return []error{e.first, e.cause} }

// cancellationPassError returns the result of a pass: cause alone when no
// attempt failed.
func cancellationPassError(firstErr error, failed int, cause error) error {
	if firstErr == nil {
		return cause
	}
	return &subscriptionCancellationFailures{failed: failed, first: firstErr, cause: cause}
}

// pendingSubscriptionCancellations returns the next candidates in ID order
// after the given ID. A wrapped scan stops at the cursor of the pass, which
// the unwrapped scan has passed already.
func (s *Service) pendingSubscriptionCancellations(ctx context.Context, after string, wrap bool, cursor *string) ([]string, error) {
	query := `SELECT p.paddle_subscription_id
		FROM pending_subscription_cancellations p
		JOIN paddle_subscriptions m ON m.paddle_subscription_id = p.paddle_subscription_id
		JOIN subscriptions sub ON sub.billing_account_id = m.billing_account_id
			AND sub.paddle_subscription_id = p.paddle_subscription_id
		WHERE p.paddle_subscription_id > $1`
	args := []any{after}
	if wrap {
		query += " AND p.paddle_subscription_id <= $2"
		args = append(args, *cursor)
	}
	rows, err := s.db.Pool.Query(ctx, query+fmt.Sprintf(" ORDER BY p.paddle_subscription_id LIMIT %d", subscriptionCancellationBatch), args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *Service) reconcileBoundSubscriptionCancellation(ctx context.Context, providerID string) error {
	ctx, cancel := context.WithTimeout(ctx, s.subscriptionCancellationTimeout)
	defer cancel()
	return s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
		if err := lockProviderSubscription(ctx, tx, providerID); err != nil {
			return err
		}
		accountID, _, err := resolveAccount(ctx, tx, "", providerID, "", nil)
		if err != nil || accountID == "" {
			return err
		}
		if _, err := lockAccount(ctx, tx, accountID); err != nil {
			return err
		}
		sub, err := LoadSubscription(ctx, tx, accountID, true)
		if err != nil || sub.ProviderSubscriptionID != providerID {
			return err
		}
		applied, err := reconcileCheckoutCancellation(ctx, tx, &sub)
		if err != nil || !applied {
			return err
		}
		now := s.timestamp()
		if err := saveSubscription(ctx, tx, accountID, sub, "", now); err != nil {
			return err
		}
		observations.pending = append(observations.pending, func() {
			s.logger.InfoContext(ctx, "billing_pending_subscription_cancellation_reconciled",
				slog.String("billing_account_id", accountID), slog.String("provider_subscription_id", providerID))
		})
		return s.syncStatuses(ctx, tx, observations, accountID, now)
	})
}
