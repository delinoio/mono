// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/internal/usage"
)

// boundaryTx advances the clock between two real PostgreSQL writes so the
// first one hits a sealed window without waiting for a five-minute boundary.
type boundaryTx struct {
	pgx.Tx
	writes int
}

func (tx *boundaryTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	clock := "TIMESTAMPTZ '2026-01-01 00:04:59+00'"
	if tx.writes > 0 {
		clock = "TIMESTAMPTZ '2026-01-01 00:05:00+00'"
	}
	tx.writes++
	return tx.Tx.Exec(ctx, strings.ReplaceAll(sql, "clock_timestamp()", clock), args...)
}

func TestInferenceWindowRollover(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	control, err := openControl(ctx, fixture.NewEmptyURL(t), make([]byte, 32), limits{installations: 1, receipts: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer control.pool.Close()
	const org = "01977670-155b-7000-a000-000000000001"
	const meter = accounts.Meter_METER_GATEWAY_INFERENCE
	c := config{billing: usage.New("", "", "", "", accounts.ServiceId_SERVICE_ID_GATEWAY, meter)}
	tx, err := control.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO product_usage (organization_id,meter,window_start,quantity,amount_usd_micros,attempts)
 VALUES ($1,$2,'2026-01-01 00:00:00+00',2,200,1)`, org, int32(meter)); err != nil {
		t.Fatal(err)
	}
	boundary := &boundaryTx{Tx: tx}
	if err := c.recordInference(ctx, boundary, org); err != nil || boundary.writes != 2 {
		t.Fatalf("writes=%d err=%v", boundary.writes, err)
	}
	var frozen, current int
	err = tx.QueryRow(ctx, `SELECT
 count(*) FILTER (WHERE attempts=1 AND quantity=2 AND amount_usd_micros=200),
 count(*) FILTER (WHERE attempts=0 AND quantity=1 AND amount_usd_micros=100 AND window_start='2026-01-01 00:05:00+00')
 FROM product_usage WHERE organization_id=$1 AND meter=$2`, org, int32(meter)).Scan(&frozen, &current)
	if err != nil || frozen != 1 || current != 1 {
		t.Fatalf("frozen=%d current=%d err=%v", frozen, current, err)
	}
}
