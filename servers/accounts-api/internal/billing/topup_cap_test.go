// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

// Month boundary of the tests: the top-up is queued before and claimed after
// the end of the UTC month.
var (
	beforeMonthEnd = time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC)
	afterMonthEnd  = time.Date(2027, 1, 1, 0, 1, 0, 0, time.UTC)
)

// capFixture returns a fixture with an account that has an active
// subscription, a 30 USD balance and automatic top-ups of 25 USD under a cap
// of 25 USD, so one top-up uses the whole monthly cap.
func capFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := newFixture(t)
	f.clock.Set(beforeMonthEnd)
	acct := f.account()
	f.activate(acct)
	f.grant(acct, LedgerManualTopUp, 30*usd)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 25*usd)
	return f, acct
}

func (f *fixture) monthToDate(acct string, at time.Time) int64 {
	f.t.Helper()
	mtd, err := MonthToDate(ctx(), f.db.Pool, acct, at)
	if err != nil {
		f.t.Fatal(err)
	}
	return mtd
}

const (
	lockCapAccount = `SELECT pg_backend_pid() FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`
	lockCapTopUp   = `SELECT pg_backend_pid() FROM top_ups WHERE billing_account_id = $1 AND status = 'pending' FOR UPDATE`
)

func (f *fixture) claimAfterMonthRollover(acct, lockQuery string) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(ctx(), 15*time.Second)
	defer cancel()
	// The holder runs outside the pool so that the worker can use a pooled
	// connection even when pool_max_conns is 1.
	tx, holderPID := f.beginDedicatedLockHolder(ctx)
	var lockedPID int
	if err := tx.QueryRow(ctx, lockQuery, acct).Scan(&lockedPID); err != nil {
		f.t.Fatal(err)
	}
	if lockedPID != holderPID {
		f.t.Fatalf("lock query ran on backend %d, want the holder backend %d", lockedPID, holderPID)
	}

	done := make(chan error, 1)
	go func() { done <- f.s.ProcessAutoTopUps(ctx) }()

	waitForClaimLock(f.t, ctx, f, holderPID, done)

	f.clock.Set(afterMonthEnd)
	if err := tx.Commit(ctx); err != nil {
		f.t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			f.t.Fatal(err)
		}
	case <-ctx.Done():
		f.t.Fatal("claim did not finish after releasing the row lock")
	}
}

// waitForClaimLock waits until the claim blocks on the row lock that
// holderPID holds. It fails the test if the claim finishes first or ctx ends.
func waitForClaimLock(t *testing.T, ctx context.Context, f *fixture, holderPID int, done <-chan error) {
	t.Helper()
	if err := observeClaimLock(ctx, f, holderPID, done); err != nil {
		t.Fatal(err)
	}
}

// observeClaimLock observes the blocked claim through a direct connection, so
// the lock holder and the claim can occupy every pooled connection.
func observeClaimLock(ctx context.Context, f *fixture, holderPID int, done <-chan error) error {
	obsCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	observed := make(chan error, 1)
	go func() { observed <- f.observeAccountLockWait(obsCtx, int32(holderPID)) }()
	select {
	case err := <-observed:
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("claim did not wait on the row lock: %w", err)
			}
			return fmt.Errorf("observe the claim lock wait: %w", err)
		}
		return nil
	case err := <-done:
		cancel()
		<-observed
		return fmt.Errorf("claim finished before waiting on the row lock: %v", err)
	}
}

func TestAutoTopUpClaimUsesMonthAfterLocks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		query string
	}{
		{"billing account", lockCapAccount},
		{"pending top-up", lockCapTopUp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testAutoTopUpClaimUsesMonthAfterLock(t, tc.query)
		})
	}
}

func testAutoTopUpClaimUsesMonthAfterLock(t *testing.T, lockQuery string) {
	t.Helper()
	f, acct := capFixture(t)
	if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
		t.Fatal("no top-up queued")
	}
	// Queued in December, the top-up already counts there.
	if got := f.monthToDate(acct, beforeMonthEnd); got != 25*usd {
		t.Fatalf("December month to date after queueing = %d", got)
	}

	f.claimAfterMonthRollover(acct, lockQuery)
	var createTime, capTime time.Time
	if err := f.db.Pool.QueryRow(ctx(), `SELECT create_time, cap_time FROM top_ups WHERE billing_account_id = $1`, acct).
		Scan(&createTime, &capTime); err != nil {
		t.Fatal(err)
	}
	if !createTime.Equal(beforeMonthEnd) || !capTime.Equal(afterMonthEnd) {
		t.Fatalf("create_time = %v, cap_time = %v, want %v and %v", createTime, capTime, beforeMonthEnd, afterMonthEnd)
	}
	charges := f.paddle.Charges()
	if len(charges) != 1 || paddletest.ChargeAmountCents(charges[0]) != "2500" {
		t.Fatalf("charges = %+v", charges)
	}
	f.completeCharge(charges[0], 2500)

	// Claimed in January, the top-up counts there and no longer in December.
	if got := f.monthToDate(acct, afterMonthEnd); got != 25*usd {
		t.Fatalf("January month to date = %d, want the claimed top-up", got)
	}
	if got := f.monthToDate(acct, beforeMonthEnd); got != 0 {
		t.Fatalf("December month to date = %d, want 0 after the claim moved the top-up", got)
	}
	// A later deduction sees the January use: the cap of 25 USD is spent.
	if res := f.deduct(acct, 25*usd); res.AutoTopUpQueued {
		t.Fatal("a top-up was queued although the claimed top-up used the whole January cap")
	}
	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	if got := len(f.paddle.Charges()); got != 1 {
		t.Fatalf("charges after the second deduction = %d, want 1", got)
	}
	if got := f.topUpStatuses(acct); len(got) != 1 || got[0] != "completed" {
		t.Fatalf("top-ups = %v", got)
	}
}

func TestAutoTopUpClaimCutoverSettlesPriorLegacyChargeOnce(t *testing.T) {
	t.Parallel()
	f, acct := capFixture(t)
	if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
		t.Fatal("no top-up queued")
	}
	// Model an automatic top-up claimed by the creation-time binary before
	// the drain. Its claim updated the status and update time with no cap time.
	var topUpID string
	if err := f.db.Pool.QueryRow(ctx(), `UPDATE top_ups SET
		status = 'charging',
		paddle_subscription_id = (SELECT paddle_subscription_id FROM subscriptions WHERE billing_account_id = $1),
		update_time = $2, cap_time = NULL
		WHERE billing_account_id = $1 AND status = 'pending' RETURNING top_up_id`,
		acct, beforeMonthEnd.Add(30*time.Second)).Scan(&topUpID); err != nil {
		t.Fatal(err)
	}

	f.clock.Set(afterMonthEnd)
	body := paddletest.Event("evt_legacy_auto_top_up", paddle.EventTransactionCompleted, f.clock.Now(),
		paddletest.Transaction(paddletest.TransactionData{
			ID: f.paddle.NewID("txn"), Origin: paddle.OriginSubscriptionCharge, TopUpID: topUpID,
			SubtotalCents: 2500, TaxCents: 250,
		}))
	signature := paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)
	for range 2 {
		if code := f.deliver(body, signature); code != http.StatusOK {
			t.Fatalf("webhook status %d", code)
		}
	}
	wantStatuses(t, "after the legacy claim settles", f.topUpStatuses(acct), "completed")
	if got := f.balance(acct); got != 30*usd {
		t.Fatalf("balance = %d, want one 25 USD credit after the deduction", got)
	}
	if got := f.monthToDate(acct, beforeMonthEnd); got != 25*usd {
		t.Fatalf("December month to date = %d, want the legacy claim", got)
	}
	if got := f.monthToDate(acct, afterMonthEnd); got != 0 {
		t.Fatalf("January month to date = %d, want 0", got)
	}
}

func TestAutoTopUpClaimedInTheQueueMonthCountsOnce(t *testing.T) {
	t.Parallel()
	f, acct := capFixture(t)
	if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
		t.Fatal("no top-up queued")
	}
	f.clock.Advance(30 * time.Second)
	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	f.completeCharge(f.paddle.Charges()[0], 2500)
	if got := f.monthToDate(acct, beforeMonthEnd); got != 25*usd {
		t.Fatalf("December month to date = %d, want one count", got)
	}
	if got := f.monthToDate(acct, afterMonthEnd); got != 0 {
		t.Fatalf("January month to date = %d, want 0", got)
	}
}

type capChargeTransport struct {
	beforeCharge func(context.Context)
}

func (c capChargeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/charge") {
		c.beforeCharge(req.Context())
	}
	return http.DefaultTransport.RoundTrip(req)
}

func TestFailedAutoTopUpReleasesTheCapOfTheClaimMonth(t *testing.T) {
	t.Parallel()
	f, acct := capFixture(t)
	f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusBadRequest, Code: paddle.CodePaymentDeclined})
	if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
		t.Fatal("no top-up queued")
	}
	var topUpID string
	if err := f.db.Pool.QueryRow(ctx(), `SELECT top_up_id FROM top_ups WHERE billing_account_id = $1`, acct).
		Scan(&topUpID); err != nil {
		t.Fatalf("read queued top-up ID: %v", err)
	}

	checkTotals := func(ctx context.Context, phase string, december, january int64) {
		t.Helper()
		for _, month := range []struct {
			at   time.Time
			want int64
		}{
			{beforeMonthEnd, december},
			{afterMonthEnd, january},
		} {
			got, err := MonthToDate(ctx, f.db.Pool, acct, month.at)
			if err != nil {
				t.Errorf("%s: read %s month to date: %v", phase, month.at.Month(), err)
			} else if got != month.want {
				t.Errorf("%s: %s month to date = %d, want %d", phase, month.at.Month(), got, month.want)
			}
		}
	}
	checkTopUp := func(ctx context.Context, wantStatus TopUpStatus, wantReason FailureReason) {
		t.Helper()
		var status TopUpStatus
		var reason FailureReason
		var createTime, capTime time.Time
		if err := f.db.Pool.QueryRow(ctx, `SELECT status, COALESCE(failure_reason, ''), create_time, cap_time
			FROM top_ups WHERE top_up_id = $1`, topUpID).Scan(&status, &reason, &createTime, &capTime); err != nil {
			t.Errorf("read %s top-up: %v", wantStatus, err)
			return
		}
		if status != wantStatus || reason != wantReason {
			t.Errorf("top-up status and reason = %q, %q, want %q, %q", status, reason, wantStatus, wantReason)
		}
		if !createTime.Equal(beforeMonthEnd) || !capTime.Equal(afterMonthEnd) {
			t.Errorf("%s top-up create_time = %v, cap_time = %v, want %v and %v",
				wantStatus, createTime, capTime, beforeMonthEnd, afterMonthEnd)
		}
	}

	checkTotals(ctx(), "queued", 25*usd, 0)
	observedCharge := false
	f.s.paddle = paddle.New(paddle.Config{
		BaseURL: f.paddle.URL,
		APIKey:  paddletest.APIKey,
		Client: &http.Client{Transport: capChargeTransport{beforeCharge: func(ctx context.Context) {
			observedCharge = true
			// Read from the pool while Paddle has yet to return a response.
			checkTopUp(ctx, TopUpCharging, "")
			checkTotals(ctx, "charging", 0, 25*usd)
			// Give settlement a different timestamp from the claim.
			f.clock.Advance(30 * time.Second)
		}}},
	})
	f.clock.Set(afterMonthEnd)
	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	if !observedCharge {
		t.Error("the transport did not observe the Paddle charge")
	}
	checkTopUp(ctx(), TopUpFailed, FailureDeclined)
	checkTotals(ctx(), "declined", 0, 0)
}

func TestPendingAutoTopUpFailsWhenTheClaimMonthCapIsUsed(t *testing.T) {
	t.Parallel()
	f, acct := capFixture(t)
	if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
		t.Fatal("no top-up queued")
	}
	// An automatic top-up of the new month already used the whole cap of 25
	// USD (completed at 00:00:30 of January). The December top-up fits its
	// own month when queued but not January, where the claim checks it, so it
	// fails as obsolete without a Paddle call and without counting as a
	// failed automatic top-up.
	claimedBefore := afterMonthEnd.Add(-30 * time.Second)
	if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO top_ups (top_up_id, billing_account_id, kind, amount_usd_micros, status,
			create_time, update_time, cap_time)
		VALUES ('01900000-0000-7000-8000-0000000000c1', $1, 'auto', $2, 'completed', $3, $3, $3)`,
		acct, 25*usd, claimedBefore); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE credit_settings SET auto_top_up_consecutive_failures = 1 WHERE billing_account_id = $1`, acct); err != nil {
		t.Fatal(err)
	}
	f.claimAfterMonthRollover(acct, lockCapAccount)
	if charges := f.paddle.Charges(); len(charges) != 0 {
		t.Fatalf("an obsolete top-up called Paddle: %+v", charges)
	}
	if got := f.topUpStatuses(acct); len(got) != 2 || got[0] != "failed:settings_changed" || got[1] != "completed" {
		t.Fatalf("top-ups = %v", got)
	}
	st, err := loadSettings(ctx(), f.db.Pool, acct)
	if err != nil {
		t.Fatal(err)
	}
	if !st.AutoEnabled || st.ConsecutiveFailures != 1 {
		t.Fatalf("the obsolete top-up changed the failure count or disabled automatic top-ups: %+v", st)
	}
	var notifications int
	if err := f.db.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_notifications
		WHERE billing_account_id = $1 AND kind IN ($2, $3)`, acct, NotifyPaymentFailed, NotifyAutoTopUpDisabled).
		Scan(&notifications); err != nil {
		t.Fatal(err)
	}
	if notifications != 0 {
		t.Fatalf("the obsolete top-up queued %d failure notifications", notifications)
	}
	// Only the completed January top-up counts in January.
	if got := f.monthToDate(acct, afterMonthEnd); got != 25*usd {
		t.Fatalf("January month to date = %d", got)
	}
}

func TestMonthToDateFallsBackToCreateTimeWithoutCapTime(t *testing.T) {
	t.Parallel()
	f, acct := capFixture(t)
	// A row that exists before the cap time column has no cap time, and a
	// manual top-up never has one; the first counts by create_time, the
	// second not at all. A subscription payment also uses no cap.
	if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO top_ups (top_up_id, billing_account_id, kind, amount_usd_micros, status,
			create_time, update_time)
		VALUES ('01900000-0000-7000-8000-0000000000a1', $1, 'auto', $2, 'completed', $3, $3)`,
		acct, 25*usd, beforeMonthEnd); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO top_ups (top_up_id, billing_account_id, kind, idempotency_key, amount_usd_micros, status,
			create_time, update_time)
		VALUES ('01900000-0000-7000-8000-0000000000a2', $1, 'manual', '01900000-0000-7000-8000-0000000000b2', $2, 'completed', $3, $3)`,
		acct, 100*usd, afterMonthEnd); err != nil {
		t.Fatal(err)
	}
	if got := f.monthToDate(acct, beforeMonthEnd); got != 25*usd {
		t.Fatalf("December month to date = %d", got)
	}
	f.clock.Set(afterMonthEnd)
	f.grant(acct, LedgerSubscriptionCredit, 10*usd)
	if got := f.monthToDate(acct, afterMonthEnd); got != 0 {
		t.Fatalf("January month to date = %d, want 0 for manual top-ups and subscription payments", got)
	}
}

func TestAutoTopUpTimeoutReservesCapThroughLateCompletion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		cap         int64
		wantCharges int
	}{
		{"cap spent", 25 * usd, 1},
		{"room for another charge", 50 * usd, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, acct := capFixture(t)
			f.clock.Set(afterMonthEnd)
			f.enableAutoTopUp(acct, 10*usd, 25*usd, tc.cap)
			if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
				t.Fatal("no initial top-up queued")
			}
			if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
				t.Fatal(err)
			}
			f.timeOutTopUps()
			wantStatuses(t, "after the timeout", f.topUpStatuses(acct), "failed:timed_out")
			if got := f.monthToDate(acct, f.clock.Now()); got != 25*usd {
				t.Fatalf("cap usage after timeout = %d, want 25 USD", got)
			}
			if res := f.deduct(acct, usd); res.AutoTopUpQueued != (tc.wantCharges == 2) {
				t.Fatalf("queued a second top-up = %v, want %v", res.AutoTopUpQueued, tc.wantCharges == 2)
			}
			if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
				t.Fatal(err)
			}
			charges := f.paddle.Charges()
			if len(charges) != tc.wantCharges {
				t.Fatalf("Paddle calls = %d, want %d", len(charges), tc.wantCharges)
			}
			wantCapUsage := int64(tc.wantCharges) * 25 * usd
			if got := f.monthToDate(acct, f.clock.Now()); got != wantCapUsage {
				t.Fatalf("cap usage before late completion = %d, want %d", got, wantCapUsage)
			}

			body := paddletest.Event("evt_late_auto_top_up", paddle.EventTransactionCompleted, f.clock.Now(),
				paddletest.Transaction(paddletest.TransactionData{
					ID: f.paddle.NewID("txn"), Origin: paddle.OriginSubscriptionCharge,
					TopUpID: paddletest.ChargeTopUpID(charges[0]), SubtotalCents: 2500,
				}))
			sig := paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)
			for range 2 {
				if code := f.deliver(body, sig); code != http.StatusOK {
					t.Fatalf("webhook status %d, want 200", code)
				}
			}
			if statuses := f.topUpStatuses(acct); statuses[0] != "completed" {
				t.Fatalf("top-ups after late completion = %v", statuses)
			}
			if got := f.count(`SELECT count(*) FROM ledger_entries WHERE billing_account_id = $1 AND kind = 'auto_top_up'`, acct); got != 1 {
				t.Fatalf("automatic top-up ledger entries = %d, want 1", got)
			}
			if got := f.balance(acct); got != 29*usd {
				t.Fatalf("balance after late completion = %d, want 29 USD", got)
			}
			st, err := loadSettings(ctx(), f.db.Pool, acct)
			if err != nil || st.ConsecutiveFailures != 0 {
				t.Fatalf("settings after completion = %+v, err = %v", st, err)
			}
			if got := f.monthToDate(acct, f.clock.Now()); got != wantCapUsage {
				t.Fatalf("cap usage after late completion = %d, want %d", got, wantCapUsage)
			}
		})
	}
}

func TestAutoTopUpClaimRespectsTimeoutWithUnknownOutcome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		timeoutCap time.Time
		wantCalls  int
		wantStatus string
	}{
		{"same UTC month", afterMonthEnd, 0, "failed:settings_changed"},
		{"prior UTC month", beforeMonthEnd, 1, "charged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, acct := capFixture(t)
			f.clock.Set(afterMonthEnd.Add(2 * time.Hour))
			if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
				t.Fatal("no pending top-up queued")
			}
			// This legacy automatic top-up has neither cap_time nor
			// provider_accept_time. Its create_time supplies the cap month.
			if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO top_ups (top_up_id, billing_account_id, kind, amount_usd_micros,
					status, failure_reason, create_time, update_time)
				VALUES ('01900000-0000-7000-8000-0000000000c2', $1, 'auto', $2, 'failed', 'timed_out', $3, $4)`,
				acct, 25*usd, tc.timeoutCap, f.clock.Now()); err != nil {
				t.Fatal(err)
			}
			if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
				t.Fatal(err)
			}
			if calls := len(f.paddle.Charges()); calls != tc.wantCalls {
				t.Fatalf("Paddle calls = %d, want %d", calls, tc.wantCalls)
			}
			wantStatuses(t, "after the claim check", f.topUpStatuses(acct), "failed:timed_out", tc.wantStatus)
			if got := f.monthToDate(acct, f.clock.Now()); got != 25*usd {
				t.Fatalf("current-month cap usage = %d, want 25 USD", got)
			}
		})
	}
}

func TestAutoTopUpTimeoutReleasesCapOnVerifiedPaymentFailure(t *testing.T) {
	t.Parallel()
	f, acct := capFixture(t)
	f.clock.Set(afterMonthEnd)
	f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusBadGateway, Code: "bad_gateway"})
	if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
		t.Fatal("no initial top-up queued")
	}
	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	wantStatuses(t, "after the unknown result", f.topUpStatuses(acct), "unknown")
	f.timeOutTopUps()
	if got := f.monthToDate(acct, f.clock.Now()); got != 25*usd {
		t.Fatalf("cap usage after unknown result timed out = %d, want 25 USD", got)
	}

	charges := f.paddle.Charges()
	if len(charges) != 1 {
		t.Fatalf("Paddle calls = %d, want 1", len(charges))
	}
	data := paddletest.Transaction(paddletest.TransactionData{
		ID: f.paddle.NewID("txn"), Origin: paddle.OriginSubscriptionCharge,
		TopUpID: paddletest.ChargeTopUpID(charges[0]), SubtotalCents: 2500,
	})
	// Separate event IDs for the same transaction must not repeat the notice
	// or failure count.
	for range 2 {
		if code := f.webhook(paddle.EventTransactionPaymentFailed, data); code != http.StatusOK {
			t.Fatalf("webhook status %d, want 200", code)
		}
	}
	wantStatuses(t, "after the verified payment failure", f.topUpStatuses(acct), "failed:payment_failed")
	if got := f.monthToDate(acct, f.clock.Now()); got != 0 {
		t.Fatalf("cap usage after payment failure = %d, want 0", got)
	}
	st, err := loadSettings(ctx(), f.db.Pool, acct)
	if err != nil || st.ConsecutiveFailures != 1 || !st.AutoEnabled {
		t.Fatalf("settings after payment failure = %+v, err = %v", st, err)
	}
	if got := f.count(`SELECT count(*) FROM billing_notifications WHERE billing_account_id = $1`, acct); got != 1 {
		t.Fatalf("failure and shutoff notifications = %d, want one timeout notice", got)
	}
	if res := f.deduct(acct, usd); !res.AutoTopUpQueued {
		t.Fatal("payment failure did not free cap room for another top-up")
	}
}

func TestAutomaticTopUpWaitsForPaddleRenewal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		code     string
		attempts int
	}{
		{"local renewal window", "", 0},
		{"Paddle renewal lock", paddle.CodeLockedRenewal, 1},
		{"next billing date too soon", paddle.CodeNextBilledAtTooSoon, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			subID := f.activate(acct)
			f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
			switch tc.code {
			case paddle.CodeLockedRenewal:
				// The local record has no period end. Paddle still holds a lock
				// because it has not processed the previous renewal.
				due := time.Unix(1, 0)
				f.paddle.SetSubscription(paddle.Subscription{ID: subID, Status: paddle.SubscriptionStatusActive, NextBilledAt: &due})
			case paddle.CodeNextBilledAtTooSoon:
				f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusConflict, Code: tc.code})
			default:
				if _, err := f.db.Pool.Exec(ctx(), `UPDATE subscriptions SET current_period_end=$2 WHERE billing_account_id=$1`, acct, f.clock.Now().Add(30*time.Minute)); err != nil {
					t.Fatal(err)
				}
			}
			f.deduct(acct, usd)
			for range 2 {
				if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
					t.Fatal(err)
				}
				wantStatuses(t, "during renewal", f.topUpStatuses(acct), "pending")
				if n := len(f.paddle.Charges()); n != tc.attempts {
					t.Fatalf("got %d attempts, want %d", n, tc.attempts)
				}
			}
			if n := f.count(`SELECT count(*) FROM billing_notifications WHERE billing_account_id = $1`, acct); n != 0 {
				t.Fatalf("renewal lock queued %d notices", n)
			}
			f.clock.Advance(31 * time.Minute)
			f.paddle.SetSubscription(paddle.Subscription{ID: subID, Status: paddle.SubscriptionStatusActive})
			f.paddle.FailCharges(nil)
			if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
				t.Fatal(err)
			}
			wantStatuses(t, "after renewal", f.topUpStatuses(acct), "charged")
			if n := len(f.paddle.Charges()); n != tc.attempts+1 {
				t.Fatalf("got %d attempts, want %d", n, tc.attempts+1)
			}
			st, err := loadSettings(ctx(), f.db.Pool, acct)
			if err != nil || !st.AutoEnabled || st.ConsecutiveFailures != 0 {
				t.Fatalf("settings %+v: %v", st, err)
			}
		})
	}
}
