// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

var errBillingLeaseEnded = errors.New("the billing enforcement lease period ended")

func (s *Service) checkBillingPeriod(ctx context.Context, period *lease.Period) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if period != nil {
		var current bool
		s.Lease.WhileHeld(func(held *lease.Period) { current = held == period })
		if !current {
			return errBillingLeaseEnded
		}
	}
	return nil
}

type billingWriteConn interface {
	db.Querier
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

// withBillingWrite locks the sandbox before sharing the lease row, so a busy
// sandbox cannot delay release or takeover. The write checks the returned
// expiry against the database clock. A manual pass uses the original connection
// and has no lease deadline.
//
// The transaction runs at READ COMMITTED whatever the session default is. The
// write reads the billing phase after it waited for the sandbox row lock, and
// each of its statements must see a billing change that committed during that
// wait. Under a REPEATABLE READ session default the snapshot starts before the
// wait, so a suspension that committed meanwhile stays invisible and the write
// records a resume that billing no longer allows.
func (s *Service) withBillingWrite(ctx context.Context, conn billingWriteConn, period *lease.Period, sandboxID string, write func(db.Querier, *time.Time) error) error {
	if err := s.checkBillingPeriod(ctx, period); err != nil {
		return err
	}
	if period == nil {
		return write(conn, nil)
	}
	return pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var locked int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM sandboxes WHERE sandbox_id = $1 FOR NO KEY UPDATE`, sandboxID).Scan(&locked); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errBillingStale
			}
			return err
		}
		expiry, err := period.LockRow(ctx, tx)
		if err != nil {
			return err
		}
		if expiry.IsZero() {
			return errBillingLeaseEnded
		}
		if err := write(tx, &expiry); err != nil {
			return err
		}
		return s.checkBillingPeriod(ctx, period)
	})
}

// sendBillingCommand checks the period after waiting for queue space. See
// sendPeriodCommand for the publication rules.
func (s *Service) sendBillingCommand(ctx context.Context, conn *hub.Conn, period *lease.Period, info commandInfo, cmd *ownsandv1.AgentCommand) (string, error) {
	if period == nil {
		return s.sendCommand(ctx, conn, info, cmd)
	}
	if err := s.checkBillingPeriod(ctx, period); err != nil {
		return "", err
	}
	return s.sendPeriodCommand(ctx, conn, period, info, cmd, errBillingLeaseEnded)
}

// sendPeriodCommand queues a command only while period is the current
// ownership period and its confirmed expiry has not passed, and returns
// errEnded otherwise. The ownership lock orders publication against lease loss
// and is held only for the nonblocking publish. WhileHeld checks the confirmed
// expiry before the publish waits for the hub lock, and that wait can cross the
// expiry while the ownership lock delays the loss transition. The guard
// therefore checks the period and its confirmed expiry again under the hub
// lock, immediately before the envelope is queued. It does not take the
// ownership lock again. The check also covers the wait for queue space and any
// work that the caller did before it, which the period context alone does not
// bound: the context ends only when the loss callback runs, and that can be
// after the confirmed expiry.
func (s *Service) sendPeriodCommand(ctx context.Context, conn *hub.Conn, period *lease.Period, info commandInfo, cmd *ownsandv1.AgentCommand, errEnded error) (string, error) {
	return s.sendAgentCommand(ctx, conn, info, cmd, func(ctx context.Context, env *ownsandv1.AgentEnvelope) error {
		return s.Hub.SendWithGuardedAdmission(ctx, conn, env, func(publish func(guard func() error) error) error {
			err := errEnded
			s.Lease.WhileHeld(func(held *lease.Period) {
				if held == period {
					err = publish(func() error {
						if !period.StillHeld() {
							return errEnded
						}
						return nil
					})
				}
			})
			return err
		})
	})
}
