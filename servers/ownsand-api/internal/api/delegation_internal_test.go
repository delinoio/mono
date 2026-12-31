// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"strings"
	"testing"
)

func TestActingUserHeader(t *testing.T) {
	t.Parallel()
	for _, users := range [][]string{nil, {}, {""}, {" "}, {"alice", "bob"}, {"alice,bob"}, {"a\x00"}, {"a\x1f"}, {"a\x7f"}, {"a\u0080"}, {"a\u009f"}, {"a\xff"}, {strings.Repeat("é", 65)}} {
		if validActingUser(users) {
			t.Errorf("accepted %q", users)
		}
	}
	if !validActingUser([]string{strings.Repeat("é", 64)}) {
		t.Fatal("rejected a 128-byte user ID")
	}
}
