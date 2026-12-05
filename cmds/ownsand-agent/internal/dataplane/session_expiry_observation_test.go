// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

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

// awaitQueuedAnswer blocks until the answer of run is queued without reading
// it, so the expiry fixture can still check it. It fails the test if the offer
// outlives its lifetime.
func awaitQueuedAnswer(t *testing.T, run *timedOffer, lifetime time.Duration) {
	t.Helper()
	deadline := time.Now().Add(lifetime + 3*time.Second)
	for len(run.results) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("offer outlived its lifetime")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The expiry fixture proves a correct expiry also when its observer resumes
// only after the answer is queued and the expiry cleanup removed the session
// from the session map. A fixture that polled the live session map for the
// gathering state would miss it and report that gathering never started.
func TestOfferExpiryFixtureSurvivesDelayedObserver(t *testing.T) {
	t.Parallel()
	const lifetime = 2 * time.Second
	for _, tc := range offerLifetimeSetters {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			obs, run := w.startExpiringOffer(t, tc.set, lifetime)
			// The observer does nothing until the answer is queued.
			awaitQueuedAnswer(t, run, lifetime)
			time.Sleep(200 * time.Millisecond)
			if n := obs.dp.sessionCount(); n != 0 {
				t.Fatalf("%d sessions in the session map, want the expiry to have removed them before the observer resumes", n)
			}
			requireExpiredDuringSetup(t, obs, run, lifetime)
		})
	}
}

// The expiry fixture still fails when the setup never gathers or the cleanup
// of the expiry is incomplete.
func TestOfferExpiryFixtureRejectsBrokenExpiry(t *testing.T) {
	t.Parallel()
	const lifetime = 2 * time.Second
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
			t.Run("session left in the map", func(t *testing.T) {
				t.Parallel()
				w := newWorld(t)
				obs, run := w.startExpiringOffer(t, tc.set, lifetime)
				awaitQueuedAnswer(t, run, lifetime)
				<-obs.gathering
				obs.mu.Lock()
				s := obs.sess
				obs.mu.Unlock()
				obs.dp.mu.Lock()
				obs.dp.sessions[s.id] = s
				obs.dp.mu.Unlock()
				t.Cleanup(func() {
					obs.dp.mu.Lock()
					delete(obs.dp.sessions, s.id)
					obs.dp.mu.Unlock()
				})
				requireFixtureError(t, obs.expiredDuringSetupError(run, lifetime), "sessions in the session map")
			})
			t.Run("not ended by expiry", func(t *testing.T) {
				t.Parallel()
				w := newWorld(t)
				obs, run := w.startExpiringOffer(t, tc.set, lifetime)
				awaitQueuedAnswer(t, run, lifetime)
				<-obs.gathering
				obs.mu.Lock()
				s := obs.sess
				obs.mu.Unlock()
				s.mu.Lock()
				s.endReason = ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED
				s.mu.Unlock()
				requireFixtureError(t, obs.expiredDuringSetupError(run, lifetime), "end reason")
			})
			t.Run("peer connection left open", func(t *testing.T) {
				t.Parallel()
				w := newWorld(t)
				obs, run := w.startExpiringOffer(t, tc.set, lifetime)
				awaitQueuedAnswer(t, run, lifetime)
				<-obs.gathering
				open, err := webrtc.NewAPI().NewPeerConnection(webrtc.Configuration{})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { open.Close() })
				obs.mu.Lock()
				obs.sess = &session{id: obs.sess.id, pc: open, endReason: ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED}
				obs.mu.Unlock()
				requireFixtureError(t, obs.expiredDuringSetupError(run, lifetime), "peer connection state")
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
