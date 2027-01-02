// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

func newTestKey(t *testing.T) string {
	t.Helper()
	key, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func (f *fixture) manualTopUpAmount(acct, key string, amount int64) error {
	f.t.Helper()
	return f.s.CreateTopUp(ctx(), acct, "admin-user", key, amount, TopUpNewCharge, func(pgx.Tx) error { return nil }, nil, nil)
}

func (f *fixture) updateAutoTopUpErr(acct string, enabled bool, threshold, amount, capAmount int64) error {
	f.t.Helper()
	return f.db.InTx(ctx(), func(tx pgx.Tx) error {
		_, err := UpdateAutoTopUp(ctx(), tx, acct, autoSettings(enabled, threshold, amount, capAmount), f.s.timestamp())
		return err
	})
}

func TestNewAccountManualTopUpSingleLimit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buyRecorded(acct, "txn_sub_init", 1000)

	// New account allows up to $100 per manual top-up and rejects $100.01.
	wantConnectCode(t, "manual top-up above new-account single limit",
		f.manualTopUpAmount(acct, newTestKey(t), 100*usd+MicrosPerCent), connect.CodeFailedPrecondition)
	if got := len(f.paddle.Charges()); got != 0 {
		t.Fatalf("Paddle charges after rejection = %d, want 0", got)
	}

	key := newTestKey(t)
	if err := f.manualTopUpAmount(acct, key, 100*usd); err != nil {
		t.Fatalf("manual top-up at $100 limit: %v", err)
	}
	if got := len(f.paddle.Charges()); got != 1 {
		t.Fatalf("Paddle charges = %d, want 1", got)
	}
	// Idempotency replay of an already-recorded top-up is never blocked by limits.
	if err := f.manualTopUpAmount(acct, key, 100*usd); err != nil {
		t.Fatalf("idempotency replay: %v", err)
	}
	if got := len(f.paddle.Charges()); got != 1 {
		t.Fatalf("Paddle charges after replay = %d, want 1", got)
	}
}

func TestNewAccountMonthlyTopUpCapAcrossManualAndAuto(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.clock.Set(time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC))
	acct := f.account()
	f.activate(acct)
	f.buyRecorded(acct, "txn_sub_init", 1000)

	// Two $100 manual top-ups ($200 total) succeed in the same UTC month.
	firstKey := newTestKey(t)
	if err := f.manualTopUpAmount(acct, firstKey, 100*usd); err != nil {
		t.Fatalf("first $100 top-up: %v", err)
	}
	f.completeCharge(f.paddle.Charges()[0], 10_000)

	secondKey := newTestKey(t)
	if err := f.manualTopUpAmount(acct, secondKey, 100*usd); err != nil {
		t.Fatalf("second $100 top-up: %v", err)
	}
	f.completeCharge(f.paddle.Charges()[1], 10_000)

	// A third $25 manual top-up in the same UTC month is rejected.
	wantConnectCode(t, "third top-up in same UTC month",
		f.manualTopUpAmount(acct, newTestKey(t), 25*usd), connect.CodeFailedPrecondition)
	// Replay of the second key still succeeds even though the monthly cap is full.
	if err := f.manualTopUpAmount(acct, secondKey, 100*usd); err != nil {
		t.Fatalf("replay when monthly cap is full: %v", err)
	}

	// Enable auto top-up within new-account settings; the combined monthly cap
	// is already full so a usage deduction below threshold does not queue one.
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 200*usd)
	if res := f.deduct(acct, 205*usd); res.AutoTopUpQueued {
		t.Fatal("auto top-up queued although manual top-ups used the $200 new-account monthly cap")
	}

	// Next UTC month resets the combined monthly cap (use a month start still
	// within 14 days of a fresh account to verify the monthly reset itself).
	acct2 := f.account()
	f.clock.Set(time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC))
	f.activate(acct2)
	f.buyRecorded(acct2, "txn_sub_init_2", 1000)
	if err := f.manualTopUpAmount(acct2, newTestKey(t), 100*usd); err != nil {
		t.Fatalf("May first $100 top-up: %v", err)
	}
	if err := f.manualTopUpAmount(acct2, newTestKey(t), 100*usd); err != nil {
		t.Fatalf("May second $100 top-up: %v", err)
	}
	wantConnectCode(t, "May third top-up",
		f.manualTopUpAmount(acct2, newTestKey(t), 25*usd), connect.CodeFailedPrecondition)

	// Move to June 1 (4 days after first grant -> still immature, but new UTC month).
	f.clock.Set(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	if err := f.manualTopUpAmount(acct2, newTestKey(t), 100*usd); err != nil {
		t.Fatalf("June $100 manual top-up: %v", err)
	}
	// Auto top-up of $100 also shares the $200 June combined cap.
	f.enableAutoTopUp(acct2, 10*usd, 100*usd, 200*usd)
	if res := f.deduct(acct2, 5*usd); !res.AutoTopUpQueued {
		t.Fatal("June $100 auto top-up should fit within $200 combined cap")
	}
	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	// Now June has $100 manual + $100 auto = $200 -> another $25 manual top-up fails.
	wantConnectCode(t, "June manual top-up after $100 manual + $100 auto",
		f.manualTopUpAmount(acct2, newTestKey(t), 25*usd), connect.CodeFailedPrecondition)
}

func TestNewAccountMonthlyCapFailedAndTimedOutSemantics(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buyRecorded(acct, "txn_sub_init", 1000)

	// A declined manual top-up does not consume the $200 monthly cap.
	f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusBadRequest, Code: paddle.CodePaymentDeclined})
	wantConnectCode(t, "declined $100 top-up",
		f.manualTopUpAmount(acct, newTestKey(t), 100*usd), connect.CodeFailedPrecondition)
	wantConnectCode(t, "second declined $100 top-up",
		f.manualTopUpAmount(acct, newTestKey(t), 100*usd), connect.CodeFailedPrecondition)
	f.paddle.FailCharges(nil)

	// Two successful $100 top-ups still fit in the same month, except first
	// let's make the first one time out and verify it DOES hold its reservation.
	if err := f.manualTopUpAmount(acct, newTestKey(t), 100*usd); err != nil {
		t.Fatalf("first $100 top-up: %v", err)
	}
	firstCharge := f.paddle.Charges()[len(f.paddle.Charges())-1]
	firstTopUpID := paddletest.ChargeTopUpID(firstCharge)
	f.clock.Advance(TopUpTimeout + time.Minute)
	if err := f.s.TimeOutTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	wantStatuses(t, "after timeout", f.topUpStatuses(acct),
		"failed:payment_declined", "failed:payment_declined", "failed:timed_out")

	// The timed-out $100 top-up still reserves $100, so one more $100 top-up fits...
	if err := f.manualTopUpAmount(acct, newTestKey(t), 100*usd); err != nil {
		t.Fatalf("second $100 top-up alongside timed-out charge: %v", err)
	}
	// ...and a third $25 top-up is blocked by the $200 cap.
	wantConnectCode(t, "blocked by timed-out reservation",
		f.manualTopUpAmount(acct, newTestKey(t), 25*usd), connect.CodeFailedPrecondition)

	// A verified payment_failed webhook for the timed-out top-up releases its reservation.
	if code := f.webhook(paddle.EventTransactionPaymentFailed, paddletest.Transaction(paddletest.TransactionData{
		ID: f.paddle.NewID("txn"), Origin: paddle.OriginSubscriptionCharge, TopUpID: firstTopUpID,
		SubtotalCents: 10_000,
	})); code != http.StatusOK {
		t.Fatalf("payment_failed webhook status = %d, want 200", code)
	}
	if err := f.manualTopUpAmount(acct, newTestKey(t), 100*usd); err != nil {
		t.Fatalf("top-up after timed-out charge confirmed failed: %v", err)
	}
}

func TestNewAccountMaturityAfter14Days(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buyRecorded(acct, "txn_first_paid", 1000)

	// Just before 14 days, account is still subject to new-account limits.
	f.clock.Advance(NewAccountMaturityAge - time.Second)
	wantConnectCode(t, "1 second before maturity",
		f.manualTopUpAmount(acct, newTestKey(t), 150*usd), connect.CodeFailedPrecondition)

	// At exactly 14 days, single > $100 and monthly > $200 are unlocked.
	f.clock.Advance(time.Second)
	if err := f.manualTopUpAmount(acct, newTestKey(t), 500*usd); err != nil {
		t.Fatalf("mature $500 manual top-up: %v", err)
	}
	if err := f.manualTopUpAmount(acct, newTestKey(t), 1_000*usd); err != nil {
		t.Fatalf("mature $1,000 manual top-up: %v", err)
	}
}

func TestMetadataOnlyGrantDoesNotGrantMaturity(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)

	// Metadata-only purchase (no recorded checkout/subscription/top-up match).
	f.buy(acct, "txn_metadata_only", 1000)
	f.clock.Advance(NewAccountMaturityAge + 24*time.Hour)

	wantConnectCode(t, "manual top-up with only old metadata grant",
		f.manualTopUpAmount(acct, newTestKey(t), 150*usd), connect.CodeFailedPrecondition)
	wantConnectCode(t, "auto top-up settings with only old metadata grant",
		f.updateAutoTopUpErr(acct, true, 10*usd, 150*usd, 300*usd), connect.CodeFailedPrecondition)

	// Once a recorded grant reaches 14 days, maturity unlocks.
	f.buyRecorded(acct, "txn_recorded_paid", 1000)
	f.clock.Advance(NewAccountMaturityAge)
	if err := f.manualTopUpAmount(acct, newTestKey(t), 150*usd); err != nil {
		t.Fatalf("manual top-up after recorded grant matures: %v", err)
	}
}

func TestUnreversedChargebackRevertsAccountToNewAccountLimits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buyRecorded(acct, "txn_initial", 5000)
	f.clock.Advance(NewAccountMaturityAge)

	// Account is mature.
	if err := f.updateAutoTopUpErr(acct, true, 10*usd, 500*usd, 1_000*usd); err != nil {
		t.Fatalf("mature auto top-up settings: %v", err)
	}

	// A regular refund does NOT revert maturity.
	f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated,
		paddletest.Adjustment("adj_refund", "refund", "approved", "txn_initial", 1000)), webhookApplied)
	if err := f.manualTopUpAmount(acct, newTestKey(t), 150*usd); err != nil {
		t.Fatalf("manual top-up after normal refund: %v", err)
	}

	// A chargeback on a metadata-only grant does NOT revert maturity.
	f.buy(acct, "txn_meta", 2000)
	f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated,
		paddletest.Adjustment("adj_meta_cb", "chargeback", "approved", "txn_meta", 2000)), webhookApplied)
	if err := f.manualTopUpAmount(acct, newTestKey(t), 150*usd); err != nil {
		t.Fatalf("manual top-up after metadata-only chargeback: %v", err)
	}

	// An unreversed chargeback on a recorded grant reverts the account to new-account limits.
	f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated,
		paddletest.Adjustment("adj_cb", "chargeback", "approved", "txn_initial", 2000)), webhookApplied)
	wantConnectCode(t, "manual top-up during unreversed chargeback",
		f.manualTopUpAmount(acct, newTestKey(t), 150*usd), connect.CodeFailedPrecondition)
	wantConnectCode(t, "auto top-up settings during unreversed chargeback",
		f.updateAutoTopUpErr(acct, true, 10*usd, 150*usd, 300*usd), connect.CodeFailedPrecondition)

	// Partial chargeback reversal still leaves exposure > 0, so limits remain active.
	f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated,
		paddletest.Adjustment("adj_rev_partial", "chargeback_reverse", "approved", "txn_initial", 1000)), webhookApplied)
	wantConnectCode(t, "manual top-up after partial chargeback reversal",
		f.manualTopUpAmount(acct, newTestKey(t), 150*usd), connect.CodeFailedPrecondition)

	// Full chargeback reversal clears exposure and restores maturity.
	f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated,
		paddletest.Adjustment("adj_rev_rest", "chargeback_reverse", "approved", "txn_initial", 1000)), webhookApplied)
	if err := f.manualTopUpAmount(acct, newTestKey(t), 150*usd); err != nil {
		t.Fatalf("manual top-up after full chargeback reversal: %v", err)
	}
	if err := f.updateAutoTopUpErr(acct, true, 10*usd, 500*usd, 1_000*usd); err != nil {
		t.Fatalf("auto top-up settings after full chargeback reversal: %v", err)
	}
}

func TestAutoTopUpNewAccountLimits(t *testing.T) {
	t.Parallel()

	t.Run("UpdateAutoTopUp enforces limits only when enabled", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.buyRecorded(acct, "txn_sub", 1000)

		wantConnectCode(t, "enabled amount > $100",
			f.updateAutoTopUpErr(acct, true, 10*usd, 100*usd+MicrosPerCent, 200*usd), connect.CodeFailedPrecondition)
		wantConnectCode(t, "enabled monthly cap > $200",
			f.updateAutoTopUpErr(acct, true, 10*usd, 100*usd, 200*usd+MicrosPerCent), connect.CodeFailedPrecondition)
		// Disabling with large values is still allowed.
		if err := f.updateAutoTopUpErr(acct, false, 10*usd, 500*usd, 1_000*usd); err != nil {
			t.Fatalf("disabled large settings: %v", err)
		}
		// Exact new-account maximums succeed.
		if err := f.updateAutoTopUpErr(acct, true, 10*usd, 100*usd, 200*usd); err != nil {
			t.Fatalf("enabled at new-account maximums: %v", err)
		}
	})

	t.Run("queueAutoTopUp skips when chargeback reverts mature account with large auto amount", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.buyRecorded(acct, "txn_sub", 5000)
		f.clock.Advance(NewAccountMaturityAge)
		f.enableAutoTopUp(acct, 10*usd, 200*usd, 1_000*usd)

		// Chargeback reverts maturity while auto amount is $200.
		f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated,
			paddletest.Adjustment("adj_cb", "chargeback", "approved", "txn_sub", 2000)), webhookApplied)

		if res := f.deduct(acct, 25*usd); res.AutoTopUpQueued {
			t.Fatal("auto top-up queued despite new-account single limit after chargeback")
		}
		if got := len(f.paddle.Charges()); got != 0 {
			t.Fatalf("charges = %d, want 0", got)
		}
	})

	t.Run("claimAutoTopUp fails cleanly when monthly cap filled after queueing", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.buyRecorded(acct, "txn_sub", 2000)
		f.enableAutoTopUp(acct, 10*usd, 50*usd, 200*usd)

		// Queue a $50 auto top-up while monthly total is $0.
		if res := f.deduct(acct, 15*usd); !res.AutoTopUpQueued {
			t.Fatal("auto top-up was not queued")
		}
		// Before claim, manual top-ups consume $175 of the $200 monthly cap
		// (remember: pending $50 auto top-up already reserves $50, so a $150
		// manual top-up fits if it's <= $100 each: $75 + $75 = $150 -> total
		// $200; to exceed $200 at claim, test with $100 manual + $75 manual
		// after setting the pending auto top-up to $50 — wait: CreateTopUp
		// counts pending auto top-ups too! So let's test BOTH:
		// 1) CreateTopUp sees the pending $50 auto top-up and blocks $100 + $75!
		// 2) A $150 auto top-up queued while mature, then chargeback arrives before claim!).
		if err := f.manualTopUpAmount(acct, newTestKey(t), 100*usd); err != nil {
			t.Fatalf("$100 manual top-up alongside $50 pending auto: %v", err)
		}
		// $50 pending auto + $100 manual = $150, so a $75 manual top-up is rejected.
		wantConnectCode(t, "manual top-up exceeding combined cap with pending auto",
			f.manualTopUpAmount(acct, newTestKey(t), 75*usd), connect.CodeFailedPrecondition)

		// Simulate a race or month-boundary shift where an earlier month's
		// queued $50 auto top-up is claimed in a new UTC month that already
		// has $175 in manual top-ups.
		nextMonth := MonthStart(f.clock.Now()).AddDate(0, 1, 0)
		// Keep account immature by setting first grant create_time near nextMonth.
		if _, err := f.db.Pool.Exec(ctx(), `UPDATE credit_grants SET create_time = $2 WHERE billing_account_id = $1`,
			acct, nextMonth.Add(-24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		f.clock.Set(nextMonth.Add(time.Hour))
		// In nextMonth, pending auto top-up still has cap_time in the previous month,
		// so two manual top-ups of $100 and $75 succeed in nextMonth.
		if err := f.manualTopUpAmount(acct, newTestKey(t), 100*usd); err != nil {
			t.Fatalf("nextMonth $100 manual top-up: %v", err)
		}
		if err := f.manualTopUpAmount(acct, newTestKey(t), 75*usd); err != nil {
			t.Fatalf("nextMonth $75 manual top-up: %v", err)
		}

		chargesBefore := len(f.paddle.Charges())
		if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
			t.Fatal(err)
		}
		if got := len(f.paddle.Charges()); got != chargesBefore {
			t.Fatalf("Paddle charges after claim = %d, want unchanged %d", got, chargesBefore)
		}
		// Verify the auto top-up failed with new_account_limit and did not count as a failure.
		var status TopUpStatus
		var reason FailureReason
		if err := f.db.Pool.QueryRow(ctx(), `SELECT status, COALESCE(failure_reason, '') FROM top_ups
			WHERE billing_account_id = $1 AND kind = 'auto'`, acct).Scan(&status, &reason); err != nil {
			t.Fatal(err)
		}
		if status != TopUpFailed || reason != FailureNewAccountLimit {
			t.Fatalf("auto top-up = %s:%s, want failed:new_account_limit", status, reason)
		}
		st, err := loadSettings(ctx(), f.db.Pool, acct)
		if err != nil || !st.AutoEnabled || st.ConsecutiveFailures != 0 {
			t.Fatalf("settings after new_account_limit failure = %+v, %v; want enabled with 0 failures", st, err)
		}
		if err := f.s.DeliverNotifications(ctx()); err != nil {
			t.Fatal(err)
		}
		for _, m := range f.email.Messages() {
			if m.Kind == "payment_failed" || m.Kind == "auto_top_up_disabled" {
				t.Fatalf("unexpected failure email sent: %+v", m)
			}
		}
	})

	t.Run("claimAutoTopUp fails cleanly when chargeback reverts mature account after queueing", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.buyRecorded(acct, "txn_sub", 5000)
		f.clock.Advance(NewAccountMaturityAge)
		f.enableAutoTopUp(acct, 10*usd, 150*usd, 500*usd)

		// Queue $150 auto top-up while mature.
		if res := f.deduct(acct, 45*usd); !res.AutoTopUpQueued {
			t.Fatal("mature auto top-up was not queued")
		}
		// Before claim, a chargeback arrives on the recorded grant.
		f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated,
			paddletest.Adjustment("adj_cb_claim", "chargeback", "approved", "txn_sub", 2000)), webhookApplied)

		if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
			t.Fatal(err)
		}
		wantStatuses(t, "after claim following chargeback", f.topUpStatuses(acct),
			fmt.Sprintf("%s:%s", TopUpFailed, FailureNewAccountLimit))
		if got := len(f.paddle.Charges()); got != 0 {
			t.Fatalf("Paddle charges = %d, want 0", got)
		}
		st, err := loadSettings(ctx(), f.db.Pool, acct)
		if err != nil || !st.AutoEnabled || st.ConsecutiveFailures != 0 {
			t.Fatalf("settings = %+v, %v; want enabled with 0 consecutive failures", st, err)
		}
	})
}
