// SPDX-License-Identifier: Apache-2.0

package keys

import (
	"encoding/json"
	"testing"
	"time"
)

// Each token version keeps the person who received it, also during an overlap.
func TestTokenHolders(t *testing.T) {
	t.Parallel()
	var s State
	now := time.Now()
	call := func(action string, in any) any {
		t.Helper()
		raw, _ := json.Marshal(in)
		out, err := s.Execute("alice", "w", action, raw, now)
		if err != nil {
			t.Fatal(action, err)
		}
		return out
	}
	holder := func(token string) string {
		t.Helper()
		a, err := s.Authenticate(token, "", now)
		if err != nil {
			t.Fatal(err)
		}
		return a.Holder
	}
	first := call("key.issue", struct{}{}).(Issued)
	if holder(first.Token) != "" {
		t.Fatal("an unrecorded token has a holder")
	}
	s.Disclosed(first.KeyID, first.VersionID, "alice")
	second := call("key.rotate", map[string]any{"KeyID": first.KeyID, "OverlapSeconds": 60}).(Issued)
	s.Disclosed(second.KeyID, second.VersionID, "bob")
	if holder(first.Token) != "alice" || holder(second.Token) != "bob" {
		t.Fatal("the versions share a holder")
	}
	if a, err := s.Inspect("w", first.KeyID, "", now); err != nil || a.Holder != "bob" {
		t.Fatal(a, err)
	}
	child := call("key.derive", map[string]any{"KeyID": first.KeyID, "ExpiresAt": now.Add(time.Minute)}).(Issued)
	if holder(child.Token) != "" {
		t.Fatal("a derived token inherited the holder of its parent")
	}
	now = now.Add(2 * time.Minute)
	plan := call("key.schedule", map[string]any{"KeyID": first.KeyID, "Destination": "d", "At": now.Add(time.Second)}).(*Schedule)
	plan.Holder = "alice"
	now = now.Add(2 * time.Second)
	d, ok := s.BeginDelivery(now)
	if !ok || s.FinishDelivery(d.ID, true, now) != nil || holder(d.Token) != "alice" {
		t.Fatal("a scheduled delivery lost its holder")
	}
}
