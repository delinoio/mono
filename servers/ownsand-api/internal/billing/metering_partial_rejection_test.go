// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

// logRecords returns the structured log records of the fixture with msg.
func (f *fixture) logRecords(t *testing.T, msg string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(f.logText(), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q is not JSON: %v", line, err)
		}
		if rec["msg"] == msg {
			out = append(out, rec)
		}
	}
	return out
}

// reportsByResult reads the reports_total counter for every result label.
func reportsByResult(t *testing.T, reg *testMeter) map[string]int64 {
	t.Helper()
	got := map[string]int64{}
	for _, result := range []string{"charged", "duplicate", "unattributed", "unavailable"} {
		got[result] = reg.counter(t, "ownsand_billing_usage_reports", attribute.String("result", result))
	}
	return got
}

// TestReportCountsTheAcknowledgedPrefixOfARejectedRequest covers the rows that
// accounts-api committed before a rejected report. Each row that the pass
// acknowledges is counted and logged once with the unavailable result,
// because a rejection carries no per-row Accounts result, and the rejection
// still records its failure telemetry for the rejected row only.
func TestReportCountsTheAcknowledgedPrefixOfARejectedRequest(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(30*time.Minute))
	accounts, client := newFakeAccounts(t)
	reg := newTestMeter(t)
	f.seedOutbox(t, org1, classA, t0, 4)
	meter := accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC
	window := func(i int) time.Time { return t0.Add(time.Duration(i) * 5 * time.Minute) }
	accounts.setBelowMinimum(org1, meter, window(2), true)

	m := f.metering(client, func(o *billing.Options) { o.Metrics = reg })
	if err := m.Report(context.Background()); err != nil {
		t.Fatalf("report with a rejected row: %v", err)
	}
	acknowledged := 0
	for i := range 4 {
		if s, _ := f.outbox(t, org1, classA, window(i)); s.reported {
			acknowledged++
		}
	}
	if acknowledged != 3 {
		t.Fatalf("committed acknowledgements = %d, want 3", acknowledged)
	}
	got := reportsByResult(t, reg)
	if want := map[string]int64{"charged": 1, "duplicate": 0, "unattributed": 0, "unavailable": 2}; !equalCounts(got, want) {
		t.Fatalf("reports_total by result = %v, want %v", got, want)
	}
	var sum int64
	for _, n := range got {
		sum += n
	}
	if sum != int64(acknowledged) {
		t.Fatalf("reports_total sum = %d, want the %d committed acknowledgements", sum, acknowledged)
	}

	reported := f.logRecords(t, "billing_usage_reported")
	if len(reported) != 3 {
		t.Fatalf("billing_usage_reported records = %d, want 3", len(reported))
	}
	byWindow := map[string]map[string]any{}
	for _, rec := range reported {
		byWindow[rec["window_start"].(string)] = rec
	}
	for i, wantResult := range []string{"unavailable", "unavailable", "", "charged"} {
		rec, ok := byWindow[window(i).Format(time.RFC3339Nano)]
		if wantResult == "" {
			if ok {
				t.Errorf("rejected row 2 has a billing_usage_reported record: %v", rec)
			}
			continue
		}
		if !ok || rec["result"] != wantResult || rec["attempt"] != float64(1) {
			t.Errorf("row %d record = %v (found %t), want result %q and attempt 1", i, rec, ok, wantResult)
			continue
		}
		if wantResult == "unavailable" && rec["billing_account_id"] != "" {
			t.Errorf("row %d record has billing_account_id %v without an Accounts result", i, rec["billing_account_id"])
		}
	}

	rejected := f.logRecords(t, "billing_usage_report_rejected")
	if len(rejected) != 1 || rejected[0]["report_index"] != float64(2) || rejected[0]["acknowledged_before"] != float64(2) {
		t.Fatalf("billing_usage_report_rejected records = %v, want one with report_index 2 and acknowledged_before 2", rejected)
	}
	if failed := f.logRecords(t, "billing_usage_report_failed"); len(failed) != 1 {
		t.Errorf("billing_usage_report_failed records = %d, want 1 (the rejected row)", len(failed))
	}
	if n := reg.counter(t, "ownsand_billing_usage_report_failures", attribute.String("code", "failed_precondition")); n != 1 {
		t.Errorf("report_failures_total{code=failed_precondition} = %d, want 1", n)
	}
}

// TestReportCountsOnlyThePrefixRowsThatThePassAcknowledged covers a rejection
// response that arrives after another lease holder acknowledged one prefix
// row: the delayed pass counts and logs only the row that its own update
// acknowledged.
func TestReportCountsOnlyThePrefixRowsThatThePassAcknowledged(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(30*time.Minute))
	accounts, client := newFakeAccounts(t)
	reg := newTestMeter(t)
	f.seedOutbox(t, org1, classA, t0, 3)
	meter := accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC
	window := func(i int) time.Time { return t0.Add(time.Duration(i) * 5 * time.Minute) }
	accounts.setBelowMinimum(org1, meter, window(2), true)
	var once sync.Once
	accounts.beforeRequest = func() {
		once.Do(func() {
			// Another holder acknowledges row 0 while this RPC is in flight.
			if _, err := f.db.Pool.Exec(context.Background(), `UPDATE usage_outbox SET report_time = $1, attempts = attempts + 1
				WHERE organization_id = $2 AND meter = $3 AND window_start = $4`, f.clock.Now(), org1, int16(classA), window(0)); err != nil {
				t.Errorf("simulate the other holder: %v", err)
			}
		})
	}

	m := f.metering(client, func(o *billing.Options) { o.Metrics = reg })
	if err := m.Report(context.Background()); err != nil {
		t.Fatalf("report: %v", err)
	}
	if got, want := reportsByResult(t, reg), map[string]int64{"charged": 0, "duplicate": 0, "unattributed": 0, "unavailable": 1}; !equalCounts(got, want) {
		t.Fatalf("reports_total by result = %v, want %v", got, want)
	}
	reported := f.logRecords(t, "billing_usage_reported")
	if len(reported) != 1 || reported[0]["window_start"] != window(1).Format(time.RFC3339Nano) || reported[0]["result"] != "unavailable" {
		t.Fatalf("billing_usage_reported records = %v, want only row 1 as unavailable", reported)
	}
	rejected := f.logRecords(t, "billing_usage_report_rejected")
	if len(rejected) != 1 || rejected[0]["report_index"] != float64(2) || rejected[0]["acknowledged_before"] != float64(1) {
		t.Fatalf("billing_usage_report_rejected records = %v, want acknowledged_before 1 for the one row that this pass updated", rejected)
	}
}

// TestReportCountsNoAcknowledgementWhenTheFirstReportIsRejected covers a
// rejection at index 0: the rejected request acknowledges nothing, and the
// ordinary request for the remaining rows still reports its Accounts result.
func TestReportCountsNoAcknowledgementWhenTheFirstReportIsRejected(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(30*time.Minute))
	accounts, client := newFakeAccounts(t)
	reg := newTestMeter(t)
	f.seedOutbox(t, org1, classA, t0, 2)
	meter := accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC
	accounts.setBelowMinimum(org1, meter, t0, true)

	m := f.metering(client, func(o *billing.Options) { o.Metrics = reg })
	if err := m.Report(context.Background()); err != nil {
		t.Fatalf("report: %v", err)
	}
	if got, want := reportsByResult(t, reg), map[string]int64{"charged": 1, "duplicate": 0, "unattributed": 0, "unavailable": 0}; !equalCounts(got, want) {
		t.Fatalf("reports_total by result = %v, want %v", got, want)
	}
	reported := f.logRecords(t, "billing_usage_reported")
	if len(reported) != 1 || reported[0]["result"] != "charged" || reported[0]["billing_account_id"] == "" {
		t.Fatalf("billing_usage_reported records = %v, want only the resent row with its Accounts result", reported)
	}
	rejected := f.logRecords(t, "billing_usage_report_rejected")
	if len(rejected) != 1 || rejected[0]["report_index"] != float64(0) || rejected[0]["acknowledged_before"] != float64(0) {
		t.Fatalf("billing_usage_report_rejected records = %v, want report_index 0 and acknowledged_before 0", rejected)
	}
}

func equalCounts(got, want map[string]int64) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

// TestReportCountsARejectedRequestWhenThePrefixAcknowledgementFails covers a
// rejection after accepted rows when the update that acknowledges those rows
// fails: the pass ends with the update error, no prefix row is acknowledged,
// and the rejected request is still counted once with its Connect code.
func TestReportCountsARejectedRequestWhenThePrefixAcknowledgementFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(30*time.Minute))
	accounts, client := newFakeAccounts(t)
	reg := newTestMeter(t)
	f.seedOutbox(t, org1, classA, t0, 3)
	meter := accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC
	window := func(i int) time.Time { return t0.Add(time.Duration(i) * 5 * time.Minute) }
	accounts.setBelowMinimum(org1, meter, window(1), true)
	ctx := context.Background()

	// The constraint rejects acknowledgements and allows the retry update.
	if _, err := f.db.Pool.Exec(ctx, `ALTER TABLE usage_outbox ADD CONSTRAINT test_acknowledgement_fault
		CHECK (report_time IS NULL) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	m := f.metering(client, func(o *billing.Options) { o.Metrics = reg })
	var pgErr *pgconn.PgError
	if err := m.Report(ctx); !errors.As(err, &pgErr) || pgErr.ConstraintName != "test_acknowledgement_fault" {
		t.Fatalf("report error = %v, want the acknowledgement constraint error", err)
	}
	for i := range 3 {
		if s, ok := f.outbox(t, org1, classA, window(i)); !ok || s.reported {
			t.Fatalf("row %d is acknowledged or missing after the failed acknowledgement: %+v", i, s)
		}
	}
	if n := reg.counter(t, "ownsand_billing_usage_report_failures", attribute.String("code", "failed_precondition")); n != 1 {
		t.Errorf("report_failures_total{code=failed_precondition} = %d, want 1", n)
	}
	if got, want := reportsByResult(t, reg), map[string]int64{"charged": 0, "duplicate": 0, "unattributed": 0, "unavailable": 0}; !equalCounts(got, want) {
		t.Errorf("reports_total by result = %v, want %v", got, want)
	}
}
