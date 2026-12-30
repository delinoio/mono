// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/auth"
	"github.com/delinoio/mono/servers/accounts-api/internal/auth/authtest"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

const (
	ownsand      = accountsv1.ServiceId_SERVICE_ID_OWNSAND
	meterEgress  = accountsv1.Meter_METER_OWNSAND_RELAY_EGRESS
	meterStorage = accountsv1.Meter_METER_OWNSAND_R2_STORAGE
	meterClassA  = accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC
	meterClassB  = accountsv1.Meter_METER_OWNSAND_CLASS_B_RPC
	allowed      = accountsv1.BillingStatus_BILLING_STATUS_ALLOWED
	blocked      = accountsv1.BillingStatus_BILLING_STATUS_BLOCKED
)

func newOrg(t *testing.T) string {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// window returns the start of the 5-minute window that contains t.
func window(t time.Time) time.Time { return t.UTC().Truncate(billing.WindowLength) }

func report(org string, meter accountsv1.Meter, start time.Time, quantity, amount int64) *accountsv1.UsageReport {
	return &accountsv1.UsageReport{Service: ownsand, OrganizationId: org, Meter: meter, WindowStart: timestamppb.New(start),
		Quantity: quantity, AmountUsdMicros: amount}
}

func reportUsage(t *testing.T, c accountsv1connect.UsageServiceClient, reports ...*accountsv1.UsageReport) *accountsv1.ReportUsageResponse {
	t.Helper()
	resp, err := c.ReportUsage(ctx(), connect.NewRequest(&accountsv1.ReportUsageRequest{Reports: reports}))
	if err != nil {
		t.Fatalf("ReportUsage: %v", err)
	}
	return resp.Msg
}

func link(t *testing.T, env *testenv.Env, accountID, org, userID, name string) *accountsv1.LinkOrganizationResponse {
	t.Helper()
	resp, err := env.Service().LinkOrganization(ctx(), connect.NewRequest(&accountsv1.LinkOrganizationRequest{
		Service: ownsand, OrganizationId: org, BillingAccountId: accountID, UserId: userID, OrganizationName: name,
	}))
	if err != nil {
		t.Fatalf("LinkOrganization: %v", err)
	}
	return resp.Msg
}

func unlink(t *testing.T, env *testenv.Env, org string) {
	t.Helper()
	if _, err := env.Service().UnlinkOrganization(ctx(), connect.NewRequest(&accountsv1.UnlinkOrganizationRequest{
		Service: ownsand, OrganizationId: org,
	})); err != nil {
		t.Fatalf("UnlinkOrganization: %v", err)
	}
}

func poll(t *testing.T, env *testenv.Env, after int64, size int32) *accountsv1.ListBillingStatusChangesResponse {
	t.Helper()
	resp, err := env.Service().ListBillingStatusChanges(ctx(), connect.NewRequest(&accountsv1.ListBillingStatusChangesRequest{
		Service: ownsand, AfterSequence: after, PageSize: size,
	}))
	if err != nil {
		t.Fatalf("ListBillingStatusChanges: %v", err)
	}
	return resp.Msg
}

func usageReportCount(t *testing.T, env *testenv.Env) int {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM usage_reports`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestUsageServiceAuthorization(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	call := func(c accountsv1connect.UsageServiceClient) error {
		_, err := c.ListBillingStatusChanges(ctx(), connect.NewRequest(&accountsv1.ListBillingStatusChangesRequest{Service: ownsand}))
		return err
	}
	// Missing, invalid and ID tokens are unauthenticated.
	wantCode(t, call(env.Usage("")), connect.CodeUnauthenticated)
	wantCode(t, call(env.Usage("not-a-token")), connect.CodeUnauthenticated)
	wantCode(t, call(env.Usage(env.Issuer.IDToken(t, "user-1"))), connect.CodeUnauthenticated)
	wantCode(t, call(env.Usage(env.Issuer.Sign(t, authtest.Claims{Subject: testenv.UsageClientID, ClientID: testenv.UsageClientID,
		Audience: "https://ownsand.api.delino.io", Scopes: []string{auth.ScopeReportUsage}}))), connect.CodeUnauthenticated)
	wantCode(t, call(env.Usage(env.Issuer.Sign(t, authtest.Claims{Subject: testenv.UsageClientID, ClientID: testenv.UsageClientID,
		Scopes: []string{auth.ScopeReportUsage}, Expiry: time.Now().Add(-time.Hour)}))), connect.CodeUnauthenticated)
	// A user token, also one that carries the usage scope, is
	// permission_denied.
	wantCode(t, call(env.Usage(env.Issuer.UserToken(t, "user-1"))), connect.CodePermissionDenied)
	wantCode(t, call(env.Usage(env.Issuer.Sign(t, authtest.Claims{Subject: "user-1", ClientID: "web-app",
		Scopes: []string{auth.ScopeReportUsage}}))), connect.CodePermissionDenied)
	// A machine-to-machine token without the scope is permission_denied.
	wantCode(t, call(env.Usage(env.Issuer.MachineToken(t, testenv.UsageClientID))), connect.CodePermissionDenied)
	wantCode(t, call(env.Usage(env.Issuer.MachineToken(t, testenv.UsageClientID, auth.ScopeBilling))), connect.CodePermissionDenied)
	// A client that is not mapped to the service is permission_denied.
	wantCode(t, call(env.Usage(env.Issuer.MachineToken(t, testenv.UnmappedClientID, auth.ScopeReportUsage))), connect.CodePermissionDenied)
	_, err := env.Usage(env.Issuer.MachineToken(t, testenv.UnmappedClientID, auth.ScopeReportUsage)).ListManageableBillingAccounts(ctx(),
		connect.NewRequest(&accountsv1.ListManageableBillingAccountsRequest{UserId: "user-1"}))
	wantCode(t, err, connect.CodePermissionDenied)
	wantCode(t, call(env.Service()), 0)

	logs := env.Logs.String()
	for _, reason := range []string{"missing_token", "token_type", "claims", "token_kind", "missing_scope"} {
		if !strings.Contains(logs, `"reason":"`+reason+`"`) {
			t.Errorf("no auth_rejected record with reason %s", reason)
		}
	}
	if !strings.Contains(logs, `"msg":"usage_client_not_mapped","client_id":"`+testenv.UnmappedClientID+`"`) {
		t.Error("no usage_client_not_mapped record")
	}
}

func TestBillingUsageServiceRejectsMachineTokens(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	c := env.BillingUsageClient(env.Issuer.MachineToken(t, testenv.UsageClientID, auth.ScopeBilling, auth.ScopeReportUsage))
	_, err := c.ListLinkedOrganizations(ctx(), connect.NewRequest(&accountsv1.ListLinkedOrganizationsRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, connect.CodePermissionDenied)
}

func TestReportUsageValidation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	c := env.Service()
	org := newOrg(t)
	// The fixture states the window length of the contract itself instead of
	// reading billing.WindowLength, so that a change of that constant fails here
	// instead of moving the inputs together with the checks. boundary is at
	// minute 05 in UTC: it is on a 5-minute grid and outside a 10-minute grid.
	const fiveMinutes = 5 * time.Minute
	boundary := time.Date(2026, time.March, 10, 12, 5, 0, 0, time.UTC)
	env.Clock.Set(boundary)
	hourAgo := boundary.Add(-time.Hour)
	good := report(org, meterEgress, hourAgo, 10, 5)
	future := boundary.Add(2 * fiveMinutes)
	for name, bad := range map[string]*accountsv1.UsageReport{
		"no service":       {OrganizationId: org, Meter: meterEgress, WindowStart: good.WindowStart},
		"unknown service":  {Service: 99, OrganizationId: org, Meter: meterEgress, WindowStart: good.WindowStart},
		"empty org":        report("", meterEgress, hourAgo, 1, 1),
		"long org":         report(strings.Repeat("a", 129), meterEgress, hourAgo, 1, 1),
		"non-ascii org":    report("org-é", meterEgress, hourAgo, 1, 1),
		"no meter":         report(org, accountsv1.Meter_METER_UNSPECIFIED, hourAgo, 1, 1),
		"no window":        {Service: ownsand, OrganizationId: org, Meter: meterEgress},
		"unaligned":        report(org, meterEgress, hourAgo.Add(time.Minute), 1, 1),
		"nanos":            report(org, meterEgress, hourAgo.Add(time.Nanosecond), 1, 1),
		"future":           report(org, meterEgress, future, 1, 1),
		"negative qty":     report(org, meterEgress, hourAgo, -1, 1),
		"negative amount":  report(org, meterEgress, hourAgo, 1, -1),
		"nil report entry": nil,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := c.ReportUsage(ctx(), connect.NewRequest(&accountsv1.ReportUsageRequest{Reports: []*accountsv1.UsageReport{good, bad}}))
			wantCode(t, err, connect.CodeInvalidArgument)
			if !strings.Contains(err.Error(), "reports[1]") {
				t.Fatalf("error %v does not name the index", err)
			}
		})
	}
	// The valid report of the failed requests was not applied.
	if n := usageReportCount(t, env); n != 0 {
		t.Fatalf("%d usage reports stored after invalid requests", n)
	}
	_, err := c.ReportUsage(ctx(), connect.NewRequest(&accountsv1.ReportUsageRequest{}))
	wantCode(t, err, connect.CodeInvalidArgument)
	many := make([]*accountsv1.UsageReport, 501)
	for i := range many {
		many[i] = report(org, meterEgress, hourAgo.Add(-time.Duration(i)*fiveMinutes), 1, 1)
	}
	_, err = c.ReportUsage(ctx(), connect.NewRequest(&accountsv1.ReportUsageRequest{Reports: many}))
	wantCode(t, err, connect.CodeInvalidArgument)
	// The server accepts a window that ends at most 1 minute after its own
	// time. endingAtBoundary covers the 5 minutes before boundary and
	// startingAtBoundary the 5 minutes after it.
	endingAtBoundary := report(org, meterEgress, boundary.Add(-fiveMinutes), 1, 0)
	startingAtBoundary := report(org, meterEgress, boundary, 1, 0)
	rejectedAsAhead := func(at time.Time, r *accountsv1.UsageReport) {
		t.Helper()
		env.Clock.Set(at)
		_, err := c.ReportUsage(ctx(), connect.NewRequest(&accountsv1.ReportUsageRequest{Reports: []*accountsv1.UsageReport{r}}))
		wantCode(t, err, connect.CodeInvalidArgument)
		if want := "reports[0]: the window must not end more than 1 minute after the server time"; !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
	// One second before the limit the window that ends at boundary is still too
	// far ahead.
	rejectedAsAhead(boundary.Add(-time.Minute-time.Second), endingAtBoundary)
	// At the limit the window that ends at boundary is accepted, and the next
	// window, which ends 5 minutes later, is rejected.
	rejectedAsAhead(boundary.Add(-time.Minute), startingAtBoundary)
	env.Clock.Set(boundary.Add(-time.Minute))
	// An old window is accepted together with it; 500 reports are accepted.
	reportUsage(t, c, endingAtBoundary, report(org, meterEgress, time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC), 1, 0))
	reportUsage(t, c, many[:500]...)
	// The window that starts at minute 05 ends exactly 5 minutes later, so it
	// reaches the limit 4 minutes after its start.
	rejectedAsAhead(boundary.Add(fiveMinutes-time.Minute-time.Second), startingAtBoundary)
	env.Clock.Set(boundary.Add(fiveMinutes - time.Minute))
	reportUsage(t, c, startingAtBoundary)
}

// TestReportUsageWindowStartValidation separates a missing window_start from
// a present one that is not a valid timestamp, and keeps the whole batch
// unapplied for both.
func TestReportUsageWindowStartValidation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	c := env.Service()
	org := newOrg(t)
	aligned := window(env.Clock.Now()).Add(-time.Hour)
	good := report(org, meterEgress, aligned, 10, 5)
	for name, tc := range map[string]struct {
		windowStart *timestamppb.Timestamp
		want        string
	}{
		"missing":           {windowStart: nil, want: "reports[1]: window_start is required"},
		"nanos too large":   {windowStart: &timestamppb.Timestamp{Seconds: aligned.Unix(), Nanos: 1_000_000_000}, want: "reports[1]: window_start must be a valid timestamp"},
		"negative nanos":    {windowStart: &timestamppb.Timestamp{Seconds: aligned.Unix(), Nanos: -1}, want: "reports[1]: window_start must be a valid timestamp"},
		"seconds too large": {windowStart: &timestamppb.Timestamp{Seconds: 253402300800}, want: "reports[1]: window_start must be a valid timestamp"},
		"seconds too small": {windowStart: &timestamppb.Timestamp{Seconds: -62135596801}, want: "reports[1]: window_start must be a valid timestamp"},
	} {
		t.Run(name, func(t *testing.T) {
			bad := &accountsv1.UsageReport{Service: ownsand, OrganizationId: org, Meter: meterEgress, WindowStart: tc.windowStart}
			_, err := c.ReportUsage(ctx(), connect.NewRequest(&accountsv1.ReportUsageRequest{Reports: []*accountsv1.UsageReport{good, bad}}))
			wantCode(t, err, connect.CodeInvalidArgument)
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
		})
	}
	// The valid report of every failed request was not applied.
	if n := usageReportCount(t, env); n != 0 {
		t.Fatalf("%d usage reports stored after invalid requests", n)
	}
	// A valid aligned window_start is accepted.
	reportUsage(t, c, good)
	if n := usageReportCount(t, env); n != 1 {
		t.Fatalf("%d usage reports stored after the valid request, want 1", n)
	}
}

// TestZeroAmountReportExpiringGrantQueuesLowBalance reports usage of zero
// after the only grant of the billing account is due. The report expires the
// grant inline, which takes the balance below the alert threshold, so the
// low-balance email is queued and sent once.
func TestZeroAmountReportExpiringGrantQueuesLowBalance(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f) // a 10 USD grant, equal to the default alert threshold
	org := newOrg(t)
	link(t, env, f.AccountID, org, f.Owner.ID, "Acme")
	lowBalanceQueued := func() int {
		var n int
		if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_notifications WHERE kind = $1`,
			string(billing.NotifyLowBalance)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := lowBalanceQueued(); n != 0 {
		t.Fatalf("%d low-balance notifications before the expiry", n)
	}

	// Advance from the stored expiry. Recomputing it with GrantExpireTime from
	// the current clock can land before the stored value around month-end and
	// leap-day boundaries, because AddDate normalizes the date.
	var expires time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT expire_time FROM credit_grants
		WHERE billing_account_id = $1 AND source = 'subscription_credit'`, f.AccountID).Scan(&expires); err != nil {
		t.Fatal(err)
	}
	if d := expires.Add(time.Hour).Sub(env.Clock.Now()); d > 0 {
		env.Clock.Advance(d)
	}
	if !env.Clock.Now().After(expires) {
		t.Fatalf("clock %v is not after the stored expiry %v", env.Clock.Now(), expires)
	}
	w := window(env.Clock.Now()).Add(-billing.WindowLength)
	reportUsage(t, env.Service(), report(org, meterEgress, w, 1, 0))

	if b := balanceOf(t, env, f.Owner.ID, f.AccountID).GetBalanceUsdMicros(); b != 0 {
		t.Fatalf("balance %d after the expiry", b)
	}
	if kinds := ledgerKinds(t, env, f.Owner.ID, f.AccountID); strings.Join(kinds, " ") != "USAGE EXPIRY SUBSCRIPTION_CREDIT" {
		t.Fatalf("ledger = %v", kinds)
	}
	if n := lowBalanceQueued(); n != 1 {
		t.Fatalf("%d low-balance notifications after the expiry, want 1", n)
	}
	if err := env.Billing.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	// The notification reaches the owner and the admin exactly once each and
	// no viewer.
	var recipients []string
	for _, m := range env.Email.Messages() {
		if m.Kind == email.KindLowBalance {
			recipients = append(recipients, m.To)
		}
	}
	want := []string{f.Admin.Email, f.Owner.Email}
	slices.Sort(recipients)
	slices.Sort(want)
	if !slices.Equal(recipients, want) {
		t.Fatalf("low-balance email recipients = %v, want exactly the owner and the admin %v", recipients, want)
	}
}

func TestReportUsageIdempotency(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f) // $10 of credit and an ACTIVE subscription
	org := newOrg(t)
	link(t, env, f.AccountID, org, f.Owner.ID, "Acme")
	// Windows after the link time overlap the link.
	env.Clock.Advance(15 * time.Minute)
	w := window(env.Clock.Now()).Add(-billing.WindowLength)
	r := report(org, meterEgress, w, 1000, 3*usd)

	first := reportUsage(t, env.Service(), r)
	res := first.GetResults()[0]
	if res.GetDuplicate() || res.GetUnattributed() || res.GetBillingAccountId() != f.AccountID || res.GetLedgerEntryId() == "" ||
		res.GetOrganizationId() != org || res.GetMeter() != meterEgress || !res.GetWindowStart().AsTime().Equal(w) {
		t.Fatalf("first result = %v", res)
	}
	if len(first.GetStatuses()) != 1 || first.GetStatuses()[0].GetStatus() != allowed {
		t.Fatalf("statuses = %v", first.GetStatuses())
	}
	if b := balanceOf(t, env, f.Owner.ID, f.AccountID).GetBalanceUsdMicros(); b != 7*usd {
		t.Fatalf("balance %d after the first report, want %d", b, 7*usd)
	}
	// Within one new request, the second report of a key is a duplicate.
	second := report(org, meterEgress, w.Add(-billing.WindowLength), 1, usd)
	both := reportUsage(t, env.Service(), second, second).GetResults()
	if len(both) != 2 {
		t.Fatalf("repeated key in one request returned %d results, want 2", len(both))
	}
	secondResult := both[0]
	if secondResult.GetDuplicate() || secondResult.GetUnattributed() || secondResult.GetBillingAccountId() != f.AccountID ||
		secondResult.GetLedgerEntryId() == "" || secondResult.GetLedgerEntryId() == res.GetLedgerEntryId() ||
		!both[1].GetDuplicate() || both[1].GetLedgerEntryId() != secondResult.GetLedgerEntryId() {
		t.Fatalf("results = %v", both)
	}

	// Replay distinct keys in reverse submission order so a swapped result
	// fails the test. A replay with different values keeps the first charge.
	other := report(org, meterEgress, w, 99, 9*usd)
	replayReports := []*accountsv1.UsageReport{second, other}
	originalResults := []*accountsv1.UsageReportResult{secondResult, res}
	replayResults := reportUsage(t, env.Service(), replayReports...).GetResults()
	if len(replayResults) != len(replayReports) {
		t.Fatalf("replay returned %d results, want %d", len(replayResults), len(replayReports))
	}
	for i, dup := range replayResults {
		submitted, original := replayReports[i], originalResults[i]
		if !dup.GetDuplicate() || dup.GetUnattributed() || dup.GetBillingAccountId() != original.GetBillingAccountId() ||
			dup.GetLedgerEntryId() != original.GetLedgerEntryId() || dup.GetService() != submitted.GetService() ||
			dup.GetOrganizationId() != submitted.GetOrganizationId() || dup.GetMeter() != submitted.GetMeter() ||
			!dup.GetWindowStart().AsTime().Equal(submitted.GetWindowStart().AsTime()) {
			t.Fatalf("replay result %d = %v, want the result for %v as a duplicate of %v", i, dup, submitted, original)
		}
	}
	if b := balanceOf(t, env, f.Owner.ID, f.AccountID).GetBalanceUsdMicros(); b != 6*usd {
		t.Fatalf("balance %d after replay, want %d", b, 6*usd)
	}
	if kinds := ledgerKinds(t, env, f.Owner.ID, f.AccountID); strings.Join(kinds, " ") != "USAGE USAGE SUBSCRIPTION_CREDIT" {
		t.Fatalf("ledger = %v", kinds)
	}
	if !strings.Contains(env.Logs.String(), `"msg":"billing_usage_report_mismatch"`) {
		t.Error("no mismatch record for the repeated key with other values")
	}
	// The USAGE ledger entry carries the usage fields.
	entries, err := env.Credit(f.Owner.ID).ListLedgerEntries(ctx(), connect.NewRequest(&accountsv1.ListLedgerEntriesRequest{BillingAccountId: f.AccountID}))
	if err != nil {
		t.Fatal(err)
	}
	e := entries.Msg.GetLedgerEntries()[1]
	if e.GetLedgerEntryId() != res.GetLedgerEntryId() || e.GetService() != "ownsand" || e.GetOrganizationId() != org ||
		e.GetMeter() != "ownsand.relay_egress" || !e.GetWindowStart().AsTime().Equal(w) || e.GetQuantity() != 1000 ||
		e.GetAmountUsdMicros() != -3*usd {
		t.Fatalf("usage ledger entry = %v", e)
	}
}

// TestReportUsageReplaySuspendsMoreThanOneBatchOfAccounts replays the
// reports of 101 organizations on 101 distinct unpaid billing accounts after
// every suspension time passed. The test server runs no worker, so the
// replay itself records the suspensions, in more than one batch of accounts.
func TestReportUsageReplaySuspendsMoreThanOneBatchOfAccounts(t *testing.T) {
	t.Parallel()
	const n = 101
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accounts := make([]string, n)
	orgs := make([]string, n)
	for i := range orgs {
		accounts[i] = createAccount(t, owner, fmt.Sprintf("Unpaid %d", i)).GetBillingAccountId()
		orgs[i] = newOrg(t)
		// An account without a subscription blocks its link at once.
		if st := link(t, env, accounts[i], orgs[i], owner.ID, fmt.Sprintf("Org %d", i)).GetStatus(); st.GetStatus() != blocked {
			t.Fatalf("status of organization %d = %v, want BLOCKED", i, st)
		}
	}
	env.Clock.Advance(15 * time.Minute)
	w := window(env.Clock.Now()).Add(-billing.WindowLength)
	reports := make([]*accountsv1.UsageReport, n)
	for i, org := range orgs {
		reports[i] = report(org, meterEgress, w, 1, usd)
	}
	first := reportUsage(t, env.Service(), reports...)
	if len(first.GetStatuses()) != n {
		t.Fatalf("first report returned %d statuses, want %d", len(first.GetStatuses()), n)
	}
	if len(first.GetResults()) != n {
		t.Fatalf("first report returned %d results, want %d", len(first.GetResults()), n)
	}
	for _, res := range first.GetResults() {
		if res.GetDuplicate() || res.GetUnattributed() {
			t.Fatalf("first result = %v", res)
		}
	}
	for _, st := range first.GetStatuses() {
		if st.GetStatus() != blocked {
			t.Fatalf("status before the suspension time = %v, want BLOCKED", st)
		}
	}

	env.Clock.Advance(billing.SuspendAfter)
	again := reportUsage(t, env.Service(), reports...)
	if len(again.GetResults()) != n {
		t.Fatalf("replay returned %d results, want %d", len(again.GetResults()), n)
	}
	for i, res := range again.GetResults() {
		if !res.GetDuplicate() || res.GetLedgerEntryId() != first.GetResults()[i].GetLedgerEntryId() {
			t.Fatalf("replayed result %d = %v, want the first result as duplicate", i, res)
		}
	}
	if len(again.GetStatuses()) != n {
		t.Fatalf("replay returned %d statuses, want %d", len(again.GetStatuses()), n)
	}
	for _, st := range again.GetStatuses() {
		if st.GetStatus() != accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED {
			t.Fatalf("status after the suspension time = %v, want SUSPENDED", st)
		}
	}
	// The replay deducted no credit again: each account has its one usage entry.
	for _, acct := range accounts {
		if b := balanceOf(t, env, owner.ID, acct).GetBalanceUsdMicros(); b != -usd {
			t.Fatalf("balance of %s = %d, want one deduction", acct, b)
		}
	}
	var blockedLinks int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM organization_links WHERE billing_status = 'blocked'`).Scan(&blockedLinks); err != nil || blockedLinks != 0 {
		t.Fatalf("%d links stay blocked after the replay, %v", blockedLinks, err)
	}
}

// TestReportUsageReplayLogsSuspendSummary checks that a replay which records
// an overdue suspension logs the individual transition and the
// billing_suspend_due summary, and that a replay without a due link logs no
// summary.
func TestReportUsageReplayLogsSuspendSummary(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Unpaid").GetBillingAccountId()
	org := newOrg(t)
	// An account without a subscription blocks its link at once.
	if st := link(t, env, accountID, org, owner.ID, "Org").GetStatus(); st.GetStatus() != blocked {
		t.Fatalf("status after the link = %v, want BLOCKED", st)
	}
	env.Clock.Advance(15 * time.Minute)
	w := window(env.Clock.Now()).Add(-billing.WindowLength)
	reports := []*accountsv1.UsageReport{report(org, meterEgress, w, 1, usd)}

	offset := len(env.Logs.String())
	first := reportUsage(t, env.Service(), reports...)
	if st := first.GetStatuses(); len(st) != 1 || st[0].GetStatus() != blocked {
		t.Fatalf("statuses before the suspension time = %v, want one BLOCKED", st)
	}
	if got := strings.Count(env.Logs.String()[offset:], `"msg":"billing_suspend_due"`); got != 0 {
		t.Fatalf("report before the suspension time logged %d summaries, want 0", got)
	}

	env.Clock.Advance(billing.SuspendAfter)
	offset = len(env.Logs.String())
	again := reportUsage(t, env.Service(), reports...)
	if st := again.GetStatuses(); len(st) != 1 || st[0].GetStatus() != accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED {
		t.Fatalf("statuses after the suspension time = %v, want one SUSPENDED", st)
	}
	logs := env.Logs.String()[offset:]
	if got := strings.Count(logs, `"msg":"billing_organization_suspended"`); got != 1 {
		t.Errorf("suspension transition logs = %d, want 1", got)
	}
	if got := strings.Count(logs, `"msg":"billing_suspend_due"`); got != 1 {
		t.Fatalf("replay logged %d billing_suspend_due summaries, want 1", got)
	}
	for _, line := range strings.Split(logs, "\n") {
		if !strings.Contains(line, `"msg":"billing_suspend_due"`) {
			continue
		}
		for _, want := range []string{`"service":"ownsand"`, `"accounts":1`, `"batches":1`} {
			if !strings.Contains(line, want) {
				t.Errorf("billing_suspend_due log %s lacks %s", line, want)
			}
		}
	}

	// Nothing is due any more: a second replay recomputes nothing.
	offset = len(env.Logs.String())
	reportUsage(t, env.Service(), reports...)
	if got := strings.Count(env.Logs.String()[offset:], `"msg":"billing_suspend_due"`); got != 0 {
		t.Errorf("replay without a due link logged %d summaries, want 0", got)
	}
}

func TestReportUsageReplayRechecksSuspensionAfterLockWait(t *testing.T) {
	t.Parallel()
	const suspended = accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED
	for _, tc := range []struct {
		name     string
		advance  bool
		wantCode connect.Code
		want     [2]accountsv1.BillingStatus
	}{
		{name: "second deadline passes", advance: true, want: [2]accountsv1.BillingStatus{suspended, suspended}},
		{name: "second deadline stays in the future", want: [2]accountsv1.BillingStatus{suspended, blocked}},
		{name: "cancellation", wantCode: connect.CodeCanceled, want: [2]accountsv1.BillingStatus{blocked, blocked}},
		{name: "second recomputation fails", advance: true, wantCode: connect.CodeInternal, want: [2]accountsv1.BillingStatus{suspended, blocked}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			owner := newPerson(env, "owner")
			orgs := [2]string{"org-a", "org-b"}
			accounts := [2]string{
				createAccount(t, owner, "Unpaid A").GetBillingAccountId(),
				createAccount(t, owner, "Unpaid B").GetBillingAccountId(),
			}
			statusA := link(t, env, accounts[0], orgs[0], owner.ID, "A").GetStatus()
			env.Clock.Advance(time.Minute)
			statusB := link(t, env, accounts[1], orgs[1], owner.ID, "B").GetStatus()

			env.Clock.Advance(15 * time.Minute)
			w := window(env.Clock.Now()).Add(-billing.WindowLength)
			// Results follow request order, while statuses follow organization ID order.
			reportB := report(orgs[1], meterEgress, w, 1, usd)
			reportA := report(orgs[0], meterEgress, w, 1, usd)
			first := reportUsage(t, env.Service(), reportB, reportA)
			if len(first.GetResults()) != 2 || len(first.GetStatuses()) != 2 {
				t.Fatalf("initial report = %v, want two results and two statuses", first)
			}
			for i, res := range first.GetResults() {
				if res.GetDuplicate() || res.GetUnattributed() || res.GetLedgerEntryId() == "" ||
					res.GetBillingAccountId() != accounts[1-i] || res.GetOrganizationId() != orgs[1-i] {
					t.Fatalf("initial result %d = %v, want a new deduction", i, res)
				}
			}
			for i, st := range first.GetStatuses() {
				if st.GetOrganizationId() != orgs[i] || st.GetStatus() != blocked || st.GetSequence() == 0 {
					t.Fatalf("initial status %d = %v, want BLOCKED for %s", i, st, orgs[i])
				}
			}

			deadlineA, deadlineB := statusA.GetSuspendTime().AsTime(), statusB.GetSuspendTime().AsTime()
			env.Clock.Advance(deadlineA.Add(15 * time.Second).Sub(env.Clock.Now()))
			if now := env.Clock.Now(); now.Before(deadlineA) || !now.Before(deadlineB) {
				t.Fatalf("replay time %v, want between deadlines %v and %v", now, deadlineA, deadlineB)
			}
			if tc.wantCode == connect.CodeInternal {
				if _, err := env.DB.Pool.Exec(ctx(), `ALTER TABLE organization_links ADD CONSTRAINT test_reject_suspension_b
					CHECK (organization_id <> 'org-b' OR billing_status <> 'suspended')`); err != nil {
					t.Fatal(err)
				}
			}

			release := holdAccountRow(t, env, accounts[0])
			rpcCtx, cancel := context.WithCancel(ctx())
			defer cancel()
			done := reportAsyncWithContext(rpcCtx, env, reportB, reportA, reportB)
			waitRowLockWaiters(t, env, 1)
			t.Log("PostgreSQL confirmed the replay was waiting for account A")
			if tc.advance {
				env.Clock.Advance(deadlineB.Add(time.Second).Sub(env.Clock.Now()))
			}
			if tc.wantCode == connect.CodeCanceled {
				cancel()
				waitRowLockWaiters(t, env, 0)
			}
			release()

			var replay usageOutcome
			select {
			case replay = <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("ReportUsage did not finish after the lock wait")
			}
			if tc.wantCode != 0 {
				wantCode(t, replay.Err, tc.wantCode)
				if tc.wantCode == connect.CodeInternal && !strings.Contains(env.Logs.String(), "test_reject_suspension_b") {
					t.Fatal("the handler did not log the recomputation failure")
				}
			} else {
				if replay.Err != nil {
					t.Fatal(replay.Err)
				}
				if len(replay.Result.GetResults()) != 3 || len(replay.Result.GetStatuses()) != 2 {
					t.Fatalf("replay = %v, want three results and two statuses", replay.Result)
				}
				for i, dup := range replay.Result.GetResults() {
					original := first.GetResults()[i%2]
					if !dup.GetDuplicate() || dup.GetUnattributed() || dup.GetLedgerEntryId() != original.GetLedgerEntryId() ||
						dup.GetBillingAccountId() != original.GetBillingAccountId() || dup.GetOrganizationId() != original.GetOrganizationId() {
						t.Fatalf("replayed result %d = %v, want original result %v as duplicate", i, dup, original)
					}
				}
			}

			for i, org := range orgs {
				stored, found, err := billing.CurrentStatus(ctx(), env.DB.Pool, "ownsand", org)
				if err != nil || !found {
					t.Fatalf("read stored status for %s: found = %t, error = %v", org, found, err)
				}
				previous := first.GetStatuses()[i].GetSequence()
				if stored.Status.Proto() != tc.want[i] ||
					(tc.want[i] == suspended && stored.Sequence <= previous) ||
					(tc.want[i] == blocked && stored.Sequence != previous) {
					t.Fatalf("stored %s = %s at sequence %d, want %s with the corresponding change from sequence %d",
						org, stored.Status, stored.Sequence, tc.want[i], previous)
				}
				if tc.wantCode == 0 {
					got := replay.Result.GetStatuses()[i]
					if got.GetOrganizationId() != org || got.GetStatus() != tc.want[i] || got.GetSequence() != stored.Sequence {
						t.Fatalf("replayed status %d = %v, want %s for %s at persisted sequence %d",
							i, got, tc.want[i], org, stored.Sequence)
					}
				}
				if count := usageLedgerEntries(t, env, accounts[i]); count != 1 {
					t.Fatalf("organization %s has %d usage ledger entries, want one", org, count)
				}
				t.Logf("%s: %s at persisted sequence %d (initial sequence %d), one usage deduction", org, stored.Status, stored.Sequence, previous)
			}
		})
	}
}

// concurrentReportTimeout bounds the ReportUsage calls that one concurrent
// fixture starts together. The calls wait for each other on the account lock and
// answer much sooner, so the bound only turns a stalled call into a local
// failure.
const concurrentReportTimeout = time.Minute

// runConcurrentFixtureCalls runs calls at the same time with one context that
// the fixture owns: it ends after timeout, when this function returns or when
// the test finishes. It returns the error of each call, in call order. A stalled
// call that honors its context returns the deadline error at timeout. A call
// that ignores it is reported to report after timeout+stopTimeout, and ok is
// false. The result of each call is then incomplete.
func runConcurrentFixtureCalls(t *testing.T, report fixtureReporter, timeout, stopTimeout time.Duration, calls []func(ctx context.Context) error) (errs []error, ok bool) {
	t.Helper()
	callCtx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	type result struct {
		index int
		err   error
	}
	// The buffer holds every result, so a call that returns late does not block.
	results := make(chan result, len(calls))
	for i, call := range calls {
		go func() { results <- result{index: i, err: call(callCtx)} }()
	}
	bound := time.NewTimer(timeout + stopTimeout)
	defer bound.Stop()
	errs = make([]error, len(calls))
	for answered := range len(calls) {
		select {
		case r := <-results:
			errs[r.index] = r.err
		case <-bound.C:
			report.Errorf("concurrent fixture: %d of %d calls did not return within %s; each call must pass its context to the RPC",
				len(calls)-answered, len(calls), timeout+stopTimeout)
			return errs, false
		}
	}
	return errs, true
}

func TestReportUsageConcurrentForOneBillingAccount(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f)
	orgs := []string{newOrg(t), newOrg(t), newOrg(t)}
	for _, org := range orgs {
		link(t, env, f.AccountID, org, f.Admin.ID, "")
	}
	env.Clock.Advance(2 * time.Hour)
	base := window(env.Clock.Now()).Add(-time.Hour)
	const workers = 12
	service := env.Service()
	var calls []func(ctx context.Context) error
	for i := range workers {
		call := func(ctx context.Context) error {
			var reports []*accountsv1.UsageReport
			for j, org := range orgs {
				reports = append(reports, report(org, meterEgress, base.Add(time.Duration(i)*billing.WindowLength), int64(j+1), 250_000))
			}
			_, err := service.ReportUsage(ctx, connect.NewRequest(&accountsv1.ReportUsageRequest{Reports: reports}))
			return err
		}
		calls = append(calls, call, call) // every request is sent twice at the same time
	}
	errs, ok := runConcurrentFixtureCalls(t, t, concurrentReportTimeout, fixtureStopTimeout, calls)
	if !ok {
		t.FailNow()
	}
	for i, err := range errs {
		if err != nil {
			t.Errorf("ReportUsage call %d of %d (fixture deadline %s): %v", i+1, len(errs), concurrentReportTimeout, err)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	// 12 windows of 3 organizations at $0.25 each: $9 from $10, once.
	if b := balanceOf(t, env, f.Owner.ID, f.AccountID).GetBalanceUsdMicros(); b != usd {
		t.Fatalf("balance %d, want %d", b, usd)
	}
	var usage, ledgerSum int64
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*), COALESCE(SUM(amount_usd_micros), 0) FROM ledger_entries
		WHERE billing_account_id = $1 AND kind = 'usage'`, f.AccountID).Scan(&usage, &ledgerSum); err != nil {
		t.Fatal(err)
	}
	if usage != workers*int64(len(orgs)) || ledgerSum != -9*usd {
		t.Fatalf("%d usage entries with %d, want %d with %d", usage, ledgerSum, workers*len(orgs), -9*usd)
	}

	// A burst that drains the balance below zero blocks every organization,
	// and the balance goes negative.
	var burst []*accountsv1.UsageReport
	for _, org := range orgs {
		burst = append(burst, report(org, meterClassA, base, 1, 2*usd))
	}
	// Each clock read advances it, so the block time falls between these two.
	beforeBurst := env.Clock.Now()
	resp := reportUsage(t, env.Service(), burst...)
	afterBurst := env.Clock.Now()
	if len(resp.GetStatuses()) != 3 {
		t.Fatalf("statuses = %v", resp.GetStatuses())
	}
	// Every organization appears exactly once, and each status matches the
	// stored transition that the burst made.
	unseen := make(map[string]bool, len(orgs))
	for _, org := range orgs {
		unseen[org] = true
	}
	for _, st := range resp.GetStatuses() {
		org := st.GetOrganizationId()
		if !unseen[org] {
			t.Fatalf("statuses = %v, want each of %v exactly once", resp.GetStatuses(), orgs)
		}
		delete(unseen, org)
		stored, found, err := billing.CurrentStatus(ctx(), env.DB.Pool, "ownsand", org)
		if err != nil || !found {
			t.Fatalf("read stored status for %s: found = %t, error = %v", org, found, err)
		}
		for source, got := range map[string]*accountsv1.OrganizationBillingStatus{"response": st, "stored": stored.Proto()} {
			since := got.GetBlockedSince().AsTime()
			if got.GetStatus() != blocked || got.GetReason() != accountsv1.BillingStatusReason_BILLING_STATUS_REASON_NON_POSITIVE_BALANCE ||
				got.GetBlockedSince() == nil || !since.After(beforeBurst) || !since.Before(afterBurst) ||
				got.GetSuspendTime() == nil || !got.GetSuspendTime().AsTime().Equal(since.Add(billing.SuspendAfter)) {
				t.Fatalf("%s status of %s = %v, want BLOCKED for a non-positive balance by the burst", source, org, got)
			}
		}
		if st.GetSequence() != stored.Sequence || !st.GetBlockedSince().AsTime().Equal(stored.Proto().GetBlockedSince().AsTime()) {
			t.Fatalf("status of %s = %v, stored %v", org, st, stored.Proto())
		}
	}
	if b := balanceOf(t, env, f.Owner.ID, f.AccountID).GetBalanceUsdMicros(); b != -5*usd {
		t.Fatalf("balance %d, want -5 USD", b)
	}
}

func TestReportUsageAttributionThroughLinkHistory(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	a := newFixture(t, env)
	b := newFixture(t, env)
	subscribe(t, env, a)
	subscribe(t, env, b)
	org := newOrg(t)
	start := startOfNextWindow(env)
	t0 := env.Clock.Now()
	before := window(t0).Add(-2 * billing.WindowLength)
	link(t, env, a.AccountID, org, a.Owner.ID, "")
	env.Clock.Advance(time.Hour)
	unlink(t, env, org)
	env.Clock.Advance(time.Hour)
	link(t, env, b.AccountID, org, b.Owner.ID, "")
	env.Clock.Advance(time.Hour)
	var unlinkedAt, relinkedAt time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT (SELECT unlink_time FROM organization_links WHERE organization_id = $1 AND billing_account_id = $2),
		(SELECT link_time FROM organization_links WHERE organization_id = $1 AND billing_account_id = $3)`,
		org, a.AccountID, b.AccountID).Scan(&unlinkedAt, &relinkedAt); err != nil {
		t.Fatal(err)
	}

	unlinkWindowStart := start.Add(time.Hour)
	if !unlinkedAt.After(unlinkWindowStart) || !unlinkedAt.Before(unlinkWindowStart.Add(billing.WindowLength)) {
		t.Fatalf("unlink_time = %s, want strictly inside the window starting at %s", unlinkedAt, unlinkWindowStart)
	}

	cases := []struct {
		start   time.Time
		account string
	}{
		{before, ""}, // before the first link
		{window(t0.Add(30 * time.Minute)), a.AccountID}, // while linked to A
		{unlinkWindowStart, a.AccountID},                // the window of the unlink still overlapped A
		{window(unlinkedAt.Add(30 * time.Minute)), ""},  // between the links
		{window(relinkedAt), b.AccountID},               // the window of the relink overlapped B
		{window(relinkedAt.Add(30 * time.Minute)), b.AccountID},
	}
	var reports []*accountsv1.UsageReport
	for _, c := range cases {
		reports = append(reports, report(org, meterStorage, c.start, 7, 100_000))
	}
	resp := reportUsage(t, env.Service(), reports...)
	for i, c := range cases {
		res := resp.GetResults()[i]
		if res.GetBillingAccountId() != c.account || res.GetUnattributed() != (c.account == "") ||
			(res.GetLedgerEntryId() == "") != (c.account == "") {
			t.Errorf("report %d (%v) = %v, want billing account %q", i, c.start, res, c.account)
		}
	}
	// Only the current link reports a status.
	if len(resp.GetStatuses()) != 1 || resp.GetStatuses()[0].GetBillingAccountId() != b.AccountID {
		t.Fatalf("statuses = %v", resp.GetStatuses())
	}
	// A window that overlaps both links goes to the overlapping link with the latest link time.
	org2 := newOrg(t)
	link(t, env, a.AccountID, org2, a.Owner.ID, "")
	unlink(t, env, org2)
	relink := env.Clock.Now()
	link(t, env, b.AccountID, org2, b.Owner.ID, "")
	env.Clock.Advance(billing.WindowLength)
	both := reportUsage(t, env.Service(), report(org2, meterStorage, window(relink), 1, 1))
	if got := both.GetResults()[0].GetBillingAccountId(); got != b.AccountID {
		t.Fatalf("a window that overlapped both links went to %q, want %q", got, b.AccountID)
	}

	// The organization usage counts every report of the month; the summary
	// of each billing account counts only its own.
	billingResp, err := env.Service().GetOrganizationBilling(ctx(), connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{
		Service: ownsand, OrganizationId: org,
	}))
	if err != nil {
		t.Fatal(err)
	}
	monthStart := billingResp.Msg.GetMonthStart().AsTime()
	var wantQty int64
	for _, c := range cases {
		if !c.start.Before(monthStart) {
			wantQty += 7
		}
	}
	var gotQty int64
	for _, mu := range billingResp.Msg.GetMeterUsages() {
		if mu.GetMeter() == meterStorage {
			gotQty = mu.GetQuantity()
		}
	}
	if gotQty != wantQty {
		t.Fatalf("storage quantity %d, want %d", gotQty, wantQty)
	}
}

func TestReportUsageAttributionAtUnlinkBoundary(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	a := newFixture(t, env)
	subscribe(t, env, a)
	org := newOrg(t)
	start := startOfNextWindow(env)
	link(t, env, a.AccountID, org, a.Owner.ID, "")

	boundary := start.Add(billing.WindowLength)
	// Now advances the fixture clock by 1 ms. Set the next read to boundary.
	now := env.Clock.Now()
	env.Clock.Advance(boundary.Sub(now.Add(time.Millisecond)))
	unlink(t, env, org)
	if got := unlinkTime(t, env, org); !got.Equal(boundary) {
		t.Fatalf("unlink_time = %s, want %s", got, boundary)
	}

	env.Clock.Advance(billing.WindowLength)
	results := reportUsage(t, env.Service(),
		report(org, meterStorage, start, 7, 100_000),
		report(org, meterStorage, boundary, 7, 100_000),
	).GetResults()
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}
	if res := results[0]; res.GetUnattributed() || res.GetBillingAccountId() != a.AccountID || res.GetLedgerEntryId() == "" {
		t.Errorf("window ending at unlink: got %v, want charge to %q with a ledger entry", res, a.AccountID)
	}
	if res := results[1]; !res.GetUnattributed() || res.GetBillingAccountId() != "" || res.GetLedgerEntryId() != "" {
		t.Errorf("window starting at unlink: got %v, want unattributed with empty billing account and ledger entry IDs", res)
	}
	if got := usageLedgerEntries(t, env, a.AccountID); got != 1 {
		t.Errorf("got %d usage ledger entries, want 1", got)
	}
}

// startOfNextWindow advances the clock to 30 seconds into the next 5-minute
// window and returns the start of that window.
func startOfNextWindow(env *testenv.Env) time.Time {
	now := env.Clock.Now()
	start := window(now).Add(billing.WindowLength)
	env.Clock.Advance(start.Add(30 * time.Second).Sub(now))
	return start
}

// emptyLink makes the link of the organization an empty interval, as a link
// that was unlinked at the instant it started. It changes only the current
// link.
func emptyLink(t *testing.T, env *testenv.Env, org string) {
	t.Helper()
	tag, err := env.DB.Pool.Exec(ctx(), `UPDATE organization_links SET unlink_time = link_time WHERE organization_id = $1 AND unlink_time IS NULL`, org)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("empty the link: %v (%d rows)", err, tag.RowsAffected())
	}
}

func TestReportUsageIgnoresEmptyLinkInterval(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	a := newFixture(t, env)
	b := newFixture(t, env)
	subscribe(t, env, a)
	subscribe(t, env, b)

	// An empty link that is the latest one inside the window does not take
	// the report from the older link that overlapped the window.
	org := newOrg(t)
	start := startOfNextWindow(env)
	link(t, env, a.AccountID, org, a.Owner.ID, "")
	env.Clock.Advance(30 * time.Second)
	unlink(t, env, org)
	link(t, env, b.AccountID, org, b.Owner.ID, "")
	emptyLink(t, env, org)
	env.Clock.Advance(4 * time.Minute) // the window may end at most a minute after the server time
	res := reportUsage(t, env.Service(), report(org, meterStorage, start, 3, 5_000)).GetResults()[0]
	if res.GetUnattributed() || res.GetBillingAccountId() != a.AccountID {
		t.Fatalf("report with an empty newer link = %v, want billing account %q", res, a.AccountID)
	}

	// Without another overlapping link the report is unattributed.
	org2 := newOrg(t)
	start2 := startOfNextWindow(env)
	link(t, env, a.AccountID, org2, a.Owner.ID, "")
	emptyLink(t, env, org2)
	env.Clock.Advance(4 * time.Minute)
	res2 := reportUsage(t, env.Service(), report(org2, meterStorage, start2, 3, 5_000)).GetResults()[0]
	if !res2.GetUnattributed() || res2.GetBillingAccountId() != "" || res2.GetLedgerEntryId() != "" {
		t.Fatalf("report with only an empty link = %v, want unattributed", res2)
	}
}

func TestBillingStatusPollCursor(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subID := subscribe(t, env, f)
	org1, org2 := newOrg(t), newOrg(t)
	l1 := link(t, env, f.AccountID, org1, f.Owner.ID, "One")
	l2 := link(t, env, f.AccountID, org2, f.Owner.ID, "Two")
	if l1.GetStatus().GetStatus() != allowed || l1.GetStatus().GetSequence() <= 0 || l2.GetStatus().GetSequence() <= l1.GetStatus().GetSequence() ||
		l1.GetBillingAccountName() != "Fixture" {
		t.Fatalf("link responses = %v, %v", l1, l2)
	}

	all := poll(t, env, 0, 0)
	if len(all.GetStatuses()) != 2 || all.GetStatuses()[0].GetOrganizationId() != org1 || all.GetStatuses()[1].GetOrganizationId() != org2 ||
		all.GetNextSequence() != l2.GetStatus().GetSequence() {
		t.Fatalf("poll from 0 = %v", all)
	}
	// Paging with page_size 1.
	page := poll(t, env, 0, 1)
	if len(page.GetStatuses()) != 1 || page.GetNextSequence() != l1.GetStatus().GetSequence() {
		t.Fatalf("first page = %v", page)
	}
	page = poll(t, env, page.GetNextSequence(), 1)
	if len(page.GetStatuses()) != 1 || page.GetStatuses()[0].GetOrganizationId() != org2 {
		t.Fatalf("second page = %v", page)
	}
	cursor := all.GetNextSequence()
	env.Clock.Advance(10 * time.Minute)
	if empty := poll(t, env, cursor, 0); len(empty.GetStatuses()) != 0 || empty.GetNextSequence() != cursor {
		t.Fatalf("poll at the head = %v", empty)
	}

	// Draining the balance blocks both, and the cancellation of the
	// subscription changes the reason: two changes of each organization
	// give one entry each, with its latest status.
	reportUsage(t, env.Service(), report(org1, meterEgress, window(env.Clock.Now()).Add(-billing.WindowLength), 1, 12*usd))
	if code := env.Webhook("subscription.canceled", map[string]any{"id": subID, "status": "canceled", "updated_at": env.Clock.Now()}); code != 200 {
		t.Fatalf("webhook status %d", code)
	}
	changes := poll(t, env, cursor, 0)
	if len(changes.GetStatuses()) != 2 || changes.GetNextSequence() != cursor+4 {
		t.Fatalf("changes = %v", changes)
	}
	var org1Seq int64
	for _, st := range changes.GetStatuses() {
		if st.GetStatus() != blocked || st.GetSequence() <= cursor ||
			st.GetReason() != accountsv1.BillingStatusReason_BILLING_STATUS_REASON_NO_ACTIVE_SUBSCRIPTION {
			t.Fatalf("change = %v", st)
		}
		if st.GetOrganizationId() == org1 {
			org1Seq = st.GetSequence()
		}
	}
	// A relink to the same billing account changes only the name.
	again := link(t, env, f.AccountID, org1, f.Admin.ID, "One renamed")
	if again.GetStatus().GetSequence() != org1Seq || again.GetBillingAccountName() != "Fixture" {
		t.Fatalf("relink changed the status: %v", again)
	}
	if n := poll(t, env, changes.GetNextSequence(), 0); len(n.GetStatuses()) != 0 {
		t.Fatalf("relink added a status change: %v", n)
	}
	// An unlink adds no entry, and the organization leaves the full list.
	unlink(t, env, org2)
	if n := poll(t, env, changes.GetNextSequence(), 0); len(n.GetStatuses()) != 0 {
		t.Fatalf("unlink added a status change: %v", n)
	}
	if n := poll(t, env, 0, 0); len(n.GetStatuses()) != 1 || n.GetStatuses()[0].GetOrganizationId() != org1 {
		t.Fatalf("poll from 0 after the unlink = %v", n)
	}
	// After 3 days the poll reports the suspension without a usage report
	// (the test server runs no worker).
	env.Clock.Advance(billing.SuspendAfter)
	suspended := poll(t, env, changes.GetNextSequence(), 0)
	if len(suspended.GetStatuses()) != 1 || suspended.GetStatuses()[0].GetStatus() != accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED ||
		suspended.GetStatuses()[0].GetOrganizationId() != org1 {
		t.Fatalf("poll after 3 days = %v", suspended)
	}
	_, err := env.Service().ListBillingStatusChanges(ctx(), connect.NewRequest(&accountsv1.ListBillingStatusChangesRequest{Service: ownsand, AfterSequence: -1}))
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = env.Service().ListBillingStatusChanges(ctx(), connect.NewRequest(&accountsv1.ListBillingStatusChangesRequest{}))
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = env.Service().ListBillingStatusChanges(ctx(), connect.NewRequest(&accountsv1.ListBillingStatusChangesRequest{Service: ownsand, PageSize: -1}))
	wantCode(t, err, connect.CodeInvalidArgument)
}

func TestBillingStatusPollRechecksSuspensionAfterLockWait(t *testing.T) {
	t.Parallel()
	const suspended = accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED
	for _, tc := range []struct {
		name     string
		advance  time.Duration
		pageSize int32
	}{
		{name: "deadline passes", advance: time.Minute},
		{name: "deadline stays in the future"},
		{name: "deadline passes with pagination", advance: time.Minute, pageSize: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			owner := newPerson(env, "owner")
			accountA := createAccount(t, owner, "Account A").GetBillingAccountId()
			accountB := createAccount(t, owner, "Account B").GetBillingAccountId()
			orgA, orgB := newOrg(t), newOrg(t)
			statusA := link(t, env, accountA, orgA, owner.ID, "A").GetStatus()
			env.Clock.Advance(time.Minute)
			statusB := link(t, env, accountB, orgB, owner.ID, "B").GetStatus()

			// This future link moves into the first page when B's sequence changes.
			var future *accountsv1.OrganizationBillingStatus
			if tc.pageSize == 1 {
				env.Clock.Advance(30 * time.Second)
				future = link(t, env, accountB, newOrg(t), owner.ID, "Future").GetStatus()
			}
			pollStart := statusA.GetSuspendTime().AsTime().Add(15 * time.Second)
			env.Clock.Advance(pollStart.Sub(env.Clock.Now()))
			if statusA.GetStatus() != blocked || statusB.GetStatus() != blocked ||
				!env.Clock.Now().Before(statusB.GetSuspendTime().AsTime()) {
				t.Fatalf("want A due and B blocked before the poll, got A = %v, B = %v", statusA, statusB)
			}

			client := env.Service()
			var first *connect.Response[accountsv1.ListBillingStatusChangesResponse]
			err := raceMembershipChange(t, env, accountA, func(pgx.Tx) {
				env.Clock.Advance(tc.advance)
			}, func(ctx context.Context) error {
				var err error
				first, err = client.ListBillingStatusChanges(ctx, connect.NewRequest(&accountsv1.ListBillingStatusChangesRequest{
					Service: ownsand, PageSize: tc.pageSize,
				}))
				return err
			})
			if err != nil {
				t.Fatal(err)
			}

			// Check what the first poll persisted before any follow-up poll can
			// perform its own sweep.
			stored, found, err := billing.CurrentStatus(ctx(), env.DB.Pool, "ownsand", orgB)
			if err != nil || !found {
				t.Fatalf("read stored status B: found = %t, error = %v", found, err)
			}
			wantB := blocked
			if tc.advance > 0 {
				wantB = suspended
			}
			if stored.Status.Proto() != wantB ||
				(wantB == suspended && stored.Sequence <= statusB.GetSequence()) ||
				(wantB == blocked && stored.Sequence != statusB.GetSequence()) {
				t.Fatalf("stored B = %s at sequence %d, want %s with the corresponding change from sequence %d",
					stored.Status, stored.Sequence, wantB, statusB.GetSequence())
			}

			type expectedStatus struct {
				org    string
				status accountsv1.BillingStatus
			}
			want := []expectedStatus{{orgA, suspended}, {orgB, wantB}}
			if wantB == blocked {
				want[0], want[1] = want[1], want[0]
			}
			if future != nil {
				want = append([]expectedStatus{{future.GetOrganizationId(), blocked}}, want...)
			}
			page, cursor := first.Msg, int64(0)
			for i, expected := range want {
				if tc.pageSize == 1 && i > 0 {
					page = poll(t, env, cursor, 1)
				}
				statuses := page.GetStatuses()
				index, count := i, len(want)
				if tc.pageSize == 1 {
					index, count = 0, 1
				}
				if len(statuses) != count {
					t.Fatalf("page after sequence %d = %v, want %d statuses", cursor, page, count)
				}
				status := statuses[index]
				if status.GetOrganizationId() != expected.org || status.GetStatus() != expected.status || status.GetService() != ownsand ||
					status.GetSequence() <= cursor || (expected.org == orgB && status.GetSequence() != stored.Sequence) {
					t.Fatalf("status after sequence %d = %v, want %s for organization %s", cursor, status, expected.status, expected.org)
				}
				cursor = status.GetSequence()
				if index == count-1 && page.GetNextSequence() != cursor {
					t.Fatalf("page cursor = %d, want %d", page.GetNextSequence(), cursor)
				}
			}
			if head := poll(t, env, cursor, tc.pageSize); len(head.GetStatuses()) != 0 || head.GetNextSequence() != cursor {
				t.Fatalf("poll at the head = %v", head)
			}
			t.Logf("confirmed PostgreSQL lock wait and stored B at sequence %d -> %d (%s); head cursor %d",
				statusB.GetSequence(), stored.Sequence, stored.Status, cursor)
		})
	}
}

func TestListLinkedOrganizationsRechecksSuspensionAfterLockWait(t *testing.T) {
	t.Parallel()
	const suspended = accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED
	for _, tc := range []struct {
		name            string
		crossesDeadline bool
		pageSize        int32
	}{
		{name: "deadline passes", crossesDeadline: true},
		{name: "deadline stays in the future"},
		{name: "deadline passes with pagination", crossesDeadline: true, pageSize: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			owner := newPerson(env, "owner")
			accountID := createAccount(t, owner, "Unpaid account").GetBillingAccountId()
			orgID := newOrg(t)
			initial := link(t, env, accountID, orgID, owner.ID, "First").GetStatus()
			deadline := initial.GetSuspendTime().AsTime()
			if initial.GetStatus() != blocked || initial.GetSuspendTime() == nil {
				t.Fatalf("first link must start blocked with a deadline: %v", initial)
			}
			var future *accountsv1.OrganizationBillingStatus
			if tc.pageSize == 1 {
				env.Clock.Advance(time.Minute)
				future = link(t, env, accountID, newOrg(t), owner.ID, "Second").GetStatus()
				if future.GetStatus() != blocked || !future.GetSuspendTime().AsTime().After(deadline) {
					t.Fatalf("second link must have a later deadline: %v", future)
				}
			}
			env.Clock.Advance(deadline.Add(-15 * time.Second).Sub(env.Clock.Now()))

			client := env.BillingUsage(owner.ID)
			request := &accountsv1.ListLinkedOrganizationsRequest{BillingAccountId: accountID, PageSize: tc.pageSize}
			var page *connect.Response[accountsv1.ListLinkedOrganizationsResponse]
			err := raceLockWait(t, env, "organization links table lock", func(tx pgx.Tx) {
				execTx(t, tx, `LOCK TABLE organization_links IN ACCESS EXCLUSIVE MODE`)
			}, func(pgx.Tx) {
				if tc.crossesDeadline {
					env.Clock.Advance(deadline.Sub(env.Clock.Now()))
				}
			}, func(ctx context.Context) error {
				var err error
				page, err = client.ListLinkedOrganizations(ctx, connect.NewRequest(request))
				return err
			})
			if err != nil {
				t.Fatal(err)
			}

			stored, found, err := billing.CurrentStatus(ctx(), env.DB.Pool, "ownsand", orgID)
			if err != nil || !found {
				t.Fatalf("read stored first link: found = %t, error = %v", found, err)
			}
			want := blocked
			if tc.crossesDeadline {
				want = suspended
			}
			links := page.Msg.GetLinkedOrganizations()
			if len(links) != 1 || links[0].GetOrganizationId() != orgID ||
				links[0].GetStatus().GetStatus() != want || links[0].GetStatus().GetSequence() != stored.Sequence {
				t.Fatalf("first page = %v, want %s at stored sequence %d for %s", page.Msg, want, stored.Sequence, orgID)
			}
			if stored.Status.Proto() != want ||
				(tc.crossesDeadline && stored.Sequence <= initial.GetSequence()) ||
				(!tc.crossesDeadline && stored.Sequence != initial.GetSequence()) {
				t.Fatalf("stored first link = %s at sequence %d, want %s with the corresponding change from sequence %d",
					stored.Status, stored.Sequence, want, initial.GetSequence())
			}
			t.Logf("confirmed PostgreSQL lock wait and stored first link at sequence %d -> %d (%s)",
				initial.GetSequence(), stored.Sequence, stored.Status)

			token := page.Msg.GetNextPageToken()
			if future == nil {
				if token != "" {
					t.Fatalf("unexpected token for the only link: %q", token)
				}
				return
			}
			if token == "" {
				t.Fatal("first page is missing a token for the second link")
			}
			next, err := client.ListLinkedOrganizations(ctx(), connect.NewRequest(&accountsv1.ListLinkedOrganizationsRequest{
				BillingAccountId: accountID, PageSize: tc.pageSize, PageToken: token,
			}))
			if err != nil {
				t.Fatal(err)
			}
			links = next.Msg.GetLinkedOrganizations()
			if len(links) != 1 || links[0].GetOrganizationId() != future.GetOrganizationId() ||
				links[0].GetStatus().GetStatus() != blocked || links[0].GetStatus().GetSequence() != future.GetSequence() ||
				next.Msg.GetNextPageToken() != "" {
				t.Fatalf("second page = %v, want only the second link at its original blocked sequence %d", next.Msg, future.GetSequence())
			}
		})
	}
}

func TestLinkOrganizationRoles(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	other := newFixture(t, env)
	try := func(accountID, userID, org string) error {
		_, err := env.Service().LinkOrganization(ctx(), connect.NewRequest(&accountsv1.LinkOrganizationRequest{
			Service: ownsand, OrganizationId: org, BillingAccountId: accountID, UserId: userID, OrganizationName: "Org",
		}))
		return err
	}
	wantCode(t, try(f.AccountID, f.Viewer.ID, newOrg(t)), connect.CodePermissionDenied)
	wantCode(t, try(f.AccountID, f.Outsider.ID, newOrg(t)), connect.CodeNotFound)
	wantCode(t, try(newOrg(t), f.Owner.ID, newOrg(t)), connect.CodeNotFound)
	wantCode(t, try("not-a-uuid", f.Owner.ID, newOrg(t)), connect.CodeInvalidArgument)
	wantCode(t, try(f.AccountID, "", newOrg(t)), connect.CodeInvalidArgument)
	_, err := env.Service().LinkOrganization(ctx(), connect.NewRequest(&accountsv1.LinkOrganizationRequest{
		Service: ownsand, OrganizationId: newOrg(t), BillingAccountId: f.AccountID, UserId: f.Owner.ID, OrganizationName: "bad\x07name",
	}))
	wantCode(t, err, connect.CodeInvalidArgument)
	org := newOrg(t)
	wantCode(t, try(f.AccountID, f.Admin.ID, org), 0)
	wantCode(t, try(f.AccountID, f.Owner.ID, org), 0)
	// Linked elsewhere: already_exists, also for the owner of the other
	// billing account.
	wantCode(t, try(other.AccountID, other.Owner.ID, org), connect.CodeAlreadyExists)
	// A billing account with a link cannot be deleted; after the unlink it
	// can, and a deleted billing account is not_found.
	_, err = f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, connect.CodeFailedPrecondition)
	unlink(t, env, org)
	unlink(t, env, org) // idempotent
	unlink(t, env, newOrg(t))
	wantCode(t, try(other.AccountID, other.Owner.ID, org), 0)
	unlink(t, env, org)
	_, err = f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, 0)
	wantCode(t, try(f.AccountID, f.Owner.ID, newOrg(t)), connect.CodeNotFound)

	// Concurrent links of one organization to two billing accounts: exactly
	// one wins.
	race := newOrg(t)
	third := newFixture(t, env)
	errs := make(chan error, 2)
	go func() { errs <- try(other.AccountID, other.Owner.ID, race) }()
	go func() { errs <- try(third.AccountID, third.Owner.ID, race) }()
	e1, e2 := <-errs, <-errs
	if e1 != nil {
		e1, e2 = e2, e1
	}
	if e1 != nil || connect.CodeOf(e2) != connect.CodeAlreadyExists {
		t.Fatalf("concurrent links: %v, %v", e1, e2)
	}

	logs := env.Logs.String()
	for _, kind := range []string{"organization_linked", "organization_unlinked"} {
		if !strings.Contains(logs, `"kind":"`+kind+`"`) {
			t.Errorf("no audit event %s", kind)
		}
	}
}

// TestLinkOrganizationFirstNonpaymentStartsAtLinkTime links an organization to
// an account that has no good standing and no recorded non-payment. The
// test clock advances on every read, so a status sync that samples the clock
// again after the link insert would start the block after the link time.
func TestLinkOrganizationFirstNonpaymentStartsAtLinkTime(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Empty").GetBillingAccountId()
	org := newOrg(t)

	resp := link(t, env, accountID, org, owner.ID, "Org")

	var linkTime time.Time
	var nonpayment *time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT l.link_time, a.nonpayment_since
		FROM organization_links l JOIN billing_accounts a USING (billing_account_id)
		WHERE l.service = $1 AND l.organization_id = $2`, "ownsand", org).Scan(&linkTime, &nonpayment); err != nil {
		t.Fatal(err)
	}
	if nonpayment == nil || !nonpayment.Equal(linkTime) {
		t.Errorf("nonpayment_since = %v, want link time %v", nonpayment, linkTime)
	}
	st := resp.GetStatus()
	if st.GetStatus() != blocked {
		t.Fatalf("status = %v, want blocked", st.GetStatus())
	}
	if got := st.GetBlockedSince().AsTime(); !got.Equal(linkTime) {
		t.Errorf("blocked_since = %v, want link time %v", got, linkTime)
	}
	suspend := linkTime.Add(billing.SuspendAfter)
	if got := st.GetSuspendTime().AsTime(); !got.Equal(suspend) {
		t.Errorf("suspend_time = %v, want %v", got, suspend)
	}
	var key, suspendDetail string
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT dedup_key, details->>'suspend_time' FROM billing_notifications
		WHERE billing_account_id = $1 AND kind = $2`, accountID, string(billing.NotifyOrganizationBlocked)).Scan(&key, &suspendDetail); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("/%d/0", linkTime.UnixMicro()); !strings.HasSuffix(key, want) {
		t.Errorf("notice key %q does not end in %q", key, want)
	}
	if want := suspend.UTC().Format(time.RFC3339Nano); suspendDetail != want {
		t.Errorf("notice suspend_time = %q, want %q", suspendDetail, want)
	}

	// The suspension boundary: one microsecond before it the link is still
	// blocked, at it the link is suspended. The next clock read returns
	// the time that the clock holds after the advance.
	syncAt := func(at time.Time) billing.OrganizationStatus {
		t.Helper()
		peek := env.Clock.Now() // the clock now holds peek plus one millisecond
		env.Clock.Advance(at.Sub(peek) - time.Millisecond)
		if err := env.Billing.SyncAccount(ctx(), accountID); err != nil {
			t.Fatal(err)
		}
		cur, ok, err := billing.CurrentStatus(ctx(), env.DB.Pool, "ownsand", org)
		if err != nil || !ok {
			t.Fatalf("CurrentStatus = %v, %v", ok, err)
		}
		return cur
	}
	if cur := syncAt(suspend.Add(-time.Microsecond)); cur.Status != billing.StatusBlocked {
		t.Errorf("status one microsecond before the boundary = %v, want blocked", cur.Status)
	}
	if cur := syncAt(suspend); cur.Status != billing.StatusSuspended {
		t.Errorf("status at the boundary = %v, want suspended", cur.Status)
	}
}

type organizationLinkLog struct {
	Message          string `json:"msg"`
	Level            string `json:"level"`
	BillingAccountID string `json:"billing_account_id"`
	Service          string `json:"service"`
	OrganizationID   string `json:"organization_id"`
	ActorUserID      string `json:"actor_user_id"`
	ClientID         string `json:"client_id"`
}

func organizationLinkLogs(t *testing.T, logs string) []organizationLinkLog {
	t.Helper()
	var records []organizationLinkLog
	for line := range strings.SplitSeq(logs, "\n") {
		if line == "" {
			continue
		}
		var record organizationLinkLog
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode log record: %v", err)
		}
		switch record.Message {
		case "billing_organization_linked", "billing_organization_unlinked":
			records = append(records, record)
		}
	}
	return records
}

func TestLinkOrganizationLogsCommittedChanges(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	org := newOrg(t)
	offset := len(env.Logs.String())

	link(t, env, accountID, org, owner.ID, "Original")
	wantLink := organizationLinkLog{
		Message: "billing_organization_linked", Level: "INFO", BillingAccountID: accountID,
		Service: "ownsand", OrganizationID: org, ActorUserID: owner.ID,
	}
	logs := env.Logs.String()[offset:]
	if got := organizationLinkLogs(t, logs); len(got) != 1 || got[0] != wantLink {
		t.Errorf("link logs = %+v, want one %+v", got, wantLink)
	}
	if got := strings.Count(logs, `"msg":"billing_organization_blocked"`); got != 1 {
		t.Errorf("blocked status logs = %d, want 1", got)
	}

	offset = len(env.Logs.String())
	link(t, env, accountID, org, owner.ID, "Original")
	link(t, env, accountID, org, owner.ID, "Renamed")
	var name string
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT organization_name FROM organization_links
		WHERE organization_id = $1 AND unlink_time IS NULL`, org).Scan(&name); err != nil || name != "Renamed" {
		t.Fatalf("active organization name = %q, %v, want Renamed", name, err)
	}
	if got := organizationLinkLogs(t, env.Logs.String()[offset:]); len(got) != 0 {
		t.Errorf("same-account relink logs = %+v, want none", got)
	}

	env.Clock.Advance(billing.SuspendAfter)
	offset = len(env.Logs.String())
	if st := link(t, env, accountID, org, owner.ID, "Renamed").GetStatus(); st.GetStatus() != accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED {
		t.Fatalf("status after due repeated link = %v, want SUSPENDED", st)
	}
	logs = env.Logs.String()[offset:]
	if got := strings.Count(logs, `"msg":"billing_suspend_due"`); got != 1 {
		t.Fatalf("due repeated link logged %d billing_suspend_due summaries, want 1", got)
	}
	for _, want := range []string{`"service":""`, `"filtered_accounts":1`, `"accounts":1`, `"batches":1`, `"complete":true`} {
		if !strings.Contains(logs, want) {
			t.Errorf("billing_suspend_due log %s lacks %s", logs, want)
		}
	}

	offset = len(env.Logs.String())
	link(t, env, accountID, org, owner.ID, "Renamed")
	if got := strings.Count(env.Logs.String()[offset:], `"msg":"billing_suspend_due"`); got != 0 {
		t.Errorf("repeated suspended link logged %d summaries, want 0", got)
	}

	offset = len(env.Logs.String())
	unlink(t, env, org)
	wantUnlink := organizationLinkLog{
		Message: "billing_organization_unlinked", Level: "INFO", BillingAccountID: accountID,
		Service: "ownsand", OrganizationID: org, ClientID: testenv.UsageClientID,
	}
	if got := organizationLinkLogs(t, env.Logs.String()[offset:]); len(got) != 1 || got[0] != wantUnlink {
		t.Errorf("unlink logs = %+v, want one %+v", got, wantUnlink)
	}
	var unlinked bool
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT unlink_time IS NOT NULL FROM organization_links
		WHERE organization_id = $1`, org).Scan(&unlinked); err != nil || !unlinked {
		t.Fatalf("stored link ended = %t, %v, want true", unlinked, err)
	}

	offset = len(env.Logs.String())
	unlink(t, env, org)
	if got := organizationLinkLogs(t, env.Logs.String()[offset:]); len(got) != 0 {
		t.Errorf("repeated unlink logs = %+v, want none", got)
	}
}

func TestLinkOrganizationDoesNotLogRolledBackDueSuspension(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	org := newOrg(t)
	link(t, env, accountID, org, owner.ID, "Org")
	env.Clock.Advance(billing.SuspendAfter)
	if _, err := env.DB.Pool.Exec(ctx(), `CREATE FUNCTION fail_link_status() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'forced link status failure'; END $$`); err != nil {
		t.Fatalf("create failure function: %v", err)
	}
	if _, err := env.DB.Pool.Exec(ctx(), `CREATE CONSTRAINT TRIGGER fail_link_status AFTER UPDATE
		ON organization_links DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
		WHEN (OLD.billing_status IS DISTINCT FROM NEW.billing_status AND NEW.billing_status = 'suspended')
		EXECUTE FUNCTION fail_link_status()`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	offset := len(env.Logs.String())
	_, err := env.Service().LinkOrganization(ctx(), connect.NewRequest(&accountsv1.LinkOrganizationRequest{
		Service: ownsand, OrganizationId: org, BillingAccountId: accountID, UserId: owner.ID, OrganizationName: "Org",
	}))
	wantCode(t, err, connect.CodeInternal)
	logs := env.Logs.String()[offset:]
	if got := strings.Count(logs, `"msg":"billing_suspend_due"`); got != 0 {
		t.Errorf("rolled-back due suspension logged %d summaries, want 0", got)
	}
	if got := strings.Count(logs, `"msg":"billing_organization_suspended"`); got != 0 {
		t.Errorf("rolled-back due suspension logged %d transition records, want 0", got)
	}
	st, found, err := billing.CurrentStatus(ctx(), env.DB.Pool, "ownsand", org)
	if err != nil || !found || st.Status != billing.StatusBlocked {
		t.Errorf("stored status after rollback = %v, found %t, err %v; want BLOCKED", st.Status, found, err)
	}
}

func TestLinkOrganizationDoesNotLogRolledBackChanges(t *testing.T) {
	t.Parallel()
	const auditTrigger = `CREATE TRIGGER fail_link_change BEFORE INSERT ON billing_audit_events
		FOR EACH ROW WHEN (NEW.kind = '%s') EXECUTE FUNCTION fail_link_change()`
	const commitTrigger = `CREATE CONSTRAINT TRIGGER fail_link_change AFTER INSERT ON billing_audit_events
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.kind = '%s') EXECUTE FUNCTION fail_link_change()`

	for _, tc := range []struct {
		name    string
		kind    api.AuditKind
		trigger string
	}{
		{"link audit failure", api.AuditOrganizationLinked, fmt.Sprintf(auditTrigger, api.AuditOrganizationLinked)},
		{"link status failure", api.AuditOrganizationLinked, `CREATE TRIGGER fail_link_change BEFORE UPDATE OF billing_status
			ON organization_links FOR EACH ROW EXECUTE FUNCTION fail_link_change()`},
		{"link commit failure", api.AuditOrganizationLinked, fmt.Sprintf(commitTrigger, api.AuditOrganizationLinked)},
		{"unlink audit failure", api.AuditOrganizationUnlinked, fmt.Sprintf(auditTrigger, api.AuditOrganizationUnlinked)},
		{"unlink commit failure", api.AuditOrganizationUnlinked, fmt.Sprintf(commitTrigger, api.AuditOrganizationUnlinked)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			owner := newPerson(env, "owner")
			accountID := createAccount(t, owner, "Team").GetBillingAccountId()
			org := newOrg(t)
			unlinking := tc.kind == api.AuditOrganizationUnlinked
			wantRows := 0
			if unlinking {
				link(t, env, accountID, org, owner.ID, "Org")
				wantRows = 1
			}
			for _, stmt := range []string{
				`CREATE FUNCTION fail_link_change() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN RAISE EXCEPTION 'forced link transaction failure'; END $$`,
				tc.trigger,
			} {
				if _, err := env.DB.Pool.Exec(ctx(), stmt); err != nil {
					t.Fatalf("install failure trigger: %v", err)
				}
			}

			offset := len(env.Logs.String())
			var err error
			if unlinking {
				_, err = env.Service().UnlinkOrganization(ctx(), connect.NewRequest(&accountsv1.UnlinkOrganizationRequest{
					Service: ownsand, OrganizationId: org,
				}))
			} else {
				_, err = env.Service().LinkOrganization(ctx(), connect.NewRequest(&accountsv1.LinkOrganizationRequest{
					Service: ownsand, OrganizationId: org, BillingAccountId: accountID, UserId: owner.ID, OrganizationName: "Org",
				}))
			}
			wantCode(t, err, connect.CodeInternal)
			logs := env.Logs.String()[offset:]
			if !strings.Contains(logs, "forced link transaction failure") {
				t.Errorf("RPC did not log the forced database error")
			}
			if got := organizationLinkLogs(t, logs); len(got) != 0 {
				t.Errorf("rolled-back change logs = %+v, want none", got)
			}
			if got := strings.Count(logs, `"msg":"billing_organization_blocked"`); got != 0 {
				t.Errorf("rolled-back blocked status logs = %d, want 0", got)
			}
			if n := auditRecordCount(logs, tc.kind); n != 0 {
				t.Errorf("audit logs = %d, want 0", n)
			}
			if n := auditRowCount(t, env, accountID, tc.kind); n != 0 {
				t.Errorf("audit rows = %d, want 0", n)
			}

			var total, active int
			if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*), count(*) FILTER (WHERE unlink_time IS NULL)
				FROM organization_links WHERE organization_id = $1`, org).Scan(&total, &active); err != nil {
				t.Fatalf("count organization links: %v", err)
			}
			if total != wantRows || active != wantRows {
				t.Errorf("organization links = %d total, %d active, want %d of each", total, active, wantRows)
			}
		})
	}
}

func checkUsagePageToken(t *testing.T, rpc string, page, pageLimit int, token, nextToken string) {
	t.Helper()
	if nextToken == "" {
		return
	}
	if nextToken == token {
		t.Fatalf("%s page %d returned a repeated continuation token", rpc, page)
	}
	if page == pageLimit {
		t.Fatalf("%s page %d returned a continuation token at the page limit (%d)", rpc, page, pageLimit)
	}
}

func TestListManageableBillingAccounts(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	user := newPerson(env, "multi")
	var ids []string
	for i := range 3 {
		ids = append(ids, createAccount(t, user, fmt.Sprintf("Mine %d", i)).GetBillingAccountId())
	}
	f := newFixture(t, env)
	join(t, env, f.Owner, f.AccountID, user, roleAdmin)
	g := newFixture(t, env)
	join(t, env, g.Owner, g.AccountID, user, roleViewer)
	ids = append(ids, f.AccountID)

	var got []string
	token, firstToken := "", ""
	const pageLimit = 2 // Four eligible accounts, three per page.
	for page := 1; page <= pageLimit; page++ {
		resp, err := env.Service().ListManageableBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListManageableBillingAccountsRequest{
			UserId: user.ID, PageSize: 3, PageToken: token,
		}))
		if err != nil {
			t.Fatal(err)
		}
		nextToken := resp.Msg.GetNextPageToken()
		checkUsagePageToken(t, "ListManageableBillingAccounts", page, pageLimit, token, nextToken)
		for _, a := range resp.Msg.GetBillingAccounts() {
			want := roleOwner
			if a.GetBillingAccountId() == f.AccountID {
				want = roleAdmin
			}
			if a.GetCallerRole() != want {
				t.Fatalf("caller_role of %s = %s", a.GetBillingAccountId(), a.GetCallerRole())
			}
			got = append(got, a.GetBillingAccountId())
		}
		if page == 1 {
			firstToken = nextToken
		}
		if token = nextToken; token == "" {
			break
		}
	}
	if strings.Join(got, ",") != strings.Join(ids, ",") {
		t.Fatalf("accounts = %v, want %v (in creation order, without the viewer account)", got, ids)
	}

	// The last page has no continuation token, so the page token checks use
	// the token that the first page returned (3 of 4 accounts per page).
	if firstToken == "" {
		t.Fatal("first page returned no next_page_token")
	}
	list := func(userID, pageToken string) (*accountsv1.ListManageableBillingAccountsResponse, error) {
		resp, err := env.Service().ListManageableBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListManageableBillingAccountsRequest{
			UserId: userID, PageSize: 3, PageToken: pageToken,
		}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	// The token continues the listing for the user it was issued to.
	next, err := list(user.ID, firstToken)
	if err != nil {
		t.Fatalf("first-page token for the original user: %v", err)
	}
	if len(next.GetBillingAccounts()) != 1 || next.GetBillingAccounts()[0].GetBillingAccountId() != ids[3] {
		t.Fatalf("continuation page = %v, want only %s", next.GetBillingAccounts(), ids[3])
	}
	// The same unmodified token is scoped to its user: another user gets
	// invalid_argument.
	_, err = list(newPerson(env, "other").ID, firstToken)
	wantCode(t, err, connect.CodeInvalidArgument)
	// A malformed token is rejected independently of the scope check.
	_, err = list(user.ID, "x")
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = list(user.ID, firstToken+"x")
	wantCode(t, err, connect.CodeInvalidArgument)
}

func TestGetOrganizationBillingAndUsageViews(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	// Keep both completed usage windows in the fixture clock's UTC month.
	midMonth := time.Date(2026, time.November, 15, 12, 0, 0, 0, time.UTC)
	env.Clock.Advance(midMonth.Sub(env.Clock.Now()) - time.Millisecond)
	f := newFixture(t, env)
	subscribe(t, env, f)
	org1, org2 := "Z-usage", "a-usage"
	_, err := env.Service().GetOrganizationBilling(ctx(), connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{Service: ownsand, OrganizationId: org1}))
	wantCode(t, err, connect.CodeNotFound)
	link(t, env, f.AccountID, org1, f.Owner.ID, "First")
	link(t, env, f.AccountID, org2, f.Owner.ID, "Second")
	env.Clock.Advance(15 * time.Minute)
	w := window(env.Clock.Now()).Add(-billing.WindowLength)
	reportUsage(t, env.Service(),
		report(org1, meterEgress, w, 100, 10_000),
		report(org1, meterEgress, w.Add(-billing.WindowLength), 50, 5_000),
		report(org1, meterClassB, w, 3, 30),
		report(org2, meterClassA, w, 9, 90),
	)

	resp, err := env.Service().GetOrganizationBilling(ctx(), connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{Service: ownsand, OrganizationId: org1}))
	if err != nil {
		t.Fatal(err)
	}
	monthStart := billing.MonthStart(env.Clock.Now())
	m := resp.Msg
	if m.GetBillingAccountId() != f.AccountID || m.GetBillingAccountName() != "Fixture" || m.GetBalanceUsdMicros() != 10*usd-15_030-90 ||
		m.GetStatus().GetStatus() != allowed || !m.GetMonthStart().AsTime().Equal(monthStart) {
		t.Fatalf("GetOrganizationBilling = %v", m)
	}
	var meters []string
	for _, mu := range m.GetMeterUsages() {
		meters = append(meters, fmt.Sprintf("%s=%d/%d", mu.GetMeter(), mu.GetQuantity(), mu.GetAmountUsdMicros()))
	}
	if got := strings.Join(meters, " "); got != "METER_OWNSAND_RELAY_EGRESS=150/15000 METER_OWNSAND_R2_STORAGE=0/0 METER_OWNSAND_CLASS_A_RPC=0/0 METER_OWNSAND_CLASS_B_RPC=3/30" {
		t.Fatalf("meter usages = %s", got)
	}

	// Every member may list the linked organizations, in link order.
	for _, p := range []person{f.Owner, f.Admin, f.Viewer} {
		resp, err := env.BillingUsage(p.ID).ListLinkedOrganizations(ctx(), connect.NewRequest(&accountsv1.ListLinkedOrganizationsRequest{BillingAccountId: f.AccountID, PageSize: 1}))
		if err != nil {
			t.Fatalf("%s: %v", p.ID, err)
		}
		l := resp.Msg.GetLinkedOrganizations()
		if len(l) != 1 || l[0].GetOrganizationId() != org1 || l[0].GetOrganizationName() != "First" || l[0].GetStatus().GetStatus() != allowed ||
			resp.Msg.GetNextPageToken() == "" {
			t.Fatalf("first page = %v", resp.Msg)
		}
		next, err := env.BillingUsage(p.ID).ListLinkedOrganizations(ctx(), connect.NewRequest(&accountsv1.ListLinkedOrganizationsRequest{
			BillingAccountId: f.AccountID, PageSize: 1, PageToken: resp.Msg.GetNextPageToken()}))
		if err != nil || len(next.Msg.GetLinkedOrganizations()) != 1 || next.Msg.GetLinkedOrganizations()[0].GetOrganizationId() != org2 {
			t.Fatalf("second page = %v, %v", next, err)
		}
	}
	_, err = env.BillingUsage(f.Outsider.ID).ListLinkedOrganizations(ctx(), connect.NewRequest(&accountsv1.ListLinkedOrganizationsRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, connect.CodeNotFound)

	// The monthly summary by service, organization and meter, with the
	// total of every page.
	year, month := int32(monthStart.Year()), int32(monthStart.Month())
	summary := func(p person, token string, size int32) (*accountsv1.ListUsageSummaryResponse, error) {
		resp, err := env.BillingUsage(p.ID).ListUsageSummary(ctx(), connect.NewRequest(&accountsv1.ListUsageSummaryRequest{
			BillingAccountId: f.AccountID, Year: year, Month: month, PageSize: size, PageToken: token}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	wantTotal := int64(15_000 + 30 + 90)
	wantRows := []string{
		fmt.Sprintf("%s/%s/3", org1, meterClassB),
		fmt.Sprintf("%s/%s/150", org1, meterEgress),
		fmt.Sprintf("%s/%s/9", org2, meterClassA),
	}
	rowKeys := func(page *accountsv1.ListUsageSummaryResponse) []string {
		var keys []string
		for _, r := range page.GetRows() {
			keys = append(keys, fmt.Sprintf("%s/%s/%d", r.GetOrganizationId(), r.GetMeter(), r.GetQuantity()))
		}
		return keys
	}
	var rows []string
	token := ""
	const pageLimit = 2 // Three summary rows, two per page.
	wantPageLens := [pageLimit]int{2, 1}
	for pageNumber := 1; pageNumber <= pageLimit; pageNumber++ {
		page, err := summary(f.Viewer, token, 2)
		if err != nil {
			t.Fatal(err)
		}
		nextToken := page.GetNextPageToken()
		checkUsagePageToken(t, "ListUsageSummary", pageNumber, pageLimit, token, nextToken)
		if got, want := len(page.GetRows()), wantPageLens[pageNumber-1]; got != want {
			t.Fatalf("page %d has %d rows, want %d: %v", pageNumber, got, want, rowKeys(page))
		}
		if last := pageNumber == pageLimit; last && nextToken != "" {
			t.Fatalf("last page %d continues with token %q", pageNumber, nextToken)
		} else if !last && nextToken == "" {
			t.Fatalf("page %d has no continuation token", pageNumber)
		}
		if page.GetTotalAmountUsdMicros() != wantTotal {
			t.Fatalf("page %d total = %d, want %d", pageNumber, page.GetTotalAmountUsdMicros(), wantTotal)
		}
		if pageNumber == 1 {
			_, err := summary(f.Outsider, nextToken, 2)
			wantCode(t, err, connect.CodeNotFound)
		}
		rows = append(rows, rowKeys(page)...)
		if token = nextToken; token == "" {
			break
		}
	}
	if !slices.Equal(rows, wantRows) {
		t.Fatalf("summary rows = %v, want %v", rows, wantRows)
	}
	// A canonical position can precede a row even if no report has that key.
	scope := fmt.Sprintf("%s/%04d-%02d", f.AccountID, year, month)
	absentToken := forgedPageToken(t, "ListUsageSummary", scope, "ownsand\n"+org1+"\nownsand.r2_storage", 0)
	afterAbsent, err := summary(f.Viewer, absentToken, 0)
	if err != nil {
		t.Fatal(err)
	}
	if keys := rowKeys(afterAbsent); !slices.Equal(keys, wantRows[1:]) ||
		afterAbsent.GetNextPageToken() != "" || afterAbsent.GetTotalAmountUsdMicros() != wantTotal {
		t.Fatalf("summary after an absent position = %v", afterAbsent)
	}
	_, err = summary(f.Outsider, "", 0)
	wantCode(t, err, connect.CodeNotFound)
	for _, bad := range [][2]int32{{1999, 1}, {10000, 1}, {2026, 0}, {2026, 13}} {
		_, err := env.BillingUsage(f.Owner.ID).ListUsageSummary(ctx(), connect.NewRequest(&accountsv1.ListUsageSummaryRequest{
			BillingAccountId: f.AccountID, Year: bad[0], Month: bad[1]}))
		wantCode(t, err, connect.CodeInvalidArgument)
	}
	// A future month has no rows.
	future, err := env.BillingUsage(f.Owner.ID).ListUsageSummary(ctx(), connect.NewRequest(&accountsv1.ListUsageSummaryRequest{
		BillingAccountId: f.AccountID, Year: 9999, Month: 12}))
	if err != nil || len(future.Msg.GetRows()) != 0 || future.Msg.GetTotalAmountUsdMicros() != 0 {
		t.Fatalf("future month = %v, %v", future, err)
	}
}

// A month that is future by the business clock has no rows, also when an
// instance with a later clock already stored usage for it.
func TestListUsageSummaryFutureMonthByBusinessClock(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	pinMidMonth(env)
	f := newFixture(t, env)
	subscribe(t, env, f)
	org := "future-usage"
	link(t, env, f.AccountID, org, f.Owner.ID, "Future")

	// Report the first windows of the next month after they end.
	monthStart := billing.MonthStart(env.Clock.Now()).AddDate(0, 1, 0)
	env.Clock.Set(monthStart.Add(2 * billing.WindowLength))
	reportUsage(t, env.Service(),
		report(org, meterClassB, monthStart, 3, 30),
		report(org, meterEgress, monthStart, 100, 10_000),
	)

	summary := func(p person, token string) (*accountsv1.ListUsageSummaryResponse, error) {
		resp, err := env.BillingUsage(p.ID).ListUsageSummary(ctx(), connect.NewRequest(&accountsv1.ListUsageSummaryRequest{
			BillingAccountId: f.AccountID, Year: int32(monthStart.Year()), Month: int32(monthStart.Month()), PageSize: 1, PageToken: token}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	first, err := summary(f.Viewer, "")
	if err != nil || len(first.GetRows()) != 1 || first.GetTotalAmountUsdMicros() != 10_030 || first.GetNextPageToken() == "" {
		t.Fatalf("current month = %v, %v", first, err)
	}

	// The clock steps back to the previous UTC day.
	env.Clock.Set(monthStart.Add(-24 * time.Hour))
	for _, token := range []string{"", first.GetNextPageToken()} {
		future, err := summary(f.Viewer, token)
		if err != nil || len(future.GetRows()) != 0 || future.GetTotalAmountUsdMicros() != 0 || future.GetNextPageToken() != "" {
			t.Fatalf("future month with token %q = %v, %v", token, future, err)
		}
	}
	_, err = summary(f.Outsider, "")
	wantCode(t, err, connect.CodeNotFound)

	// The same data appears when the month is current again.
	env.Clock.Set(monthStart)
	again, err := summary(f.Viewer, "")
	if err != nil || len(again.GetRows()) != 1 || again.GetRows()[0].GetMeter() != first.GetRows()[0].GetMeter() ||
		again.GetTotalAmountUsdMicros() != 10_030 || again.GetNextPageToken() == "" {
		t.Fatalf("restored month = %v, %v", again, err)
	}
	next, err := summary(f.Viewer, again.GetNextPageToken())
	if err != nil || len(next.GetRows()) != 1 || next.GetTotalAmountUsdMicros() != 10_030 || next.GetNextPageToken() != "" {
		t.Fatalf("second page = %v, %v", next, err)
	}
}

// pinMidMonth moves the clock to noon UTC on the 15th of the current month,
// or of the next month when that moment has passed. A test that reads usage
// by the clock month and by the month of its windows calls it before the
// fixture exists. Otherwise the 15-minute advance of sameMonthWindows
// crosses a month end when the test starts shortly before the end of a UTC
// month, and GetOrganizationBilling then reads a month that has none of
// the windows.
func pinMidMonth(env *testenv.Env) {
	now := env.Clock.Now().UTC()
	target := time.Date(now.Year(), now.Month(), 15, 12, 0, 0, 0, time.UTC)
	if !target.After(now) {
		target = target.AddDate(0, 1, 0)
	}
	env.Clock.Advance(target.Sub(now))
}

// sameMonthWindows advances the clock and returns two usage windows that
// start in the same UTC calendar month, the later one first.
func sameMonthWindows(env *testenv.Env) (w, earlier time.Time) {
	env.Clock.Advance(15 * time.Minute)
	for {
		w = window(env.Clock.Now()).Add(-billing.WindowLength)
		earlier = w.Add(-billing.WindowLength)
		if !earlier.Before(billing.MonthStart(w)) {
			return w, earlier
		}
		env.Clock.Advance(billing.WindowLength)
	}
}

// usageRow is one row of ListUsageSummary or one meter of
// GetOrganizationBilling, with every field a client sees. Service and
// Organization are zero for a meter usage.
type usageRow struct {
	Service      accountsv1.ServiceId
	Organization string
	Meter        accountsv1.Meter
	Quantity     int64
	Amount       int64
}

// usagePage is one ListUsageSummary response as received.
type usagePage struct {
	Rows  []usageRow
	Total int64
	Token string
}

// usageRowKey is the ordering key of ListUsageSummary: the service, the
// organization ID and the meter key, each compared bytewise (COLLATE "C").
func usageRowKey(r usageRow) [3]string {
	key, _, _ := billing.MeterKey(r.Meter)
	return [3]string{accountsv1.ServiceId_name[int32(r.Service)], r.Organization, key}
}

// sortedUsageRows returns rows in the order of ListUsageSummary, so a test
// states its expected rows in any order and still pins the contract order.
func sortedUsageRows(rows ...usageRow) []usageRow {
	out := slices.Clone(rows)
	slices.SortFunc(out, func(a, b usageRow) int {
		ka, kb := usageRowKey(a), usageRowKey(b)
		return slices.Compare(ka[:], kb[:])
	})
	return out
}

// monthlyUsage reads the usage views of a linked organization and billing
// account for the month of w: the meter usages of GetOrganizationBilling in
// response order and the pages of ListUsageSummary (read with 2 rows per page)
// exactly as received, with each page's rows in order, total and token.
func monthlyUsage(t *testing.T, env *testenv.Env, f fixture, org string, w time.Time) (meters []usageRow, pages []usagePage) {
	t.Helper()
	resp, err := env.Service().GetOrganizationBilling(ctx(), connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{Service: ownsand, OrganizationId: org}))
	if err != nil {
		t.Fatalf("GetOrganizationBilling: %v", err)
	}
	for _, mu := range resp.Msg.GetMeterUsages() {
		meters = append(meters, usageRow{Meter: mu.GetMeter(), Quantity: mu.GetQuantity(), Amount: mu.GetAmountUsdMicros()})
	}
	token := ""
	const pageLimit = 2 // The saturation fixtures have three or four rows, two per page.
	for pageNumber := 1; pageNumber <= pageLimit; pageNumber++ {
		page, err := env.BillingUsage(f.Viewer.ID).ListUsageSummary(ctx(), connect.NewRequest(&accountsv1.ListUsageSummaryRequest{
			BillingAccountId: f.AccountID, Year: int32(w.Year()), Month: int32(w.Month()), PageSize: 2, PageToken: token}))
		if err != nil {
			t.Fatalf("ListUsageSummary: %v", err)
		}
		nextToken := page.Msg.GetNextPageToken()
		checkUsagePageToken(t, "ListUsageSummary", pageNumber, pageLimit, token, nextToken)
		got := usagePage{Total: page.Msg.GetTotalAmountUsdMicros(), Token: nextToken}
		for _, r := range page.Msg.GetRows() {
			got.Rows = append(got.Rows, usageRow{Service: r.GetService(), Organization: r.GetOrganizationId(), Meter: r.GetMeter(), Quantity: r.GetQuantity(), Amount: r.GetAmountUsdMicros()})
		}
		pages = append(pages, got)
		if token = nextToken; token == "" {
			break
		}
	}
	return meters, pages
}

// checkUsagePages compares the pages of ListUsageSummary with the expected
// rows in contract order, split into pages of the given lengths. Every page
// carries wantTotal; every page but the last continues and the last ends the
// listing with an empty token.
func checkUsagePages(t *testing.T, pages []usagePage, wantRows []usageRow, wantTotal int64, wantLens ...int) {
	t.Helper()
	wantRows = sortedUsageRows(wantRows...)
	if len(pages) != len(wantLens) {
		t.Fatalf("ListUsageSummary returned %d pages, want %d: %+v", len(pages), len(wantLens), pages)
	}
	rest := wantRows
	for i, page := range pages {
		last := i == len(pages)-1
		if len(rest) < wantLens[i] {
			t.Fatalf("test bug: page lengths %v exceed the %d expected rows", wantLens, len(wantRows))
		}
		wantPage := rest[:wantLens[i]]
		rest = rest[wantLens[i]:]
		if !slices.Equal(page.Rows, wantPage) {
			t.Errorf("ListUsageSummary page %d rows = %+v, want %+v", i+1, page.Rows, wantPage)
		}
		if page.Total != wantTotal {
			t.Errorf("ListUsageSummary page %d total_amount_usd_micros = %d, want %d", i+1, page.Total, wantTotal)
		}
		if last && page.Token != "" {
			t.Errorf("ListUsageSummary last page %d continues with token %q", i+1, page.Token)
		}
		if !last && page.Token == "" {
			t.Errorf("ListUsageSummary page %d has no continuation token", i+1)
		}
	}
	if len(rest) != 0 {
		t.Errorf("ListUsageSummary omitted rows %+v", rest)
	}
}

func storedSum(t *testing.T, env *testenv.Env, column, org string, meter accountsv1.Meter) string {
	t.Helper()
	key, _, _ := billing.MeterKey(meter)
	var sum string
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT COALESCE(SUM(`+column+`), 0)::text FROM usage_reports WHERE organization_id = $1 AND meter = $2`,
		org, key).Scan(&sum); err != nil {
		t.Fatal(err)
	}
	return sum
}

// A monthly quantity sum above the int64 range saturates at the maximum in
// both read RPCs instead of failing them; a sum of exactly the maximum, the
// other meters, the paging and the total are unchanged, and ReportUsage and
// the stored rows stay exact.
func TestUsageQuantitySumSaturates(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	pinMidMonth(env)
	f := newFixture(t, env)
	subscribe(t, env, f)
	org1, org2 := newOrg(t), newOrg(t)
	link(t, env, f.AccountID, org1, f.Owner.ID, "First")
	link(t, env, f.AccountID, org2, f.Owner.ID, "Second")
	w, earlier := sameMonthWindows(env)
	// reportUsage fails the test when a report fails, also the one that
	// pushes a sum beyond the int64 range.
	reportUsage(t, env.Service(),
		report(org1, meterEgress, w, math.MaxInt64, 10),
		report(org1, meterEgress, earlier, 2, 20),
		report(org1, meterStorage, w, math.MaxInt64-5, 30),
		report(org1, meterStorage, earlier, 5, 40),
		report(org1, meterClassA, w, 9, 50),
		report(org1, meterClassA, earlier, 1, 60),
		report(org2, meterClassB, w, 7, 70),
	)

	maxInt := int64(math.MaxInt64)
	meters, pages := monthlyUsage(t, env, f, org1, w)
	// GetOrganizationBilling lists every meter of the service in Meter order.
	wantMeters := []usageRow{
		{Meter: meterEgress, Quantity: maxInt, Amount: 30},  // saturated
		{Meter: meterStorage, Quantity: maxInt, Amount: 70}, // exactly the maximum
		{Meter: meterClassA, Quantity: 10, Amount: 110},
		{Meter: meterClassB},
	}
	if !slices.Equal(meters, wantMeters) {
		t.Errorf("GetOrganizationBilling meter usages = %+v, want %+v", meters, wantMeters)
	}
	// Four rows over two organizations: two pages of two rows each.
	checkUsagePages(t, pages, []usageRow{
		{Service: ownsand, Organization: org1, Meter: meterEgress, Quantity: maxInt, Amount: 30},
		{Service: ownsand, Organization: org1, Meter: meterStorage, Quantity: maxInt, Amount: 70},
		{Service: ownsand, Organization: org1, Meter: meterClassA, Quantity: 10, Amount: 110},
		{Service: ownsand, Organization: org2, Meter: meterClassB, Quantity: 7, Amount: 70},
	}, 10+20+30+40+50+60+70, 2, 2)

	// The stored rows keep the exact quantities.
	if got := storedSum(t, env, "quantity", org1, meterEgress); got != "9223372036854775809" {
		t.Errorf("stored egress quantity sum = %s, want 9223372036854775809", got)
	}
}

// A monthly amount sum above the int64 range saturates in the same way,
// including the total of ListUsageSummary. The rows are inserted directly,
// because the ledger rejects a deduction that overflows the balance.
func TestUsageAmountSumSaturates(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	pinMidMonth(env)
	f := newFixture(t, env)
	subscribe(t, env, f)
	org := newOrg(t)
	link(t, env, f.AccountID, org, f.Owner.ID, "First")
	w, earlier := sameMonthWindows(env)
	var linkID string
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT organization_link_id::text FROM organization_links WHERE organization_id = $1 AND unlink_time IS NULL`, org).Scan(&linkID); err != nil {
		t.Fatal(err)
	}
	insert := func(meter accountsv1.Meter, start time.Time, quantity, amount int64) {
		t.Helper()
		id, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		key, _, _ := billing.MeterKey(meter)
		if _, err := env.DB.Pool.Exec(ctx(), `INSERT INTO usage_reports
			(usage_report_id, service, organization_id, meter, window_start, quantity, amount_usd_micros, billing_account_id, organization_link_id, create_time)
			VALUES ($1, 'ownsand', $2, $3, $4, $5, $6, $7, $8, now())`, id, org, key, start, quantity, amount, f.AccountID, linkID); err != nil {
			t.Fatal(err)
		}
	}
	insert(meterEgress, w, 1, math.MaxInt64)
	insert(meterEgress, earlier, 2, math.MaxInt64)
	insert(meterStorage, w, 3, math.MaxInt64-5)
	insert(meterStorage, earlier, 4, 5)
	insert(meterClassA, w, 9, 10)
	insert(meterClassA, earlier, 1, 20)

	meters, pages := monthlyUsage(t, env, f, org, w)
	maxInt := int64(math.MaxInt64)
	wantMeters := []usageRow{
		{Meter: meterEgress, Quantity: 3, Amount: maxInt},  // saturated
		{Meter: meterStorage, Quantity: 7, Amount: maxInt}, // exactly the maximum
		{Meter: meterClassA, Quantity: 10, Amount: 30},
		{Meter: meterClassB},
	}
	if !slices.Equal(meters, wantMeters) {
		t.Errorf("GetOrganizationBilling meter usages = %+v, want %+v", meters, wantMeters)
	}
	// Three rows of one organization: pages of two rows and one row. The
	// total saturates like the sums.
	checkUsagePages(t, pages, []usageRow{
		{Service: ownsand, Organization: org, Meter: meterEgress, Quantity: 3, Amount: maxInt},
		{Service: ownsand, Organization: org, Meter: meterStorage, Quantity: 7, Amount: maxInt},
		{Service: ownsand, Organization: org, Meter: meterClassA, Quantity: 10, Amount: 30},
	}, maxInt, 2, 1)
	if got := storedSum(t, env, "amount_usd_micros", org, meterEgress); got != "18446744073709551614" {
		t.Errorf("stored egress amount sum = %s, want 18446744073709551614", got)
	}
}

// setBalance writes the balance of a billing account directly: the ledger
// rejects a balance below the minimum, so the fixture of a balance at the
// boundary cannot come from reports.
func setBalance(t *testing.T, env *testenv.Env, accountID string, balance int64) {
	t.Helper()
	if _, err := env.DB.Pool.Exec(ctx(), `UPDATE billing_accounts SET balance_usd_micros = $2 WHERE billing_account_id = $1`, accountID, balance); err != nil {
		t.Fatal(err)
	}
}

func storedBalance(t *testing.T, env *testenv.Env, accountID string) int64 {
	t.Helper()
	var balance int64
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT balance_usd_micros FROM billing_accounts WHERE billing_account_id = $1`, accountID).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	return balance
}

func ledgerEntryCount(t *testing.T, env *testenv.Env, accountID string) int {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM ledger_entries WHERE billing_account_id = $1`, accountID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestReportUsageBalanceLowerBound covers the lower bound of the balance: a
// report whose exact result is math.MinInt64 succeeds, one micro-USD below
// fails with failed_precondition and the report index, the rejection is
// atomic, earlier reports of the request stay applied, later reports of the
// request are not applied, and the rejected and later reports are deducted
// exactly once after credit raises the balance.
func TestReportUsageBalanceLowerBound(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f)
	org := newOrg(t)
	link(t, env, f.AccountID, org, f.Owner.ID, "Acme")
	// Advance far enough that all four windows used below overlap the link.
	env.Clock.Advance(30 * time.Minute)
	w := window(env.Clock.Now()).Add(-billing.WindowLength)
	at := func(i int) time.Time { return w.Add(-time.Duration(i) * billing.WindowLength) }

	// The exact result math.MinInt64 is a valid balance.
	setBalance(t, env, f.AccountID, math.MinInt64+7)
	exact := reportUsage(t, env.Service(), report(org, meterEgress, at(0), 1, 7))
	if exact.GetResults()[0].GetDuplicate() || exact.GetResults()[0].GetLedgerEntryId() == "" {
		t.Fatalf("exact lower bound result = %v", exact.GetResults()[0])
	}
	if b := storedBalance(t, env, f.AccountID); b != math.MinInt64 {
		t.Fatalf("balance %d after the exact lower bound, want %d", b, int64(math.MinInt64))
	}

	// One micro-USD below the lower bound is rejected, after an earlier
	// report of the same request that fits.
	setBalance(t, env, f.AccountID, math.MinInt64+6)
	before := usageReportCount(t, env)
	entriesBefore := ledgerEntryCount(t, env, f.AccountID)
	// The report after the rejected one would fit on its own: a handler that
	// kept applying later reports after the rejection would apply it.
	fits := report(org, meterEgress, at(1), 2, 1)
	rejected := report(org, meterEgress, at(2), 3, 7)
	after := report(org, meterEgress, at(3), 4, 1)
	_, err := env.Service().ReportUsage(ctx(), connect.NewRequest(&accountsv1.ReportUsageRequest{
		Reports: []*accountsv1.UsageReport{fits, rejected, after},
	}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("ReportUsage below the lower bound = %v, want failed_precondition", err)
	}
	var ce *connect.Error
	if !errors.As(err, &ce) || len(ce.Details()) != 1 {
		t.Fatalf("error details = %v, want one detail", err)
	}
	msg, err := ce.Details()[0].Value()
	if err != nil {
		t.Fatal(err)
	}
	detail, ok := msg.(*accountsv1.UsageReportRejection)
	if !ok || detail.GetReportIndex() != 1 ||
		detail.GetReason() != accountsv1.UsageReportRejectionReason_USAGE_REPORT_REJECTION_REASON_BALANCE_BELOW_MINIMUM {
		t.Fatalf("detail = %v, want balance_below_minimum at index 1", msg)
	}
	// The rejected and the later report left no row and no entry; the earlier
	// report stays.
	if n := usageReportCount(t, env); n != before+1 {
		t.Fatalf("usage_reports rows = %d, want %d (only the earlier report)", n, before+1)
	}
	if n := ledgerEntryCount(t, env, f.AccountID); n != entriesBefore+1 {
		t.Fatalf("ledger entries = %d, want %d", n, entriesBefore+1)
	}
	if b := storedBalance(t, env, f.AccountID); b != math.MinInt64+5 {
		t.Fatalf("balance %d, want %d (only the earlier report deducted)", b, int64(math.MinInt64)+5)
	}
	if !strings.Contains(env.Logs.String(), `"msg":"billing_usage_report_rejected"`) {
		t.Error("no billing_usage_report_rejected record")
	}

	// The same request fails again at the same index; the earlier report is
	// a duplicate and deducts nothing again.
	_, err = env.Service().ReportUsage(ctx(), connect.NewRequest(&accountsv1.ReportUsageRequest{
		Reports: []*accountsv1.UsageReport{fits, rejected, after},
	}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("repeated ReportUsage = %v, want failed_precondition", err)
	}
	if !errors.As(err, &ce) || len(ce.Details()) != 1 {
		t.Fatalf("repeated error details = %v, want one detail", err)
	}
	if msg, err = ce.Details()[0].Value(); err != nil {
		t.Fatal(err)
	}
	if detail, ok = msg.(*accountsv1.UsageReportRejection); !ok || detail.GetReportIndex() != 1 ||
		detail.GetReason() != accountsv1.UsageReportRejectionReason_USAGE_REPORT_REJECTION_REASON_BALANCE_BELOW_MINIMUM {
		t.Fatalf("repeated detail = %v, want balance_below_minimum at index 1", msg)
	}
	if n := usageReportCount(t, env); n != before+1 {
		t.Fatalf("usage_reports rows = %d after the repeat, want %d (only the earlier report)", n, before+1)
	}
	if n := ledgerEntryCount(t, env, f.AccountID); n != entriesBefore+1 {
		t.Fatalf("ledger entries = %d after the repeat, want %d", n, entriesBefore+1)
	}
	if b := storedBalance(t, env, f.AccountID); b != math.MinInt64+5 {
		t.Fatalf("balance %d after the repeat, want %d", b, int64(math.MinInt64)+5)
	}

	// Credit raises the balance: the retry with the original keys succeeds,
	// the earlier report is a duplicate, and the rejected and the later
	// reports deduct once each.
	setBalance(t, env, f.AccountID, 10)
	retry := reportUsage(t, env.Service(), fits, rejected, after).GetResults()
	if len(retry) != 3 || !retry[0].GetDuplicate() || retry[1].GetDuplicate() || retry[1].GetLedgerEntryId() == "" ||
		retry[2].GetDuplicate() || retry[2].GetLedgerEntryId() == "" {
		t.Fatalf("retry results = %v", retry)
	}
	if b := storedBalance(t, env, f.AccountID); b != 2 {
		t.Fatalf("balance %d after the retry, want 2", b)
	}
	again := reportUsage(t, env.Service(), rejected).GetResults()[0]
	if !again.GetDuplicate() || again.GetLedgerEntryId() != retry[1].GetLedgerEntryId() {
		t.Fatalf("second retry result = %v", again)
	}
	if b := storedBalance(t, env, f.AccountID); b != 2 {
		t.Fatalf("balance %d after the second retry, want 2 (deducted once)", b)
	}
	againAfter := reportUsage(t, env.Service(), after).GetResults()[0]
	if !againAfter.GetDuplicate() || againAfter.GetLedgerEntryId() != retry[2].GetLedgerEntryId() {
		t.Fatalf("later report retry result = %v", againAfter)
	}
	if b := storedBalance(t, env, f.AccountID); b != 2 {
		t.Fatalf("balance %d after the later report retry, want 2 (deducted once)", b)
	}
}
