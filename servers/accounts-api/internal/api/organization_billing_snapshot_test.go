// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func TestGetOrganizationBillingSerializesWithUsageReports(t *testing.T) {
	t.Parallel()
	// The usage read and the concurrent report each hold a pooled connection
	// while they wait behind the table lock.
	env := testenv.New(t, testenv.WithMinPoolConns(stagedRequestConns))
	pinMidMonth(env)
	f := newFixture(t, env)
	subscribe(t, env, f)
	org := newOrg(t)
	former := createAccount(t, f.Owner, "Former").GetBillingAccountId()
	unattributedWindow := window(env.Clock.Now()).Add(-time.Hour)
	link(t, env, former, org, f.Owner.ID, "")
	env.Clock.Advance(time.Hour)
	formerWindow := window(env.Clock.Now()).Add(-30 * time.Minute)
	unlink(t, env, org)
	link(t, env, f.AccountID, org, f.Owner.ID, "")
	env.Clock.Advance(time.Hour)
	currentWindow := window(env.Clock.Now()).Add(-30 * time.Minute)

	rpcCtx, cancel := context.WithTimeout(t.Context(), 2*lockObservationTimeout)
	defer cancel()
	// The holder stays off the application pool so the reader and the report
	// both reach PostgreSQL when the pool has only two connections.
	tableLock := beginDedicatedHolder(t, env)
	execTx(t, tableLock, `LOCK TABLE usage_reports IN ACCESS EXCLUSIVE MODE`)

	getBilling := func() (*connect.Response[accountsv1.GetOrganizationBillingResponse], error) {
		return env.Service().GetOrganizationBilling(rpcCtx, connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{
			Service: ownsand, OrganizationId: org,
		}))
	}
	type billingOutcome struct {
		response *connect.Response[accountsv1.GetOrganizationBillingResponse]
		err      error
	}
	read := make(chan billingOutcome, 1)
	go func() {
		resp, err := getBilling()
		read <- billingOutcome{response: resp, err: err}
	}()

	// Pause the reader at the aggregate and verify that neither a debit on
	// the current account nor a report using a different attribution can
	// take the reader's locks.
	const usageReadWaiters = `SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a USING (pid)
		WHERE l.relation = 'usage_reports'::regclass AND NOT l.granted AND a.query LIKE '%GROUP BY meter%'`
	waitForLockWaiterCount(t, env.DB.Pool, "organization usage read", 1, usageReadWaiters)
	var canLockAccount, canLockOrganization bool
	err := tableLock.QueryRow(rpcCtx, `SELECT
		EXISTS (SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE SKIP LOCKED),
		pg_try_advisory_xact_lock(hashtextextended('usage_attr:ownsand:' || $2::text, 0))`,
		f.AccountID, org).Scan(&canLockAccount, &canLockOrganization)
	if err != nil {
		t.Fatal(err)
	}
	if canLockAccount || canLockOrganization {
		t.Fatalf("during monthly rollup, account lock available = %v, organization lock available = %v",
			canLockAccount, canLockOrganization)
	}

	reports := reportAsyncWithContext(rpcCtx, env,
		report(org, meterEgress, currentWindow, 1, 10*usd),
		report(org, meterEgress, formerWindow, 2, 7),
		report(org, meterEgress, unattributedWindow, 3, 11),
	)
	const reportWaiters = `SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a USING (pid)
		WHERE l.relation = 'usage_reports'::regclass AND NOT l.granted AND a.query LIKE '%SELECT quantity, amount_usd_micros%'`
	waitForLockWaiterCount(t, env.DB.Pool, "concurrent usage report", 1, reportWaiters)
	rollbackLockHolder(t, tableLock)

	checkSnapshot := func(msg *accountsv1.GetOrganizationBillingResponse, balance int64, standing accountsv1.BillingStatus, quantity, amount int64) {
		t.Helper()
		for _, meter := range msg.GetMeterUsages() {
			if meter.GetMeter() == meterEgress && msg.GetBalanceUsdMicros() == balance &&
				msg.GetStatus().GetStatus() == standing && meter.GetQuantity() == quantity && meter.GetAmountUsdMicros() == amount {
				return
			}
		}
		t.Fatalf("billing snapshot = %v, want balance %d, standing %s and egress %d/%d", msg, balance, standing, quantity, amount)
	}
	before := <-read
	if before.err != nil {
		t.Fatal(before.err)
	}
	checkSnapshot(before.response.Msg, 10*usd, allowed, 0, 0)
	applied := waitUsage(t, reports).GetResults()
	if len(applied) != 3 || applied[0].GetBillingAccountId() != f.AccountID ||
		applied[1].GetBillingAccountId() != former || !applied[2].GetUnattributed() {
		t.Fatalf("report attribution = %v", applied)
	}
	after, err := getBilling()
	if err != nil {
		t.Fatal(err)
	}
	checkSnapshot(after.Msg, 0, blocked, 6, 10*usd+18)
}
