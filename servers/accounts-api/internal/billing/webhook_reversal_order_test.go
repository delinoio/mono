// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"fmt"
	"slices"
	"testing"
	"time"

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

// The reversal may arrive before one or both chargebacks. Each adjustment
// has an independent Paddle ID, even when the amounts match.
func TestReversalOfChargebacksIsOrderIndependent(t *testing.T) {
	t.Parallel()
	for _, otherCents := range []int64{300, 600} {
		other := otherCents * (usd / 100)
		names := []string{"purchase", "cb_b", "cb_a", "rv_a"}
		for _, order := range permutations(names) {
			t.Run(fmt.Sprintf("%d/%v", otherCents, order), func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				acct := f.account()
				events := map[string]func(){
					"purchase": func() { f.buy(acct, "txn_buy", 1000) },
					"cb_b":     func() { f.adjust("adj_b", "chargeback", "approved", "txn_buy", otherCents) },
					"cb_a":     func() { f.adjust("adj_a", "chargeback", "approved", "txn_buy", 600) },
					"rv_a":     func() { f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 600) },
				}
				for _, name := range order {
					f.clock.Advance(time.Second)
					events[name]()
				}
				f.reconcile()
				if f.balance(acct) != 10*usd-other || f.grantRefunded("txn_buy") != other || f.restoredTotal() != 6*usd || f.reversalCount() != 1 || f.pendingCount() != 0 {
					t.Fatalf("balance %d, refunded %d, restored %d, reversal rows %d, pending %d", f.balance(acct), f.grantRefunded("txn_buy"), f.restoredTotal(), f.reversalCount(), f.pendingCount())
				}
				f.checkInvariant(acct)
				f.replayAdjustments(acct, map[string]map[string]any{
					"cb_b": paddletest.Adjustment("adj_b", "chargeback", "approved", "txn_buy", otherCents),
					"cb_a": paddletest.Adjustment("adj_a", "chargeback", "approved", "txn_buy", 600),
					"rv_a": paddletest.Adjustment("adj_rev", "chargeback_reverse", "approved", "txn_buy", 600),
				})
			})
		}
	}
}
