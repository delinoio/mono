// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
)

// A retry that starts inside the replay window and waits for the account lock
// must bind to the top-up it is a replay of, even when another request reuses
// the key after the window ended and commits first.
func TestManualTopUpRetryBeforeLockStaysOnOriginalWindow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		laterAmount int64
		retryAmount int64
	}{
		{name: "second generation with another amount", laterAmount: 50 * usd, retryAmount: 25 * usd},
		{name: "second generation with the same amount", laterAmount: 25 * usd, retryAmount: 25 * usd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			if err := f.manualTopUp(acct, topUpKey); err != nil {
				t.Fatalf("first CreateTopUp: %v", err)
			}
			wantStatuses(t, "after the first request", f.topUpStatuses(acct), "charged")

			// The retry starts one minute before its window ends.
			f.clock.Advance(TopUpIdempotencyWindow - time.Minute)

			runCtx, cancel := context.WithTimeout(ctx(), isolationFixtureTimeout)
			defer cancel()
			// The holder runs outside the pool so that the retry can use a
			// pooled connection even when pool_max_conns is 1.
			holder, holderPID := f.beginDedicatedLockHolder(runCtx)
			var lockedPID int
			if err := holder.QueryRow(runCtx, lockCapAccount, acct).Scan(&lockedPID); err != nil {
				t.Fatal(err)
			}
			if lockedPID != holderPID {
				t.Fatalf("lock query ran on backend %d, want the holder backend %d", lockedPID, holderPID)
			}

			done := make(chan error, 1)
			go func() {
				_, err := f.s.CreateTopUp(runCtx, acct, "admin-user", topUpKey, tc.retryAmount,
					func(pgx.Tx) error { return nil }, nil, nil)
				done <- err
			}()
			waitForClaimLock(t, runCtx, f, holderPID, done)

			// The window ends while the retry waits; a later request reuses
			// the key and commits before the retry gets the lock.
			f.clock.Advance(2 * time.Minute)
			laterAt := f.clock.Now()
			laterID, err := newID()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := holder.Exec(runCtx, `INSERT INTO top_ups (top_up_id, billing_account_id, kind, idempotency_key, actor_user_id,
					amount_usd_micros, status, paddle_subscription_id, create_time, update_time)
				SELECT $1, billing_account_id, 'manual', idempotency_key, actor_user_id, $2, 'charging', paddle_subscription_id, $3, $3
				FROM top_ups WHERE billing_account_id = $4 AND idempotency_key = $5`,
				laterID, tc.laterAmount, laterAt, acct, topUpKey); err != nil {
				t.Fatal(err)
			}
			if err := holder.Commit(runCtx); err != nil {
				t.Fatal(err)
			}

			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("early retry = %v, want the original charged top-up", err)
				}
			case <-runCtx.Done():
				t.Fatal("the retry did not finish after the lock was released")
			}
			if n := len(f.polar.Charges()); n != 1 {
				t.Fatalf("charges = %d, want 1", n)
			}
			wantStatuses(t, "after the retry", f.topUpStatuses(acct), "charged", "charging")

			// A request that starts after the window ended binds to the
			// second generation instead of the expired top-up.
			_, err = f.s.CreateTopUp(ctx(), acct, "admin-user", topUpKey, tc.laterAmount,
				func(pgx.Tx) error { return nil }, nil, nil)
			wantConnectCode(t, "replay of the second generation", err, connect.CodeUnavailable)
		})
	}
}

// A key used again after its window ended records a new top-up.
func TestManualTopUpKeyReuseAfterWindowRecordsNewTopUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatalf("first CreateTopUp: %v", err)
	}
	f.clock.Advance(TopUpIdempotencyWindow + time.Minute)
	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatalf("CreateTopUp after the window: %v", err)
	}
	if n := len(f.polar.Charges()); n != 2 {
		t.Fatalf("charges = %d, want 2", n)
	}
	// A replay in the second window returns the second top-up, not the expired one.
	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatalf("replay in the second window: %v", err)
	}
	if n := len(f.polar.Charges()); n != 2 {
		t.Fatalf("charges after the replay = %d, want 2", n)
	}
}
