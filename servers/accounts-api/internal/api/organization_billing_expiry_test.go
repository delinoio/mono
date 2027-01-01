// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func TestGetOrganizationBillingRefreshesExpiredCredit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		hasTopUp bool
	}{
		{name: "last grant expires"},
		{name: "another grant remains", hasTopUp: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			env.Clock.Set(expiryFixtureStart)
			f := newFixture(t, env)
			subscribe(t, env, f)
			org := newOrg(t)
			link(t, env, f.AccountID, org, f.Owner.ID, "Expiring credit")

			expires := grantExpiry(t, env, f.AccountID, "subscription_credit")
			beforeBalance := 10 * usd
			if tc.hasTopUp {
				addLaterTopUp(t, env, f)
				beforeBalance += 25 * usd
			}

			read := func() *accountsv1.GetOrganizationBillingResponse {
				t.Helper()
				resp, err := env.Service().GetOrganizationBilling(ctx(), connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{
					Service: ownsand, OrganizationId: org,
				}))
				if err != nil {
					t.Fatal(err)
				}
				return resp.Msg
			}
			setClock := func(at time.Time) {
				env.Clock.Advance(at.Sub(env.Clock.Now()) - time.Millisecond)
			}
			setClock(expires.Add(-time.Microsecond))
			before := read()
			if before.GetBalanceUsdMicros() != beforeBalance || before.GetStatus().GetStatus() != allowed {
				t.Fatalf("before expiry = %v", before)
			}

			setClock(expires)
			atExpiry := read()
			status := atExpiry.GetStatus()
			if tc.hasTopUp {
				if atExpiry.GetBalanceUsdMicros() != 25*usd || !proto.Equal(status, before.GetStatus()) {
					t.Fatalf("at expiry with remaining credit = %v", atExpiry)
				}
				return
			}
			suspends := expires.Add(billing.SuspendAfter)
			if atExpiry.GetBalanceUsdMicros() != 0 || status.GetStatus() != blocked ||
				status.GetReason() != accountsv1.BillingStatusReason_BILLING_STATUS_REASON_NON_POSITIVE_BALANCE ||
				!status.GetBlockedSince().AsTime().Equal(expires) || !status.GetSuspendTime().AsTime().Equal(suspends) ||
				status.GetSequence() <= before.GetStatus().GetSequence() {
				t.Fatalf("at expiry = %v", atExpiry)
			}
			changes := poll(t, env, before.GetStatus().GetSequence(), 10).GetStatuses()
			if len(changes) != 1 || !proto.Equal(changes[0], status) {
				t.Fatalf("poll after expiry = %v", changes)
			}
			if again := read(); !proto.Equal(again.GetStatus(), status) {
				t.Fatalf("repeated read = %v", again)
			}
			if kinds := ledgerKinds(t, env, f.Owner.ID, f.AccountID); len(kinds) != 1 || kinds[0] != "SUBSCRIPTION_CREDIT" {
				t.Fatalf("ledger before expiry job = %v", kinds)
			}
			if err := env.Billing.ExpireGrants(ctx()); err != nil {
				t.Fatal(err)
			}
			if afterJob := read(); afterJob.GetBalanceUsdMicros() != 0 || !proto.Equal(afterJob.GetStatus(), status) {
				t.Fatalf("after expiry job = %v", afterJob)
			}
			if kinds := ledgerKinds(t, env, f.Owner.ID, f.AccountID); len(kinds) != 2 || kinds[0] != "EXPIRY" || kinds[1] != "SUBSCRIPTION_CREDIT" {
				t.Fatalf("ledger after expiry job = %v", kinds)
			}
			var notifications int
			if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_notifications
				WHERE billing_account_id = $1 AND kind = $2`, f.AccountID, string(billing.NotifyOrganizationBlocked)).Scan(&notifications); err != nil {
				t.Fatal(err)
			}
			if notifications != 1 {
				t.Fatalf("blocked notifications = %d, want 1", notifications)
			}

			setClock(suspends)
			suspended := read().GetStatus()
			if suspended.GetStatus() != accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED ||
				suspended.GetSequence() <= status.GetSequence() ||
				!proto.Equal(suspended.GetBlockedSince(), status.GetBlockedSince()) ||
				!proto.Equal(suspended.GetSuspendTime(), status.GetSuspendTime()) {
				t.Fatalf("at suspension = %v", suspended)
			}
		})
	}
}

// A read that samples a lower clock than a committed decision of the billing
// account must return the later decision: the balance, standing, suspension
// and UTC month all use the one decision time that is floored at the recorded
// decisions. The fixture grant expires at the end of a UTC month, so a read
// that used the lower clock sample would also name the earlier month.
func TestGetOrganizationBillingUsesRecordedDecisionTime(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.Clock.Set(time.Date(2026, time.June, 30, 23, 59, 59, 0, time.UTC))
	f := newFixture(t, env)
	subscribe(t, env, f)
	org := newOrg(t)
	link(t, env, f.AccountID, org, f.Owner.ID, "Recorded decision")
	expires := grantExpiry(t, env, f.AccountID, "subscription_credit")
	if want := time.Date(2027, time.July, 1, 0, 0, 0, 0, time.UTC); expires.Before(want.Add(-time.Second)) || !expires.Before(want) {
		t.Fatalf("grant expires at %v, want within the last second before %v", expires, want)
	}

	read := func() *accountsv1.GetOrganizationBillingResponse {
		t.Helper()
		resp, err := env.Service().GetOrganizationBilling(ctx(), connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{
			Service: ownsand, OrganizationId: org,
		}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg
	}
	setClock := func(at time.Time) {
		env.Clock.Advance(at.Sub(env.Clock.Now()) - time.Millisecond)
	}
	juneStart := time.Date(2027, time.June, 1, 0, 0, 0, 0, time.UTC)
	julyStart := time.Date(2027, time.July, 1, 0, 0, 0, 0, time.UTC)

	setClock(expires.Add(-time.Microsecond))
	before := read()
	if before.GetBalanceUsdMicros() != 10*usd || before.GetStatus().GetStatus() != allowed ||
		!before.GetMonthStart().AsTime().Equal(juneStart) {
		t.Fatalf("before expiry = %v", before)
	}

	setClock(julyStart.Add(6 * time.Minute))
	later := read()
	if later.GetBalanceUsdMicros() != 0 || later.GetStatus().GetStatus() != blocked ||
		!later.GetMonthStart().AsTime().Equal(julyStart) ||
		later.GetStatus().GetSequence() <= before.GetStatus().GetSequence() {
		t.Fatalf("after expiry = %v", later)
	}
	// Usage in the window that ended before this read, in the later month.
	usageWindow := window(env.Clock.Now()).Add(-billing.WindowLength)
	reportUsage(t, env.Service(), report(org, meterEgress, usageWindow, 3, usd))
	later = read()
	if later.GetBalanceUsdMicros() != -usd {
		t.Fatalf("balance after usage = %v", later)
	}
	var usage int64
	for _, meter := range later.GetMeterUsages() {
		if meter.GetMeter() == meterEgress {
			usage = meter.GetQuantity()
		}
	}
	if usage != 3 {
		t.Fatalf("monthly egress usage = %d, want 3 in %v", usage, later)
	}

	// A lower clock sample, such as a slower instance or a backward wall-clock
	// step, returns the later decision and records nothing.
	ledger := ledgerKinds(t, env, f.Owner.ID, f.AccountID)
	for _, back := range []time.Time{expires.Add(-time.Microsecond), expires.Add(-time.Hour), juneStart} {
		setClock(back)
		if again := read(); !proto.Equal(again, later) {
			t.Fatalf("read with the clock at %v = %v, want the later decision %v", back, again, later)
		}
	}
	if kinds := ledgerKinds(t, env, f.Owner.ID, f.AccountID); !slices.Equal(kinds, ledger) {
		t.Fatalf("ledger after the lower clock reads = %v, want %v", kinds, ledger)
	}
}

// Each case starts a new Accounts HTTP server with a fresh PostgreSQL database
// and no worker. Only the selected RPC can record the transition at expiry.
func TestStatusReadersRefreshExpiredCredit(t *testing.T) {
	t.Parallel()
	for _, reader := range []string{"full poll", "incremental poll", "usage replay", "member list"} {
		t.Run(reader, func(t *testing.T) {
			for _, credit := range []string{"last grant expires", "another grant remains"} {
				t.Run(credit, func(t *testing.T) {
					testStatusReaderAtExpiry(t, reader, credit == "another grant remains")
				})
			}
		})
	}
}

// initialReportResult returns the only result of the initial ReportUsage
// call. It rejects any other count before the expiry fixture indexes the
// response, so a regressed response fails with its actual count.
func initialReportResult(resp *accountsv1.ReportUsageResponse) (*accountsv1.UsageReportResult, error) {
	results := resp.GetResults()
	if len(results) != 1 {
		return nil, fmt.Errorf("initial report returned %d results, want 1", len(results))
	}
	return results[0], nil
}

func TestInitialReportResult(t *testing.T) {
	t.Parallel()
	result := &accountsv1.UsageReportResult{LedgerEntryId: "ledger"}
	for _, tc := range []struct {
		name    string
		results []*accountsv1.UsageReportResult
		wantErr string
	}{
		{name: "zero results", wantErr: "initial report returned 0 results, want 1"},
		{name: "one result", results: []*accountsv1.UsageReportResult{result}},
		{name: "two results", results: []*accountsv1.UsageReportResult{result, {LedgerEntryId: "extra"}}, wantErr: "initial report returned 2 results, want 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := initialReportResult(&accountsv1.ReportUsageResponse{Results: tc.results})
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				if got != result {
					t.Fatalf("result = %v, want %v", got, result)
				}
				return
			}
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if got != nil {
				t.Fatalf("result = %v, want nil", got)
			}
		})
	}
}

func testStatusReaderAtExpiry(t *testing.T, reader string, hasTopUp bool) {
	t.Helper()
	env := testenv.New(t)
	env.Clock.Set(expiryFixtureStart)
	f := newFixture(t, env)
	subscribe(t, env, f)
	org := newOrg(t)
	before := link(t, env, f.AccountID, org, f.Owner.ID, "Expiring credit").GetStatus()
	env.Clock.Advance(15 * time.Minute)
	usage := report(org, meterEgress, window(env.Clock.Now()).Add(-billing.WindowLength), 1, usd)
	first, err := initialReportResult(reportUsage(t, env.Service(), usage))
	if err != nil {
		t.Fatal(err)
	}
	if first.GetLedgerEntryId() == "" || first.GetBillingAccountId() != f.AccountID || before.GetStatus() != allowed {
		t.Fatalf("before expiry: status = %v, usage = %v", before, first)
	}
	if hasTopUp {
		addLaterTopUp(t, env, f)
	}

	expires := grantExpiry(t, env, f.AccountID, "subscription_credit")
	env.Clock.Advance(expires.Sub(env.Clock.Now()) - time.Millisecond)

	var statuses []*accountsv1.OrganizationBillingStatus
	switch reader {
	case "full poll", "incremental poll":
		var cursor int64
		if reader == "incremental poll" {
			cursor = before.GetSequence()
		}
		page := poll(t, env, cursor, 1)
		statuses = page.GetStatuses()
		next := cursor
		if len(statuses) == 1 {
			next = statuses[0].GetSequence()
		}
		if page.GetNextSequence() != next {
			t.Fatalf("poll cursor = %d, want %d", page.GetNextSequence(), next)
		}
		if tail := poll(t, env, next, 1); len(tail.GetStatuses()) != 0 || tail.GetNextSequence() != next {
			t.Fatalf("poll after page = %v, want empty with cursor %d", tail, next)
		}
	case "usage replay":
		replay := reportUsage(t, env.Service(), usage)
		want := proto.CloneOf(first)
		want.Duplicate = true
		if results := replay.GetResults(); len(results) != 1 || !proto.Equal(results[0], want) {
			t.Fatalf("replay results = %v, want %v", results, want)
		}
		statuses = replay.GetStatuses()
	case "member list":
		resp, err := env.BillingUsage(f.Viewer.ID).ListLinkedOrganizations(ctx(), connect.NewRequest(&accountsv1.ListLinkedOrganizationsRequest{
			BillingAccountId: f.AccountID,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if links := resp.Msg.GetLinkedOrganizations(); len(links) == 1 {
			statuses = append(statuses, links[0].GetStatus())
		}
	}

	persisted, found, err := billing.CurrentStatus(ctx(), env.DB.Pool, "ownsand", org)
	if err != nil || !found {
		t.Fatalf("read stored status: found = %t, err = %v", found, err)
	}
	if hasTopUp {
		if !proto.Equal(persisted.Proto(), before) {
			t.Fatalf("stored status with remaining credit = %v, want %v", persisted.Proto(), before)
		}
	} else if persisted.Status != billing.StatusBlocked || persisted.Reason != billing.ReasonNonPositiveBalance ||
		persisted.Sequence <= before.GetSequence() || persisted.LastAllowedSequence != before.GetLastAllowedSequence() ||
		persisted.BlockedSince == nil || persisted.BlockedSince.Before(expires) || persisted.SuspendTime == nil ||
		!persisted.SuspendTime.Equal(persisted.BlockedSince.Add(billing.SuspendAfter)) {
		t.Fatalf("at expiry = %v, want persisted block with fresh sequence and three-day grace period", persisted.Proto())
	}
	if hasTopUp && reader == "incremental poll" {
		if len(statuses) != 0 {
			t.Fatalf("incremental poll with remaining credit = %v, want no changes", statuses)
		}
	} else if len(statuses) != 1 || !proto.Equal(statuses[0], persisted.Proto()) {
		t.Fatalf("returned statuses = %v, want %v", statuses, persisted.Proto())
	}
	if n := usageReportCount(t, env); n != 1 {
		t.Fatalf("stored usage reports = %d, want 1", n)
	}
	var usageCount, expiryCount int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FILTER (WHERE kind = 'usage'), count(*) FILTER (WHERE kind = 'expiry')
		FROM ledger_entries WHERE billing_account_id = $1`, f.AccountID).Scan(&usageCount, &expiryCount); err != nil {
		t.Fatal(err)
	}
	if usageCount != 1 || expiryCount != 0 {
		t.Fatalf("ledger has %d usage and %d expiry entries, want 1 usage and 0 expiry", usageCount, expiryCount)
	}
	t.Logf("stored status %s (%s), sequence %d to %d, %d usage and %d expiry entries",
		persisted.Status, persisted.Reason, before.GetSequence(), persisted.Sequence, usageCount, expiryCount)
}

// The clock advances by one millisecond on every read, so each reader below
// samples the standing sweep at the last millisecond before the deadline and
// selects its result at the deadline. Only a recheck of standing deadlines at
// the selection time can record the transition. The control case keeps the
// deadline far away and must leave the stored status untouched.
func TestStatusReadersApplyDeadlineAfterLastSweep(t *testing.T) {
	t.Parallel()
	type reader struct {
		name string
		// reads is the number of clock reads before the read that selects the
		// result, including the standing sweep.
		reads int
		read  func(t *testing.T, env *testenv.Env, accountID, org string, after int64) []billing.OrganizationStatus
	}
	readers := []reader{
		{name: "incremental poll", reads: 2, read: func(t *testing.T, env *testenv.Env, _, _ string, after int64) []billing.OrganizationStatus {
			statuses, err := env.Billing.ListStatusChanges(ctx(), "ownsand", after, 10)
			if err != nil {
				t.Fatal(err)
			}
			return statuses
		}},
		{name: "current statuses", reads: 1, read: func(t *testing.T, env *testenv.Env, _, org string, _ int64) []billing.OrganizationStatus {
			statuses, err := env.Billing.CurrentStatuses(ctx(), "ownsand", []string{org})
			if err != nil {
				t.Fatal(err)
			}
			return statuses
		}},
		{name: "member list", reads: 2, read: func(t *testing.T, env *testenv.Env, accountID, _ string, _ int64) []billing.OrganizationStatus {
			statuses, err := env.Billing.LinkedOrganizations(ctx(), accountID, time.Time{}, "00000000-0000-0000-0000-000000000000", false, 10, nil)
			if err != nil {
				t.Fatal(err)
			}
			return statuses
		}},
	}
	for _, r := range readers {
		t.Run(r.name, func(t *testing.T) {
			for _, deadline := range []string{"credit expiry", "cancellation", "unexpired control"} {
				t.Run(deadline, func(t *testing.T) {
					env := testenv.New(t)
					f := newFixture(t, env)
					subscribe(t, env, f)
					org := newOrg(t)
					before := link(t, env, f.AccountID, org, f.Owner.ID, "Deadline after sweep").GetStatus()

					var due time.Time
					switch deadline {
					case "cancellation":
						resp, err := env.Credit(f.Owner.ID).CancelSubscription(ctx(), connect.NewRequest(&accountsv1.CancelSubscriptionRequest{BillingAccountId: f.AccountID}))
						if err != nil {
							t.Fatal(err)
						}
						due = resp.Msg.GetSubscription().GetCurrentPeriodEnd().AsTime()
					default:
						if err := env.DB.Pool.QueryRow(ctx(), `SELECT expire_time FROM credit_grants
							WHERE billing_account_id = $1 AND source = 'subscription_credit'`, f.AccountID).Scan(&due); err != nil {
							t.Fatal(err)
						}
					}
					first := due.Add(-time.Duration(r.reads) * time.Millisecond)
					if deadline == "unexpired control" {
						first = first.Add(-time.Hour)
					}
					env.Clock.Advance(first.Sub(env.Clock.Now()) - time.Millisecond)

					statuses := r.read(t, env, f.AccountID, org, before.GetSequence())
					persisted, found, err := billing.CurrentStatus(ctx(), env.DB.Pool, "ownsand", org)
					if err != nil || !found {
						t.Fatalf("read stored status: found = %t, err = %v", found, err)
					}
					if deadline == "unexpired control" {
						if !proto.Equal(persisted.Proto(), before) {
							t.Fatalf("stored status = %v, want unchanged %v", persisted.Proto(), before)
						}
						if r.name == "incremental poll" {
							if len(statuses) != 0 {
								t.Fatalf("incremental poll = %v, want no changes", statuses)
							}
						} else if len(statuses) != 1 || !proto.Equal(statuses[0].Proto(), before) {
							t.Fatalf("returned statuses = %v, want %v", statuses, before)
						}
						return
					}
					wantReason := billing.ReasonNonPositiveBalance
					if deadline == "cancellation" {
						wantReason = billing.ReasonNoActiveSubscription
					}
					if persisted.Status != billing.StatusBlocked || persisted.Reason != wantReason ||
						persisted.Sequence <= before.GetSequence() {
						t.Fatalf("stored status = %v, want blocked (%s) with a new sequence", persisted.Proto(), wantReason)
					}
					if len(statuses) != 1 || !proto.Equal(statuses[0].Proto(), persisted.Proto()) {
						t.Fatalf("returned statuses = %v, want %v", statuses, persisted.Proto())
					}
				})
			}
		})
	}
}

// expiryFixtureStart is the fixed start time of the expiry scenarios. It is
// not a leap day, so a grant created an hour after the subscription grant
// expires an hour after it too.
var expiryFixtureStart = time.Date(2026, time.June, 15, 12, 0, 0, 0, time.UTC)

func grantExpiry(t *testing.T, env *testenv.Env, accountID, source string) time.Time {
	t.Helper()
	var expires time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT expire_time FROM credit_grants
		WHERE billing_account_id = $1 AND source = $2`, accountID, source).Scan(&expires); err != nil {
		t.Fatal(err)
	}
	return expires
}

func addLaterTopUp(t *testing.T, env *testenv.Env, f fixture) {
	t.Helper()
	env.Clock.Advance(time.Hour)
	if _, err := env.Credit(f.Owner.ID).CreateTopUp(ctx(), connect.NewRequest(&accountsv1.CreateTopUpRequest{
		BillingAccountId: f.AccountID, IdempotencyKey: newKey(t), AmountUsdMicros: 25 * usd,
	})); err != nil {
		t.Fatal(err)
	}
	charge := env.Paddle.Charges()[0]
	if code := env.Webhook(paddle.EventTransactionCompleted, paddletest.Transaction(paddletest.TransactionData{
		ID: env.Paddle.NewID("txn"), Origin: paddle.OriginSubscriptionCharge,
		TopUpID: paddletest.ChargeTopUpID(charge), SubtotalCents: 2500, TaxCents: 250,
	})); code != http.StatusOK {
		t.Fatalf("top-up webhook status = %d", code)
	}
	subscription := grantExpiry(t, env, f.AccountID, "subscription_credit")
	if topUp := grantExpiry(t, env, f.AccountID, "manual_top_up"); !topUp.After(subscription) {
		t.Fatalf("top-up expires at %v, want after the subscription grant at %v", topUp, subscription)
	}
}

func TestGetOrganizationBillingRechecksLinkAfterLockWait(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		relink bool
	}{
		{name: "unlink"},
		{name: "relink", relink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			f := newFixture(t, env)
			subscribe(t, env, f)
			org := newOrg(t)
			link(t, env, f.AccountID, org, f.Owner.ID, "Original")
			replacement := createAccount(t, f.Owner, "Replacement").GetBillingAccountId()

			var response *connect.Response[accountsv1.GetOrganizationBillingResponse]
			var observations billing.TxObservations
			err := raceMembershipChange(t, env, f.AccountID, func(tx pgx.Tx) {
				now := env.Clock.Now()
				execTx(t, tx, `UPDATE organization_links SET unlink_time = $2
					WHERE service = 'ownsand' AND organization_id = $1 AND unlink_time IS NULL`, org, now)
				if tc.relink {
					if err := billing.LockAccount(ctx(), tx, replacement); err != nil {
						t.Fatal(err)
					}
					execTx(t, tx, `INSERT INTO organization_links
						(organization_link_id, service, organization_id, billing_account_id, organization_name, link_time)
						VALUES ($1, 'ownsand', $2, $3, 'Replacement', $4)`, newKey(t), org, replacement, now)
					if err := env.Billing.SyncStatuses(ctx(), tx, &observations, replacement); err != nil {
						t.Fatal(err)
					}
				}
			}, func(ctx context.Context) error {
				var err error
				response, err = env.Service().GetOrganizationBilling(ctx, connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{
					Service: ownsand, OrganizationId: org,
				}))
				return err
			})
			observations.Flush()
			if !tc.relink {
				wantCode(t, err, connect.CodeNotFound)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := response.Msg; got.GetBillingAccountId() != replacement || got.GetStatus().GetBillingAccountId() != replacement ||
				got.GetBillingAccountName() != "Replacement" || got.GetBalanceUsdMicros() != 0 || got.GetStatus().GetStatus() != blocked {
				t.Fatalf("billing after relink = %v", got)
			}
		})
	}
}
