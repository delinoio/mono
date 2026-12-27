// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestReconcilePendingAccountDeletionsBudgetLeavesWorkerPassActive(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.s.accountDeletionReconcileBudget = 120 * time.Millisecond
	f.s.accountDeletionCallTimeout = 50 * time.Millisecond

	// Create an overdue credit grant so we can confirm RunOnce still runs later
	// billing tasks after account deletion reconciliation hits its budget.
	acct := f.account()
	grantID := f.grant(acct, LedgerSubscriptionCredit, 10_000_000)
	f.clock.Advance(400 * 24 * time.Hour)

	// Enqueue 12 pending account deletions.
	now := f.clock.Now()
	for i := range 12 {
		userID := fmt.Sprintf("usr_timeout_%02d", i)
		if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO account_deletions (user_id, request_time) VALUES ($1, $2)`,
			userID, now.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatalf("insert pending deletion %s: %v", userID, err)
		}
	}

	// Simulate a Logto outage where every DeleteUser call hangs until its
	// request context expires.
	var attempts atomic.Int32
	f.dir.SetOnDeleteUser(func(callCtx context.Context, _ string) error {
		attempts.Add(1)
		<-callCtx.Done()
		return callCtx.Err()
	})
	defer f.dir.SetOnDeleteUser(nil)

	passCtx, cancel := context.WithTimeout(ctx(), 5*time.Second)
	defer cancel()

	start := time.Now()
	f.s.RunOnce(passCtx)
	elapsed := time.Since(start)

	if passCtx.Err() != nil {
		t.Fatalf("expected parent worker pass context to stay active, got %v", passCtx.Err())
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("RunOnce took %v, expected deletion reconciliation to stop within its budget", elapsed)
	}
	if got := attempts.Load(); got == 0 || got >= 12 {
		t.Fatalf("expected bounded deletion attempts (0 < attempts < 12), got %d", got)
	}

	// Confirm subsequent billing task (ExpireGrants) ran in the same pass.
	var remaining int64
	if err := f.db.Pool.QueryRow(ctx(), `SELECT remaining_usd_micros FROM credit_grants WHERE credit_grant_id = $1`, grantID).Scan(&remaining); err != nil {
		t.Fatalf("read grant remaining: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("expected ExpireGrants to expire overdue grant after deletion budget elapsed, remaining=%d", remaining)
	}
}

func TestReconcilePendingAccountDeletionsStopsOnParentCancel(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.s.accountDeletionReconcileBudget = 5 * time.Second
	f.s.accountDeletionCallTimeout = 5 * time.Second

	if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO account_deletions (user_id, request_time) VALUES ('usr_cancel', $1)`, f.clock.Now()); err != nil {
		t.Fatalf("insert pending deletion: %v", err)
	}

	parentCtx, cancel := context.WithCancel(ctx())
	f.dir.SetOnDeleteUser(func(callCtx context.Context, _ string) error {
		cancel()
		<-callCtx.Done()
		return callCtx.Err()
	})
	defer f.dir.SetOnDeleteUser(nil)

	err := f.s.ReconcilePendingAccountDeletions(parentCtx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
