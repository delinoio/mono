// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"log/slog"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// runDirectoryApprovals leaves room for retries before an approval expires.
// It runs independently of both the incremental poll and the serial presence
// checks, which can take longer than StaleAfter to reach a particular link.
func (s *Statuses) runDirectoryApprovals(ctx context.Context) {
	tick := time.NewTicker(s.timing.Tick)
	defer tick.Stop()
	var next time.Time
	var lastEpoch uint64
	for ctx.Err() == nil {
		epoch, held := s.ownership()
		if now := s.now(); held && (epoch != lastEpoch || !now.Before(next)) {
			lastEpoch, next = epoch, now.Add(StaleAfter/3)
			if err := s.refreshDirectoryApprovals(ctx, epoch); err != nil && ctx.Err() == nil {
				s.logger.WarnContext(ctx, "billing_directory_approval_refresh_failed", slog.Any("error", err))
				next = s.now().Add(s.timing.Poll)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Statuses) refreshDirectoryApprovals(ctx context.Context, epoch uint64) error {
	if s.whileHeld != nil {
		var period *lease.Period
		if !s.whileHeld(func(p *lease.Period) { period = p }) {
			return nil
		}
		bounded, cancel := period.ContextUntilLoss(ctx)
		defer cancel()
		ctx = bounded
	}

	// Bound this traversal even if new changes keep arriving. Only the
	// incremental poll owns the persistent cursor and applies changes.
	var through int64
	if err := s.db.Pool.QueryRow(ctx, `SELECT COALESCE(MAX(status_sequence), 0)
		FROM organization_billing JOIN directory_organizations USING (organization_id)
		WHERE phase = $1 AND billing_account_id IS NOT NULL`, int16(PhaseAllowed)).Scan(&through); err != nil {
		return err
	}
	for after := int64(0); after < through; {
		if current, held := s.ownership(); !held || current != epoch {
			return nil
		}
		observed := s.now()
		pageCtx, cancel := context.WithTimeout(ctx, linkPresenceTimeout)
		page, err := s.statusPage(pageCtx, after)
		cancel()
		if err != nil {
			return err
		}
		if current, held := s.ownership(); !held || current != epoch {
			return nil
		}
		if err := s.confirmDirectoryApprovals(ctx, page.GetStatuses(), observed); err != nil {
			return err
		}
		if len(page.GetStatuses()) < StatusPageSize {
			break
		}
		after = page.GetNextSequence()
	}
	return nil
}

// confirmDirectoryApprovals only renews unchanged approvals. Match the link
// and its sequence in the write so a concurrent unlink, replacement or block
// wins. Omitted links receive no confirmation.
func (s *Statuses) confirmDirectoryApprovals(ctx context.Context, statuses []*accountsv1.OrganizationBillingStatus, observed time.Time) error {
	var orgs, accounts []string
	var sequences []int64
	for _, r := range statuses {
		org, ok := remoteOrganization(r)
		if !ok || r.GetStatus() != accountsv1.BillingStatus_BILLING_STATUS_ALLOWED || !uuidv7.Valid(r.GetBillingAccountId()) || r.GetSequence() <= 0 {
			continue
		}
		orgs = append(orgs, org)
		accounts = append(accounts, r.GetBillingAccountId())
		sequences = append(sequences, r.GetSequence())
	}
	if len(orgs) == 0 {
		return nil
	}
	_, err := s.db.Pool.Exec(ctx, `UPDATE organization_billing b SET status_sync_time = $1
		FROM unnest($2::text[], $3::text[], $4::bigint[]) AS live(org, account, seq)
		JOIN directory_organizations d ON d.organization_id = live.org::uuid
		WHERE b.organization_id = d.organization_id AND b.billing_account_id = live.account::uuid
			AND b.status_sequence = live.seq AND b.phase = $5
			AND (b.status_sync_time IS NULL OR b.status_sync_time < $1)`,
		observed, orgs, accounts, sequences, int16(PhaseAllowed))
	return err
}
