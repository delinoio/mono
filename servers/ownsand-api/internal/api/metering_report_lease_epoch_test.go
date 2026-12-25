// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestMeteringReportStopsWhenTheSameInstanceReacquiresTheLease drives the
// reporter of a running app with its real lease. The first batch RPC is held
// while the instance releases the lease and acquires it again. The held pass
// belongs to the earlier lease period, so it acknowledges its first batch and
// sends no second batch. The next pass, which the new acquisition wakes,
// reports the row that stayed due.
func TestMeteringReportStopsWhenTheSameInstanceReacquiresTheLease(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fake := accountstest.New(t, nil)
	ticks := make(chan time.Time)
	env := testenv.New(t, testenv.WithAccounts(fake), func(o *app.Options) { o.LeaseRenewTicks = ticks })
	env.WaitForLease()
	firstEpoch, held := env.App.Lease.Ownership()
	if !held {
		t.Fatal("the instance does not hold the lease")
	}
	org := env.NewOrg("alice")

	// Seed one more due row than a batch holds.
	due := env.Clock.Now().Add(-time.Hour)
	first := due.Add(-48 * time.Hour).Truncate(5 * time.Minute)
	if _, err := env.DB.Pool.Exec(ctx, `INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time)
		SELECT $1, $2, $3::timestamptz + make_interval(mins => 5 * i), 1, 1, $4, $4 FROM generate_series(0, $5 - 1) AS i`,
		org.ID, int16(ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS), first, due, billing.MaxReportBatch+1); err != nil {
		t.Fatal(err)
	}
	gate := fake.Hold(accountstest.MethodReportUsage)
	// Release the held request when the test ends. A local deadline can fail
	// the test while a request waits at the gate, and the fake server's
	// cleanup waits for outstanding requests. Gate.Release is idempotent, so
	// the explicit release after the lease reacquisition stays.
	t.Cleanup(gate.Release)
	env.App.Metering.WakeReporter()
	select {
	case <-gate.Entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first batch RPC did not start")
	}

	// End the lease period and start a new one while the RPC is held.
	env.App.Lease.Release()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case ticks <- time.Now():
		case <-deadline:
			t.Fatal("the lease renewal did not receive a tick")
		}
		if epoch, held := env.App.Lease.Ownership(); held && epoch > firstEpoch {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	gate.Release()

	err := pollReportCount(ctx, 20*time.Second, billing.MaxReportBatch+1, func(ctx context.Context) (int, error) {
		var n int
		err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM usage_outbox WHERE organization_id = $1 AND report_time IS NOT NULL", org.ID).Scan(&n)
		return n, err
	})
	if err != nil {
		t.Fatalf("waiting for the next pass: %v", err)
	}
	if !strings.Contains(env.Logs.String(), "billing_usage_report_lease_lost") {
		t.Fatal("the held pass did not stop with billing_usage_report_lease_lost after the lease period changed")
	}
	if got := fake.Calls(accountstest.MethodReportUsage); got != 2 {
		t.Fatalf("ReportUsage calls = %d, want 2: the held pass sends one batch and the next pass the remaining row", got)
	}
}

// pollReportCount waits until observe returns want. One deadline bounds the
// complete wait, including a pending observation, and a match after it fails.
// The error names the last completed observation, so a caller does not have to
// read the count again.
func pollReportCount(parent context.Context, timeout time.Duration, want int, observe func(context.Context) (int, error)) error {
	last := "none"
	err := pollChannel(parent, timeout, func(ctx context.Context) (bool, error) {
		n, err := observe(ctx)
		if err != nil {
			return false, err
		}
		last = strconv.Itoa(n)
		return n == want, nil
	})
	if err != nil {
		return fmt.Errorf("reported rows: last observation %s, want %d: %w", last, want, err)
	}
	return nil
}
