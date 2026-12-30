// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/auth"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func TestSharedProductLinks(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	other := newPerson(env, "other")
	account := createAccount(t, owner, "Payer").BillingAccountId
	orgs := env.Organizations(owner.ID)
	org, err := orgs.CreateOrganization(t.Context(), connect.NewRequest(&v1.CreateOrganizationRequest{Slug: "studio", Name: "Studio"}))
	wantCode(t, err, 0)
	set := func(user, account string, action v1.ProductBillingAction) error {
		_, err := env.BillingUsage(user).SetProductBilling(t.Context(), connect.NewRequest(&v1.SetProductBillingRequest{OrganizationSlug: "studio", BillingAccountId: account, Action: action}))
		return err
	}
	const link = v1.ProductBillingAction_PRODUCT_BILLING_ACTION_LINK
	const unlink = v1.ProductBillingAction_PRODUCT_BILLING_ACTION_UNLINK
	wantCode(t, set(other.ID, createAccount(t, other, "Other").BillingAccountId, link), connect.CodeNotFound)
	wantCode(t, set(other.ID, account, link), connect.CodeNotFound)
	check := func(n int) {
		resp, err := env.BillingUsage(owner.ID).ListLinkedOrganizations(t.Context(), connect.NewRequest(&v1.ListLinkedOrganizationsRequest{BillingAccountId: account}))
		wantCode(t, err, 0)
		if len(resp.Msg.LinkedOrganizations) != n {
			t.Fatalf("links: %v", resp.Msg)
		}
	}
	for range 2 {
		wantCode(t, set(owner.ID, account, link), 0)
	}
	check(4)
	orgID := org.Msg.Organization.OrganizationId
	_, err = env.Service().UnlinkOrganization(t.Context(), connect.NewRequest(&v1.UnlinkOrganizationRequest{Service: ownsand, OrganizationId: orgID}))
	wantCode(t, err, connect.CodePermissionDenied)
	check(4)
	meter := v1.Meter_METER_SANDRUN_CI_JOB
	service := env.Usage(env.Issuer.MachineToken(t, "sandrun-test", auth.ScopeReportUsage))
	env.Clock.Advance(6 * time.Minute)
	job := report(org.Msg.Organization.OrganizationId, meter, window(env.Clock.Now().Add(-5*time.Minute)), 1, 5000)
	job.Service = v1.ServiceId_SERVICE_ID_SANDRUN
	charge := reportUsage(t, env.Service(), report(orgID, meterClassA, job.WindowStart.AsTime(), 1, 1)).Results[0]
	if charge.BillingAccountId != account || charge.Unattributed {
		t.Fatalf("OwnSand usage: %v", charge)
	}
	for i := range 2 {
		receipt := reportUsage(t, service, job).Results[0]
		if receipt.BillingAccountId != account || receipt.Duplicate != (i == 1) {
			t.Fatalf("unexpected receipt %v", receipt)
		}
	}
	for _, tc := range []struct {
		client           string
		service          v1.ServiceId
		meter            v1.Meter
		quantity, amount int64
	}{
		{"sandflow-test", v1.ServiceId_SERVICE_ID_SANDFLOW, v1.Meter_METER_SANDFLOW_STEP, 1, 1000},
		{"sandflow-test", v1.ServiceId_SERVICE_ID_SANDFLOW, v1.Meter_METER_SANDFLOW_R2_STORAGE, 300, 1},
		{"gateway-test", v1.ServiceId_SERVICE_ID_GATEWAY, v1.Meter_METER_GATEWAY_INFERENCE, 1, 100},
	} {
		client := env.Usage(env.Issuer.MachineToken(t, tc.client, auth.ScopeReportUsage))
		item := report(org.Msg.Organization.OrganizationId, tc.meter, job.WindowStart.AsTime(), tc.quantity, tc.amount)
		item.Service = tc.service
		receipt := reportUsage(t, client, item).Results[0]
		if receipt.BillingAccountId != account || receipt.Duplicate || receipt.Unattributed {
			t.Fatalf("unattributed or duplicate usage: %v", receipt)
		}
	}
	_, err = env.Service().ReportUsage(ctx(), connect.NewRequest(&v1.ReportUsageRequest{Reports: []*v1.UsageReport{job}}))
	wantCode(t, err, connect.CodePermissionDenied)
	wantCode(t, set(owner.ID, createAccount(t, owner, "Second").BillingAccountId, link), connect.CodeAlreadyExists)
	del := func() error {
		_, err := orgs.DeleteOrganization(t.Context(), connect.NewRequest(&v1.DeleteOrganizationRequest{OrganizationId: org.Msg.Organization.OrganizationId}))
		return err
	}
	wantCode(t, del(), connect.CodeFailedPrecondition)
	// Reproduce an organization with only the original OwnSand link.
	_, err = env.DB.Pool.Exec(t.Context(), `UPDATE organization_links SET unlink_time=$2
		WHERE organization_id=$1 AND service<>'ownsand' AND unlink_time IS NULL`, orgID, env.Clock.Now())
	wantCode(t, err, 0)
	check(1)
	wantCode(t, del(), connect.CodeFailedPrecondition)
	// A conflict on the last service must roll back the first three links.
	third := createAccount(t, owner, "Third").BillingAccountId
	wantCode(t, set(owner.ID, third, link), connect.CodeAlreadyExists)
	links, err := env.BillingUsage(owner.ID).ListLinkedOrganizations(t.Context(), connect.NewRequest(&v1.ListLinkedOrganizationsRequest{BillingAccountId: third}))
	wantCode(t, err, 0)
	if len(links.Msg.LinkedOrganizations) != 0 {
		t.Fatalf("partial link after conflict: %v", links.Msg)
	}
	wantCode(t, set(owner.ID, account, link), 0)
	check(4)
	for range 2 {
		wantCode(t, set(owner.ID, account, unlink), 0)
	}
	check(0)
	_, err = env.Service().LinkOrganization(t.Context(), connect.NewRequest(&v1.LinkOrganizationRequest{Service: ownsand, OrganizationId: orgID, BillingAccountId: account, UserId: owner.ID, OrganizationName: "Studio"}))
	wantCode(t, err, connect.CodePermissionDenied)
	check(0)
	wantCode(t, del(), 0)
}

func TestPersonalProductLinkBlocksDeletion(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner, admin := newPerson(env, "payer"), newPerson(env, "admin")
	account := createAccount(t, owner, "Payer").BillingAccountId
	join(t, env, owner, account, admin, roleAdmin)
	ctx := t.Context()
	org, err := env.Organizations(admin.ID).EnsurePersonalOrganization(ctx, connect.NewRequest(&v1.EnsurePersonalOrganizationRequest{}))
	wantCode(t, err, 0)
	client := env.AccountClient(env.Issuer.UserToken(t, admin.ID))
	set := func(action v1.ProductBillingAction, linked bool) {
		t.Helper()
		_, err := env.BillingUsage(admin.ID).SetProductBilling(ctx, connect.NewRequest(&v1.SetProductBillingRequest{
			BillingAccountId: account, OrganizationSlug: org.Msg.Organization.Slug, Action: action,
		}))
		wantCode(t, err, 0)
		status, err := client.GetAccountDeletionStatus(ctx, connect.NewRequest(&v1.GetAccountDeletionStatusRequest{}))
		wantCode(t, err, 0)
		if status.Msg.CanDelete == linked || status.Msg.PersonalBillingLinked != linked || len(status.Msg.BlockingBillingAccounts) != 0 {
			t.Fatalf("linked=%t status=%v", linked, status.Msg)
		}
	}
	set(v1.ProductBillingAction_PRODUCT_BILLING_ACTION_LINK, true)
	_, err = client.DeleteAccount(ctx, connect.NewRequest(&v1.DeleteAccountRequest{}))
	wantCode(t, err, connect.CodeFailedPrecondition)
	set(v1.ProductBillingAction_PRODUCT_BILLING_ACTION_UNLINK, false)

	// A pre-existing OwnSand link alone must still block pending deletion.
	set(v1.ProductBillingAction_PRODUCT_BILLING_ACTION_LINK, true)
	_, err = env.DB.Pool.Exec(ctx, `UPDATE organization_links SET unlink_time=$2
		WHERE organization_id=$1 AND service<>'ownsand' AND unlink_time IS NULL`, org.Msg.Organization.OrganizationId, env.Clock.Now())
	wantCode(t, err, 0)
	_, err = env.DB.Pool.Exec(ctx, `INSERT INTO account_deletions(user_id, request_time) VALUES ($1, $2)`, admin.ID, env.Clock.Now())
	wantCode(t, err, 0)
	if err := env.Billing.CompleteAccountDeletion(ctx, admin.ID); !errors.Is(err, billing.ErrAccountDeletionBlocked) {
		t.Fatalf("complete account deletion with linked personal organization: %v", err)
	}
	status, err := client.GetAccountDeletionStatus(ctx, connect.NewRequest(&v1.GetAccountDeletionStatusRequest{}))
	wantCode(t, err, 0)
	if status.Msg.CanDelete || !status.Msg.PersonalBillingLinked {
		t.Fatalf("personal billing link state after blocked completion: %v", status.Msg)
	}
}

func TestProductBillingDuringAccountDeletion(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "payer")
	account := createAccount(t, owner, "Payer").BillingAccountId
	ctx := t.Context()
	org, err := env.Organizations(owner.ID).EnsurePersonalOrganization(ctx, connect.NewRequest(&v1.EnsurePersonalOrganizationRequest{}))
	wantCode(t, err, 0)
	_, err = env.DB.Pool.Exec(ctx, `INSERT INTO account_deletions(user_id,request_time) VALUES ($1,$2)`, owner.ID, env.Clock.Now())
	wantCode(t, err, 0)
	for _, action := range []v1.ProductBillingAction{v1.ProductBillingAction_PRODUCT_BILLING_ACTION_LINK, v1.ProductBillingAction_PRODUCT_BILLING_ACTION_UNLINK} {
		_, err = env.BillingUsage(owner.ID).SetProductBilling(ctx, connect.NewRequest(&v1.SetProductBillingRequest{
			BillingAccountId: account, OrganizationSlug: org.Msg.Organization.Slug, Action: action,
		}))
		wantCode(t, err, connect.CodeFailedPrecondition)
	}
}

func TestPayerCanDiscoverUnlinkTarget(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	payer, admin := newPerson(env, "payer"), newPerson(env, "admin")
	account := createAccount(t, payer, "Payer").BillingAccountId
	join(t, env, payer, account, admin, roleAdmin)
	ctx := t.Context()
	org, err := env.Organizations(admin.ID).CreateOrganization(ctx, connect.NewRequest(&v1.CreateOrganizationRequest{Slug: "studio", Name: "Design"}))
	wantCode(t, err, 0)
	_, err = env.BillingUsage(admin.ID).SetProductBilling(ctx, connect.NewRequest(&v1.SetProductBillingRequest{
		BillingAccountId: account, OrganizationSlug: org.Msg.Organization.Slug, Action: v1.ProductBillingAction_PRODUCT_BILLING_ACTION_LINK,
	}))
	wantCode(t, err, 0)
	client := env.BillingUsage(payer.ID)
	list := func() []*v1.LinkedOrganization {
		t.Helper()
		links, err := client.ListLinkedOrganizations(ctx, connect.NewRequest(&v1.ListLinkedOrganizationsRequest{BillingAccountId: account}))
		wantCode(t, err, 0)
		return links.Msg.LinkedOrganizations
	}
	links := list()
	if len(links) != 4 {
		t.Fatalf("missing links: %v", links)
	}
	for _, entry := range links {
		if entry.OrganizationSlug != "studio" {
			t.Fatalf("missing slug: %v", entry)
		}
	}
	_, err = client.SetProductBilling(ctx, connect.NewRequest(&v1.SetProductBillingRequest{
		BillingAccountId: account, OrganizationSlug: links[0].OrganizationSlug, Action: v1.ProductBillingAction_PRODUCT_BILLING_ACTION_UNLINK,
	}))
	wantCode(t, err, 0)
	if len(list()) != 0 {
		t.Fatal("payer could not unlink services")
	}
}
