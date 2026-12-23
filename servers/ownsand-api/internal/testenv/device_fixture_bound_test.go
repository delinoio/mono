// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// stubDeviceControlPlane answers the device setup RPCs with fixed responses
// and holds the request of stalled, once the request body has been read, until
// the test ends. reached, when not nil, receives one value for that held
// request. removed makes Authenticate answer with a removal notice.
func stubDeviceControlPlane(t *testing.T, stalled string, reached chan<- struct{}, removed bool) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	auth := &ownsandv1.AuthenticateResponse{Result: &ownsandv1.AuthenticateResponse_Session{
		Session: &ownsandv1.DeviceSession{DeviceSessionCredential: "osd_credential"},
	}}
	if removed {
		auth = &ownsandv1.AuthenticateResponse{Result: &ownsandv1.AuthenticateResponse_RemovalNotice{RemovalNotice: &ownsandv1.RemovalNotice{}}}
	}
	responses := map[string]proto.Message{
		ownsandv1connect.DeviceServiceCreateEnrollmentTokenProcedure: &ownsandv1.CreateEnrollmentTokenResponse{EnrollmentToken: "token"},
		ownsandv1connect.AgentServiceEnrollProcedure:                 &ownsandv1.EnrollResponse{DeviceId: "device-1"},
		ownsandv1connect.AgentServiceCreateChallengeProcedure:        &ownsandv1.CreateChallengeResponse{Nonce: []byte("nonce")},
		ownsandv1connect.AgentServiceAuthenticateProcedure:           auth,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The request body is complete before the stall: the stage is stuck
		// on the response, not on the upload.
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Path == stalled {
			if reached != nil {
				reached <- struct{}{}
			}
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		msg, ok := responses[r.URL.Path]
		if !ok {
			http.Error(w, "unexpected "+r.URL.Path, http.StatusInternalServerError)
			return
		}
		body, err := proto.Marshal(msg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/proto")
		_, _ = w.Write(body)
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	return srv
}

func testDevice(t *testing.T) *Device {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &Device{ID: "device-1", OrgID: "org-1", PrivateKey: priv, Epoch: "epoch-1"}
}

// deviceFixtureStages are the four device setup RPCs, with the start of the
// failure message of each one and the helper that runs it on tb.
func deviceFixtureStages(t *testing.T) []struct {
	name      string
	procedure string
	message   string
	run       func(env *Env, tb testing.TB)
} {
	t.Helper()
	enroll := func(env *Env, tb testing.TB) {
		env.EnrollDeviceT(tb, "org-1", env.User("alice"), ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	}
	device := testDevice(t)
	credential := func(env *Env, tb testing.TB) { env.SessionCredentialT(tb, device) }
	return []struct {
		name      string
		procedure string
		message   string
		run       func(env *Env, tb testing.TB)
	}{
		{"CreateEnrollmentToken", ownsandv1connect.DeviceServiceCreateEnrollmentTokenProcedure, "create enrollment token: ", enroll},
		{"Enroll", ownsandv1connect.AgentServiceEnrollProcedure, "enroll: ", enroll},
		{"CreateChallenge", ownsandv1connect.AgentServiceCreateChallengeProcedure, "authenticate device: create challenge: ", credential},
		{"Authenticate", ownsandv1connect.AgentServiceAuthenticateProcedure, "authenticate device: authenticate: ", credential},
	}
}

// newDeviceHandles returns an environment over srv and the handle that a
// helper is given, which is not the handle of the environment.
func newDeviceHandles(t *testing.T, ctx context.Context, srv *httptest.Server, bound time.Duration) (*Env, *stallingTB, *stallingTB) {
	t.Helper()
	parent := &stallingTB{TB: t, ctx: t.Context(), failed: make(chan string, 1)}
	owner := &stallingTB{TB: t, ctx: ctx, failed: make(chan string, 1)}
	return &Env{T: parent, Server: srv, fixtureTimeout: bound}, owner, parent
}

func assertNoFailure(t *testing.T, tb *stallingTB) {
	t.Helper()
	select {
	case msg := <-tb.failed:
		t.Fatalf("the failure reached the environment handle: %q", msg)
	default:
	}
}

func TestDeviceFixturesReportTheStalledStage(t *testing.T) {
	t.Parallel()
	for _, tc := range deviceFixtureStages(t) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := stubDeviceControlPlane(t, tc.procedure, nil, false)
			env, owner, parent := newDeviceHandles(t, t.Context(), srv, fixtureBoundTestTimeout)
			msg, took := runFixture(t, owner, func() { tc.run(env, owner) })
			if took > fixtureBoundLimit {
				t.Fatalf("the helper took %v, want it bounded near %v", took, fixtureBoundTestTimeout)
			}
			if !strings.HasPrefix(msg, tc.message) || !strings.Contains(msg, "deadline_exceeded") {
				t.Fatalf("Fatalf message = %q, want the %q stage with a deadline error", msg, tc.message)
			}
			assertNoFailure(t, parent)
		})
	}
}

func TestDeviceFixturesEndWithTheOwningContext(t *testing.T) {
	t.Parallel()
	for _, tc := range deviceFixtureStages(t) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reached := make(chan struct{}, 1)
			srv := stubDeviceControlPlane(t, tc.procedure, reached, false)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// The fixture bound is far longer than the test.
			env, owner, parent := newDeviceHandles(t, ctx, srv, time.Minute)
			// Cancel only once the stalled call is in flight.
			go func() {
				select {
				case <-reached:
					cancel()
				case <-ctx.Done():
				}
			}()
			msg, took := runFixture(t, owner, func() { tc.run(env, owner) })
			if took > fixtureBoundLimit {
				t.Fatalf("the helper took %v, the cancellation of the owning context was ignored", took)
			}
			if !strings.HasPrefix(msg, tc.message) || !strings.Contains(msg, "canceled") {
				t.Fatalf("Fatalf message = %q, want the %q stage with a cancellation", msg, tc.message)
			}
			assertNoFailure(t, parent)
		})
	}
}

// TestDeviceFixturesKeepASuccessfulSetup proves that the bound leaves a setup
// that does not stall unchanged, on the handle of a subtest.
func TestDeviceFixturesKeepASuccessfulSetup(t *testing.T) {
	t.Parallel()
	env := &Env{T: t, Server: stubDeviceControlPlane(t, "", nil, false)}
	t.Run("subtest", func(t *testing.T) {
		device := env.EnrollDeviceT(t, "org-1", env.User("alice"), ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
		if device.ID != "device-1" || device.OrgID != "org-1" || len(device.PrivateKey) == 0 || device.Epoch == "" {
			t.Fatalf("device = %+v, want the enrolled device with its key and epoch", device)
		}
		if got := env.SessionCredentialT(t, device); got != "osd_credential" {
			t.Fatalf("credential = %q, want the session credential", got)
		}
	})
}

func TestSessionCredentialReportsARemovalNotice(t *testing.T) {
	t.Parallel()
	srv := stubDeviceControlPlane(t, "", nil, true)
	env, owner, parent := newDeviceHandles(t, t.Context(), srv, fixtureBoundTestTimeout)
	msg, _ := runFixture(t, owner, func() { env.SessionCredentialT(owner, testDevice(t)) })
	if msg != "authenticate device: got a removal notice" {
		t.Fatalf("Fatalf message = %q, want the removal notice", msg)
	}
	assertNoFailure(t, parent)
}

// TestSessionCredentialReportsAHeldDeviceRowLock proves the bound against the
// wired control plane: Authenticate waits on the device row lock, the helper
// fails within the bound and names that stage, and it works once the lock is
// released.
func TestSessionCredentialReportsAHeldDeviceRowLock(t *testing.T) {
	t.Parallel()
	env := New(t)
	org := env.NewOrg("alice")
	device := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)

	tx, err := env.DB.Pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE`, device.ID); err != nil {
		t.Fatalf("lock the device row: %v", err)
	}

	// The bound is long enough for CreateChallenge on a loaded runner, so the
	// stalled stage is the one that waits on the lock.
	const bound = 2 * time.Second
	owner := &stallingTB{TB: t, ctx: t.Context(), failed: make(chan string, 1)}
	blocked := &Env{T: owner, Server: env.Server, fixtureTimeout: bound}
	msg, took := runFixture(t, owner, func() { blocked.SessionCredential(device) })
	if took > fixtureBoundLimit {
		t.Fatalf("SessionCredential took %v, want it bounded near %v", took, bound)
	}
	if !strings.HasPrefix(msg, "authenticate device: authenticate: ") || !strings.Contains(msg, "deadline_exceeded") {
		t.Fatalf("Fatalf message = %q, want the authenticate stage with a deadline error", msg)
	}

	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatalf("release the device row: %v", err)
	}
	if got := env.SessionCredential(device); !strings.HasPrefix(got, "osd_") {
		t.Fatalf("credential = %q, want a device session credential", got)
	}
}
