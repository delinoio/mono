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
)

// reconcilePendingSubscriptionCancellations finds checkouts bound by a writer
// that did not consume the early cancellation. The original event has already
// been acknowledged, so repair does not depend on redelivery.
func (s *Service) reconcilePendingSubscriptionCancellations(ctx context.Context) error {
	var firstErr error
	cursor := ""
	for {
		rows, err := s.db.Pool.Query(ctx, `SELECT p.paddle_subscription_id
			FROM pending_subscription_cancellations p
			JOIN paddle_subscriptions m ON m.paddle_subscription_id = p.paddle_subscription_id
			JOIN subscriptions sub ON sub.billing_account_id = m.billing_account_id
				AND sub.paddle_subscription_id = p.paddle_subscription_id
			WHERE p.paddle_subscription_id > $1
			ORDER BY p.paddle_subscription_id LIMIT $2`, cursor, subscriptionCancellationBatch)
		if err != nil {
			return errors.Join(firstErr, err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return errors.Join(firstErr, err)
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := s.reconcileBoundSubscriptionCancellation(ctx, id); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("reconcile pending cancellation of subscription %s: %w", id, err)
			}
		}
		if len(ids) < subscriptionCancellationBatch {
			return firstErr
		}
		cursor = ids[len(ids)-1]
	}
}

func (s *Service) reconcileBoundSubscriptionCancellation(ctx context.Context, paddleID string) error {
	ctx, cancel := context.WithTimeout(ctx, subscriptionCancellationTimeout)
	defer cancel()
	return s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
		if err := lockPaddleSubscription(ctx, tx, paddleID); err != nil {
			return err
		}
		accountID, _, err := resolveAccount(ctx, tx, "", paddleID, "", nil)
		if err != nil || accountID == "" {
			return err
		}
		if _, err := lockAccount(ctx, tx, accountID); err != nil {
			return err
		}
		sub, err := LoadSubscription(ctx, tx, accountID, true)
		if err != nil || sub.PaddleSubscriptionID != paddleID {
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
				slog.String("billing_account_id", accountID), slog.String("paddle_subscription_id", paddleID))
		})
		return s.syncStatuses(ctx, tx, observations, accountID, now)
	})
}
