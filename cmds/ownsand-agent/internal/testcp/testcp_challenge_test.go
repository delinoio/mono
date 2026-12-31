// SPDX-License-Identifier: FSL-1.1-ALv2

package testcp

import (
	"context"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/identity"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// challengeFixture enrolls one device on a fake whose challenge clock the test
// controls.
type challengeFixture struct {
	t        *testing.T
	s        *Server
	client   ownsandv1connect.AgentServiceClient
	key      *identity.Key
	deviceID string
	now      time.Time
}

func newChallengeFixture(t *testing.T) *challengeFixture {
	t.Helper()
	s := New(t)
	f := &challengeFixture{t: t, s: s, now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	s.SetNow(func() time.Time { return f.now })
	f.client = ownsandv1connect.NewAgentServiceClient(http.DefaultClient, s.URL)
	key, _, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	f.key = key
	resp, err := f.client.Enroll(context.Background(), connect.NewRequest(&ownsandv1.EnrollRequest{EnrollmentToken: Token, PublicKey: key.PublicKey()}))
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	f.deviceID = resp.Msg.GetDeviceId()
	return f
}

// challenge creates a challenge at the current fake time.
func (f *challengeFixture) challenge() *ownsandv1.CreateChallengeResponse {
	f.t.Helper()
	resp, err := f.client.CreateChallenge(context.Background(), connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: f.deviceID}))
	if err != nil {
		f.t.Fatalf("CreateChallenge: %v", err)
	}
	return resp.Msg
}

func (f *challengeFixture) authenticate(ch *ownsandv1.CreateChallengeResponse) error {
	_, err := f.client.Authenticate(context.Background(), connect.NewRequest(&ownsandv1.AuthenticateRequest{
		DeviceId: f.deviceID, Nonce: ch.GetNonce(), Signature: f.key.Sign(identity.PurposeAuthenticate, ch.GetNonce()),
	}))
	return err
}

func (f *challengeFixture) confirmRemoval(ch *ownsandv1.CreateChallengeResponse) error {
	_, err := f.client.ConfirmRemoval(context.Background(), connect.NewRequest(&ownsandv1.ConfirmRemovalRequest{
		DeviceId: f.deviceID, Nonce: ch.GetNonce(), Signature: f.key.Sign(identity.PurposeConfirmRemoval, ch.GetNonce()),
	}))
	return err
}

func requireUnauthenticated(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s succeeded, want unauthenticated", what)
	}
	if got := connect.CodeOf(err); got != connect.CodeUnauthenticated {
		t.Fatalf("%s code = %v (%v), want unauthenticated", what, got, err)
	}
}

func TestChallengeAdvertisesFixedLifetime(t *testing.T) {
	t.Parallel()
	f := newChallengeFixture(t)
	ch := f.challenge()
	if got, want := ch.GetExpireTime().AsTime(), f.now.Add(60*time.Second); !got.Equal(want) {
		t.Fatalf("ExpireTime = %v, want %v", got, want)
	}
}

func TestAuthenticateChallengeExpiryBoundary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		offset  time.Duration // from the advertised deadline
		wantErr bool
	}{
		{name: "just before the deadline", offset: -time.Nanosecond},
		{name: "at the deadline", offset: 0, wantErr: true},
		{name: "after the deadline", offset: time.Nanosecond, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newChallengeFixture(t)
			ch := f.challenge()
			f.now = ch.GetExpireTime().AsTime().Add(tc.offset)
			err := f.authenticate(ch)
			if tc.wantErr {
				requireUnauthenticated(t, "Authenticate", err)
			} else if err != nil {
				t.Fatalf("Authenticate: %v", err)
			}
		})
	}
}

func TestConfirmRemovalChallengeExpiryBoundary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		offset       time.Duration // from the advertised deadline
		wantErr      bool
		wantConfirms int
	}{
		{name: "just before the deadline", offset: -time.Nanosecond, wantConfirms: 1},
		{name: "at the deadline", offset: 0, wantErr: true},
		{name: "after the deadline", offset: time.Nanosecond, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newChallengeFixture(t)
			f.s.MarkRemoved(f.deviceID)
			ch := f.challenge()
			f.now = ch.GetExpireTime().AsTime().Add(tc.offset)
			err := f.confirmRemoval(ch)
			if tc.wantErr {
				requireUnauthenticated(t, "ConfirmRemoval", err)
			} else if err != nil {
				t.Fatalf("ConfirmRemoval: %v", err)
			}
			if got := f.s.Confirms(); got != tc.wantConfirms {
				t.Fatalf("Confirms = %d, want %d", got, tc.wantConfirms)
			}
		})
	}
}

// An expired challenge is rejected without being consumed, as in production:
// the same nonce still works when the clock is back inside the window.
func TestExpiredChallengeIsNotConsumed(t *testing.T) {
	t.Parallel()
	t.Run("Authenticate", func(t *testing.T) {
		f := newChallengeFixture(t)
		ch := f.challenge()
		in := f.now
		f.now = ch.GetExpireTime().AsTime()
		requireUnauthenticated(t, "Authenticate", f.authenticate(ch))
		f.now = in
		if err := f.authenticate(ch); err != nil {
			t.Fatalf("Authenticate inside the window after a rejection: %v", err)
		}
	})
	t.Run("ConfirmRemoval", func(t *testing.T) {
		f := newChallengeFixture(t)
		f.s.MarkRemoved(f.deviceID)
		ch := f.challenge()
		in := f.now
		f.now = ch.GetExpireTime().AsTime()
		requireUnauthenticated(t, "ConfirmRemoval", f.confirmRemoval(ch))
		if got := f.s.Confirms(); got != 0 {
			t.Fatalf("Confirms after an expired challenge = %d, want 0", got)
		}
		f.now = in
		if err := f.confirmRemoval(ch); err != nil {
			t.Fatalf("ConfirmRemoval inside the window after a rejection: %v", err)
		}
		if got := f.s.Confirms(); got != 1 {
			t.Fatalf("Confirms = %d, want 1", got)
		}
	})
}

// The default clock is wall time, so a challenge created now is valid now.
func TestChallengeDefaultClock(t *testing.T) {
	t.Parallel()
	f := newChallengeFixture(t)
	f.s.SetNow(nil)
	ch := f.challenge()
	if err := f.authenticate(ch); err != nil {
		t.Fatalf("Authenticate with the default clock: %v", err)
	}
}
