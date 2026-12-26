// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestDevinConcurrentReleaseSendsOneOperatorMessage holds the operator message
// of the lease holder's release while a second instance releases the same
// ended, unstarted claim. The session must get one message, also when the
// release call of the first attempt fails and the claim is released later.
func TestDevinConcurrentReleaseSendsOneOperatorMessage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		failReleases bool
	}{
		{name: "release accepted"},
		{name: "release retried", failReleases: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const sid = "ses-two-instances"
			w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			w.full()
			w.devin.AddSession(sid, true)
			req := w.requestBySource(t, sid)
			var next layers.Layers
			replica := w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
				OwnSand: w.fake, Devin: devin.Options{BaseURL: w.devin.Server.URL, ReleaseGrace: time.Minute},
			}, &next))
			// The holder keeps the lease, so only the explicit Poll below runs
			// on the second instance.
			replica.StopBackground()
			w.devin.FailReleases(tc.failReleases)
			gate := w.devin.GateMessages(sid)
			t.Cleanup(gate.Release)

			w.env.Clock.Advance(2 * time.Hour)
			select {
			case <-gate.Arrived():
			case <-time.After(lockWaitTimeout):
				t.Fatal("the holder did not send the operator message")
			}
			polled := make(chan struct{})
			go func() { defer close(polled); next.Agents.Poll(t.Context()) }()
			// The second instance either waits for the first release or
			// sends its own message.
			eventually(t, "the second release attempt", func() bool {
				select {
				case <-gate.Arrived():
					return true
				default:
				}
				var waiting bool
				if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
					AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				return waiting
			})
			gate.Release()
			select {
			case <-polled:
			case <-time.After(lockWaitTimeout):
				t.Fatal("the second instance did not finish its poll")
			}

			if tc.failReleases {
				w.assertClaim(t, req.GetRequestId(), agent.ClaimHeld)
				w.devin.FailReleases(false)
			}
			eventually(t, "the claim released", func() bool {
				next.Agents.Poll(t.Context())
				cl, err := next.Agents.Claim(t.Context(), req.GetRequestId())
				return err == nil && cl.State == agent.ClaimReleased
			})
			if m := w.devin.Messages(sid); len(m) != 1 {
				t.Fatalf("operator messages = %q, want one", m)
			}
			if releases := w.devin.Releases(sid); releases != 1 {
				t.Fatalf("releases = %d, want 1", releases)
			}
		})
	}
}
