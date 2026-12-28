// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"testing"
	"time"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/usage"
)

func TestCompletedJobUsageAfterExpiry(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	runnerID, stopDrivers := prepareWaitingRunner(t, w)
	stopDrivers()
	w.env.Clock.Advance(time.Hour + time.Minute)
	w.l.Engine.Pass(t.Context(), w.org.ID)
	expired := w.requestOfJob(t, 1)
	if expired.GetState() != sandrunv1.RequestState_REQUEST_STATE_EXPIRED {
		t.Fatalf("expected an expired request, got %v", expired)
	}

	// Enable local usage recording after provisioning to keep Accounts RPCs
	// out of this webhook test. GitHub never delivered in_progress.
	w.env.App.Service.Billing = usage.New("", "", "", "", accounts.ServiceId_SERVICE_ID_SANDRUN, accounts.Meter_METER_SANDRUN_CI_JOB)
	checkUsage := func(want int64) {
		t.Helper()
		var jobs, amount int64
		if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT coalesce(sum(quantity),0), coalesce(sum(amount_usd_micros),0) FROM product_usage WHERE organization_id=$1", w.org.ID).Scan(&jobs, &amount); err != nil {
			t.Fatal(err)
		}
		if jobs != want || amount != want*5000 {
			t.Fatalf("jobs=%d amount=%d, want %d jobs at 5000 each", jobs, amount, want)
		}
	}
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, "foreign"))
	checkUsage(0)
	for range 2 {
		w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, "sandrun-"+runnerID))
		checkUsage(1)
	}
	if got := w.requestOfJob(t, 1); got.GetState() != expired.GetState() || got.GetEndReason() != expired.GetEndReason() || got.GetRunnerId() != "" {
		t.Fatalf("completion changed the expired request: %v", got)
	}
}
