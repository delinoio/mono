// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// The low-balance event describes the committed alert. A failure after the
// alert update (here the notification insert) rolls the alert back and logs
// nothing; the retry logs one event with the committed balance and threshold,
// and a later decrease while alerted logs no second one.
func TestLowBalanceLogsAfterCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.grant(acct, LedgerManualTopUp, 25*usd)
	logs := f.captureLogs()
	settings, err := LoadSettings(ctx(), f.db.Pool, acct)
	if err != nil {
		t.Fatal(err)
	}

	exec := func(sql string) {
		t.Helper()
		if _, err := f.db.Pool.Exec(ctx(), sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE FUNCTION fail_notification() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'notification fixture fault'; END;
	$$`)
	exec(`CREATE TRIGGER fail_notification BEFORE INSERT ON billing_notifications
		FOR EACH ROW EXECUTE FUNCTION fail_notification()`)

	_, err = f.deductWithError(acct, 20*usd) // 5 USD: below the default threshold
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Message != "notification fixture fault" {
		t.Fatalf("deduction error = %v, want fixture fault", err)
	}
	if got := loggedEvents(t, logs, "billing_low_balance"); len(got) != 0 {
		t.Fatalf("low-balance events after rollback = %+v, want none", got)
	}
	f.wantLowBalance(acct, 0, false)
	if got := f.balance(acct); got != 25*usd {
		t.Fatalf("balance after rollback = %d", got)
	}
	exec(`DROP TRIGGER fail_notification ON billing_notifications`)

	f.deduct(acct, 20*usd)
	got := loggedEvents(t, logs, "billing_low_balance")
	if len(got) != 1 {
		t.Fatalf("low-balance events after commit = %+v, want 1", got)
	}
	event := got[0]
	if event["billing_account_id"] != acct ||
		event["balance_usd_micros"] != float64(5*usd) ||
		event["threshold_usd_micros"] != float64(settings.LowBalanceThreshold) {
		t.Fatalf("low-balance event = %+v", event)
	}
	f.wantLowBalance(acct, 1, true)

	// Still alerted: no second event or notification.
	f.deduct(acct, usd)
	if got := loggedEvents(t, logs, "billing_low_balance"); len(got) != 1 {
		t.Fatalf("low-balance events after a later decrease = %d, want 1", len(got))
	}
	f.wantLowBalance(acct, 1, true)
}
