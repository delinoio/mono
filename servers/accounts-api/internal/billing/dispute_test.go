// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"html"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

func dispute(action string) map[string]any {
	return paddletest.Adjustment("adj_"+action, action, "approved", "txn_buy", 1000)
}

func (f *fixture) wantSuspendedImmediately(org string, reason StatusReason) OrganizationStatus {
	f.t.Helper()
	st := f.status(org)
	if st.Status != StatusSuspended || st.Reason != reason {
		f.t.Fatalf("status of %s = %s/%s, want %s/%s", org, st.Status, st.Reason, StatusSuspended, reason)
	}
	if st.BlockedSince == nil || st.SuspendTime == nil {
		f.t.Fatalf("status of %s missing timestamps: blocked_since=%v suspend_time=%v", org, st.BlockedSince, st.SuspendTime)
	}
	if !st.SuspendTime.Equal(*st.BlockedSince) {
		f.t.Fatalf("suspend_time %v != blocked_since %v (want zero grace period)", st.SuspendTime, st.BlockedSince)
	}
	return st
}

// A warning holds new charges. Only a chargeback removes the credit.
func TestDisputeStopsChargesUntilItsDecision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		decision string
		balance  int64
	}{
		{"chargeback_warning_reverse", 10 * usd},
		{"chargeback", 0},
	} {
		t.Run(string(tc.decision), func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			f.buyRecorded(acct, "txn_buy", 1000)

			f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning")), webhookIgnored)
			f.wantResult(f.webhookResult(paddle.EventAdjustmentUpdated, dispute("chargeback_warning")), webhookIgnored)
			if f.balance(acct) != 10*usd {
				t.Fatalf("balance of the open dispute = %d, want 10 USD", f.balance(acct))
			}
			wantConnectCode(t, "top-up during the dispute", f.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)
			f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
			if res := f.deduct(acct, 0); res.AutoTopUpQueued {
				t.Fatal("an automatic top-up was queued during the dispute")
			}
			if n := len(f.paddle.Charges()); n != 0 {
				t.Fatalf("charges during the dispute = %d, want 0", n)
			}

			f.webhookResult(paddle.EventAdjustmentUpdated, dispute(tc.decision))
			// A late event of the open dispute does not open it again.
			f.webhookResult(paddle.EventAdjustmentUpdated, dispute("chargeback_warning"))
			if f.balance(acct) != tc.balance {
				t.Fatalf("balance after the decision = %d, want %d", f.balance(acct), tc.balance)
			}
			if err := f.manualTopUp(acct, topUpKey); err != nil {
				t.Fatalf("top-up after the decision = %v", err)
			}
			f.checkInvariant(acct)
		})
	}
}

// A top-up that was queued before the dispute is not charged and does not
// count as a failure.
func TestDisputeStopsAQueuedAutoTopUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buyRecorded(acct, "txn_buy", 1000)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
	if res := f.deduct(acct, usd); !res.AutoTopUpQueued {
		t.Fatal("no top-up queued")
	}
	f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning"))
	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	wantStatuses(t, "after the claim", f.topUpStatuses(acct), "failed:open_dispute")
	st, err := loadSettings(ctx(), f.db.Pool, acct)
	if err != nil || !st.AutoEnabled || st.ConsecutiveFailures != 0 || len(f.paddle.Charges()) != 0 {
		t.Fatalf("settings = %+v, %v with %d charges", st, err, len(f.paddle.Charges()))
	}
}

func TestDisputeOfMetadataOnlyPurchaseAllowsCharges(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buy(acct, "txn_buy", 1000)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)

	f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning")), webhookIgnored)
	var open bool
	if err := f.db.Pool.QueryRow(ctx(), `SELECT open FROM payment_disputes WHERE order_id = 'txn_buy'`).Scan(&open); err != nil || !open {
		t.Fatalf("stored dispute open = %t, error = %v", open, err)
	}
	if balance := f.balance(acct); balance != 10*usd {
		t.Fatalf("balance during the dispute = %d, want 0", balance)
	}

	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatalf("manual top-up during the dispute: %v", err)
	}
	wantStatuses(t, "after the manual charge", f.topUpStatuses(acct), "charged")
	if res := f.deduct(acct, usd); !res.AutoTopUpQueued {
		t.Fatal("no automatic top-up queued during the dispute")
	}

	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	wantStatuses(t, "after the claim", f.topUpStatuses(acct), "charged", "charged")
	if n := len(f.paddle.Charges()); n != 2 {
		t.Fatalf("charges during the dispute = %d, want 2", n)
	}
	f.checkInvariant(acct)
}

func TestChargebackWarningSuspendsImmediatelyAndReverseRecovers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buyRecorded(acct, "txn_buy", 1000)
	org := f.link(acct, "Disputed Org")
	allowed := f.wantStatus(org, StatusAllowed, ReasonNone)

	f.clock.Advance(time.Hour)
	disputeAt := f.s.timestamp()
	f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning")), webhookIgnored)

	suspended := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
	if !suspended.BlockedSince.Equal(disputeAt) || suspended.Sequence <= allowed.Sequence {
		t.Fatalf("suspended = %+v, want blocked_since=%v and sequence > %d", suspended, disputeAt, allowed.Sequence)
	}
	snap, ok, err := f.s.ReadOrganizationBilling(ctx(), "ownsand", org)
	if err != nil || !ok || snap.Status.Status != StatusSuspended || !snap.Status.SuspendTime.Equal(*snap.Status.BlockedSince) {
		t.Fatalf("ReadOrganizationBilling during dispute = %+v, ok=%t, err=%v", snap, ok, err)
	}

	f.clock.Advance(time.Hour)
	f.wantResult(f.webhookResult(paddle.EventAdjustmentUpdated, dispute("chargeback_warning_reverse")), webhookIgnored)
	resumed := f.wantStatus(org, StatusAllowed, ReasonNone)
	if resumed.Sequence <= suspended.Sequence {
		t.Fatalf("resumed sequence %d <= suspended sequence %d", resumed.Sequence, suspended.Sequence)
	}
	f.checkInvariant(acct)
}

func TestImmediateSuspensionDeadlinePreservedUntilRecovery(t *testing.T) {
	t.Parallel()

	t.Run("chargeback_warning_reverse_while_zero_balance", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.buyRecorded(acct, "txn_buy", 1000)
		org := f.link(acct, "Zero Balance Warning Org")
		f.wantStatus(org, StatusAllowed, ReasonNone)

		// Exhaust balance so the account is in non-payment.
		f.clock.Advance(time.Hour)
		blockedAt := f.s.timestamp()
		f.deduct(acct, 10*usd)
		f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)

		// Warning suspends immediately with suspend_time = blocked_since.
		f.clock.Advance(time.Hour)
		f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning")), webhookIgnored)
		suspended := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
		if !suspended.BlockedSince.Equal(blockedAt) {
			t.Fatalf("blocked_since = %v, want %v", suspended.BlockedSince, blockedAt)
		}

		// Warning reversal within 3 days while balance is still 0 must NOT
		// downgrade SUSPENDED back to BLOCKED or extend suspend_time.
		f.clock.Advance(time.Hour)
		f.wantResult(f.webhookResult(paddle.EventAdjustmentUpdated, dispute("chargeback_warning_reverse")), webhookIgnored)
		afterReverse := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
		if !afterReverse.BlockedSince.Equal(blockedAt) || afterReverse.Sequence != suspended.Sequence {
			t.Fatalf("after warning reverse = %+v, want unchanged suspension %+v", afterReverse, suspended)
		}

		// Full recovery (positive balance + active subscription) returns to ALLOWED.
		f.clock.Advance(time.Hour)
		f.buyRecorded(acct, "txn_topup", 1000)
		resumed := f.wantStatus(org, StatusAllowed, ReasonNone)
		if resumed.Sequence <= suspended.Sequence {
			t.Fatalf("resumed sequence %d <= suspended sequence %d", resumed.Sequence, suspended.Sequence)
		}
		f.checkInvariant(acct)
	})

	t.Run("chargeback_reverse_while_balance_remains_non_positive", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.buyRecorded(acct, "txn_buy", 1000)
		org := f.link(acct, "Debt Chargeback Reverse Org")
		f.wantStatus(org, StatusAllowed, ReasonNone)

		// Create -$10 debt so reversing a $10 chargeback still leaves balance <= 0.
		f.clock.Advance(time.Hour)
		blockedAt := f.s.timestamp()
		f.deduct(acct, 20*usd)
		f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)

		// Chargeback removes $10 (balance -$20) and suspends immediately.
		f.clock.Advance(time.Hour)
		f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookApplied)
		suspended := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
		if !suspended.BlockedSince.Equal(blockedAt) {
			t.Fatalf("blocked_since = %v, want %v", suspended.BlockedSince, blockedAt)
		}

		// Chargeback reversal clears chargeback exposure but leaves balance at -$10.
		// The recorded immediate suspension deadline must be preserved until recovery.
		f.clock.Advance(time.Hour)
		f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookApplied)
		afterReverse := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
		if !afterReverse.BlockedSince.Equal(blockedAt) || afterReverse.Sequence != suspended.Sequence {
			t.Fatalf("after chargeback reverse = %+v, want unchanged suspension %+v", afterReverse, suspended)
		}

		// Paying off debt to a positive balance restores ALLOWED.
		f.clock.Advance(time.Hour)
		f.buyRecorded(acct, "txn_topup", 2000)
		resumed := f.wantStatus(org, StatusAllowed, ReasonNone)
		if resumed.Sequence <= suspended.Sequence {
			t.Fatalf("resumed sequence %d <= suspended sequence %d", resumed.Sequence, suspended.Sequence)
		}
		f.checkInvariant(acct)
	})
}

func TestChargebackWarningReverseLocksAccountBeforeDecisionTime(t *testing.T) {
	t.Parallel()

	t.Run("credit_expires_during_lock_wait", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.buyRecorded(acct, "txn_buy", 1000)
		org := f.link(acct, "Expiry Lock Wait Org")
		f.wantStatus(org, StatusAllowed, ReasonNone)

		expire := f.grantExpireTime("txn_buy")
		f.clock.Set(expire.Add(-2 * time.Minute))
		f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning")), webhookIgnored)
		suspended := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)

		f.clock.Set(expire.Add(-time.Minute))
		holderPID, release := f.holdAccountLock(acct)
		status := startWorker(t, ctx(), release, func(context.Context) int {
			return f.webhook(paddle.EventAdjustmentUpdated, dispute("chargeback_warning_reverse"))
		})
		f.waitForAccountLockWait(holderPID)
		f.clock.Set(expire.Add(time.Minute))
		release()
		if code := <-status; code != http.StatusOK {
			t.Fatalf("webhook status = %d, want %d", code, http.StatusOK)
		}

		got := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
		if !got.BlockedSince.Equal(*suspended.BlockedSince) || got.Sequence != suspended.Sequence {
			t.Fatalf("after warning reverse across expiry = %+v, want unchanged suspension %+v", got, suspended)
		}
		f.checkInvariant(acct)
	})

	t.Run("scheduled_cancellation_due_during_lock_wait", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.buyRecorded(acct, "txn_buy", 1000)
		cancelAt := f.clock.Now().Add(24 * time.Hour)
		if _, err := f.db.Pool.Exec(ctx(), `UPDATE subscriptions
			SET cancel_at_period_end = true, current_period_end = $2
			WHERE billing_account_id = $1`, acct, cancelAt); err != nil {
			t.Fatal(err)
		}
		org := f.link(acct, "Cancel Lock Wait Org")
		f.wantStatus(org, StatusAllowed, ReasonNone)

		f.clock.Set(cancelAt.Add(-2 * time.Minute))
		f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning")), webhookIgnored)
		suspended := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)

		f.clock.Set(cancelAt.Add(-time.Minute))
		holderPID, release := f.holdAccountLock(acct)
		status := startWorker(t, ctx(), release, func(context.Context) int {
			return f.webhook(paddle.EventAdjustmentUpdated, dispute("chargeback_warning_reverse"))
		})
		f.waitForAccountLockWait(holderPID)
		f.clock.Set(cancelAt.Add(time.Minute))
		release()
		if code := <-status; code != http.StatusOK {
			t.Fatalf("webhook status = %d, want %d", code, http.StatusOK)
		}

		got := f.wantSuspendedImmediately(org, ReasonNoActiveSubscription)
		if !got.BlockedSince.Equal(*suspended.BlockedSince) || got.Sequence <= suspended.Sequence {
			t.Fatalf("after warning reverse across cancellation = %+v, want suspended with reason %s and sequence > %d",
				got, ReasonNoActiveSubscription, suspended.Sequence)
		}
		f.checkInvariant(acct)
	})
}

func TestDirectChargebackSuspendsImmediatelyAndRecovers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		recover func(f *fixture, acct string)
	}{
		{
			name: "top_up",
			recover: func(f *fixture, acct string) {
				f.buyRecorded(acct, "txn_topup", 1000)
			},
		},
		{
			name: "chargeback_reverse",
			recover: func(f *fixture, acct string) {
				f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookApplied)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			f.buyRecorded(acct, "txn_buy", 1000)
			org := f.link(acct, "Direct Chargeback Org")
			f.wantStatus(org, StatusAllowed, ReasonNone)

			f.clock.Advance(time.Hour)
			chargebackAt := f.s.timestamp()
			f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookApplied)

			suspended := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
			if !suspended.BlockedSince.Equal(chargebackAt) {
				t.Fatalf("blocked_since = %v, want %v", suspended.BlockedSince, chargebackAt)
			}

			f.clock.Advance(time.Hour)
			tc.recover(f, acct)
			resumed := f.wantStatus(org, StatusAllowed, ReasonNone)
			if resumed.Sequence <= suspended.Sequence {
				t.Fatalf("resumed sequence %d <= suspended sequence %d", resumed.Sequence, suspended.Sequence)
			}
			// If the chargeback remains unreversed (recovered via top-up), a
			// later drop to non-positive balance also suspends immediately.
			if tc.name == "top_up" {
				f.clock.Advance(time.Hour)
				f.deduct(acct, 10*usd)
				f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
			}
			f.checkInvariant(acct)
		})
	}
}

func TestBlockedOrgTransitionsImmediatelyToSuspendedOnDisputeOrChargeback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		event func(f *fixture)
	}{
		{
			name: "chargeback_warning",
			event: func(f *fixture) {
				f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning")), webhookIgnored)
			},
		},
		{
			name: "chargeback",
			event: func(f *fixture) {
				f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookApplied)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			f.buyRecorded(acct, "txn_buy", 1000)
			org := f.link(acct, "Grace Period Org")
			f.wantStatus(org, StatusAllowed, ReasonNone)

			// Exhaust credit to enter the normal 72-hour BLOCKED grace period.
			f.clock.Advance(time.Hour)
			blockedAt := f.s.timestamp()
			f.deduct(acct, 10*usd)
			blocked := f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
			if !blocked.BlockedSince.Equal(blockedAt) {
				t.Fatalf("blocked_since = %v, want %v", blocked.BlockedSince, blockedAt)
			}

			// Within the 72-hour grace period, a dispute or chargeback arrives.
			f.clock.Advance(time.Hour)
			tc.event(f)

			suspended := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
			if !suspended.BlockedSince.Equal(blockedAt) || suspended.Sequence <= blocked.Sequence {
				t.Fatalf("suspended = %+v, want blocked_since=%v and sequence > %d", suspended, blockedAt, blocked.Sequence)
			}
			f.checkInvariant(acct)
		})
	}
}

func TestOutOfOrderChargebackWarningBeforeGrantSuspendsImmediately(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buyRecorded(acct, "txn_existing", 1000)
	org := f.link(acct, "Out Of Order Org")
	f.wantStatus(org, StatusAllowed, ReasonNone)

	// Warning arrives before transaction.completed creates the recorded grant.
	f.clock.Advance(time.Hour)
	f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning")), webhookIgnored)
	// No grant for txn_buy exists yet, so org remains ALLOWED.
	f.wantStatus(org, StatusAllowed, ReasonNone)

	// When transaction.completed creates the recorded grant, SyncStatuses sees
	// the open dispute and immediately suspends the linked organization.
	f.clock.Advance(time.Hour)
	grantAt := f.s.timestamp()
	f.buyRecorded(acct, "txn_buy", 1000)

	suspended := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
	if !suspended.BlockedSince.Equal(grantAt) {
		t.Fatalf("blocked_since = %v, want %v", suspended.BlockedSince, grantAt)
	}
	f.checkInvariant(acct)
}

func TestMetadataOnlyPurchaseDisputeDoesNotImmediatelySuspend(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buy(acct, "txn_buy", 1000)
	org := f.link(acct, "Metadata Org")
	allowed := f.wantStatus(org, StatusAllowed, ReasonNone)

	// Metadata-only chargeback_warning must not suspend linked orgs.
	f.clock.Advance(time.Hour)
	f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning")), webhookIgnored)
	afterWarn := f.wantStatus(org, StatusAllowed, ReasonNone)
	if afterWarn.Sequence != allowed.Sequence {
		t.Fatalf("metadata dispute warning changed sequence: %d -> %d", allowed.Sequence, afterWarn.Sequence)
	}

	// Metadata-only chargeback that zeroes the balance gets the normal 72-hour
	// BLOCKED grace period, not immediate suspension.
	f.clock.Advance(time.Hour)
	f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookApplied)
	f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	f.checkInvariant(acct)
}

func TestReadOrganizationBillingDetectsImmediateSuspension(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buyRecorded(acct, "txn_buy", 1000)
	org := f.link(acct, "Read Refresh Org")

	// Enter BLOCKED state with normal 72-hour grace period.
	f.clock.Advance(time.Hour)
	blockedAt := f.s.timestamp()
	f.deduct(acct, 10*usd)
	blocked := f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)

	// Seed an open dispute row directly without running SyncStatuses so the
	// link is still persisted as BLOCKED with the same status reason.
	f.clock.Advance(time.Hour)
	if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO payment_disputes (dispute_id, order_id, open, update_time)
		VALUES ('txn_buy', 'txn_buy', true, $1)`, f.s.timestamp()); err != nil {
		t.Fatal(err)
	}

	snap, ok, err := f.s.ReadOrganizationBilling(ctx(), "ownsand", org)
	if err != nil || !ok {
		t.Fatalf("ReadOrganizationBilling = %+v, ok=%t, err=%v", snap, ok, err)
	}
	if snap.Status.Status != StatusSuspended || snap.Status.Reason != ReasonNonPositiveBalance ||
		!snap.Status.BlockedSince.Equal(blockedAt) || !snap.Status.SuspendTime.Equal(blockedAt) ||
		snap.Status.Sequence <= blocked.Sequence {
		t.Fatalf("ReadOrganizationBilling status = %+v, want immediate suspension at %v", snap.Status, blockedAt)
	}
}

func TestReconcilePreExistingDisputeAndChargebackLinks(t *testing.T) {
	t.Parallel()

	// Pre-existing open recorded dispute on an ALLOWED link is reconciled by
	// SuspendDue (worker sweep), ListStatusChanges, CurrentStatuses, and
	// LinkedOrganizations.
	for _, trigger := range []string{"suspend_due", "list_status_changes", "current_statuses", "linked_organizations"} {
		t.Run("open_dispute_allowed/"+trigger, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			f.buyRecorded(acct, "txn_buy", 1000)
			org := f.link(acct, "PreExisting Dispute Org")
			allowed := f.wantStatus(org, StatusAllowed, ReasonNone)

			// Seed an open dispute directly, simulating state persisted before
			// immediate dispute suspension was enabled.
			f.clock.Advance(time.Hour)
			reconcileAt := f.s.timestamp()
			if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO payment_disputes (dispute_id, order_id, open, update_time)
				VALUES ('txn_buy', 'txn_buy', true, $1)`, reconcileAt); err != nil {
				t.Fatal(err)
			}

			switch trigger {
			case "suspend_due":
				if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
					t.Fatal(err)
				}
			case "list_status_changes":
				page, err := f.s.ListStatusChanges(ctx(), "ownsand", allowed.Sequence, 10)
				if err != nil {
					t.Fatal(err)
				}
				if len(page) != 1 || page[0].OrganizationID != org || page[0].Status != StatusSuspended {
					t.Fatalf("ListStatusChanges = %+v, want suspended %s", page, org)
				}
			case "current_statuses":
				statuses, err := f.s.CurrentStatuses(ctx(), "ownsand", []string{org})
				if err != nil {
					t.Fatal(err)
				}
				if len(statuses) != 1 || statuses[0].Status != StatusSuspended {
					t.Fatalf("CurrentStatuses = %+v, want suspended %s", statuses, org)
				}
			case "linked_organizations":
				statuses, err := f.s.LinkedOrganizations(ctx(), acct, time.Time{}, "00000000-0000-0000-0000-000000000000", false, 10, nil)
				if err != nil {
					t.Fatal(err)
				}
				if len(statuses) != 1 || statuses[0].Status != StatusSuspended {
					t.Fatalf("LinkedOrganizations = %+v, want suspended %s", statuses, org)
				}
			}

			suspended := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
			if !suspended.BlockedSince.Equal(reconcileAt) || suspended.Sequence <= allowed.Sequence {
				t.Fatalf("suspended = %+v, want blocked_since=%v and sequence > %d", suspended, reconcileAt, allowed.Sequence)
			}
		})
	}

	// Pre-existing unreversed recorded chargeback on a BLOCKED link is
	// reconciled by SuspendDue and ListStatusChanges, while an ALLOWED link
	// with an unreversed recorded chargeback stays ALLOWED.
	for _, trigger := range []string{"suspend_due", "list_status_changes"} {
		t.Run("unreversed_chargeback_blocked/"+trigger, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			f.buyRecorded(acct, "txn_buy", 1000)
			org := f.link(acct, "PreExisting Chargeback Org")

			// Create a real chargeback so chargeback exposure > 0, then top up
			// to test an ALLOWED link with unreversed exposure first.
			f.clock.Advance(time.Hour)
			f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookApplied)
			f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)

			// Recover via top-up: exposure remains > 0, link is ALLOWED.
			f.clock.Advance(time.Hour)
			f.buyRecorded(acct, "txn_topup", 1000)
			allowed := f.wantStatus(org, StatusAllowed, ReasonNone)

			// Neither SuspendDue nor ListStatusChanges should alter an ALLOWED
			// link that merely has historical unreversed chargeback exposure.
			if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
				t.Fatal(err)
			}
			if page, err := f.s.ListStatusChanges(ctx(), "ownsand", allowed.Sequence, 10); err != nil || len(page) != 0 {
				t.Fatalf("ListStatusChanges on ALLOWED with unreversed chargeback = %+v, err=%v", page, err)
			}

			// Simulate a pre-deployment BLOCKED link (72-hour grace period) on
			// the same account with non-positive balance and unreversed
			// chargeback exposure.
			f.clock.Advance(time.Hour)
			blockedAt := f.s.timestamp()
			f.deduct(acct, 10*usd)
			f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
			if _, err := f.db.Pool.Exec(ctx(), `UPDATE organization_links
				SET billing_status = 'blocked', suspend_time = blocked_since + interval '72 hours'
				WHERE organization_id = $1 AND unlink_time IS NULL`, org); err != nil {
				t.Fatal(err)
			}
			blocked := f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)

			f.clock.Advance(time.Hour)
			switch trigger {
			case "suspend_due":
				if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
					t.Fatal(err)
				}
			case "list_status_changes":
				page, err := f.s.ListStatusChanges(ctx(), "ownsand", blocked.Sequence, 10)
				if err != nil {
					t.Fatal(err)
				}
				if len(page) != 1 || page[0].OrganizationID != org || page[0].Status != StatusSuspended {
					t.Fatalf("ListStatusChanges = %+v, want suspended %s", page, org)
				}
			}

			suspended := f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)
			if !suspended.BlockedSince.Equal(blockedAt) || suspended.Sequence <= blocked.Sequence {
				t.Fatalf("suspended = %+v, want blocked_since=%v and sequence > %d", suspended, blockedAt, blocked.Sequence)
			}
		})
	}

	// Metadata-only disputes are not reconciled into suspension.
	t.Run("metadata_dispute_not_reconciled", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.buy(acct, "txn_buy", 1000)
		org := f.link(acct, "Metadata Dispute Org")
		allowed := f.wantStatus(org, StatusAllowed, ReasonNone)

		f.clock.Advance(time.Hour)
		if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO payment_disputes (dispute_id, order_id, open, update_time)
			VALUES ('txn_buy', 'txn_buy', true, $1)`, f.s.timestamp()); err != nil {
			t.Fatal(err)
		}

		if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
			t.Fatal(err)
		}
		if page, err := f.s.ListStatusChanges(ctx(), "ownsand", allowed.Sequence, 10); err != nil || len(page) != 0 {
			t.Fatalf("ListStatusChanges = %+v, err=%v; want no change for metadata dispute", page, err)
		}
		f.wantStatus(org, StatusAllowed, ReasonNone)
	})
}

func TestImmediateSuspensionNotificationsDescribeCause(t *testing.T) {
	t.Parallel()

	t.Run("chargeback_warning_with_positive_balance", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.buyRecorded(acct, "txn_buy", 1000)
		org := f.link(acct, "Dispute Notice Org")
		f.wantStatus(org, StatusAllowed, ReasonNone)

		f.clock.Advance(time.Hour)
		f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning")), webhookIgnored)
		f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)

		if err := f.s.DeliverNotifications(ctx()); err != nil {
			t.Fatal(err)
		}
		var suspended []email.Message
		for _, m := range f.email.Messages() {
			if m.Kind == email.KindOrganizationSuspended {
				suspended = append(suspended, m)
			}
		}
		if len(suspended) == 0 {
			t.Fatal("no suspension notification sent for chargeback_warning")
		}
		for _, msg := range suspended {
			if msg.Subject != "A linked organization was suspended for a payment dispute" {
				t.Errorf("subject = %q", msg.Subject)
			}
			for _, body := range []string{msg.Text, html.UnescapeString(msg.HTML)} {
				for _, want := range []string{
					`OwnSand organization "Dispute Notice Org" (` + org + ") was suspended immediately because of an open payment dispute.",
					"a recorded purchase on the billing account had an open payment dispute.",
					"Access remains suspended until the payment dispute is resolved, the billing account has an active subscription, and its credit balance is positive.",
				} {
					if !strings.Contains(body, want) {
						t.Errorf("body lacks %q:\n%s", want, body)
					}
				}
				for _, forbid := range []string{"after 3 days of non-payment", "0 credits or less"} {
					if strings.Contains(body, forbid) {
						t.Errorf("body unexpectedly contains %q:\n%s", forbid, body)
					}
				}
			}
		}
	})

	t.Run("direct_chargeback_non_positive_balance", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.buyRecorded(acct, "txn_buy", 1000)
		org := f.link(acct, "Chargeback Notice Org")
		f.wantStatus(org, StatusAllowed, ReasonNone)

		f.clock.Advance(time.Hour)
		f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookApplied)
		f.wantSuspendedImmediately(org, ReasonNonPositiveBalance)

		if err := f.s.DeliverNotifications(ctx()); err != nil {
			t.Fatal(err)
		}
		var suspended []email.Message
		for _, m := range f.email.Messages() {
			if m.Kind == email.KindOrganizationSuspended {
				suspended = append(suspended, m)
			}
		}
		if len(suspended) == 0 {
			t.Fatal("no suspension notification sent for direct chargeback")
		}
		for _, msg := range suspended {
			if msg.Subject != "A linked organization was suspended for non-payment" {
				t.Errorf("subject = %q", msg.Subject)
			}
			for _, body := range []string{msg.Text, html.UnescapeString(msg.HTML)} {
				for _, want := range []string{
					`OwnSand organization "Chargeback Notice Org" (` + org + ") was suspended immediately because of an unreversed chargeback.",
					"the billing account's credit balance was 0 credits or less and a recorded purchase had an unreversed chargeback.",
					"If the suspension is still active, check the subscription and credit balance to restore access.",
				} {
					if !strings.Contains(body, want) {
						t.Errorf("body lacks %q:\n%s", want, body)
					}
				}
				if strings.Contains(body, "after 3 days of non-payment") {
					t.Errorf("body unexpectedly mentions 3 days of non-payment:\n%s", body)
				}
			}
		}
	})
}
