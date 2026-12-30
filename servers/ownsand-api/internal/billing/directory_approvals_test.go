// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

func (f *statusFixture) linkDirectory(t *testing.T, org string) billing.Status {
	t.Helper()
	f.addOrg(t, org)
	if _, err := f.db.Pool.Exec(t.Context(), "INSERT INTO directory_organizations (organization_id, subject) VALUES ($1, $2)", org, owner); err != nil {
		t.Fatal(err)
	}
	return f.link(t, org, accountA)
}

func TestDirectoryApprovalsOutlastSlowPresenceRotation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	start := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, start)
	f.linkDirectory(t, org1)
	f.linkDirectory(t, org2)
	// Keep one live approval beyond the first page of current links.
	for i := 0; i < billing.StatusPageSize-1; i++ {
		_, err := f.fake.Client().LinkOrganization(ctx, connect.NewRequest(&accountsv1.LinkOrganizationRequest{
			Service: billing.ServiceID, OrganizationId: fmt.Sprintf("0190f3a4-1111-7000-8000-%012x", i),
			BillingAccountId: accountA, UserId: owner, OrganizationName: "other",
		}))
		if err != nil {
			t.Fatal(err)
		}
	}
	const last = "0190f3a4-2222-7000-8000-000000000001"
	latest := f.linkDirectory(t, last)
	f.poll(t)
	if _, err := f.fake.Client().UnlinkOrganization(ctx, connect.NewRequest(&accountsv1.UnlinkOrganizationRequest{
		Service: billing.ServiceID, OrganizationId: org2,
	})); err != nil {
		t.Fatal(err)
	}

	// The incremental poll has no changes and the per-organization scan
	// cannot reach these rows before the original approval expires.
	f.clock.Advance(40 * time.Minute)
	worker := billing.NewStatuses(billing.StatusOptions{
		DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: f.fake.Client(), ManualLinkPresence: true,
	})
	run := startStatusRun(t, worker, nil)
	eventuallyContext(t, "confirmation of the last live directory approval", func(ctx context.Context) bool {
		return equalTime(f.loadContext(ctx, t, last).SyncTime, f.clock.Now())
	})
	if err := run.stop(statusWorkerTimeout); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(21 * time.Minute)
	for _, id := range []string{org1, last} {
		if st := f.load(t, id); st.Enforced(f.clock.Now()) != billing.PhaseAllowed {
			t.Errorf("live approval expired: %+v", st)
		}
	}
	if st := f.load(t, org2); !equalTime(st.SyncTime, start) || st.Enforced(f.clock.Now()) != billing.PhaseBlocked {
		t.Errorf("missing link received a confirmation: %+v", st)
	}
	if cursor, _ := f.pollCheckpoint(t); cursor != latest.Sequence {
		t.Errorf("incremental cursor = %d, want %d", cursor, latest.Sequence)
	}
	if n := f.fake.Calls(accountstest.MethodGetOrganizationBilling); n != 0 {
		t.Errorf("individual lookups = %d", n)
	}
}

func TestDirectoryApprovalsRejectUnconfirmedStatus(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	start := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, start)
	st := f.linkDirectory(t, org1)
	f.clock.Advance(billing.StaleAfter + time.Minute)
	epoch := uint64(1)
	client := &approvalClient{UsageServiceClient: f.fake.Client()}
	worker := billing.NewStatuses(billing.StatusOptions{
		DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: client,
		Ownership: func() (uint64, bool) { return epoch, true },
	})
	for _, tc := range []struct {
		name string
		edit func(*accountsv1.OrganizationBillingStatus)
	}{
		{"other service", func(r *accountsv1.OrganizationBillingStatus) { r.Service = 0 }},
		{"other organization", func(r *accountsv1.OrganizationBillingStatus) { r.OrganizationId = org2 }},
		{"other account", func(r *accountsv1.OrganizationBillingStatus) { r.BillingAccountId = accountB }},
		{"different sequence", func(r *accountsv1.OrganizationBillingStatus) { r.Sequence++ }},
		{"blocked", func(r *accountsv1.OrganizationBillingStatus) { r.Status = remoteBlocked }},
		{"lease reacquired during read", func(*accountsv1.OrganizationBillingStatus) { epoch++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client.edit = tc.edit
			if err := worker.RefreshDirectoryApprovalsForTest(ctx, epoch); err != nil {
				t.Fatal(err)
			}
			if got := f.load(t, org1); !equalTime(got.SyncTime, start) || got.Sequence != st.Sequence || got.Enforced(f.clock.Now()) != billing.PhaseBlocked {
				t.Fatalf("unconfirmed approval changed: %+v", got)
			}
		})
	}
	client.edit = func(*accountsv1.OrganizationBillingStatus) {}
	if err := worker.RefreshDirectoryApprovalsForTest(ctx, epoch); err != nil {
		t.Fatal(err)
	}
	if got := f.load(t, org1); got.Enforced(f.clock.Now()) != billing.PhaseAllowed {
		t.Fatalf("live approval did not recover: %+v", got)
	}
	if cursor, polled := f.pollCheckpoint(t); cursor != 0 || polled != nil {
		t.Fatalf("directory refresh changed the incremental checkpoint: %d %v", cursor, polled)
	}
}

type approvalClient struct {
	accountsv1connect.UsageServiceClient
	edit func(*accountsv1.OrganizationBillingStatus)
}

func (c *approvalClient) ListBillingStatusChanges(ctx context.Context, req *connect.Request[accountsv1.ListBillingStatusChangesRequest]) (*connect.Response[accountsv1.ListBillingStatusChangesResponse], error) {
	resp, err := c.UsageServiceClient.ListBillingStatusChanges(ctx, req)
	if err == nil {
		r := resp.Msg.Statuses[0]
		c.edit(r)
		resp.Msg.NextSequence = r.Sequence
	}
	return resp, err
}
