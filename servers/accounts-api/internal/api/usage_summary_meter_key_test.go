// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"fmt"
	"slices"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// A malformed stored meter keeps its position, quantity and amount in the
// summary, even if its key contains a newline.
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
	newlineMeter := canonical + "\nlegacy"
	insert(newlineMeter, 11, 1_100)
	insert("ownsand_relay.egress", 13, 1_300)

	type usageRow struct {
		meter            accountsv1.Meter
		quantity, amount int64
	}
	page := func(token string, size int32) ([]usageRow, string) {
		t.Helper()
		resp, err := env.BillingUsage(f.Viewer.ID).ListUsageSummary(ctx(), connect.NewRequest(&accountsv1.ListUsageSummaryRequest{
			BillingAccountId: f.AccountID, Year: int32(w.Year()), Month: int32(w.Month()), PageToken: token, PageSize: size,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if total := resp.Msg.GetTotalAmountUsdMicros(); total != 3_100 {
			t.Fatalf("total = %d, want 3100", total)
		}
		var rows []usageRow
		for _, r := range resp.Msg.GetRows() {
			if r.GetService() != ownsand || r.GetOrganizationId() != org {
				t.Fatalf("unexpected service or organization: %v", r)
			}
			rows = append(rows, usageRow{r.GetMeter(), r.GetQuantity(), r.GetAmountUsdMicros()})
		}
		return rows, resp.Msg.GetNextPageToken()
	}
	want := []usageRow{
		{meterEgress, 7, 700},
		{accountsv1.Meter_METER_UNSPECIFIED, 11, 1_100},
		{accountsv1.Meter_METER_UNSPECIFIED, 13, 1_300},
	}
	first, token := page("", 2)
	if !slices.Equal(first, want[:2]) || token == "" {
		t.Fatalf("first page = %v, want %v and a next token", first, want[:2])
	}
	second, next := page(token, 2)
	if !slices.Equal(second, want[2:]) || next != "" {
		t.Fatalf("second page = %v, want %v and an empty next token", second, want[2:])
	}

	scope := fmt.Sprintf("%s/%04d-%02d", f.AccountID, w.Year(), w.Month())
	oldCanonical := forgedPageToken(t, "ListUsageSummary", scope, "ownsand\n"+org+"\n"+canonical, 0)
	if rows, next := page(oldCanonical, 0); !slices.Equal(rows, want[1:]) || next != "" {
		t.Fatalf("page after legacy canonical token = %v, want %v and an empty next token", rows, want[1:])
	}
	oldMalformed := forgedPageToken(t, "ListUsageSummary", scope, "ownsand\n"+org+"\nownsand_relay.egress", 0)
	if rows, next := page(oldMalformed, 0); len(rows) != 0 || next != "" {
		t.Fatalf("page after legacy malformed token = %v, want empty rows and next token", rows)
	}

	otherAccount := createAccount(t, f.Owner, "Other").GetBillingAccountId()
	for _, tc := range []struct {
		account string
		year    int
		month   int
	}{
		{f.AccountID, w.AddDate(0, 1, 0).Year(), int(w.AddDate(0, 1, 0).Month())},
		{otherAccount, w.Year(), int(w.Month())},
	} {
		scope := fmt.Sprintf("%s/%04d-%02d", tc.account, tc.year, tc.month)
		token := forgedPageToken(t, "ListUsageSummary", scope, "ownsand\n"+org+"\n"+newlineMeter, 0)
		_, err := env.BillingUsage(f.Owner.ID).ListUsageSummary(ctx(), connect.NewRequest(&accountsv1.ListUsageSummaryRequest{
			BillingAccountId: tc.account, Year: int32(tc.year), Month: int32(tc.month), PageToken: token,
		}))
		wantCode(t, err, connect.CodeInvalidArgument)
	}
}
