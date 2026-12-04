// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

func TestAutoTopUpSettingsReadOneSnapshot(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
	f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusBadRequest, Code: paddle.CodePaymentDeclined})

	if res := f.deduct(acct, usd); !res.AutoTopUpQueued {
		t.Fatal("first automatic top-up was not queued")
	}
	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	if res := f.deduct(acct, usd); !res.AutoTopUpQueued {
		t.Fatal("second automatic top-up was not queued")
	}

	// Read on a fixture-owned connection outside the application pool so the
	// worker still finds a pooled connection when the pool allows only one
	// (pool_max_conns=1); a pooled checkout would starve the worker.
	readConn, err := pgx.ConnectConfig(ctx(), f.db.Pool.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readConn.Close(context.Background()) })
	now := f.clock.Now()
	var declineRan bool
	q := &interleavingQuerier{inner: readConn, afterFirst: func() {
		if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
			t.Fatal(err)
		}
		// ProcessAutoTopUps returns nil when it claims no work, so verify the
		// second decline was persisted before the buffered read finishes.
		settings, err := LoadAutoTopUpSettings(ctx(), f.db.Pool, acct, now)
		if err != nil {
			t.Fatal(err)
		}
		if settings.GetConsecutiveFailures() != 2 {
			t.Fatalf("setup: consecutive failures after the second decline = %d, want 2", settings.GetConsecutiveFailures())
		}
		declineRan = true
	}}
	read := func(q db.Querier) *accountsv1.AutoTopUpSettings {
		t.Helper()
		settings, err := LoadAutoTopUpSettings(ctx(), q, acct, now)
		if err != nil {
			t.Fatal(err)
		}
		return settings
	}
	before := read(q)
	if !declineRan {
		t.Fatal("the second decline did not run between the buffered read and its result")
	}
	after := read(readConn)
	want := &accountsv1.AutoTopUpSettings{
		Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 25 * usd,
		MonthlyCapUsdMicros: 100 * usd, ConsecutiveFailures: 1, MonthToDateUsdMicros: 25 * usd,
	}
	if !proto.Equal(before, want) {
		t.Errorf("read during the second decline = %v, want %v", before, want)
	}
	want.Enabled, want.ConsecutiveFailures, want.MonthToDateUsdMicros = false, 2, 0
	if !proto.Equal(after, want) {
		t.Errorf("read after the second decline = %v, want %v", after, want)
	}
}
