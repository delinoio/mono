// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"fmt"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func TestListUsageSummaryMalformedStoredMeterKey(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f)
	org := newOrg(t)
	link(t, env, f.AccountID, org, f.Owner.ID, "Linked")
	w, _ := sameMonthWindows(env)
	var linkID string
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT organization_link_id::text FROM organization_links WHERE organization_id = $1 AND unlink_time IS NULL`, org).Scan(&linkID); err != nil {
		t.Fatal(err)
	}
	canonical, _, _ := billing.MeterKey(meterEgress)
	insert := func(storedMeter string, quantity, amount int64) {
		t.Helper()
		id, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.DB.Pool.Exec(ctx(), `INSERT INTO usage_reports
			(usage_report_id, service, organization_id, meter, window_start, quantity, amount_usd_micros, billing_account_id, organization_link_id, create_time)
			VALUES ($1, 'ownsand', $2, $3, $4, $5, $6, $7, $8, now())`, id, org, storedMeter, w, quantity, amount, f.AccountID, linkID); err != nil {
			t.Fatal(err)
		}
	}
	insert(canonical, 7, 700)
	scope := fmt.Sprintf("%s/%04d-%02d", f.AccountID, w.Year(), w.Month())
	list := func(token string) error {
		_, err := env.BillingUsage(f.Viewer.ID).ListUsageSummary(ctx(), connect.NewRequest(&accountsv1.ListUsageSummaryRequest{
			BillingAccountId: f.AccountID, Year: int32(w.Year()), Month: int32(w.Month()), PageToken: token,
		}))
		return err
	}
	for _, key := range []string{canonical + "\nextra", "ownsand_relay.egress", "sandrun.ci_job"} {
		insert(key, 11, 1_100)
		token := forgedPageToken(t, "ListUsageSummary", scope, "ownsand\n"+org+"\n"+key, 0)
		wantCode(t, list(token), connect.CodeInvalidArgument)
	}
	// A corrupt report must not silently disappear from the monthly bill or
	// produce an ambiguous row or an unusable continuation.
	wantCode(t, list(""), connect.CodeInternal)
	var count, total int64
	if err := env.DB.Pool.QueryRow(ctx(), "SELECT count(*), sum(amount_usd_micros) FROM usage_reports WHERE billing_account_id = $1", f.AccountID).Scan(&count, &total); err != nil {
		t.Fatal(err)
	}
	if count != 4 || total != 4_000 {
		t.Fatalf("stored usage = %d reports, %d micro-USD, want 4 reports and 4000 micro-USD", count, total)
	}
}
