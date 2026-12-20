// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"testing"
	"time"
)

// A usage deduction decides at the later of its clock sample and the
// decisions already recorded for the account. A recorded decision that counts
// a grant as due therefore also expires the whole grant before the usage, so
// the uncovered usage becomes debt and the later worker run posts no second
// expiry, also when the clock sample is lower (a slower instance or a backward
// wall-clock step).
func TestDeductExpiresGrantDueAtRecordedDecisionTimeBeforeUsage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	grant := f.grant(acct, LedgerSubscriptionCredit, 10*usd)
	expire := GrantExpireTime(f.clock.Now())
	org := f.link(acct, "recorded")
	f.wantStatus(org, StatusAllowed, ReasonNone)

	// The status recomputation counts the due grant out of the usable balance
	// and records the non-payment at expire+1s. The worker has not expired the
	// grant yet.
	recordedAt := expire.Add(time.Second)
	f.clock.Set(recordedAt)
	if err := f.s.SyncAccount(ctx(), acct); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	if f.remaining(grant) != 10*usd {
		t.Fatalf("grant remaining %d before the deduction, want %d", f.remaining(grant), 10*usd)
	}

	// A lower clock sample: before the expiry of the grant.
	f.clock.Set(expire.Add(-time.Hour))
	res := f.deduct(acct, 4*usd)
	if res.BalanceAfterUSDMicros != -4*usd || f.balance(acct) != -4*usd {
		t.Fatalf("balance after the deduction = %d (stored %d), want %d", res.BalanceAfterUSDMicros, f.balance(acct), -4*usd)
	}
	wantLedger := []wantEntry{
		{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
		{LedgerExpiry, -10 * usd, 0},
		{LedgerUsage, -4 * usd, -4 * usd},
	}
	f.wantLedger(acct, wantLedger...)
	if f.remaining(grant) != 0 {
		t.Fatalf("grant remaining %d after the deduction, want 0", f.remaining(grant))
	}
	// One decision time serves every entry of the deduction.
	entries := f.ledger(acct)
	if !entries[1].CreateTime.Equal(recordedAt) || !entries[2].CreateTime.Equal(recordedAt) {
		t.Fatalf("EXPIRY at %v and USAGE at %v, want both at the decision time %v",
			entries[1].CreateTime, entries[2].CreateTime, recordedAt)
	}

	// The worker finds nothing left to expire.
	f.clock.Set(expire.Add(time.Hour))
	f.s.RunOnce(ctx())
	f.wantLedger(acct, wantLedger...)
}

// A grant that is still usable at the floored decision time still covers the
// usage, also when the clock sample is lower than the recorded decision.
func TestDeductKeepsGrantUsableBeforeRecordedDecisionTime(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	// No subscription: standing is not good, so the link records a decision at
	// the link time, long before the grant expires.
	grant := f.grant(acct, LedgerManualTopUp, 10*usd)
	f.link(acct, "recorded")
	recordedAt := f.clock.Now()

	f.clock.Set(recordedAt.Add(-time.Hour))
	res := f.deduct(acct, 4*usd)
	if res.BalanceAfterUSDMicros != 6*usd {
		t.Fatalf("balance after the deduction = %d, want %d", res.BalanceAfterUSDMicros, 6*usd)
	}
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerUsage, -4 * usd, 6 * usd},
	)
	if f.remaining(grant) != 6*usd {
		t.Fatalf("grant remaining %d, want %d", f.remaining(grant), 6*usd)
	}
	entries := f.ledger(acct)
	if !entries[1].CreateTime.Equal(recordedAt) {
		t.Fatalf("USAGE at %v, want the floored decision time %v", entries[1].CreateTime, recordedAt)
	}
}

// Control: with no recorded decision, a deduction before the expiry consumes
// the grant and a deduction after the expiry expires it first.
func TestDeductWithoutRecordedDecisionUsesItsClock(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.grant(acct, LedgerSubscriptionCredit, 10*usd)
	expire := GrantExpireTime(f.clock.Now())

	f.clock.Set(expire.Add(-time.Hour))
	f.deduct(acct, 4*usd)
	f.wantLedger(acct,
		wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
		wantEntry{LedgerUsage, -4 * usd, 6 * usd},
	)

	f.clock.Set(expire.Add(time.Second))
	f.deduct(acct, 1*usd)
	f.wantLedger(acct,
		wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
		wantEntry{LedgerUsage, -4 * usd, 6 * usd},
		wantEntry{LedgerExpiry, -6 * usd, 0},
		wantEntry{LedgerUsage, -1 * usd, -1 * usd},
	)
}
