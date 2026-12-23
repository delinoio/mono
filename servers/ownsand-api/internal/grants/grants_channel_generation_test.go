// SPDX-License-Identifier: FSL-1.1-ALv2

package grants

import (
	"errors"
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
