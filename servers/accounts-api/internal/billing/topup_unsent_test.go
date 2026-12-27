// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

// errPolarDialRefused is the dial failure that refusePolarConnections
// injects.
var errPolarDialRefused = errors.New("injected polar dial failure")

// refusePolarConnections makes every charge fail to connect and write no
// request byte. The fixture owns the transport: its dialer reports the failed
// connect through the httptrace ConnectDone hook, as the real dialer does,
// and returns without a socket, so the outcome never depends on a loopback
// port or on a local listener.
func (f *fixture) refusePolarConnections() {
	f.s.polar = polar.New(polar.Config{
		BaseURL:     "http://polar.invalid",
		AccessToken: polartest.AccessToken,
		Client: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if trace := httptrace.ContextClientTrace(ctx); trace != nil && trace.ConnectDone != nil {
					trace.ConnectDone(network, addr, errPolarDialRefused)
				}
				return nil, errPolarDialRefused
			},
		}},
	})
}

// dropPolarResponses delivers the charge to the fake and then fails the
// call before any response header reaches the service, as a connection that
// closes after Polar read the whole request. The fake records the charge and
// the transport fires its write hooks, so the service cannot prove that
// nothing was sent.
func (f *fixture) dropPolarResponses() { f.dropPolarResponsesOf("/finalize") }

// dropPolarResponsesOf drops the answers of the requests whose path ends with
// suffix.
func (f *fixture) dropPolarResponsesOf(suffix string) {
	f.t.Helper()
	base := http.DefaultTransport.(*http.Transport).Clone()
	f.t.Cleanup(base.CloseIdleConnections)
	f.s.polar = polar.New(polar.Config{
		BaseURL:     f.polar.URL,
		AccessToken: polartest.AccessToken,
		Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			resp, err := base.RoundTrip(req)
			if err != nil || !strings.HasSuffix(req.URL.Path, suffix) {
				return resp, err
			}
			// Discard the answer without reading it: the service never sees it.
			_ = resp.Body.Close()
			return nil, errPolarConnectionClosed
		})},
	})
}

// errPolarConnectionClosed is the transport error that dropPolarResponses
// injects after the fake received the request.
var errPolarConnectionClosed = errors.New("injected paddle connection closed before the response headers")

// roundTripFunc is an http.RoundTripper that calls a function.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// A charge that failed to connect was never sent: the manual top-up is
// removed and the same idempotency key charges on the retry.
func TestManualTopUpRefusedConnectionCanBeRetried(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	authorize := func(pgx.Tx) error { return nil }
	key, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	working := f.s.polar
	f.refusePolarConnections()

	_, err = f.s.CreateTopUp(ctx(), acct, "owner-1", key, 25*usd, TopUpNewCharge, authorize, nil, nil)
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("CreateTopUp with a refused connection = %v, want unavailable", err)
	}
	if got := f.topUpStatuses(acct); len(got) != 0 {
		t.Fatalf("top-ups after the refused connection = %v, want none", got)
	}

	f.s.polar = working
	if _, err := f.s.CreateTopUp(ctx(), acct, "owner-1", key, 25*usd, TopUpNewCharge, authorize, nil, nil); err != nil {
		t.Fatalf("retry with the same key = %v", err)
	}
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges after the retry = %d, want 1", n)
	}
}

// A charge that failed to connect does not count toward the automatic
// top-up shutoff.
func TestAutoTopUpRefusedConnectionDoesNotCountTowardShutoff(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
	f.refusePolarConnections()

	for i := 0; i < 3; i++ {
		f.deduct(acct, usd)
		if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
			t.Fatal(err)
		}
	}
	// Each refused charge ends its top-up, so the next deduction queues another;
	// an unknown outcome would stay in flight and block them.
	if got := f.topUpStatuses(acct); len(got) != 3 {
		t.Fatalf("top-ups after refused connections = %v, want 3 ended top-ups", got)
	}
	st, err := loadSettings(ctx(), f.db.Pool, acct)
	if err != nil {
		t.Fatal(err)
	}
	if !st.AutoEnabled || st.ConsecutiveFailures != 0 {
		t.Fatalf("settings after refused connections = %+v, want enabled with no failures", st)
	}
}

// A connection that breaks after the request was written may have charged:
// the manual top-up keeps its unknown-outcome reservation.
func TestManualTopUpBrokenAfterWriteStaysUnknown(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.polar.FailCharges(&polartest.Failure{Status: http.StatusInternalServerError, Code: "internal_error"})

	err := f.manualTopUp(acct, topUpKey)
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("CreateTopUp = %v, want unavailable", err)
	}
	wantStatuses(t, "after the 5xx", f.topUpStatuses(acct), "unknown")
}

// A connection that closes after Polar read the whole charge request, before
// any response header, may have charged: the manual top-up keeps its
// unknown-outcome reservation, and the same key charges nothing again.
func TestManualTopUpConnectionClosedBeforeHeadersStaysUnknown(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.dropPolarResponses()

	err := f.manualTopUp(acct, topUpKey)
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("CreateTopUp = %v, want unavailable", err)
	}
	wantStatuses(t, "after the closed connection", f.topUpStatuses(acct), "unknown")
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges after the closed connection = %d, want 1", n)
	}

	// Replay with the same key, even over a working connection, finds the
	// unknown top-up and sends no second charge until reconciliation.
	f.s.polar = polar.New(polar.Config{BaseURL: f.polar.URL, AccessToken: polartest.AccessToken})
	err = f.manualTopUp(acct, topUpKey)
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("replay = %v, want unavailable", err)
	}
	wantStatuses(t, "after the replay", f.topUpStatuses(acct), "unknown")
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges after the replay = %d, want 1", n)
	}
}

// The automatic top-up keeps the same unknown-outcome reservation when the
// connection closes before any response header, and the worker does not
// charge it again.
func TestAutoTopUpConnectionClosedBeforeHeadersStaysUnknown(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
	f.dropPolarResponses()

	f.deduct(acct, usd)
	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	wantStatuses(t, "after the closed connection", f.topUpStatuses(acct), "unknown")
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges after the closed connection = %d, want 1", n)
	}

	f.deduct(acct, usd)
	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	wantStatuses(t, "after the next run", f.topUpStatuses(acct), "unknown")
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges after the next run = %d, want 1", n)
	}
}

// A lost answer of the draft order charged nothing, so the top-up is removed
// and the same key can charge.
func TestManualTopUpLostDraftAnswerCanBeRetried(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.dropPolarResponsesOf("/v1/orders/")
	if err := f.manualTopUp(acct, topUpKey); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("CreateTopUp = %v, want unavailable", err)
	}
	wantStatuses(t, "after the lost draft", f.topUpStatuses(acct))
	if n := len(f.polar.Charges()); n != 0 {
		t.Fatalf("charges = %d, want 0", n)
	}
	f.s.polar = polar.New(polar.Config{BaseURL: f.polar.URL, AccessToken: polartest.AccessToken})
	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatalf("retry = %v", err)
	}
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges after the retry = %d, want 1", n)
	}
}
