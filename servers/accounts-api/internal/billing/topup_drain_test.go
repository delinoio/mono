// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

// holdCharge is an HTTP transport that holds a one-time charge until release
// runs, then forwards it to the fake Polar server. It models a provider
// whose response arrives after the public HTTP drain ended.
type holdCharge struct {
	next    http.RoundTripper
	started chan struct{}
	release chan struct{}
	once    sync.Once
	// releaseOnce makes releaseCharge safe to call from the test body and from
	// the cleanup that runs after an early failure.
	releaseOnce sync.Once
}

func newHoldCharge() *holdCharge {
	return &holdCharge{next: http.DefaultTransport, started: make(chan struct{}), release: make(chan struct{})}
}

func (h *holdCharge) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/finalize") {
		h.once.Do(func() { close(h.started) })
		select {
		case <-h.release:
		case <-req.Context().Done():
			return nil, context.Cause(req.Context())
		}
	}
	return h.next.RoundTrip(req)
}

// releaseCharge lets the held charge continue. It is safe to call more than once.
func (h *holdCharge) releaseCharge() {
	h.releaseOnce.Do(func() { close(h.release) })
}

func (h *holdCharge) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-h.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the charge never reached the provider")
	}
}

// drainTestJoinTimeout bounds each wait of the cleanup of a drain test. The
// held charge is released first, so a goroutine that outlives it is a defect.
const drainTestJoinTimeout = 10 * time.Second

// waitDrainTestGoroutine waits for done to close and reports a goroutine that
// does not stop within drainTestJoinTimeout.
func waitDrainTestGoroutine(t *testing.T, name string, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(drainTestJoinTimeout):
		t.Errorf("%s did not stop within %v during cleanup", name, drainTestJoinTimeout)
	}
}

// drainFixture returns a fixture whose Polar charge is held by the returned
// transport, and an account with an active subscription.
func drainFixture(t *testing.T) (*fixture, string, *holdCharge) {
	t.Helper()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	hold := newHoldCharge()
	f.s.polar = polar.New(polar.Config{
		BaseURL:     f.polar.URL,
		AccessToken: polartest.AccessToken,
		Client:      &http.Client{Transport: hold},
	})
	return f, acct, hold
}

func (f *fixture) providerAcceptTimeSet(acct string) bool {
	f.t.Helper()
	var set bool
	err := f.db.Pool.QueryRow(ctx(), `SELECT bool_and(provider_accept_time IS NOT NULL) FROM top_ups
		WHERE billing_account_id = $1`, acct).Scan(&set)
	if err != nil {
		f.t.Fatal(err)
	}
	return set
}

// The drain waits for a manual top-up whose charge is still with the
// provider, even when the HTTP connection of its handler was force-closed
// after the public drain deadline. The outcome is recorded before the drain
// returns, and a repeated key sends no second charge.
func TestDrainManualTopUpsWaitsForCommittedCharge(t *testing.T) {
	t.Parallel()
	f, acct, hold := drainFixture(t)

	handlerEntered := make(chan struct{})
	handlerDone := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(handlerEntered)
		defer close(handlerDone)
		// Like the Connect handler, the top-up outlives the request context.
		_, err := f.s.CreateTopUp(r.Context(), acct, "admin-user", topUpKey, 25*usd, TopUpNewCharge, func(pgx.Tx) error { return nil }, nil, nil)
		if err != nil {
			t.Errorf("CreateTopUp: %v", err)
		}
	})}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// The done channels are closed, not sent to, so the cleanup below can wait
	// on them after the normal path already did.
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(listener)
	}()

	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		resp, err := http.Post("http://"+listener.Addr().String(), "text/plain", nil) //nolint:noctx // The request ends when the server closes the connection.
		if err == nil {
			_ = resp.Body.Close()
		}
	}()

	// drainStarted is set once the drain goroutine starts, and drainDone is
	// closed when it returns. The cleanup reads drainStarted after the test
	// function returned or failed, on the same goroutine.
	var (
		drainStarted bool
		drainDone    = make(chan struct{})
		drainErr     error
	)
	// Registered after the fixture, so it runs before the database closes. A
	// failed assertion below cannot skip it: it closes the server and the
	// listener, releases the held charge and joins every goroutine of this
	// test, each with a bounded wait.
	t.Cleanup(func() {
		hold.releaseCharge()
		_ = srv.Close()
		_ = listener.Close()
		waitDrainTestGoroutine(t, "the server", serveDone)
		waitDrainTestGoroutine(t, "the client", clientDone)
		select {
		case <-handlerEntered:
			waitDrainTestGoroutine(t, "the handler", handlerDone)
		default:
			// The request never reached the handler, so nothing runs.
		}
		if drainStarted {
			waitDrainTestGoroutine(t, "DrainManualTopUps", drainDone)
		}
	})

	hold.waitStarted(t)
	wantStatuses(t, "while the provider holds the charge", f.topUpStatuses(acct), "charging")

	// The public drain deadline expires and the server cuts the connection.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown = %v, want the drain deadline error", err)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	<-serveDone
	<-clientDone

	drainStarted = true
	go func() {
		defer close(drainDone)
		drainCtx, cancelDrain := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancelDrain()
		drainErr = f.s.DrainManualTopUps(drainCtx)
	}()
	select {
	case <-drainDone:
		t.Fatalf("DrainManualTopUps returned %v while the charge was held", drainErr)
	case <-time.After(200 * time.Millisecond):
	}

	hold.releaseCharge()
	<-drainDone
	if drainErr != nil {
		t.Fatalf("DrainManualTopUps: %v", drainErr)
	}
	// The drain returned, so the database could close now: the outcome is in.
	wantStatuses(t, "after the drain", f.topUpStatuses(acct), "charged")
	if !f.providerAcceptTimeSet(acct) {
		t.Fatal("provider_accept_time is not recorded after the drain")
	}
	<-handlerDone

	// A new top-up is rejected after the drain started, and a repeated key
	// is answered without a second charge.
	err = f.manualTopUp(acct, topUpKey)
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeUnavailable {
		t.Fatalf("CreateTopUp after the drain = %v, want unavailable", err)
	}
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges = %d, want 1", n)
	}
}

// A drain whose context ends first reports the cause and keeps rejecting new
// top-ups; the held top-up still records its outcome afterwards.
func TestDrainManualTopUpsReportsTimeout(t *testing.T) {
	t.Parallel()
	f, acct, hold := drainFixture(t)
	// topUpDone is closed, not sent to, so the cleanup below can wait on it
	// after the normal path already did.
	var topUpErr error
	topUpDone := make(chan struct{})
	go func() {
		defer close(topUpDone)
		topUpErr = f.manualTopUp(acct, topUpKey)
	}()
	// Registered after the fixture, so it runs before the fake provider and
	// the database close, also after a failed assertion below.
	t.Cleanup(func() {
		hold.releaseCharge()
		waitDrainTestGoroutine(t, "the held CreateTopUp", topUpDone)
	})
	hold.waitStarted(t)

	drainCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := f.s.DrainManualTopUps(drainCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("DrainManualTopUps = %v, want the deadline error", err)
	}
	other := f.manualTopUp(acct, "0197f2c0-0000-7000-8000-000000000002")
	var connectErr *connect.Error
	if !errors.As(other, &connectErr) || connectErr.Code() != connect.CodeUnavailable {
		t.Fatalf("CreateTopUp during the drain = %v, want unavailable", other)
	}

	hold.releaseCharge()
	<-topUpDone
	if topUpErr != nil {
		t.Fatalf("held CreateTopUp: %v", topUpErr)
	}
	wantStatuses(t, "after the release", f.topUpStatuses(acct), "charged")
	if err := f.s.DrainManualTopUps(context.Background()); err != nil {
		t.Fatalf("second DrainManualTopUps: %v", err)
	}
}

// A drain with no admitted top-up returns at once.
func TestDrainManualTopUpsWithoutTopUps(t *testing.T) {
	t.Parallel()
	s := New(Config{})
	if err := s.DrainManualTopUps(context.Background()); err != nil {
		t.Fatalf("DrainManualTopUps: %v", err)
	}
}
