// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"net"
	"net/http"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

// refusePaddleConnections points the service at a loopback port with no
// listener, so every charge fails to connect and no request byte is written.
func (f *fixture) refusePaddleConnections(t *testing.T) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	f.s.paddle = paddle.New(paddle.Config{BaseURL: "http://" + addr, APIKey: paddletest.APIKey})
}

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
	working := f.s.paddle
	f.refusePaddleConnections(t)

	err = f.s.CreateTopUp(ctx(), acct, "owner-1", key, 25*usd, authorize, nil, nil)
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("CreateTopUp with a refused connection = %v, want unavailable", err)
	}
	if got := f.topUpStatuses(acct); len(got) != 0 {
		t.Fatalf("top-ups after the refused connection = %v, want none", got)
	}

	f.s.paddle = working
	if err := f.s.CreateTopUp(ctx(), acct, "owner-1", key, 25*usd, authorize, nil, nil); err != nil {
		t.Fatalf("retry with the same key = %v", err)
	}
	if n := len(f.paddle.Charges()); n != 1 {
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
	f.refusePaddleConnections(t)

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
	f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusInternalServerError, Code: "internal_error"})

	err := f.manualTopUp(acct, topUpKey)
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("CreateTopUp = %v, want unavailable", err)
	}
	wantStatuses(t, "after the 5xx", f.topUpStatuses(acct), "unknown")
}
