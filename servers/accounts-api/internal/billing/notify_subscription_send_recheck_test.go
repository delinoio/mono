// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

// waitForMembersRead blocks until a statement waits for the lock of
// billing_account_members that a test holds, which is the recipient
// eligibility read of the notifier.
func (f *fixture) waitForMembersRead(ctx context.Context, done <-chan error) {
	t := f.t
	t.Helper()
	// The lock holder and the blocked read can occupy pooled connections, so
	// observe through a dedicated connection.
	conn, err := pgx.ConnectConfig(ctx, f.db.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatalf("connect PostgreSQL members lock observer: %v", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := conn.Close(closeCtx); err != nil {
			t.Errorf("close PostgreSQL members lock observer: %v", err)
		}
	}()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		var blocked bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_locks
			WHERE relation = 'billing_account_members'::regclass
				AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
				AND mode = 'AccessShareLock' AND NOT granted)`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("pass finished before the eligibility read waited: %v", err)
		case <-ctx.Done():
			t.Fatal("eligibility read did not wait on the lock")
		case <-poll.C:
		}
	}
}

// A subscription payment failure notice must not reach a recipient when the
// payment completes, or the subscription is replaced, while the recipient's
// eligibility read is still running. The test holds that read on a table
// lock, so the change commits after the read began and before the send.
func TestSubscriptionFailureNoticeRechecksDuringEligibilityRead(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"payment completed", "subscription replaced", "unresolved"} {
		t.Run(change, func(t *testing.T) {
			// The lock holder and the blocked eligibility read each occupy a
			// pooled connection while the test reads state and applies the
			// change on a third.
			f := newFixtureOn(t, dbtest.NewWithMinPoolConns(t, 3))
			accountID := f.account()
			oldSub := f.activate(accountID)
			since := f.clock.Now()
			f.wantResult(f.webhookResult("subscription.past_due", failedRenewal(oldSub, since)), webhookApplied)
			id := f.renewalNoticeID(oldSub, since)
			admin, owner := f.resendRecipients(accountID)

			waitCtx, stopWaiting := context.WithTimeout(t.Context(), 30*time.Second)
			defer stopWaiting()
			locked := make(chan pgx.Tx, 1)
			lookups := 0
			f.s.directory = notificationDirectoryFunc(func(ctx context.Context, userID string) (directory.User, error) {
				lookups++
				// Hold the second recipient's eligibility read. The first
				// recipient already has its delivery record by now.
				if lookups == 2 {
					tx, err := f.db.Pool.Begin(waitCtx)
					if err == nil {
						if _, err = tx.Exec(waitCtx, `LOCK TABLE billing_account_members IN ACCESS EXCLUSIVE MODE`); err != nil {
							// The parent gets no transaction to roll back,
							// and the pool close in cleanup waits for every
							// acquired connection.
							_ = tx.Rollback(context.Background())
						}
					}
					if err != nil {
						t.Errorf("hold the members lock: %v", err)
						close(locked)
						return f.dir.User(ctx, userID)
					}
					locked <- tx
				}
				return f.dir.User(ctx, userID)
			})
			done := make(chan error, 1)
			go func() { done <- f.s.DeliverNotifications(waitCtx) }()

			var lockTx pgx.Tx
			select {
			case lockTx = <-locked:
			case err := <-done:
				t.Fatalf("pass finished before the second recipient: %v", err)
			case <-waitCtx.Done():
				t.Fatal("pass did not reach the second recipient")
			}
			if lockTx == nil {
				t.Fatal("members lock was not taken")
			}
			defer func() { _ = lockTx.Rollback(context.Background()) }()
			f.waitForMembersRead(waitCtx, done)
			if st := f.noticeState(id); !slices.Equal(st.Recipients, []string{admin}) || len(f.email.Messages()) != 1 {
				t.Fatalf("state before the change = %+v, sends = %d, want only the first recipient", st, len(f.email.Messages()))
			}
			switch change {
			case "payment completed":
				f.wantResult(f.webhookResult(polar.EventOrderPaid, polartest.Order(polartest.OrderData{
					ID: "txn_recovers_during_eligibility", SubscriptionID: oldSub, BillingReason: polar.BillingReasonSubscriptionCycle,
					ProductID: subscriptionProductID, SubtotalCents: 1000,
				})), webhookApplied)
			case "subscription replaced":
				f.completeReplacementCheckout(f.startReplacementCheckout(accountID, oldSub))
			}
			if err := lockTx.Commit(waitCtx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}

			st, msgs := f.noticeState(id), f.email.Messages()
			if change == "unresolved" {
				if !st.Sent || st.Abandoned || st.Attempts != 1 || !slices.Equal(st.Recipients, []string{admin, owner}) || len(msgs) != 2 {
					t.Fatalf("unresolved failure: state %+v, sends %d, want both recipients", st, len(msgs))
				}
				return
			}
			if !st.Abandoned || st.Sent || !slices.Equal(st.Recipients, []string{admin}) || len(msgs) != 1 {
				t.Fatalf("after %s: state %+v, sends %d, want the notice abandoned with only the first receipt", change, st, len(msgs))
			}
		})
	}
}
