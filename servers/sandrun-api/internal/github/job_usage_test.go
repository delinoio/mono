// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"testing"

	"github.com/jackc/pgx/v5"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/internal/usage"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

func TestJobUsage(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	layer := Layer{svc: &api.Service{Billing: usage.New("", "", "", "", accounts.ServiceId_SERVICE_ID_SANDRUN, accounts.Meter_METER_SANDRUN_CI_JOB)}}
	ctx := t.Context()
	org := api.NewID()
	for _, job := range []int64{11, 11, 12} {
		if err := database.InTx(ctx, func(tx pgx.Tx) error { return layer.chargeJob(ctx, tx, org, job) }); err != nil {
			t.Fatal(err)
		}
	}
	var jobs, amount int64
	if err := database.Pool.QueryRow(ctx, "SELECT sum(quantity),sum(amount_usd_micros) FROM product_usage WHERE organization_id=$1", org).Scan(&jobs, &amount); err != nil {
		t.Fatal(err)
	}
	if jobs != 2 || amount != 10000 {
		t.Fatalf("jobs=%d amount=%d", jobs, amount)
	}
}
