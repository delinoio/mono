// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"fmt"
	"testing"
	"time"
)

// TestAllowPrefixWarningCapacity covers the warning state of the personal API
// key prefix limit: once per prefix every 10 seconds, at most 4096 prefixes,
// and no warning for a new prefix while the state is full.
func TestAllowPrefixWarningCapacity(t *testing.T) {
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	a := &Authenticator{Service: &Service{Now: func() time.Time { return now }}}

	if !a.allowPrefixWarning("sandrun_ordi") {
		t.Fatal("first rejection of a prefix must warn")
	}
	if a.allowPrefixWarning("sandrun_ordi") {
		t.Fatal("second rejection within the interval must not warn")
	}
	now = now.Add(10 * time.Second)
	if !a.allowPrefixWarning("sandrun_ordi") {
		t.Fatal("a rejection after the interval must warn again")
	}

	// Fill the state to its capacity of 4096 prefixes, the first one included.
	for i := 1; len(a.prefixWarnings) < 4096; i++ {
		if !a.allowPrefixWarning(fmt.Sprintf("sandrun_%04d", i)) {
			t.Fatalf("prefix %d below capacity must warn", i)
		}
	}
	if a.allowPrefixWarning("sandrun_full") {
		t.Fatal("a new prefix must not warn while the state is full")
	}
	if len(a.prefixWarnings) != 4096 {
		t.Fatalf("a full state must not grow: %d entries", len(a.prefixWarnings))
	}
	if a.allowPrefixWarning("sandrun_ordi") {
		t.Fatal("a prefix in the state stays quiet for its interval")
	}

	// After the interval the sweep drops the expired entries and makes room.
	now = now.Add(10 * time.Second)
	if !a.allowPrefixWarning("sandrun_full") {
		t.Fatal("a new prefix must warn after a sweep made room")
	}
}
