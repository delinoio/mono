// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// TestListLinkedOrganizationsDeniesMemberRemovedAfterEarlyCheck holds the
// organization links table so that ListLinkedOrganizations stops in its status
// refresh, after its early membership check. The caller is removed while it
// waits. The page read must decide membership again in its own snapshot, so
// the removed member gets not_found and no page of the account.
func TestListLinkedOrganizationsDeniesMemberRemovedAfterEarlyCheck(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	orgID := newOrg(t)
	link(t, env, f.AccountID, orgID, f.Owner.ID, "Only")

	client := env.BillingUsage(f.Viewer.ID)
	var page *connect.Response[accountsv1.ListLinkedOrganizationsResponse]
	err := raceLockWait(t, env, "organization links table lock", func(tx pgx.Tx) {
		execTx(t, tx, `LOCK TABLE organization_links IN ACCESS EXCLUSIVE MODE`)
	}, func(tx pgx.Tx) {
		execTx(t, tx, `DELETE FROM billing_account_members WHERE billing_account_id = $1 AND user_id = $2`, f.AccountID, f.Viewer.ID)
	}, func(ctx context.Context) error {
		var err error
		page, err = client.ListLinkedOrganizations(ctx, connect.NewRequest(&accountsv1.ListLinkedOrganizationsRequest{BillingAccountId: f.AccountID}))
		return err
	})
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("ListLinkedOrganizations of a member removed during the request = %v (page %v), want not_found", err, page)
	}

	// The remaining members still read the whole page.
	resp, err := env.BillingUsage(f.Owner.ID).ListLinkedOrganizations(ctx(), connect.NewRequest(&accountsv1.ListLinkedOrganizationsRequest{BillingAccountId: f.AccountID}))
	if err != nil || len(resp.Msg.GetLinkedOrganizations()) != 1 || resp.Msg.GetLinkedOrganizations()[0].GetOrganizationId() != orgID {
		t.Fatalf("owner page = %v, error = %v, want the one linked organization", resp, err)
	}
}

// TestListLinkedOrganizationsDeniesDeletedAccountAfterEarlyCheck is the same
// race with the deletion of the billing account instead of the removal of the
// caller.
func TestListLinkedOrganizationsDeniesDeletedAccountAfterEarlyCheck(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	link(t, env, f.AccountID, newOrg(t), f.Owner.ID, "Only")

	client := env.BillingUsage(f.Owner.ID)
	var page *connect.Response[accountsv1.ListLinkedOrganizationsResponse]
	err := raceLockWait(t, env, "organization links table lock", func(tx pgx.Tx) {
		execTx(t, tx, `LOCK TABLE organization_links IN ACCESS EXCLUSIVE MODE`)
	}, func(tx pgx.Tx) {
		execTx(t, tx, `UPDATE billing_accounts SET delete_time = now(), update_time = now() WHERE billing_account_id = $1`, f.AccountID)
	}, func(ctx context.Context) error {
		var err error
		page, err = client.ListLinkedOrganizations(ctx, connect.NewRequest(&accountsv1.ListLinkedOrganizationsRequest{BillingAccountId: f.AccountID}))
		return err
	})
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("ListLinkedOrganizations of an account deleted during the request = %v (page %v), want not_found", err, page)
	}
}

// TestLinkedOrganizationsReadsCheckAndPageFromOneSnapshot changes a link
// through another connection after the access check of the snapshot and before
// its page statement. The page must show the state of the check, not the
// committed change. The renamed organization keeps its status sequence and
// stays linked, so the status refresh comparison does not force a reread.
func TestLinkedOrganizationsReadsCheckAndPageFromOneSnapshot(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	link(t, env, f.AccountID, newOrg(t), f.Owner.ID, "Before")

	var checks int
	statuses, err := env.Billing.LinkedOrganizations(ctx(), f.AccountID, time.Time{}, "00000000-0000-0000-0000-000000000000", false, 10,
		func(ctx context.Context, tx pgx.Tx) error {
			checks++
			var members int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM billing_account_members WHERE billing_account_id = $1`, f.AccountID).Scan(&members); err != nil {
				return err
			}
			// This commit lands after the snapshot of tx has started.
			_, err := env.DB.Pool.Exec(ctx, `UPDATE organization_links SET organization_name = 'After' WHERE billing_account_id = $1`, f.AccountID)
			return err
		})
	if err != nil {
		t.Fatal(err)
	}
	if checks != 1 {
		t.Fatalf("the check ran %d times, want once (a reread would run it again)", checks)
	}
	if len(statuses) != 1 || statuses[0].OrganizationName != "Before" {
		t.Fatalf("page = %+v, want the one link with the name %q from the snapshot of the check", statuses, "Before")
	}
}
