// SPDX-License-Identifier: FSL-1.1-ALv2

// Package usage reports immutable five-minute totals to Delino Accounts.
package usage

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	rpc "github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/internal/logtomachine"
	"github.com/delinoio/mono/servers/internal/productaccess"
)

type Client struct {
	api     rpc.UsageServiceClient
	service v1.ServiceId
	meter   v1.Meter
}

func New(origin, endpoint, id, secret string, service v1.ServiceId, meter v1.Meter) *Client {
	tokens := logtomachine.New(endpoint, id, secret, productaccess.Audience, "accounts:report-usage")
	auth := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			token, err := tokens.Token(ctx)
			if err != nil || token == "" {
				return nil, errors.New("billing credential unavailable")
			}
			req.Header().Set("Authorization", "Bearer "+token)
			return next(ctx, req)
		}
	})
	httpClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{api: rpc.NewUsageServiceClient(httpClient, origin, connect.WithInterceptors(auth)), service: service, meter: meter}
}

var ErrBlocked = errors.New("link an active billing account with credits in Delino Accounts")
var ErrUnavailable = errors.New("billing status unavailable")

// ErrWindowSealed means the worker claimed the window before this write.
// No usage was added and the transaction remains usable.
var ErrWindowSealed = errors.New("billing window already sealed")

func (c *Client) Allow(ctx context.Context, org string) error {
	r, err := c.api.GetOrganizationBilling(ctx, connect.NewRequest(&v1.GetOrganizationBillingRequest{Service: c.service, OrganizationId: org}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return ErrBlocked
	}
	if err != nil {
		return ErrUnavailable
	}
	status := r.Msg.Status
	if status.GetOrganizationId() != org || status.GetService() != c.service {
		return ErrUnavailable
	}
	if status.Status != v1.BillingStatus_BILLING_STATUS_ALLOWED {
		return ErrBlocked
	}
	return nil
}

type Writer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// Record must use the same transaction as the event's deduplication guard.
// The database clock avoids stale windows after a long operation. A writer
// that races a seal can repeat this statement to select the new window.
func (c *Client) Record(ctx context.Context, db Writer, org string, quantity, amount int64) error {
	tag, err := db.Exec(ctx, `INSERT INTO product_usage (organization_id,meter,window_start,quantity,amount_usd_micros)
 VALUES ($1,$2,date_bin('5 minutes',clock_timestamp(),'epoch'),$3,$4)
 ON CONFLICT(organization_id,meter,window_start) DO UPDATE
 SET quantity=product_usage.quantity+excluded.quantity,amount_usd_micros=product_usage.amount_usd_micros+excluded.amount_usd_micros
 WHERE product_usage.attempts=0`, org, int32(c.meter), quantity, amount)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrWindowSealed
	}
	return err
}

func (c *Client) Run(ctx context.Context, pool *pgxpool.Pool) error {
	for ctx.Err() == nil {
		err := c.send(ctx, pool)
		if err == nil {
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			slog.WarnContext(ctx, "usage_report_deferred", "service", c.service.String(), "code", connect.CodeOf(err).String())
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(5 * time.Second):
		}
	}
	return nil
}

func (c *Client) send(ctx context.Context, pool *pgxpool.Pool) error {
	report := &v1.UsageReport{Service: c.service, Meter: c.meter}
	var start time.Time
	// Claim one aggregate. A crash or an ambiguous response leaves the same
	// frozen row available for redelivery. No lock spans the network request.
	err := pool.QueryRow(ctx, `WITH due AS (
 SELECT organization_id,meter,window_start FROM product_usage
 WHERE meter=$1 AND window_start<=now()-interval '5 minutes' AND retry_at<=now() AND reported_at IS NULL
 ORDER BY retry_at,window_start LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE product_usage u SET attempts=attempts+1,retry_at=now()+interval '30 seconds'*(1<<least(attempts,5))
 FROM due WHERE (u.organization_id,u.meter,u.window_start)=(due.organization_id,due.meter,due.window_start)
 RETURNING u.organization_id::text,u.window_start,u.quantity,u.amount_usd_micros`, int32(c.meter)).Scan(&report.OrganizationId, &start, &report.Quantity, &report.AmountUsdMicros)
	if err != nil {
		return err
	}
	report.WindowStart = timestamppb.New(start)
	response, err := c.api.ReportUsage(ctx, connect.NewRequest(&v1.ReportUsageRequest{Reports: []*v1.UsageReport{report}}))
	if err != nil {
		return err
	}
	results := response.Msg.Results
	if len(results) != 1 || results[0].GetService() != c.service || results[0].Meter != c.meter || results[0].OrganizationId != report.OrganizationId || !results[0].WindowStart.IsValid() || !results[0].WindowStart.AsTime().Equal(start) {
		return errors.New("unexpected usage receipt")
	}
	if results[0].Unattributed {
		slog.WarnContext(ctx, "usage_unattributed", "organization_id", report.OrganizationId, "meter", c.meter.String(), "window", start)
	}
	_, err = pool.Exec(ctx, `UPDATE product_usage SET reported_at=now() WHERE organization_id=$1 AND meter=$2 AND window_start=$3`, report.OrganizationId, int32(c.meter), start)
	return err
}
