// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// billingOutcome is the result of one GetOrganizationBilling call that runs
// off the test goroutine.
type billingOutcome struct {
	response *connect.Response[accountsv1.GetOrganizationBillingResponse]
	err      error
}

// Names of the RPCs and stages that the staged waits of the snapshot test
// report in their diagnostics.
const (
	rpcGetOrganizationBilling = "GetOrganizationBilling"
	rpcReportUsage            = "ReportUsage"
	stageUsageRead            = "organization usage read"
	stageConcurrentReport     = "concurrent usage report"
)

// stagedRPCPoll returns the ready callback of observeLockWaiters for one staged
// RPC. On every poll it checks the result channel of the RPC without blocking.
// A result before the expected lock waiter is a staging failure: an error
// result keeps the original error in the chain with %w, and a successful result
// has its own message. While the RPC is pending, the callback only compares the
// waiter count, so a missing waiter still ends at the observation deadline.
// errOf returns the error of one outcome, or nil on success.
func stagedRPCPoll[T any](rpc, stage string, want int, done <-chan T, errOf func(T) error) func(waiting int) (bool, error) {
	return func(waiting int) (bool, error) {
		select {
		case out := <-done:
			if err := errOf(out); err != nil {
				return false, fmt.Errorf("%s returned an error during staging at %q before the lock waiter appeared: %w", rpc, stage, err)
			}
			return false, fmt.Errorf("%s finished successfully during staging at %q before the lock waiter appeared", rpc, stage)
		default:
		}
		return waiting == want, nil
	}
}

// observeStagedRPC waits for want lock waiters like waitForLockWaiterCount, and
// also stops at once when the RPC that should create the waiter has returned.
func observeStagedRPC[T any](pool *pgxpool.Pool, timeout time.Duration, rpc, stage string, want int, query string,
	done <-chan T, errOf func(T) error) error {
	observation := fmt.Sprintf("observe %s waiters (expected %d)", stage, want)
	return observeLockWaiters(pool, timeout, observation, query, stagedRPCPoll(rpc, stage, want, done, errOf))
}

func waitForStagedRPC[T any](t *testing.T, pool *pgxpool.Pool, rpc, stage string, want int, query string,
	done <-chan T, errOf func(T) error) {
	t.Helper()
	if err := observeStagedRPC(pool, lockObservationTimeout, rpc, stage, want, query, done, errOf); err != nil {
		t.Fatal(err)
	}
}

func billingErr(out billingOutcome) error { return out.err }

func usageErr(out usageOutcome) error { return out.Err }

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
	waitForStagedRPC(t, env.DB.Pool, rpcGetOrganizationBilling, stageUsageRead, 1, usageReadWaiters, read, billingErr)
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
	waitForStagedRPC(t, env.DB.Pool, rpcReportUsage, stageConcurrentReport, 1, reportWaiters, reports, usageErr)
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

// TestOrganizationBillingStagedWaitDiagnostics checks that a worker that ends
// before its lock waiter appears fails the staged wait at once with the
// original result, and that a pending worker without a waiter still ends at the
// observation deadline.
func TestOrganizationBillingStagedWaitDiagnostics(t *testing.T) {
	t.Parallel()
	const usageReadWaiters = `SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a USING (pid)
		WHERE l.relation = 'usage_reports'::regclass AND NOT l.granted AND a.query LIKE '%GROUP BY meter%'`
	const reportWaiters = `SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a USING (pid)
		WHERE l.relation = 'usage_reports'::regclass AND NOT l.granted AND a.query LIKE '%SELECT quantity, amount_usd_micros%'`

	// setup links one organization to a subscribed account and returns the
	// fixture, the organization and the usage window of the first report.
	setup := func(t *testing.T) (*testenv.Env, string, time.Time) {
		t.Helper()
		env := testenv.New(t, testenv.WithMinPoolConns(stagedRequestConns))
		pinMidMonth(env)
		f := newFixture(t, env)
		subscribe(t, env, f)
		org := newOrg(t)
		link(t, env, f.AccountID, org, f.Owner.ID, "")
		env.Clock.Advance(time.Hour)
		return env, org, window(env.Clock.Now()).Add(-30 * time.Minute)
	}
	getBilling := func(rpcCtx context.Context, env *testenv.Env, org string) <-chan billingOutcome {
		read := make(chan billingOutcome, 1)
		go func() {
			resp, err := env.Service().GetOrganizationBilling(rpcCtx, connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{
				Service: ownsand, OrganizationId: org,
			}))
			read <- billingOutcome{response: resp, err: err}
		}()
		return read
	}
	// wantInvalidArgument checks that err names the RPC and stage and keeps the
	// original invalid_argument error, and that the failure is not a timeout.
	wantInvalidArgument := func(t *testing.T, err error, rpc, stage string, started time.Time, detail string) {
		t.Helper()
		if err == nil {
			t.Fatal("staged wait succeeded, want the early RPC error")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("staged wait error = %v, want the RPC error before the observation deadline", err)
		}
		var connectErr *connect.Error
		if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeInvalidArgument {
			t.Fatalf("staged wait error = %v, want the original invalid_argument error", err)
		}
		for _, want := range []string{rpc, stage, detail} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("staged wait error = %q, want it to contain %q", err, want)
			}
		}
		if elapsed := time.Since(started); elapsed >= lockObservationTimeout/2 {
			t.Fatalf("staged wait took %v, want a failure well before the %v deadline", elapsed, lockObservationTimeout)
		}
	}

	t.Run("reader returns invalid_argument", func(t *testing.T) {
		t.Parallel()
		env, _, _ := setup(t)
		rpcCtx, cancel := context.WithTimeout(t.Context(), 2*lockObservationTimeout)
		defer cancel()
		tableLock := beginDedicatedHolder(t, env)
		execTx(t, tableLock, `LOCK TABLE usage_reports IN ACCESS EXCLUSIVE MODE`)
		read := getBilling(rpcCtx, env, "")
		started := time.Now()
		err := observeStagedRPC(env.DB.Pool, lockObservationTimeout, rpcGetOrganizationBilling, stageUsageRead, 1,
			usageReadWaiters, read, billingErr)
		wantInvalidArgument(t, err, rpcGetOrganizationBilling, stageUsageRead, started, "organization_id")
	})

	t.Run("reporter returns indexed invalid_argument", func(t *testing.T) {
		t.Parallel()
		env, org, currentWindow := setup(t)
		rpcCtx, cancel := context.WithTimeout(t.Context(), 2*lockObservationTimeout)
		defer cancel()
		tableLock := beginDedicatedHolder(t, env)
		execTx(t, tableLock, `LOCK TABLE usage_reports IN ACCESS EXCLUSIVE MODE`)
		read := getBilling(rpcCtx, env, org)
		waitForStagedRPC(t, env.DB.Pool, rpcGetOrganizationBilling, stageUsageRead, 1, usageReadWaiters, read, billingErr)
		reports := reportAsyncWithContext(rpcCtx, env, report(org, meterEgress, currentWindow, -1, 10*usd))
		started := time.Now()
		err := observeStagedRPC(env.DB.Pool, lockObservationTimeout, rpcReportUsage, stageConcurrentReport, 1,
			reportWaiters, reports, usageErr)
		wantInvalidArgument(t, err, rpcReportUsage, stageConcurrentReport, started, "reports[0]")
		// The valid reader is still blocked. Release it so that cleanup does not
		// wait for it, then check that it finishes.
		rollbackLockHolder(t, tableLock)
		if out := <-read; out.err != nil {
			t.Fatalf("reader after release: %v", out.err)
		}
	})

	t.Run("early success is a staging failure", func(t *testing.T) {
		t.Parallel()
		env, org, _ := setup(t)
		rpcCtx, cancel := context.WithTimeout(t.Context(), 2*lockObservationTimeout)
		defer cancel()
		// No lock is held, so the reader finishes without a waiter.
		read := getBilling(rpcCtx, env, org)
		started := time.Now()
		err := observeStagedRPC(env.DB.Pool, lockObservationTimeout, rpcGetOrganizationBilling, stageUsageRead, 1,
			usageReadWaiters, read, billingErr)
		if err == nil || errors.Is(err, context.DeadlineExceeded) ||
			!strings.Contains(err.Error(), "finished successfully during staging") ||
			!strings.Contains(err.Error(), rpcGetOrganizationBilling) || !strings.Contains(err.Error(), stageUsageRead) {
			t.Fatalf("early success error = %v, want a distinct staging diagnostic naming the RPC and stage", err)
		}
		if elapsed := time.Since(started); elapsed >= lockObservationTimeout/2 {
			t.Fatalf("staged wait took %v, want a failure well before the %v deadline", elapsed, lockObservationTimeout)
		}
	})

	t.Run("pending worker without a waiter reaches the observation deadline", func(t *testing.T) {
		t.Parallel()
		env := testenv.New(t)
		pending := make(chan billingOutcome)
		const shortTimeout = 500 * time.Millisecond
		err := observeStagedRPC(env.DB.Pool, shortTimeout, rpcGetOrganizationBilling, stageUsageRead, 1,
			usageReadWaiters, pending, billingErr)
		if !errors.Is(err, context.DeadlineExceeded) ||
			!strings.Contains(err.Error(), "observe "+stageUsageRead+" waiters (expected 1)") {
			t.Fatalf("pending worker error = %v, want the bounded observer failure", err)
		}
	})
}
