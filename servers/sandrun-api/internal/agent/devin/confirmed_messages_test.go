// SPDX-License-Identifier: FSL-1.1-ALv2

package devin

import (
	"fmt"
	"testing"
)

func TestUnstoredConfirmationsBoundAndRemove(t *testing.T) {
	t.Parallel()
	var u unstoredConfirmations
	if u.has("a") {
		t.Fatal("empty memory reports a request")
	}
	u.add("a")
	u.add("a")
	if !u.has("a") || len(u.order) != 1 {
		t.Fatalf("after a duplicate add: has=%v order=%v", u.has("a"), u.order)
	}
	u.remove("a")
	u.remove("a")
	if u.has("a") || len(u.order) != 0 {
		t.Fatalf("after remove: has=%v order=%v", u.has("a"), u.order)
	}
	for i := range maxUnstoredConfirmations + 5 {
		u.add(fmt.Sprint(i))
	}
	if len(u.set) != maxUnstoredConfirmations || len(u.order) != maxUnstoredConfirmations {
		t.Fatalf("size = %d set, %d order, want %d", len(u.set), len(u.order), maxUnstoredConfirmations)
	}
	if u.has("0") || u.has("4") || !u.has("5") || !u.has(fmt.Sprint(maxUnstoredConfirmations+4)) {
		t.Fatal("eviction must drop the oldest entries first")
	}
}
