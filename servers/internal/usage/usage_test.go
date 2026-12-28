// SPDX-License-Identifier: FSL-1.1-ALv2

package usage

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	rpc "github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/internal/dbfixture"
)

type accounts struct {
	rpc.UsageServiceClient
	status v1.BillingStatus
	first  *v1.UsageReport
}

func (a *accounts) GetOrganizationBilling(_ context.Context, r *connect.Request[v1.GetOrganizationBillingRequest]) (*connect.Response[v1.GetOrganizationBillingResponse], error) {
	return connect.NewResponse(&v1.GetOrganizationBillingResponse{Status: &v1.OrganizationBillingStatus{Service: r.Msg.Service, OrganizationId: r.Msg.OrganizationId, Status: a.status}}), nil
}
func (a *accounts) ReportUsage(_ context.Context, r *connect.Request[v1.ReportUsageRequest]) (*connect.Response[v1.ReportUsageResponse], error) {
	m := r.Msg.Reports[0]
	if a.first == nil {
		a.first = m
		return nil, errors.New("lost receipt")
	}
	if !proto.Equal(a.first, m) {
		return nil, errors.New("changed report")
	}
	return connect.NewResponse(&v1.ReportUsageResponse{Results: []*v1.UsageReportResult{{Service: m.Service, OrganizationId: m.OrganizationId, WindowStart: m.WindowStart, Meter: m.Meter, Duplicate: true}}}), nil
}

const org = "0190f3a4-0000-7000-8000-0000000000a1"

func TestStatus(t *testing.T) {
	t.Parallel()
	a := &accounts{}
	c := Client{api: a, service: v1.ServiceId_SERVICE_ID_SANDRUN}
	for _, status := range []v1.BillingStatus{v1.BillingStatus_BILLING_STATUS_ALLOWED, v1.BillingStatus_BILLING_STATUS_BLOCKED, v1.BillingStatus_BILLING_STATUS_SUSPENDED, v1.BillingStatus_BILLING_STATUS_UNSPECIFIED} {
		a.status = status
		if (c.Allow(t.Context(), org) == nil) != (status == v1.BillingStatus_BILLING_STATUS_ALLOWED) {
			t.Fatal(status)
		}
	}
}
func TestRedeliver(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fixture := dbfixture.Fixture{EnvVar: "SANDRUN_TEST_DATABASE_URL", NamePrefix: "usage_test_"}
	pool, err := pgxpool.New(ctx, fixture.NewURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err = pool.Exec(ctx, `CREATE TABLE product_usage(organization_id uuid,meter int,window_start timestamptz,quantity bigint,amount_usd_micros bigint,attempts int default 0,retry_at timestamptz default now(),reported_at timestamptz,primary key(organization_id,meter,window_start))`); err != nil {
		t.Fatal(err)
	}
	a := &accounts{}
	c := Client{api: a, service: v1.ServiceId_SERVICE_ID_SANDRUN, meter: v1.Meter_METER_SANDRUN_CI_JOB}
	for range 2 {
		if err = c.Record(ctx, pool, org, 1, 5000); err != nil {
			t.Fatal(err)
		}
	}
	if !errors.Is(c.send(ctx, pool), pgx.ErrNoRows) {
		t.Fatal("sent open window")
	}
	if _, err = pool.Exec(ctx, "UPDATE product_usage SET window_start=now()-interval '10 minutes'"); err != nil {
		t.Fatal(err)
	}
	if c.send(ctx, pool) == nil || a.first.GetQuantity() != 2 || a.first.GetAmountUsdMicros() != 10000 {
		t.Fatal(a.first)
	}
	if _, err = pool.Exec(ctx, "UPDATE product_usage SET retry_at=now()"); err != nil {
		t.Fatal(err)
	}
	if err = c.send(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(c.send(ctx, pool), pgx.ErrNoRows) {
		t.Fatal("resent acknowledged window")
	}
}
