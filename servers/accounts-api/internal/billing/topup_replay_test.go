// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

// wantConnectCode checks that err is a Connect error with the code.
func wantConnectCode(t *testing.T, label string, err error, want connect.Code) {
	t.Helper()
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != want {
		t.Fatalf("%s: error = %v, want code %v", label, err, want)
	}
}

// timeOutTopUps advances the clock past TopUpTimeout and runs the
// time-out task.
func (f *fixture) timeOutTopUps() {
	f.t.Helper()
	f.clock.Advance(TopUpTimeout + time.Minute)
	if err := f.s.TimeOutTopUps(ctx()); err != nil {
		f.t.Fatal(err)
	}
}

// wantCredit checks the number of credit grants and of manual top-up ledger
// entries of the account.
func (f *fixture) wantCredit(acct string, grants, entries int) {
	f.t.Helper()
	var n int
	if err := f.db.Pool.QueryRow(ctx(), `SELECT count(*) FROM credit_grants WHERE billing_account_id = $1`, acct).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	if n != grants {
		f.t.Fatalf("credit grants = %d, want %d", n, grants)
	}
	n = 0
	for _, e := range f.ledger(acct) {
		if e.Kind == LedgerManualTopUp {
			n++
		}
	}
	if n != entries {
		f.t.Fatalf("manual top-up ledger entries = %d, want %d", n, entries)
	}
}

func TestManualTopUpReplayAfterAcceptedChargeTimedOutSucceeds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	telemetry := f.captureBillingTelemetry()
	acct := f.account()
	f.activate(acct)

	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatalf("first CreateTopUp: %v", err)
	}
	wantStatuses(t, "after the charge", f.topUpStatuses(acct), "charged")
	f.timeOutTopUps()
	wantStatuses(t, "after the timeout", f.topUpStatuses(acct), "failed:timed_out")

	// The replay within the idempotency window reports the accepted charge
	// and sends no second one; another amount is still rejected.
	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatalf("replay after the timeout: %v", err)
	}
	_, err := f.s.CreateTopUp(ctx(), acct, "admin-user", topUpKey, 50*usd, TopUpNewCharge, func(pgx.Tx) error { return nil }, nil, nil)
	wantConnectCode(t, "replay with another amount", err, connect.CodeInvalidArgument)
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges = %d, want 1", n)
	}

	// The late verified webhook still adds exactly one grant and one ledger
	// entry; a duplicate delivery adds neither again.
	charge := f.polar.Charges()[0]
	body := polartest.Event("evt_late_top_up", polar.EventOrderPaid, f.clock.Now(),
		polartest.Order(polartest.OrderData{
			ID: f.polar.NewID(), BillingReason: polar.BillingReasonPurchase, ProductID: topUpProductID, TopUpID: polartest.ChargeTopUpID(charge),
			SubtotalCents: 2500, TaxCents: 250,
		}))
	signature := polartest.SignatureHeaders(whSecret, f.clock.Now(), body)
	for range 2 {
		if code := f.deliver(body, signature); code != http.StatusOK {
			t.Fatalf("webhook status %d", code)
		}
	}
	wantStatuses(t, "after the late webhook", f.topUpStatuses(acct), "completed")
	f.wantCredit(acct, 1, 1)
	if got := f.balance(acct); got != 25*usd {
		t.Fatalf("balance = %d, want one credit", got)
	}
	telemetry.wantGrants(t, f.ledger(acct)[0])
	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatalf("replay after the completion: %v", err)
	}
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges after the replays = %d, want 1", n)
	}
}

func TestManualTopUpReplayAfterUnknownResultStaysUnavailable(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.polar.FailCharges(&polartest.Failure{Status: http.StatusBadGateway, Code: "bad_gateway"})

	wantConnectCode(t, "first CreateTopUp", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)
	wantStatuses(t, "after the unknown result", f.topUpStatuses(acct), "unknown")
	wantConnectCode(t, "replay before the timeout", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)

	// The timeout has no evidence that Polar accepted the charge, so the
	// replay is not a success.
	f.polar.Fail("GET /v1/orders/", &polartest.Failure{Status: http.StatusServiceUnavailable, Code: "unavailable"})
	f.timeOutTopUps()
	wantStatuses(t, "after the timeout", f.topUpStatuses(acct), "failed:timed_out")
	wantConnectCode(t, "replay after the timeout", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges = %d, want 1", n)
	}
}

// A row that timed out before the provider_accept_time column existed has no
// evidence of acceptance.
func TestManualTopUpReplayOfLegacyTimedOutRowIsUnavailable(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	sub := f.activate(acct)
	now := f.clock.Now()
	if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO top_ups (top_up_id, billing_account_id, kind, idempotency_key, actor_user_id,
			amount_usd_micros, status, failure_reason, paddle_subscription_id, create_time, update_time)
		VALUES ('01900000-0000-7000-8000-0000000000d1', $1, 'manual', $2, 'admin-user', $3, 'failed', 'timed_out', $4, $5, $5)`,
		acct, topUpKey, 25*usd, sub, now); err != nil {
		t.Fatal(err)
	}
	wantConnectCode(t, "replay of the legacy row", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)
	if n := len(f.polar.Charges()); n != 0 {
		t.Fatalf("charges = %d, want none", n)
	}
}

func TestManualTopUpReplayAfterRejectionIsFailedPrecondition(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.polar.FailCharges(&polartest.Failure{Status: http.StatusPaymentRequired, Code: polar.CodePaymentFailed})

	wantConnectCode(t, "first CreateTopUp", f.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)
	wantStatuses(t, "after the rejection", f.topUpStatuses(acct), "failed:payment_declined")
	wantConnectCode(t, "replay", f.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges = %d, want 1", n)
	}
}

// When the result of a charge stays unknown, the timeout asks Polar for the
// order. An order that is still a draft was not charged, so the top-up fails
// for good, the owners get one notice, and a replay is a failure.
func TestManualTopUpTimeoutFindsAnUnpaidOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	telemetry := f.captureBillingTelemetry()
	acct := f.account()
	f.activate(acct)
	f.polar.FailCharges(&polartest.Failure{Status: http.StatusBadGateway, Code: "bad_gateway"})
	wantConnectCode(t, "first CreateTopUp", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)
	f.timeOutTopUps()
	wantStatuses(t, "after the timeout", f.topUpStatuses(acct), "failed:payment_failed")
	wantConnectCode(t, "replay", f.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)
	charges := f.polar.Charges()
	if len(charges) != 1 {
		t.Fatalf("charges = %d, want 1", len(charges))
	}
	for range 2 {
		if err := f.s.DeliverNotifications(ctx()); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.email.Messages()); n != 2 {
		t.Fatalf("failure emails = %d, want one each for the owner and admin", n)
	}
	id := polartest.ChargeTopUpID(charges[0])
	telemetry.wantTopUps(t, map[topUpMeasurement]int64{
		{"accounts_top_up_attempts", TopUpManual, "unknown"}: 1,
		{"accounts_top_up_results", TopUpManual, "failed"}:   1,
	}, topUpLog{
		Message: "billing_top_up_charge", BillingAccountID: acct, TopUpID: id, Kind: TopUpManual,
		Amount: 25 * usd, Outcome: "unknown", PolarErrorCode: "bad_gateway",
	}, topUpLog{
		Message: "billing_top_up_failed", BillingAccountID: acct, TopUpID: id, Kind: TopUpManual,
		Reason: FailurePaymentFailed, PreviousStatus: TopUpUnknown, Amount: 25 * usd,
	})
}

// A paid order whose answer and webhook were lost counts as accepted: the
// replay succeeds, and the late webhook still adds the credit once.
func TestManualTopUpTimeoutFindsAPaidOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.dropPolarResponsesOf("/finalize")
	wantConnectCode(t, "first CreateTopUp", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)
	wantStatuses(t, "after the lost answer", f.topUpStatuses(acct), "unknown")
	f.timeOutTopUps()
	wantStatuses(t, "after the timeout", f.topUpStatuses(acct), "failed:timed_out")
	wantChargeAcceptance(t, f, acct, true)
	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatalf("replay = %v", err)
	}
	charges := f.polar.Charges()
	if len(charges) != 1 {
		t.Fatalf("charges = %d, want 1", len(charges))
	}
	for range 2 {
		f.completeCharge(charges[0], 2500)
	}
	wantStatuses(t, "after the late webhook", f.topUpStatuses(acct), "completed")
}

func TestManualTopUpReplayAfterLegacyChargeTimesOut(t *testing.T) {
	t.Parallel()
	for _, status := range []TopUpStatus{TopUpCharged, TopUpUnknown, TopUpCharging} {
		t.Run(string(status), func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			sub := f.activate(acct)
			created := f.clock.Now()
			f.clock.Advance(time.Minute)
			updated := f.clock.Now()
			const id = "01900000-0000-7000-8000-0000000000d2"
			if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO top_ups (top_up_id, billing_account_id, kind, idempotency_key,
					actor_user_id, amount_usd_micros, status, paddle_subscription_id, create_time, update_time)
				VALUES ($1, $2, 'manual', $3, 'admin-user', $4, $5, $6, $7, $8)`,
				id, acct, topUpKey, 25*usd, status, sub, created, updated); err != nil {
				t.Fatal(err)
			}
			f.timeOutTopUps()
			wantStatuses(t, "after the timeout", f.topUpStatuses(acct), "failed:timed_out")
			var accepted *time.Time
			if err := f.db.Pool.QueryRow(ctx(), `SELECT provider_accept_time FROM top_ups WHERE top_up_id = $1`, id).Scan(&accepted); err != nil {
				t.Fatal(err)
			}
			replayErr := f.manualTopUp(acct, topUpKey)
			if n := len(f.polar.Charges()); n != 0 {
				t.Fatalf("replay sent %d charges, want none", n)
			}
			f.wantCredit(acct, 0, 0)
			if status != TopUpCharged {
				if accepted != nil {
					t.Fatalf("acceptance time = %v, want nil", accepted)
				}
				wantConnectCode(t, "replay without acceptance", replayErr, connect.CodeUnavailable)
				return
			}
			if accepted == nil || !accepted.Equal(updated) {
				t.Fatalf("acceptance time = %v, want %v", accepted, updated)
			}
			if replayErr != nil {
				t.Fatalf("replay after legacy acceptance: %v", replayErr)
			}
			_, err := f.s.CreateTopUp(ctx(), acct, "admin-user", topUpKey, 50*usd, TopUpNewCharge, func(pgx.Tx) error { return nil }, nil, nil)
			wantConnectCode(t, "replay with another amount", err, connect.CodeInvalidArgument)

			body := polartest.Event("evt_legacy_top_up", polar.EventOrderPaid, f.clock.Now(),
				polartest.Order(polartest.OrderData{
					ID: f.polar.NewID(), BillingReason: polar.BillingReasonPurchase, ProductID: topUpProductID, TopUpID: id,
					SubtotalCents: 2500,
				}))
			signature := polartest.SignatureHeaders(whSecret, f.clock.Now(), body)
			for range 2 {
				if code := f.deliver(body, signature); code != http.StatusOK {
					t.Fatalf("webhook status %d, want 200", code)
				}
			}
			wantStatuses(t, "after the late webhook", f.topUpStatuses(acct), "completed")
			f.wantCredit(acct, 1, 1)
		})
	}
}
