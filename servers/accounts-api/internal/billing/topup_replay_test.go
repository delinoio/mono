// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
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
	err := f.s.CreateTopUp(ctx(), acct, "admin-user", topUpKey, 50*usd, TopUpNewCharge, func(pgx.Tx) error { return nil }, nil, nil)
	wantConnectCode(t, "replay with another amount", err, connect.CodeInvalidArgument)
	if n := len(f.paddle.Charges()); n != 1 {
		t.Fatalf("charges = %d, want 1", n)
	}

	// The late verified webhook still adds exactly one grant and one ledger
	// entry; a duplicate delivery adds neither again.
	charge := f.paddle.Charges()[0]
	body := paddletest.Event("evt_late_top_up", paddle.EventTransactionCompleted, f.clock.Now(),
		paddletest.Transaction(paddletest.TransactionData{
			ID: f.paddle.NewID("txn"), Origin: paddle.OriginSubscriptionCharge, TopUpID: paddletest.ChargeTopUpID(charge),
			SubtotalCents: 2500, TaxCents: 250,
		}))
	signature := paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)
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
	if n := len(f.paddle.Charges()); n != 1 {
		t.Fatalf("charges after the replays = %d, want 1", n)
	}
}

func TestManualTopUpReplayAfterUnknownResultStaysUnavailable(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusBadGateway, Code: "bad_gateway"})

	wantConnectCode(t, "first CreateTopUp", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)
	wantStatuses(t, "after the unknown result", f.topUpStatuses(acct), "unknown")
	wantConnectCode(t, "replay before the timeout", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)

	// The timeout has no evidence that Paddle accepted the charge, so the
	// replay is not a success.
	f.timeOutTopUps()
	wantStatuses(t, "after the timeout", f.topUpStatuses(acct), "failed:timed_out")
	wantConnectCode(t, "replay after the timeout", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)
	if n := len(f.paddle.Charges()); n != 1 {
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
	if n := len(f.paddle.Charges()); n != 0 {
		t.Fatalf("charges = %d, want none", n)
	}
}

func TestManualTopUpReplayAfterRejectionIsFailedPrecondition(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusBadRequest, Code: paddle.CodePaymentDeclined})

	wantConnectCode(t, "first CreateTopUp", f.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)
	wantStatuses(t, "after the rejection", f.topUpStatuses(acct), "failed:payment_declined")
	wantConnectCode(t, "replay", f.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)
	if n := len(f.paddle.Charges()); n != 1 {
		t.Fatalf("charges = %d, want 1", n)
	}
}

// A payment that fails after Paddle accepted the charge is a recorded
// failure, not a timeout: the replay keeps the failed_precondition answer.
func TestManualTopUpReplayAfterFailedPaymentIsFailedPrecondition(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatal(err)
	}
	charge := f.paddle.Charges()[0]
	if code := f.webhook(paddle.EventTransactionPaymentFailed, paddletest.Transaction(paddletest.TransactionData{
		ID: f.paddle.NewID("txn"), Origin: paddle.OriginSubscriptionCharge, TopUpID: paddletest.ChargeTopUpID(charge),
		SubtotalCents: 2500, TaxCents: 250,
	})); code != http.StatusOK {
		t.Fatalf("webhook status %d", code)
	}
	wantStatuses(t, "after the failed payment", f.topUpStatuses(acct), "failed:payment_failed")
	wantConnectCode(t, "replay", f.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)
}

func TestManualTopUpReplayAfterTimedOutPaymentFails(t *testing.T) {
	t.Parallel()
	for _, status := range []TopUpStatus{TopUpCharged, TopUpUnknown} {
		t.Run(string(status), func(t *testing.T) {
			f := newFixture(t)
			telemetry := f.captureBillingTelemetry()
			acct := f.account()
			f.activate(acct)
			outcome, errorCode := "accepted", ""
			if status == TopUpUnknown {
				outcome, errorCode = "unknown", "bad_gateway"
				f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusBadGateway, Code: errorCode})
			}
			checkUnsettledReplay := func(err error) {
				t.Helper()
				if status == TopUpUnknown {
					wantConnectCode(t, "unsettled charge", err, connect.CodeUnavailable)
				} else if err != nil {
					t.Fatalf("accepted charge: %v", err)
				}
			}

			acceptedAt := f.clock.Now()
			checkUnsettledReplay(f.manualTopUp(acct, topUpKey))
			f.timeOutTopUps()
			wantStatuses(t, "after timeout", f.topUpStatuses(acct), "failed:timed_out")
			if n := f.count(`SELECT count(*) FROM billing_notifications WHERE kind = 'payment_failed'`); n != 0 {
				t.Fatalf("failure notices before verified result = %d, want none", n)
			}
			checkUnsettledReplay(f.manualTopUp(acct, topUpKey))
			charges := f.paddle.Charges()
			if len(charges) != 1 {
				t.Fatalf("Paddle charges before failure = %d, want 1", len(charges))
			}

			id := paddletest.ChargeTopUpID(charges[0])
			f.clock.Advance(time.Minute)
			data := paddletest.Transaction(paddletest.TransactionData{
				ID: f.paddle.NewID("txn"), Origin: paddle.OriginSubscriptionCharge, TopUpID: id,
			})
			body := paddletest.Event("evt_late_failure", paddle.EventTransactionPaymentFailed, f.clock.Now(), data)
			sig := paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)
			if code := f.deliver(body, sig); code != http.StatusOK {
				t.Fatalf("late failure webhook status = %d, want 200", code)
			}
			wantStatuses(t, "after late failure", f.topUpStatuses(acct), "failed:payment_failed")
			wantConnectCode(t, "replay after late failure", f.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)

			restarted := newFixtureOn(t, f.db)
			restarted.clock.Set(f.clock.Now())
			restartedTelemetry := restarted.captureBillingTelemetry()
			if code := restarted.deliver(body, sig); code != http.StatusOK {
				t.Fatalf("duplicate webhook status = %d, want 200", code)
			}
			if code := restarted.webhook(paddle.EventTransactionPaymentFailed, data); code != http.StatusOK {
				t.Fatalf("second failure event status = %d, want 200", code)
			}
			wantConnectCode(t, "replay after redelivery", restarted.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)
			wantStatuses(t, "after redelivery", f.topUpStatuses(acct), "failed:payment_failed")
			if n := len(f.paddle.Charges()) + len(restarted.paddle.Charges()); n != 1 {
				t.Fatalf("total Paddle charges = %d, want 1", n)
			}
			if n := f.count(`SELECT count(*) FROM billing_notifications WHERE kind = 'payment_failed'`); n != 1 {
				t.Fatalf("failure notices = %d, want 1", n)
			}
			for range 2 {
				if err := f.s.DeliverNotifications(ctx()); err != nil {
					t.Fatal(err)
				}
			}
			if n := len(f.email.Messages()); n != 2 {
				t.Fatalf("failure emails = %d, want one each for the owner and admin", n)
			}
			var accepted *time.Time
			if err := f.db.Pool.QueryRow(ctx(), `SELECT provider_accept_time FROM top_ups WHERE top_up_id = $1`, id).Scan(&accepted); err != nil {
				t.Fatal(err)
			}
			if status == TopUpCharged && (accepted == nil || !accepted.Equal(acceptedAt)) || status == TopUpUnknown && accepted != nil {
				t.Fatalf("provider acceptance time for %s = %v", status, accepted)
			}
			telemetry.wantTopUps(t, map[topUpMeasurement]int64{
				{"accounts_top_up_attempts", TopUpManual, outcome}:    1,
				{"accounts_top_up_results", TopUpManual, "timed_out"}: 1,
			}, topUpLog{
				Message: "billing_top_up_charge", BillingAccountID: acct, TopUpID: id, Kind: TopUpManual,
				Amount: 25 * usd, Outcome: outcome, PaddleErrorCode: errorCode,
			}, topUpLog{
				Message: "billing_top_up_failed", BillingAccountID: acct, TopUpID: id, Kind: TopUpManual,
				Reason: FailureTimedOut, PreviousStatus: status, Amount: 25 * usd,
			})
			restartedTelemetry.wantTopUps(t, nil)
		})
	}
}

func TestLegacyManualTopUpFailureNoticeWaitsForVerification(t *testing.T) {
	t.Parallel()
	for _, event := range []string{paddle.EventTransactionPaymentFailed, paddle.EventTransactionCompleted} {
		t.Run(event, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusBadGateway})
			wantConnectCode(t, "first CreateTopUp", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)
			charge := f.paddle.Charges()[0]
			f.timeOutTopUps()

			key := topUpNotificationPrefix + paddletest.ChargeTopUpID(charge)
			// Reproduce a legacy notice without the top-up ID in its details.
			const noticeID = "01900000-0000-7000-8000-0000000000d1"
			f.execResendSQL(`INSERT INTO billing_notifications (notification_id, billing_account_id, kind, dedup_key, details, create_time, next_attempt_time)
				VALUES ($1, $2, 'payment_failed', $3,
					'{"scope":"top_up","top_up_kind":"manual","amount_usd_micros":"25000000","reason":"timed_out"}', $4, $4)
				ON CONFLICT (dedup_key) DO UPDATE SET details = EXCLUDED.details`, noticeID, acct, key, f.clock.Now())
			var id string
			if err := f.db.Pool.QueryRow(ctx(), `SELECT notification_id::text FROM billing_notifications WHERE dedup_key = $1`, key).Scan(&id); err != nil {
				t.Fatal(err)
			}
			admin, owner := f.resendRecipients(acct)
			f.execResendSQL(`INSERT INTO billing_notification_deliveries (notification_id, user_id, send_time) VALUES ($1, $2, $3)`,
				id, admin, f.clock.Now())

			if err := f.s.DeliverNotifications(ctx()); err != nil {
				t.Fatal(err)
			}
			if st := f.noticeState(id); !st.Abandoned || st.Sent || len(f.email.Messages()) != 0 || !slices.Equal(st.Recipients, []string{admin}) {
				t.Fatalf("unresolved legacy notice state = %+v, email count = %d", st, len(f.email.Messages()))
			}
			data := paddletest.Transaction(paddletest.TransactionData{
				ID: f.paddle.NewID("txn"), Origin: paddle.OriginSubscriptionCharge,
				TopUpID: paddletest.ChargeTopUpID(charge), SubtotalCents: 2500,
			})
			for range 2 {
				if code := f.webhook(event, data); code != http.StatusOK {
					t.Fatalf("verified webhook status = %d, want 200", code)
				}
				if err := f.s.DeliverNotifications(ctx()); err != nil {
					t.Fatal(err)
				}
			}
			msgs, st := f.email.Messages(), f.noticeState(id)
			if event == paddle.EventTransactionCompleted {
				f.wantCredit(acct, 1, 1)
				if !st.Abandoned || st.Sent || len(msgs) != 0 {
					t.Fatalf("completed top-up notice = %+v, email count = %d", st, len(msgs))
				}
				return
			}
			if st.Abandoned || !st.Sent || len(msgs) != 1 || msgs[0].IdempotencyKey != key+"/"+owner ||
				!slices.Equal(st.Recipients, []string{admin, owner}) {
				t.Fatalf("verified failure notice = %+v, email count = %d, want only the remaining recipient to receive it", st, len(msgs))
			}
		})
	}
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
			if n := len(f.paddle.Charges()); n != 0 {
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
			err := f.s.CreateTopUp(ctx(), acct, "admin-user", topUpKey, 50*usd, TopUpNewCharge, func(pgx.Tx) error { return nil }, nil, nil)
			wantConnectCode(t, "replay with another amount", err, connect.CodeInvalidArgument)

			body := paddletest.Event("evt_legacy_top_up", paddle.EventTransactionCompleted, f.clock.Now(),
				paddletest.Transaction(paddletest.TransactionData{
					ID: f.paddle.NewID("txn"), Origin: paddle.OriginSubscriptionCharge, TopUpID: id,
					SubtotalCents: 2500,
				}))
			signature := paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)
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
