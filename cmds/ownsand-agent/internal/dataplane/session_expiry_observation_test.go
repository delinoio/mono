// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"strings"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// startExpiringOffer starts an offer with the given lifetime on a data plane
// whose gathering takes longer than the lifetime, and returns the observation
// of its setup and the offer in flight.
func (w *world) startExpiringOffer(t *testing.T, set func(lifetime time.Duration) func(*ownsandv1.SignalingOffer, time.Time), lifetime time.Duration) (*setupObservation, *timedOffer) {
	t.Helper()
	dp := newGatheringPlane(w, silentSTUN(t))
	obs := observeSetup(dp)
	ch := newChannel(1)
	dp.ChannelOpened(ch)
	return obs, w.startTimedOffer(t, dp, ch, 0, set(lifetime))
}

// The expiry fixture still fails when the setup never gathers.
func TestOfferExpiryFixtureRejectsBrokenExpiry(t *testing.T) {
	t.Parallel()
	for _, tc := range offerLifetimeSetters {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			t.Run("never gathers", func(t *testing.T) {
				t.Parallel()
				// The lifetime is over on arrival, so the agent answers
				// before it creates a peer connection.
				w := newWorld(t)
				obs, run := w.startExpiringOffer(t, tc.set, 0)
				requireFixtureError(t, obs.expiredDuringSetupError(run, 0), "did not start to gather candidates")
			})
		})
	}
}

func requireFixtureError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("fixture error = %v, want it to contain %q", err, want)
	}
}
