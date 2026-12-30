// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func TestConfirmedCancellationBillingStanding(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"billing read at deadline", "billing read after deadline", "sync", "incremental poll", "usage replay", "member list", "delayed payment", "confirmed resume"} {
		t.Run(path, func(t *testing.T) {
			testConfirmedCancellationBillingStanding(t, path)
		})
	}
}

func testConfirmedCancellationBillingStanding(t *testing.T, path string) {
	t.Helper()
	env := testenv.New(t)
	f := newFixture(t, env)
	subID := subscribe(t, env, f)
	org := newOrg(t)
	before := link(t, env, f.AccountID, org, f.Owner.ID, "Scheduled cancellation").GetStatus()
	env.Clock.Advance(15 * time.Minute)
	usage := report(org, meterEgress, window(env.Clock.Now()).Add(-billing.WindowLength), 1, usd)
	firstUsage := reportUsage(t, env.Service(), usage).GetResults()[0]

	credit := env.Credit(f.Owner.ID)
	cancel, err := credit.CancelSubscription(ctx(), connect.NewRequest(&accountsv1.CancelSubscriptionRequest{BillingAccountId: f.AccountID}))
	if err != nil {
		t.Fatal(err)
	}
	active := accountsv1.SubscriptionStatus_SUBSCRIPTION_STATUS_ACTIVE
	scheduled := cancel.Msg.GetSubscription()
	if !scheduled.GetCancelAtPeriodEnd() || scheduled.GetStatus() != active || scheduled.GetCurrentPeriodEnd() == nil {
		t.Fatalf("confirmed schedule = %v", scheduled)
	}
	deadline := scheduled.GetCurrentPeriodEnd().AsTime()
	providerSub, found := env.Paddle.Subscription(subID)
	if !found {
		t.Fatal("missing Paddle subscription")
	}

	wantBalance := 9 * usd
	read := func() *accountsv1.OrganizationBillingStatus {
		t.Helper()
		resp, err := env.Service().GetOrganizationBilling(ctx(), connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{
			Service: ownsand, OrganizationId: org,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if balance := resp.Msg.GetBalanceUsdMicros(); balance != wantBalance {
			t.Fatalf("usable balance = %d, want %d", balance, wantBalance)
		}
		return resp.Msg.GetStatus()
	}
	setClock := func(at time.Time) {
		env.Clock.Advance(at.Sub(env.Clock.Now()) - time.Millisecond)
	}

	if path == "confirmed resume" {
		resume, err := credit.ResumeSubscription(ctx(), connect.NewRequest(&accountsv1.ResumeSubscriptionRequest{BillingAccountId: f.AccountID}))
		if err != nil {
			t.Fatal(err)
		}
		if resume.Msg.GetSubscription().GetCancelAtPeriodEnd() {
			t.Fatalf("confirmed resume = %v", resume.Msg.GetSubscription())
		}
	}

	setClock(deadline.Add(-time.Microsecond))
	if status := read(); status.GetStatus() != allowed || !proto.Equal(before, status) {
		t.Fatalf("standing just before deadline = %v, want %v", status, before)
	}

	observed := deadline
	if path == "billing read after deadline" {
		observed = deadline.Add(2 * billing.SuspendAfter)
	}
	setClock(observed)
	var status *accountsv1.OrganizationBillingStatus
	switch path {
	case "sync":
		if err := env.Billing.SyncAccount(ctx(), f.AccountID); err != nil {
			t.Fatal(err)
		}
		persisted, ok, err := billing.CurrentStatus(ctx(), env.DB.Pool, "ownsand", org)
		if err != nil || !ok {
			t.Fatalf("read stored status: found = %t, err = %v", ok, err)
		}
		status = persisted.Proto()
	case "incremental poll":
		page := poll(t, env, before.GetSequence(), 1)
		if statuses := page.GetStatuses(); len(statuses) == 1 && page.GetNextSequence() == statuses[0].GetSequence() {
			status = statuses[0]
		}
	case "usage replay":
		replay := reportUsage(t, env.Service(), usage)
		want := proto.CloneOf(firstUsage)
		want.Duplicate = true
		if results := replay.GetResults(); len(results) != 1 || !proto.Equal(results[0], want) {
			t.Fatalf("replayed usage = %v, want %v", results, want)
		}
		if statuses := replay.GetStatuses(); len(statuses) == 1 {
			status = statuses[0]
		}
	case "member list":
		resp, err := env.BillingUsage(f.Viewer.ID).ListLinkedOrganizations(ctx(), connect.NewRequest(&accountsv1.ListLinkedOrganizationsRequest{
			BillingAccountId: f.AccountID,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if links := resp.Msg.GetLinkedOrganizations(); len(links) == 1 {
			status = links[0].GetStatus()
		}
	default:
		status = read()
	}

	if path == "confirmed resume" {
		if code := env.Webhook("subscription.updated", providerSub); code != http.StatusOK {
			t.Fatalf("delayed schedule webhook = %d", code)
		}
		resumed, ok := env.Paddle.Subscription(subID)
		if !ok {
			t.Fatal("missing resumed Paddle subscription")
		}
		if code := env.Webhook("subscription.updated", resumed); code != http.StatusOK {
			t.Fatalf("resume webhook = %d", code)
		}
		if !proto.Equal(status, before) || !proto.Equal(read(), before) {
			t.Fatal("confirmed resume did not preserve ALLOWED standing")
		}
		t.Log("confirmed resume kept standing ALLOWED across the original deadline and delayed schedule delivery")
		return
	}

	blockedSince := status.GetBlockedSince().AsTime()
	if status.GetStatus() != blocked ||
		status.GetReason() != accountsv1.BillingStatusReason_BILLING_STATUS_REASON_NO_ACTIVE_SUBSCRIPTION ||
		status.GetSequence() <= before.GetSequence() || blockedSince.Before(observed) ||
		!status.GetSuspendTime().AsTime().Equal(blockedSince.Add(billing.SuspendAfter)) {
		t.Fatalf("standing at %s = %v, want new NO_ACTIVE_SUBSCRIPTION block with full grace period", observed, status)
	}
	switch path {
	case "sync", "billing read at deadline", "billing read after deadline":
		if !blockedSince.Equal(observed) {
			t.Fatalf("block starts at %s, want %s", blockedSince, observed)
		}
	}
	getSubscription := func() *accountsv1.Subscription {
		t.Helper()
		resp, err := credit.GetSubscription(ctx(), connect.NewRequest(&accountsv1.GetSubscriptionRequest{BillingAccountId: f.AccountID}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetSubscription()
	}
	if sub := getSubscription(); !proto.Equal(sub, scheduled) {
		t.Fatalf("subscription before webhook = %v, want %v", sub, scheduled)
	}
	if path == "delayed payment" {
		payment := paddletest.Transaction(paddletest.TransactionData{
			ID: env.Paddle.NewID("txn"), SubscriptionID: subID, Origin: paddle.OriginSubscriptionRecurring,
			PriceID: testenv.PaddlePriceID, SubtotalCents: 1000, PeriodEnd: deadline.AddDate(0, 1, 0),
		})
		if code := env.Webhook(paddle.EventTransactionCompleted, payment); code != http.StatusOK {
			t.Fatalf("delayed payment webhook = %d", code)
		}
		wantBalance += 10 * usd
		if sub := getSubscription(); !proto.Equal(sub, scheduled) {
			t.Fatalf("subscription after payment = %v, want %v", sub, scheduled)
		}
		if afterPayment := read(); !proto.Equal(afterPayment, status) {
			t.Fatalf("standing after payment = %v, want %v", afterPayment, status)
		}
	}

	providerSub.Status = paddle.SubscriptionStatusCanceled
	providerSub.UpdatedAt = deadline
	providerSub.CurrentBillingPeriod = nil
	providerSub.ScheduledChange = nil
	if code := env.Webhook("subscription.canceled", providerSub); code != http.StatusOK {
		t.Fatalf("delayed cancellation webhook = %d", code)
	}
	if sub := getSubscription(); sub.GetStatus() != accountsv1.SubscriptionStatus_SUBSCRIPTION_STATUS_CANCELED || sub.GetCancelAtPeriodEnd() {
		t.Fatalf("subscription after webhook = %v", sub)
	}
	if afterWebhook := read(); !proto.Equal(afterWebhook, status) {
		t.Fatalf("standing after webhook = %v, want %v", afterWebhook, status)
	}
	t.Logf("standing changed from ALLOWED to BLOCKED/NO_ACTIVE_SUBSCRIPTION at observation %s, then converged without a new sequence", blockedSince)
}
