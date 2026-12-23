// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

// TestHigherSequenceKeepsNewestSyncTime checks that a status with a higher
// sequence updates the cached status of the same link without moving its
// sync time backward, so a newer confirmation keeps the status fresh. A
// different link starts from a cleared sync time, so it takes the time of its
// own confirmation.
func TestHigherSequenceKeepsNewestSyncTime(t *testing.T) {
	t.Parallel()
	confirmed := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	earlier := confirmed.Add(-2 * time.Hour)
	later := confirmed.Add(2 * time.Hour)
	blockStart := earlier.Add(-time.Hour)
	const cachedSequence, newSequence int64 = 5, 6

	report := func(account string, status accountsv1.BillingStatus, sequence int64) *accountsv1.OrganizationBillingStatus {
		r := &accountsv1.OrganizationBillingStatus{
			Service: billing.ServiceID, OrganizationId: org1, BillingAccountId: account, Status: status, Sequence: sequence,
		}
		if status != remoteAllowed {
			r.BlockedSince = timestamppb.New(blockStart)
		}
		return r
	}

	for _, tc := range []struct {
		name     string
		observed time.Time
		wantSync time.Time
	}{
		{"older observation keeps the newer confirmation", earlier, confirmed},
		{"equal observation keeps the confirmation", confirmed, confirmed},
		{"later observation advances the confirmation", later, later},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			d, err := db.Open(ctx, dbtest.NewURL(t))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(d.Close)
			if _, err := d.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', $2)", org1, earlier); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Pool.Exec(ctx, `UPDATE organization_billing SET billing_account_id = $2, phase = $3, reason = $4,
				blocked_since = NULL, suspend_time = NULL, status_sync_time = $5, status_sequence = $6, update_time = $5
				WHERE organization_id = $1`, org1, accountA, int16(billing.PhaseAllowed), int16(billing.ReasonOf(billing.PhaseAllowed, true)), confirmed, cachedSequence); err != nil {
				t.Fatal(err)
			}
			var applied bool
			if err := d.InTx(ctx, func(tx pgx.Tx) error {
				var err error
				_, applied, err = billing.ApplyRemoteTx(ctx, tx, report(accountA, remoteBlocked, newSequence), billing.SourcePoll, tc.observed)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			st, ok, err := billing.LoadStatus(ctx, d.Pool, org1, false)
			if err != nil || !ok {
				t.Fatalf("load status: %v, %v", ok, err)
			}
			if !applied || st.Sequence != newSequence || st.Phase != billing.PhaseBlocked {
				t.Fatalf("status = %+v, applied %v: want the higher sequence applied as BLOCKED", st, applied)
			}
			if !equalTime(st.SyncTime, tc.wantSync) {
				t.Fatalf("sync time = %v, want %v", st.SyncTime, tc.wantSync)
			}
			if probe := tc.wantSync.Add(billing.StaleAfter); st.Stale(probe) || !st.Stale(probe.Add(time.Second)) {
				t.Fatalf("status must go stale %v after %v", billing.StaleAfter, tc.wantSync)
			}
		})
	}

	t.Run("a different link takes the time of its own confirmation", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		d, err := db.Open(ctx, dbtest.NewURL(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.Close)
		// The organization has no link, and its row carries the later sync
		// time of the earlier state.
		if err := d.InTx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', $2)", org1, earlier); err != nil {
				return err
			}
			if err := billing.InsertStatus(ctx, tx, org1, confirmed); err != nil {
				return err
			}
			// InsertStatus writes an unlinked status without a sync time, so
			// seed the later one directly: only then can the new link inherit it.
			_, err := tx.Exec(ctx, "UPDATE organization_billing SET status_sync_time = $2 WHERE organization_id = $1", org1, later)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if seeded, ok, err := billing.LoadStatus(ctx, d.Pool, org1, false); err != nil || !ok || seeded.BillingAccountID != "" || !equalTime(seeded.SyncTime, later) {
			t.Fatalf("seeded status = %+v, %v, %v; want an unlinked status with sync time %v", seeded, ok, err, later)
		}
		var linked billing.Status
		if err := d.InTx(ctx, func(tx pgx.Tx) error {
			var err error
			linked, _, err = billing.LinkTx(ctx, tx, org1, accountB, report(accountB, remoteBlocked, newSequence), earlier)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if linked.BillingAccountID != accountB || linked.Sequence != newSequence || !equalTime(linked.SyncTime, earlier) {
			t.Fatalf("linked status = %+v, want account %s, sequence %d, sync time %v", linked, accountB, newSequence, earlier)
		}
		st, ok, err := billing.LoadStatus(ctx, d.Pool, org1, false)
		if err != nil || !ok || !equalTime(st.SyncTime, earlier) {
			t.Fatalf("stored sync time = %+v, %v, %v; want %v", st.SyncTime, ok, err, earlier)
		}
		// A status of another link is ignored and leaves the sync time as is.
		var applied bool
		if err := d.InTx(ctx, func(tx pgx.Tx) error {
			var err error
			_, applied, err = billing.ApplyRemoteTx(ctx, tx, report(accountA, remoteAllowed, newSequence+1), billing.SourcePoll, later)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if st, _, _ = billing.LoadStatus(ctx, d.Pool, org1, false); applied || !equalTime(st.SyncTime, earlier) {
			t.Fatalf("status of another link: applied %v, sync time %v; want ignored, %v", applied, st.SyncTime, earlier)
		}
	})
}
