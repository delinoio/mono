// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

// permutations returns every order of items.
func permutations[T any](items []T) [][]T {
	if len(items) <= 1 {
		return [][]T{slices.Clone(items)}
	}
	var out [][]T
	for i := range items {
		rest := slices.Concat(items[:i:i], items[i+1:])
		for _, tail := range permutations(rest) {
			out = append(out, append([]T{items[i]}, tail...))
		}
	}
	return out
}

// ownChargebackEvents are the four deliveries of a $10 purchase with two
// disputes: the purchase, the chargeback of dispute B ($3), the chargeback of
// dispute A ($6) and the reversal of dispute A (won). A reversal has the ID
// of its dispute plus "/won", so only the chargeback "dispute_a" is its own.
func ownChargebackEvents(f *fixture, acct string, disputeB int64) map[string]func() {
	return map[string]func(){
		"purchase": func() { f.buy(acct, "txn_buy", 1000) },
		"cb_b":     func() { f.adjust("dispute_b", "chargeback", "approved", "txn_buy", disputeB) },
		"cb_a":     func() { f.adjust("dispute_a", "chargeback", "approved", "txn_buy", 600) },
		"rv_a":     func() { f.adjust("dispute_a/won", "chargeback_reverse", "approved", "txn_buy", 600) },
	}
}

// deliver runs the events in the given order, one second apart, and then the
// reconciliation worker once.
func deliverOwnChargebackEvents(f *fixture, events map[string]func(), order []string) {
	f.t.Helper()
	for _, name := range order {
		f.clock.Advance(time.Second)
		events[name]()
	}
	f.reconcile()
}

// TestReversalConsumesOnlyItsOwnChargeback checks that the reversal of
// dispute A never consumes the exposure of dispute B, in each of the 24
// delivery orders: a $10 purchase, a $3 chargeback of B, a $6 chargeback of
// A and a $6 reversal of A end at $7 with $3 refunded, $9 removed and $6
// restored, whatever the order.
func TestReversalConsumesOnlyItsOwnChargeback(t *testing.T) {
	t.Parallel()
	names := []string{"purchase", "cb_b", "cb_a", "rv_a"}
	for _, order := range permutations(names) {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			deliverOwnChargebackEvents(f, ownChargebackEvents(f, acct, 300), order)
			if f.balance(acct) != 7*usd || f.grantRefunded("txn_buy") != 3*usd {
				t.Fatalf("balance %d, refunded %d, want 7 and 3", f.balance(acct)/usd, f.grantRefunded("txn_buy")/usd)
			}
			if f.removedTotal() != 9*usd || f.restoredTotal() != 6*usd || f.reversalCount() != 1 || f.pendingCount() != 0 {
				t.Fatalf("removed %d, restored %d, reversals %d, pending %d", f.removedTotal()/usd, f.restoredTotal()/usd,
					f.reversalCount(), f.pendingCount())
			}
			f.checkInvariant(acct)
			// The worker leaves the final state as it is, and so does a replay
			// of each adjustment under a new event ID and under a repeated one.
			f.replayAdjustments(acct, map[string]map[string]any{
				"cb_b": paddletest.Adjustment("dispute_b", "chargeback", "approved", "txn_buy", 300),
				"cb_a": paddletest.Adjustment("dispute_a", "chargeback", "approved", "txn_buy", 600),
				"rv_a": paddletest.Adjustment("dispute_a/won", "chargeback_reverse", "approved", "txn_buy", 600),
			})
		})
	}
}

// TestReversalOfEqualChargebacksIsOrderIndependent is the control of the
// matrix above: with two chargebacks of $6, the reversal of A ends at $4 with
// $6 refunded in all 24 delivery orders.
func TestReversalOfEqualChargebacksIsOrderIndependent(t *testing.T) {
	t.Parallel()
	names := []string{"purchase", "cb_b", "cb_a", "rv_a"}
	for _, order := range permutations(names) {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			deliverOwnChargebackEvents(f, ownChargebackEvents(f, acct, 600), order)
			if f.balance(acct) != 4*usd || f.grantRefunded("txn_buy") != 6*usd || f.pendingCount() != 0 {
				t.Fatalf("balance %d, refunded %d, pending %d, want 4, 6 and 0", f.balance(acct)/usd, f.grantRefunded("txn_buy")/usd, f.pendingCount())
			}
			f.checkInvariant(acct)
		})
	}
}

// TestReversalWaitsWhileAnotherChargebackHasExposure checks the step trace of
// the failing order: the reversal of A waits for A while B has exposure, and
// it applies once A arrives.
func TestReversalWaitsWhileAnotherChargebackHasExposure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		run  func(f *fixture, acct string)
	}{
		{"purchase first", func(f *fixture, acct string) {
			f.buy(acct, "txn_buy", 1000)
			f.wantResult(f.adjust("dispute_b", "chargeback", "approved", "txn_buy", 300), webhookApplied)
			f.wantResult(f.adjust("dispute_a/won", "chargeback_reverse", "approved", "txn_buy", 600), webhookPending)
		}},
		{"reversal before the purchase", func(f *fixture, acct string) {
			f.wantResult(f.adjust("dispute_a/won", "chargeback_reverse", "approved", "txn_buy", 600), webhookPending)
			f.clock.Advance(time.Second)
			f.buy(acct, "txn_buy", 1000)
			f.clock.Advance(time.Second)
			f.wantResult(f.adjust("dispute_b", "chargeback", "approved", "txn_buy", 300), webhookApplied)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			tc.run(f, acct)
			f.reconcile()
			// The reversal consumed nothing of dispute B.
			if f.balance(acct) != 7*usd || f.pendingCount() != 1 || f.reversalCount() != 0 || f.restoredTotal() != 0 {
				t.Fatalf("balance %d, pending %d, reversals %d, restored %d", f.balance(acct)/usd, f.pendingCount(), f.reversalCount(), f.restoredTotal()/usd)
			}
			f.clock.Advance(time.Second)
			f.wantResult(f.adjust("dispute_a", "chargeback", "approved", "txn_buy", 600), webhookApplied)
			f.reconcile()
			if f.balance(acct) != 7*usd || f.grantRefunded("txn_buy") != 3*usd || f.pendingCount() != 0 ||
				f.removedTotal() != 9*usd || f.restoredTotal() != 6*usd {
				t.Fatalf("balance %d, refunded %d, pending %d, removed %d, restored %d", f.balance(acct)/usd,
					f.grantRefunded("txn_buy")/usd, f.pendingCount(), f.removedTotal()/usd, f.restoredTotal()/usd)
			}
			f.checkInvariant(acct)
		})
	}
}

// TestReversalLargerThanItsChargebackRestoresOnlyThatChargeback is the cap
// control: a reversal of $10 of a $4 chargeback restores the $4 that the
// chargeback removed and no more.
func TestReversalLargerThanItsChargebackRestoresOnlyThatChargeback(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("dispute_a", "chargeback", "approved", "txn_buy", 400), webhookApplied)
	f.wantResult(f.adjust("dispute_a/won", "chargeback_reverse", "approved", "txn_buy", 1000), webhookApplied)
	if f.balance(acct) != 10*usd || f.removedTotal() != 4*usd || f.restoredTotal() != 4*usd || f.grantRefunded("txn_buy") != 0 {
		t.Fatalf("balance %d, removed %d, restored %d, refunded %d", f.balance(acct)/usd, f.removedTotal()/usd,
			f.restoredTotal()/usd, f.grantRefunded("txn_buy")/usd)
	}
	f.checkInvariant(acct)
}

// TestReversalIgnoresTheChargebackOfAnotherDispute checks
// that the reversal of a dispute whose chargeback never arrives restores
// nothing of other disputes and stays pending, and that the status of the
// webhook stays the documented 200.
func TestReversalIgnoresTheChargebackOfAnotherDispute(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("dispute_b", "chargeback", "approved", "txn_buy", 300), webhookApplied)
	event := paddletest.Event("evt_orphan", paddle.EventAdjustmentUpdated, f.clock.Now(),
		paddletest.Adjustment("dispute_orphan/won", "chargeback_reverse", "approved", "txn_buy", 300))
	if code := f.deliver(event, paddle.SignatureHeaderValue(whSecret, f.clock.Now(), event)); code != http.StatusOK {
		t.Fatal(code)
	}
	f.reconcile()
	if f.balance(acct) != 7*usd || f.pendingCount() != 1 || f.reversalCount() != 0 {
		t.Fatalf("balance %d, pending %d, reversals %d", f.balance(acct)/usd, f.pendingCount(), f.reversalCount())
	}
	f.checkInvariant(acct)
}
