// SPDX-License-Identifier: FSL-1.1-ALv2

package devin

import (
	"fmt"
	"testing"
)

func TestUnstoredMessagesBoundAndRemove(t *testing.T) {
	t.Parallel()
	var u unstoredMessages
	if _, ok := u.get("a"); ok {
		t.Fatal("empty memory reports a request")
	}
	u.add("a", messageUncertain)
	u.add("a", messageConfirmed)
	if got, ok := u.get("a"); !ok || got != messageUncertain || len(u.order) != 1 {
		t.Fatalf("after a duplicate add: outcome=%v ok=%v order=%v", got, ok, u.order)
	}
	u.remove("a")
	u.remove("a")
	if _, ok := u.get("a"); ok || len(u.order) != 0 {
		t.Fatalf("after remove: ok=%v order=%v", ok, u.order)
	}
	for i := range maxUnstoredMessages + 5 {
		u.add(fmt.Sprint(i), messageConfirmed)
	}
	if len(u.outcomes) != maxUnstoredMessages || len(u.order) != maxUnstoredMessages {
		t.Fatalf("size = %d outcomes, %d order, want %d", len(u.outcomes), len(u.order), maxUnstoredMessages)
	}
	for id, want := range map[string]bool{"0": false, "4": false, "5": true, fmt.Sprint(maxUnstoredMessages + 4): true} {
		if _, ok := u.get(id); ok != want {
			t.Fatalf("request %s remembered = %v, want %v: eviction must drop the oldest entries first", id, ok, want)
		}
	}
}
