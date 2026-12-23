// SPDX-License-Identifier: FSL-1.1-ALv2

package grants

import (
	"errors"
	"fmt"
	"testing"
)

// TestReserveAfterChannelReplacement covers a retry of an authorization ID
// whose grant was sent on a replaced agent channel and is still registered,
// because the replaced channel has not unregistered yet.
func TestReserveAfterChannelReplacement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		installed bool
	}{
		{name: "pending"},
		{name: "installed", installed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := New(nil)
			ids := 0
			newID := func() string { ids++; return []string{"first", "second", "third"}[ids-1] }
			old, _, err := r.Reserve(req("auth", "u", "op"), newID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.installed {
				r.Ack(old.ID, accepted, "")
			}
			current := req("auth", "u", "op")
			current.ChannelGen = 2
			// Another request under the ID stays a reuse on any channel.
			changed := current
			changed.OperationID = "other"
			if _, _, err := r.Reserve(changed, newID); !errors.Is(err, ErrReuse) {
				t.Fatalf("reuse on the new channel: %v", err)
			}
			fresh, existing, err := r.Reserve(current, newID)
			if err != nil || existing || fresh.ID == old.ID || fresh.ChannelGen != 2 || fresh.State != Pending {
				t.Fatalf("retry on the new channel: grant = %+v, existing = %t, err = %v", fresh, existing, err)
			}
			requireGrantDone(t, old, "channel replacement")
			if r.Get(old.ID) != nil || r.Len() != 1 {
				t.Fatalf("the replaced channel's grant stayed registered: %d grants", r.Len())
			}
			// The late close of the replaced channel keeps the new grant.
			r.RemoveChannel("d", 1)
			again, existing, err := r.Reserve(current, newID)
			if err != nil || !existing || again != fresh {
				t.Fatalf("retry on an unchanged channel: grant = %v, existing = %t, err = %v", again, existing, err)
			}
			// A call that read the replaced channel before the replacement
			// gets the newer grant and does not remove it.
			late, existing, err := r.Reserve(req("auth", "u", "op"), newID)
			if err != nil || !existing || late != fresh {
				t.Fatalf("call with the older channel: grant = %v, existing = %t, err = %v", late, existing, err)
			}
		})
	}
}

// TestReserveFailureAfterChannelReplacementKeepsRequestBinding covers a retry
// on a newer channel that fails at the limit, because removing the grant of the
// replaced channel frees no slot: a pending replacement and its predecessor
// share one.
func TestReserveFailureAfterChannelReplacementKeepsRequestBinding(t *testing.T) {
	t.Parallel()
	for _, retried := range []string{"predecessor", "replacement"} {
		t.Run(retried, func(t *testing.T) {
			t.Parallel()
			r := New(nil)
			ids := 0
			newID := func() string { ids++; return fmt.Sprint(ids) }
			reserve := func(request Request) *Grant {
				t.Helper()
				g, _, err := r.Reserve(request, newID)
				if err != nil {
					t.Fatal(err)
				}
				return g
			}
			grantsByAuth := map[string]*Grant{"predecessor": reserve(req("predecessor", "u", "op"))}
			r.Ack(grantsByAuth["predecessor"].ID, accepted, "")
			replacement := req("replacement", "u", "op")
			replacement.ReplacesID = grantsByAuth["predecessor"].ID
			grantsByAuth["replacement"] = reserve(replacement)
			var filler *Grant
			for i := 1; i < MaxPerPrincipal; i++ {
				filler = reserve(req(fmt.Sprintf("filler-%d", i), "u", "filler"))
			}

			old := grantsByAuth[retried]
			current := old.Request
			current.ChannelGen = 2
			before := r.Len()
			if g, existing, err := r.Reserve(current, newID); g != nil || existing || !errors.Is(err, ErrLimit) {
				t.Fatalf("retry at the limit: grant = %v, existing = %t, err = %v", g, existing, err)
			}
			if r.Get(old.ID) != old || r.Len() != before {
				t.Fatal("the failed retry changed the registered grants")
			}
			r.Release(filler.ID, filler.DeviceID)
			conflict := current
			conflict.OperationID = "other"
			if _, _, err := r.Reserve(conflict, newID); !errors.Is(err, ErrReuse) {
				t.Fatalf("conflicting request after a failed retry: %v", err)
			}
			fresh, existing, err := r.Reserve(current, newID)
			if err != nil || existing || fresh.ID == old.ID || fresh.ChannelGen != 2 {
				t.Fatalf("retry with a free slot: grant = %+v, existing = %t, err = %v", fresh, existing, err)
			}
			requireGrantDone(t, old, "channel replacement")
			if r.Get(old.ID) != nil {
				t.Fatal("the replaced channel's grant stayed registered")
			}
		})
	}
}
