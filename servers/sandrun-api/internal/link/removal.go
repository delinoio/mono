// SPDX-License-Identifier: FSL-1.1-ALv2

package link

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

const removalDBTimeout = 10 * time.Second

// RemovalOptions configures the link removal lease.
type RemovalOptions struct {
	// ReclaimLegacy permits takeover of marks written before link removal
	// leases existed. Enable it after all such servers and requests drain.
	ReclaimLegacy bool
	// LeaseDuration overrides the production duration in tests.
	LeaseDuration time.Duration
}

// RemovalClaim identifies one teardown attempt. A claim without a link
// records that there was no link to clean up.
type RemovalClaim struct {
	orgID  string
	linkID string
	token  string
}

func (c RemovalClaim) HasLink() bool { return c.linkID != "" }

// ClaimRemoval stops dispatch before an unlink attempt starts cleanup.
// A supplied expected ID must match the link when the claim takes the row lock.
func (l *Links) ClaimRemoval(ctx context.Context, orgID string, expectedID *string) (RemovalClaim, error) {
	return l.claimRemoval(ctx, orgID, api.NewID(), expectedID, nil)
}

// claimRemovalAs is ClaimRemoval for the unlink RPC of caller c. The claim
// starts cleanup that cannot be undone, so it commits only with a membership
// that the same transaction rechecked under a lock.
func (l *Links) claimRemovalAs(ctx context.Context, c api.Caller, expectedID *string) (RemovalClaim, error) {
	return l.claimRemoval(ctx, c.OrganizationID, api.NewID(), expectedID, func(ctx context.Context, tx pgx.Tx) error {
		if err := api.LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		return l.svc.RecheckMembershipLocked(ctx, tx, c, authz.ActionManageIntegrations)
	})
}

// ClaimOrganizationRemoval uses the authorized organization deletion ID as
// the link lease token. The claim runs on the session that owns the intent.
func (l *Links) ClaimOrganizationRemoval(ctx context.Context, d api.OrganizationDeletion) (RemovalClaim, error) {
	return l.claimRemoval(ctx, d.OrganizationID, d.AttemptID, nil, nil)
}

// claimRemoval claims the link of orgID. A nil authorize runs the claim on the
// session of the organization deletion or the pool. Otherwise authorize and
// the claim run in one transaction.
func (l *Links) claimRemoval(ctx context.Context, orgID, token string, expectedID *string, authorize func(context.Context, pgx.Tx) error) (RemovalClaim, error) {
	if err := ctx.Err(); err != nil {
		return RemovalClaim{}, err
	}
	// Wait for the short database step even after request cancellation. The
	// caller needs the result so it can release a claim that committed.
	claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removalDBTimeout)
	defer cancel()

	claim := RemovalClaim{orgID: orgID, token: token}
	var wasRemoving, legacy bool
	claimRow := func(q db.Querier) error {
		// Lock before evaluating expiry so a waiter uses the current claim and
		// database time. Keep removing set through the entire takeover.
		return q.QueryRow(claimCtx, `WITH locked AS MATERIALIZED (
		SELECT ownsand_link_id, removing, removal_token, removal_expires_at,
			($5::uuid IS NULL OR ownsand_link_id = $5) AS matches
		FROM ownsand_links WHERE organization_id = $1 FOR UPDATE
	), claimed AS (
		UPDATE ownsand_links AS link SET removing = true, removal_token = $2,
			removal_expires_at = clock_timestamp() + $3::interval, organization_deletion_attempt_id = NULL
		FROM locked
		WHERE link.ownsand_link_id = locked.ownsand_link_id AND locked.matches
			AND (NOT locked.removing OR locked.removal_expires_at <= clock_timestamp()
				OR ($4 AND locked.removal_token IS NULL))
		RETURNING link.ownsand_link_id
	)
	SELECT COALESCE((SELECT ownsand_link_id::text FROM claimed), ''), removing, removal_token IS NULL
	FROM locked WHERE matches`,
			orgID, token, l.removalInterval(), l.removal.ReclaimLegacy, expectedID).Scan(&claim.linkID, &wasRemoving, &legacy)
	}
	var err, denied error
	if authorize == nil {
		err = claimRow(api.OrganizationDeletionQuerier(ctx, l.svc.DB.Pool))
	} else {
		err = l.svc.DB.InTx(claimCtx, func(tx pgx.Tx) error {
			if denied = authorize(claimCtx, tx); denied != nil {
				return denied
			}
			return claimRow(tx)
		})
	}
	if denied != nil {
		// Nothing was claimed.
		return RemovalClaim{}, denied
	}
	if errors.Is(err, pgx.ErrNoRows) {
		if expectedID != nil {
			return RemovalClaim{}, api.ErrPrecondition("the OwnSand link changed; refresh and try again")
		}
		return claim, nil
	}
	if err != nil {
		// The database can commit the claim even if its reply is lost.
		l.releaseRemoval(ctx, claim.orgID, claim.token)
		return RemovalClaim{}, err
	}
	if !claim.HasLink() {
		return RemovalClaim{}, api.ErrPrecondition("the OwnSand link is being removed")
	}
	if wasRemoving {
		l.svc.Logger.InfoContext(ctx, "ownsand_link_removal_taken_over", slog.String("organization_id", orgID), slog.Bool("legacy", legacy))
	}
	return claim, nil
}

func (l *Links) removalInterval() pgtype.Interval {
	return pgtype.Interval{Microseconds: l.removal.LeaseDuration.Microseconds(), Valid: true}
}

// WatchRemoval renews the claim until the caller stops watching. A failed
// renewal cancels preparation. At step boundaries the guard also checks the
// database, so preparation cannot continue during the gap before renewal.
// The stop function returns any cancellation cause that preceded the stop.
// Finalization must check that result after verifying the claim under lock.
func (l *Links) WatchRemoval(ctx context.Context, claim RemovalClaim) (context.Context, func() error) {
	if !claim.HasLink() {
		return ctx, func() error { return context.Cause(ctx) }
	}
	ctx, cancel := context.WithCancelCause(ctx)
	renewEvery := l.removal.LeaseDuration / 3
	renewCtx, stopRenewing := context.WithCancel(ctx)
	var mu sync.Mutex
	fail := func(err error) {
		mu.Lock()
		active := renewCtx.Err() == nil
		if active {
			cancel(err)
		}
		mu.Unlock()
		if active {
			l.svc.Logger.WarnContext(ctx, "ownsand_link_removal_claim_lost",
				slog.String("organization_id", claim.orgID), slog.Any("error", err))
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(renewEvery)
		defer ticker.Stop()
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-ticker.C:
				step, finish := context.WithTimeout(renewCtx, min(renewEvery, removalDBTimeout))
				err := l.renewRemoval(step, claim)
				finish()
				if err != nil {
					fail(err)
					return
				}
			}
		}
	}()

	watchCtx := ctx
	guarded := api.WithTeardownCheck(ctx, func(ctx context.Context) error {
		// Check the watcher context first. Detached cleanup contexts
		// (context.WithoutCancel) keep the guard but lose the cancellation
		// cause, so a recorded renewal failure is visible only here.
		if err := context.Cause(watchCtx); err != nil {
			return err
		}
		if err := context.Cause(ctx); err != nil {
			return err
		}
		step, finish := context.WithTimeout(ctx, min(renewEvery, removalDBTimeout))
		defer finish()
		var owned int
		err := l.svc.DB.Pool.QueryRow(step, `SELECT 1 FROM ownsand_links
			WHERE ownsand_link_id = $1 AND removal_token = $2 AND removal_expires_at > clock_timestamp()`,
			claim.linkID, claim.token).Scan(&owned)
		if errors.Is(err, pgx.ErrNoRows) {
			err = lostRemoval()
		}
		if err != nil {
			fail(err)
		}
		return err
	})
	stop := sync.OnceValue(func() error {
		// A failure and the handoff compete under the same mutex. Cancel
		// renewal before waiting because it can be blocked on our link lock.
		mu.Lock()
		err := context.Cause(ctx)
		stopRenewing()
		cancel(nil)
		mu.Unlock()
		<-done
		return err
	})
	return guarded, stop
}

func (l *Links) renewRemoval(ctx context.Context, claim RemovalClaim) error {
	tag, err := l.svc.DB.Pool.Exec(ctx, `WITH locked AS MATERIALIZED (
		SELECT removal_expires_at FROM ownsand_links WHERE ownsand_link_id = $1 AND removal_token = $2 FOR UPDATE
	)
	UPDATE ownsand_links SET removal_expires_at = clock_timestamp() + $3::interval
	FROM locked WHERE ownsand_link_id = $1 AND locked.removal_expires_at > clock_timestamp()`,
		claim.linkID, claim.token, l.removalInterval())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return lostRemoval()
	}
	return nil
}

func lostRemoval() error {
	return api.ErrPrecondition("the OwnSand link removal claim changed or expired; try again")
}

// CheckRemoval locks the link during finalization. The caller already holds
// the organization row lock. An expired claim cannot finalize, and another
// attempt cannot take over after this transaction verifies the claim.
func (l *Links) CheckRemoval(ctx context.Context, tx pgx.Tx, claim RemovalClaim) error {
	var linkID string
	err := tx.QueryRow(ctx, `SELECT ownsand_link_id::text FROM ownsand_links
		WHERE organization_id = $1 FOR UPDATE`, claim.orgID).Scan(&linkID)
	if errors.Is(err, pgx.ErrNoRows) && !claim.HasLink() {
		return nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if linkID == "" || linkID != claim.linkID {
		// A claim that covered a link lost it when the link is gone or replaced.
		// A claim made without a link only sees a link that appeared later,
		// which is not a claim loss.
		if claim.HasLink() {
			l.svc.Logger.WarnContext(ctx, "ownsand_link_removal_claim_lost", slog.String("organization_id", claim.orgID))
		}
		return api.ErrPrecondition("the OwnSand link changed in the meantime; try again")
	}
	var owned bool
	err = tx.QueryRow(ctx, `SELECT COALESCE(removal_token = $2 AND removal_expires_at > clock_timestamp(), false)
		FROM ownsand_links WHERE ownsand_link_id = $1`, claim.linkID, claim.token).Scan(&owned)
	if err != nil {
		return err
	}
	if !owned {
		l.svc.Logger.WarnContext(ctx, "ownsand_link_removal_claim_lost", slog.String("organization_id", claim.orgID))
		return lostRemoval()
	}
	return nil
}

// ReleaseRemoval clears only the caller's unexpired claim. An expired claim
// stays marked so a later attempt can take over without admitting dispatch.
func (l *Links) ReleaseRemoval(ctx context.Context, claim RemovalClaim) {
	if !claim.HasLink() {
		return
	}
	l.releaseRemoval(ctx, claim.orgID, claim.token)
}

func (l *Links) releaseRemoval(ctx context.Context, orgID, token string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removalDBTimeout)
	defer cancel()
	// Lock by organization before checking the token. A token predicate on
	// the locking read could miss a claim that has yet to commit.
	if _, err := l.svc.DB.Pool.Exec(ctx, `WITH locked AS MATERIALIZED (
		SELECT removal_token, removal_expires_at FROM ownsand_links WHERE organization_id = $1 FOR UPDATE
	)
	UPDATE ownsand_links SET removing = false, removal_token = NULL, removal_expires_at = NULL
	FROM locked WHERE organization_id = $1
		AND locked.removal_token = $2 AND locked.removal_expires_at > clock_timestamp()`,
		orgID, token); err != nil {
		l.svc.Logger.WarnContext(ctx, "ownsand_link_removal_unmark_failed",
			slog.String("organization_id", orgID), slog.Any("error", err))
	}
}
