// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"testing"

	run "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestDeviceVisibleOnlyToSessionOwner(t *testing.T) {
	t.Parallel()
	const device = "0190f3c4-0000-7000-8000-000000000001"
	tx := &Tx{Session: &Session{OwnerUserID: "owner", DevState: run.RequestState_REQUEST_STATE_RUNNING}}
	for _, id := range []string{device, ""} {
		if err := tx.applyDev(t.Context(), &run.DevSession{State: tx.DevState, OwnsandDeviceId: id}); err != nil {
			t.Fatal(err)
		}
		if got := tx.Proto("owner").OwnsandDeviceId; got != device {
			t.Fatalf("owner saw %q, want %q", got, device)
		}
		if got := tx.Proto("another").OwnsandDeviceId; got != "" {
			t.Fatalf("other member saw %q", got)
		}
	}
}
