// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type closureLog struct {
	Message    string `json:"msg"`
	GrantID    string `json:"credit_grant_id"`
	Amount     int64  `json:"amount_usd_micros"`
	Balance    int64  `json:"balance_after_usd_micros"`
	Forfeited  int64  `json:"forfeited_usd_micros"`
	AccountRef string `json:"billing_account_id"`
}

// expiredLogs returns the billing_credit_expired events in logs.
func expiredLogs(t *testing.T, logs *bytes.Buffer) []closureLog {
	t.Helper()
	var events []closureLog
	decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	for decoder.More() {
		var event closureLog
		if err := decoder.Decode(&event); err != nil {
			t.Fatal(err)
		}
		if event.Message == "billing_credit_expired" {
			events = append(events, event)
		}
	}
	return events
}

// closeWithDueGrant creates a billing account with a due grant of 10 USD and a
// usable grant of 25 USD and returns the ID of each grant.
func closeWithDueGrant(f *fixture) (acct, due, usable string) {
	acct = f.account()
	f.activate(acct)
	due = f.grant(acct, LedgerSubscriptionCredit, 10*usd)
	f.clock.Advance(time.Hour)
	usable = f.grant(acct, LedgerManualTopUp, 25*usd)
	f.clock.Set(GrantExpireTime(f.clock.Now().Add(-time.Hour)).Add(time.Second))
	return acct, due, usable
}

// Due credit expires before the closure forfeits the rest, so the closure
// reports only the usable credit as forfeited and logs the expiry.
func TestCloseAccountExpiresDueCreditBeforeForfeiture(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct, due, usable := closeWithDueGrant(f)
	logs := f.captureLogs()

	var closure AccountClosure
	if err := f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
		var err error
		closure, err = f.s.CloseAccount(ctx(), tx, observations, acct)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if closure.ForfeitedUSDMicros != 25*usd {
		t.Fatalf("forfeited %d, want %d", closure.ForfeitedUSDMicros, 25*usd)
	}
	f.wantLedger(acct,
		wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
		wantEntry{LedgerManualTopUp, 25 * usd, 35 * usd},
		wantEntry{LedgerExpiry, -10 * usd, 25 * usd},
		wantEntry{LedgerExpiry, -25 * usd, 0},
	)
	if f.balance(acct) != 0 || f.remaining(due) != 0 || f.remaining(usable) != 0 {
		t.Fatal("the closure left balance or grant remainders")
	}
	got := expiredLogs(t, logs)
	if len(got) != 1 || got[0].GrantID != due || got[0].Amount != 10*usd || got[0].Balance != 25*usd {
		t.Fatalf("billing_credit_expired events = %+v", got)
	}
}

// A grant that the expiry worker already expired is not counted again.
func TestCloseAccountAfterWorkerExpiryDoesNotCountDueCreditTwice(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct, _, _ := closeWithDueGrant(f)
	f.s.RunOnce(ctx())
	f.wantLedger(acct,
		wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
		wantEntry{LedgerManualTopUp, 25 * usd, 35 * usd},
		wantEntry{LedgerExpiry, -10 * usd, 25 * usd},
	)
	logs := f.captureLogs()

	var closure AccountClosure
	if err := f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
		var err error
		closure, err = f.s.CloseAccount(ctx(), tx, observations, acct)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if closure.ForfeitedUSDMicros != 25*usd {
		t.Fatalf("forfeited %d, want %d", closure.ForfeitedUSDMicros, 25*usd)
	}
	if got := expiredLogs(t, logs); len(got) != 0 {
		t.Fatalf("the closure logged expiry again: %+v", got)
	}
}

// A failure after the expiry rolls back both ledger rows and logs nothing; the
// retry deducts and logs each grant once.
func TestCloseAccountRollbackKeepsDueExpiryAtomic(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct, due, _ := closeWithDueGrant(f)
	logs := f.captureLogs()
	purchases := []wantEntry{
		{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
		{LedgerManualTopUp, 25 * usd, 35 * usd},
	}

	err := f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
		if _, err := f.s.CloseAccount(ctx(), tx, observations, acct); err != nil {
			return err
		}
		return errLaterWrite
	})
	if !errors.Is(err, errLaterWrite) {
		t.Fatalf("first attempt = %v", err)
	}
	f.wantLedger(acct, purchases...)
	if f.balance(acct) != 35*usd {
		t.Fatalf("balance %d after rollback", f.balance(acct))
	}
	if got := expiredLogs(t, logs); len(got) != 0 {
		t.Fatalf("expiry events after rollback = %+v", got)
	}

	if err := f.closeAccount(acct); err != nil {
		t.Fatalf("retry = %v", err)
	}
	f.wantLedger(acct, append(purchases,
		wantEntry{LedgerExpiry, -10 * usd, 25 * usd},
		wantEntry{LedgerExpiry, -25 * usd, 0},
	)...)
	got := expiredLogs(t, logs)
	if len(got) != 1 || got[0].GrantID != due {
		t.Fatalf("expiry events after retry = %+v", got)
	}
}
