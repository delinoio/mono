// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/tracelog"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/janitor"
)

const (
	org1   = "0190f3a4-0000-7000-8000-000000000001"
	org2   = "0190f3a4-0000-7000-8000-000000000002"
	gib    = int64(1) << 30
	relay  = ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS
	r2     = ownsandv1.BillingMeter_BILLING_METER_R2_STORAGE
	classA = ownsandv1.BillingMeter_BILLING_METER_CLASS_A_RPC
	classB = ownsandv1.BillingMeter_BILLING_METER_CLASS_B_RPC
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}
func (c *clock) Advance(d time.Duration) { c.Set(c.Now().Add(d)) }

type reportKey struct {
	org    string
	meter  accountsv1.Meter
	window time.Time
}

// fakeAccounts is a fake accounts-api UsageService. It fails while failing
// is set, answers a repeated key as a duplicate, and fails the test when a
// key comes back with another quantity or amount.
type fakeAccounts struct {
	accountsv1connect.UnimplementedUsageServiceHandler
	t *testing.T

	mu           sync.Mutex
	failing      error
	requests     int
	reports      map[reportKey]*accountsv1.UsageReport
	order        []reportKey
	unattributed map[string]bool
	statuses     []*accountsv1.OrganizationBillingStatus
	badResults   bool
	// mutateResult, when set, edits every result before the fake returns it.
	// A test uses it to return a malformed echo.
	mutateResult func(*accountsv1.UsageReportResult)
	// belowMinimum holds the keys that the fake rejects like accounts-api
	// does for a balance at its lower bound. Reports before such a report in
	// the request stay stored, like in accounts-api.
	belowMinimum map[reportKey]bool
	// rejectionReason, when set, replaces the reason of the rejection detail
	// that the fake attaches for a belowMinimum key. A test uses it to send a
	// reason that the reporter does not support.
	rejectionReason *accountsv1.UsageReportRejectionReason
	// beforeRequest, when set before the first request, runs at the start of
	// every ReportUsage call, before the fake takes its lock and counts the
	// request. A test uses it to hold an RPC in flight.
	beforeRequest func()
}

func (f *fakeAccounts) ReportUsage(_ context.Context, req *connect.Request[accountsv1.ReportUsageRequest]) (*connect.Response[accountsv1.ReportUsageResponse], error) {
	if f.beforeRequest != nil {
		f.beforeRequest()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	if f.failing != nil {
		return nil, f.failing
	}
	if req.Header().Get("Authorization") != "Bearer test-token" {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("missing token"))
	}
	n := len(req.Msg.GetReports())
	if n < 1 || n > billing.MaxReportBatch {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("%d reports", n))
	}
	// accounts-api rejects the whole request when one report has no meter.
	for _, r := range req.Msg.GetReports() {
		if r.GetMeter() == accountsv1.Meter_METER_UNSPECIFIED {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("meter is required"))
		}
	}
	resp := &accountsv1.ReportUsageResponse{Statuses: f.statuses}
	for i, r := range req.Msg.GetReports() {
		ws := r.GetWindowStart().AsTime()
		if r.GetService() != accountsv1.ServiceId_SERVICE_ID_OWNSAND || ws.Unix()%300 != 0 || ws.Nanosecond() != 0 || r.GetQuantity() <= 0 || r.GetAmountUsdMicros() < 0 {
			f.t.Errorf("invalid report %v", r)
		}
		k := reportKey{r.GetOrganizationId(), r.GetMeter(), ws}
		if _, stored := f.reports[k]; !stored && f.belowMinimum[k] {
			rejected := connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("reports[%d]: the balance would fall below the minimum", i))
			reason := accountsv1.UsageReportRejectionReason_USAGE_REPORT_REJECTION_REASON_BALANCE_BELOW_MINIMUM
			if f.rejectionReason != nil {
				reason = *f.rejectionReason
			}
			if detail, derr := connect.NewErrorDetail(&accountsv1.UsageReportRejection{
				Reason:      reason,
				ReportIndex: int32(i),
			}); derr == nil {
				rejected.AddDetail(detail)
			}
			return nil, rejected
		}
		res := &accountsv1.UsageReportResult{Service: r.GetService(), OrganizationId: r.GetOrganizationId(), Meter: r.GetMeter(), WindowStart: r.GetWindowStart()}
		if prev, ok := f.reports[k]; ok {
			if prev.GetQuantity() != r.GetQuantity() || prev.GetAmountUsdMicros() != r.GetAmountUsdMicros() {
				f.t.Errorf("window %v reported again with another amount: %v then %v", k, prev, r)
			}
			res.Duplicate = true
		} else {
			f.reports[k] = r
			f.order = append(f.order, k)
		}
		if f.unattributed[r.GetOrganizationId()] {
			res.Unattributed = true
		} else {
			res.BillingAccountId = "0190f3a4-0000-7000-8000-0000000000ba"
		}
		if f.badResults {
			res.OrganizationId = "other"
		}
		if f.mutateResult != nil {
			f.mutateResult(res)
		}
		resp.Results = append(resp.Results, res)
	}
	return connect.NewResponse(resp), nil
}

func (f *fakeAccounts) report(org string, meter accountsv1.Meter, window time.Time) *accountsv1.UsageReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reports[reportKey{org, meter, window}]
}

func (f *fakeAccounts) count() (requests, reports int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests, len(f.reports)
}

// setBelowMinimum makes the fake reject (or accept again) a report key
// because the balance would fall below its minimum.
func (f *fakeAccounts) setBelowMinimum(org string, meter accountsv1.Meter, window time.Time, rejected bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.belowMinimum == nil {
		f.belowMinimum = map[reportKey]bool{}
	}
	f.belowMinimum[reportKey{org, meter, window}] = rejected
}

func (f *fakeAccounts) setFailing(err error) {
	f.mu.Lock()
	f.failing = err
	f.mu.Unlock()
}

type tokenHeader struct{}

func (tokenHeader) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		req.Header().Set("Authorization", "Bearer test-token")
		return next(ctx, req)
	}
}
func (tokenHeader) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}
func (tokenHeader) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

func newFakeAccounts(t *testing.T) (*fakeAccounts, accountsv1connect.UsageServiceClient) {
	f := &fakeAccounts{t: t, reports: map[reportKey]*accountsv1.UsageReport{}, unattributed: map[string]bool{}}
	mux := http.NewServeMux()
	mux.Handle(accountsv1connect.NewUsageServiceHandler(f))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, accountsv1connect.NewUsageServiceClient(srv.Client(), srv.URL, connect.WithInterceptors(tokenHeader{}))
}

type statusRecorder struct {
	mu   sync.Mutex
	seen []*accountsv1.OrganizationBillingStatus
}

func (s *statusRecorder) ApplyReportStatuses(_ context.Context, st []*accountsv1.OrganizationBillingStatus) {
	s.mu.Lock()
	s.seen = append(s.seen, st...)
	s.mu.Unlock()
}

type fixture struct {
	db     *db.DB
	clock  *clock
	logs   *strings.Builder
	logMu  *sync.Mutex
	logger *slog.Logger
}

type lockedWriter struct {
	mu *sync.Mutex
	b  *strings.Builder
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func newFixture(t *testing.T, start time.Time) *fixture {
	t.Helper()
	return newFixtureWithDB(dbtest.New(t), start)
}

func newFixtureWithDB(d *db.DB, start time.Time) *fixture {
	f := &fixture{db: d, clock: &clock{now: start}, logs: &strings.Builder{}, logMu: &sync.Mutex{}}
	f.logger = slog.New(slog.NewJSONHandler(lockedWriter{f.logMu, f.logs}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return f
}

func (f *fixture) logText() string { f.logMu.Lock(); defer f.logMu.Unlock(); return f.logs.String() }

func (f *fixture) metering(client accountsv1connect.UsageServiceClient, opts ...func(*billing.Options)) *billing.Metering {
	o := billing.Options{DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: client}
	for _, fn := range opts {
		fn(&o)
	}
	return billing.New(o)
}

func (f *fixture) counter(t *testing.T, org string, meter ownsandv1.BillingMeter, window time.Time) int64 {
	t.Helper()
	return f.counterContext(context.Background(), t, org, meter, window)
}

// counterContext is counter with a caller-supplied context and testing.TB. A
// stalled or canceled read fails the test with a message that names the
// organization, meter and window of the query. The proxied fixture passes its
// deadline context here, so a stalled read cannot outlive the fixture budget.
func (f *fixture) counterContext(ctx context.Context, t testing.TB, org string, meter ownsandv1.BillingMeter, window time.Time) int64 {
	t.Helper()
	var q int64
	err := f.db.Pool.QueryRow(ctx, "SELECT COALESCE(sum(quantity), 0) FROM usage_counters WHERE organization_id = $1 AND meter = $2 AND window_start = $3",
		org, int16(meter), window).Scan(&q)
	if err != nil {
		t.Fatalf("read usage_counters sum for organization %s, meter %v, window %s failed: %v", org, meter, window.Format(time.RFC3339), err)
		return 0
	}
	return q
}

type outboxState struct {
	quantity, amount int64
	attempts         int
	next             time.Time
	reported         bool
}

// outbox reads one usage_outbox row. It reports found=false only when the row
// does not exist. Any other lookup error fails the test, so a broken query,
// canceled context or lost connection cannot pass as "no outbox row".
func (f *fixture) outbox(t *testing.T, org string, meter ownsandv1.BillingMeter, window time.Time) (outboxState, bool) {
	t.Helper()
	return f.outboxContext(context.Background(), t, org, meter, window)
}

// outboxContext is outbox with a caller-supplied context and testing.TB, so a
// helper-level test can inject a query error and record the failure.
func (f *fixture) outboxContext(ctx context.Context, t testing.TB, org string, meter ownsandv1.BillingMeter, window time.Time) (outboxState, bool) {
	t.Helper()
	var s outboxState
	var reported *time.Time
	err := f.db.Pool.QueryRow(ctx, `SELECT quantity, amount_usd_micros, attempts, next_attempt_time, report_time FROM usage_outbox
		WHERE organization_id = $1 AND meter = $2 AND window_start = $3`, org, int16(meter), window).Scan(&s.quantity, &s.amount, &s.attempts, &s.next, &reported)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, false
	}
	if err != nil {
		t.Fatalf("read usage_outbox row for organization %s, meter %v, window %s failed: %v", org, meter, window.Format(time.RFC3339), err)
		return s, false
	}
	s.reported = reported != nil
	return s, true
}

var t0 = time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)

func TestFlushSealAndReport(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Minute))
	accounts, client := newFakeAccounts(t)
	accounts.statuses = []*accountsv1.OrganizationBillingStatus{{Service: accountsv1.ServiceId_SERVICE_ID_OWNSAND, OrganizationId: org1, Status: accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, Sequence: 7}}
	accounts.unattributed[org2] = true
	sink := &statusRecorder{}
	reg := newTestMeter(t)
	m := f.metering(client, func(o *billing.Options) { o.Statuses = sink; o.Metrics = reg })
	ctx := context.Background()

	m.Add(org1, classA, t0.Add(time.Minute), 2)
	m.Add(org1, classA, t0.Add(4*time.Minute+59*time.Second), 1)
	m.Add(org1, classB, t0.Add(2*time.Minute), 101)
	m.Add(org2, relay, t0.Add(3*time.Minute), gib+1)
	m.Add(org1, classA, t0.Add(5*time.Minute), 1) // next window
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if m.Pending() != 0 || f.counter(t, org1, classA, t0) != 3 || f.counter(t, org1, classB, t0) != 101 || f.counter(t, org2, relay, t0) != gib+1 ||
		f.counter(t, org1, classA, t0.Add(5*time.Minute)) != 1 {
		t.Fatal("counters were not written")
	}
	// A second instance adds to the same rows.
	other := f.metering(nil)
	other.Add(org1, classA, t0.Add(30*time.Second), 4)
	if err := other.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.counter(t, org1, classA, t0); got != 7 {
		t.Fatalf("shared counter = %d", got)
	}

	// Nothing is sealed until one minute after the window end.
	f.clock.Set(t0.Add(5*time.Minute + 59*time.Second))
	if n, err := m.Seal(ctx); err != nil || n != 0 {
		t.Fatalf("early seal: %d %v", n, err)
	}
	f.clock.Set(t0.Add(6 * time.Minute))
	if n, err := m.Seal(ctx); err != nil || n != 3 {
		t.Fatalf("seal: %d %v", n, err)
	}
	if n, err := m.Seal(ctx); err != nil || n != 0 {
		t.Fatalf("second seal: %d %v", n, err)
	}
	// Amounts: ceil(7 × 4.5) = 32, ceil(101 × 0.36) = 37, ceil((2^30 + 1) × 90,000 / 2^30) = 90,001.
	for _, c := range []struct {
		org    string
		meter  ownsandv1.BillingMeter
		q, amt int64
	}{{org1, classA, 7, 32}, {org1, classB, 101, 37}, {org2, relay, gib + 1, 90_001}} {
		s, ok := f.outbox(t, c.org, c.meter, t0)
		if !ok || s.quantity != c.q || s.amount != c.amt || s.reported || s.attempts != 0 {
			t.Fatalf("outbox %s %v = %+v %v", c.org, c.meter, s, ok)
		}
	}
	if f.counter(t, org1, classA, t0) != 0 || f.counter(t, org1, classA, t0.Add(5*time.Minute)) != 1 {
		t.Fatal("the seal did not move exactly the ended window")
	}
	// A count of the sealed window that arrives late moves to the oldest open
	// window; the sealed row keeps its amount.
	m.Add(org1, classA, t0.Add(4*time.Minute), 2)
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.counter(t, org1, classA, t0.Add(5*time.Minute)); got != 3 {
		t.Fatalf("late count: open window = %d", got)
	}
	if s, _ := f.outbox(t, org1, classA, t0); s.quantity != 7 {
		t.Fatalf("sealed row changed: %+v", s)
	}
	if !strings.Contains(f.logText(), `"msg":"billing_usage_late_count_moved"`) {
		t.Fatal("missing late count log")
	}
	if err := m.RefreshMetrics(ctx); err != nil {
		t.Fatal(err)
	}
	if got := gauge(t, reg, "ownsand_billing_usage_outbox_depth"); got != 3 {
		t.Fatalf("outbox depth = %v", got)
	}
	if got := gauge(t, reg, "ownsand_billing_usage_report_lag"); got != 60 {
		t.Fatalf("report lag = %v", got)
	}

	if err := m.Report(ctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		org    string
		meter  accountsv1.Meter
		q, amt int64
	}{{org1, accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC, 7, 32}, {org1, accountsv1.Meter_METER_OWNSAND_CLASS_B_RPC, 101, 37}, {org2, accountsv1.Meter_METER_OWNSAND_RELAY_EGRESS, gib + 1, 90_001}} {
		r := accounts.report(c.org, c.meter, t0)
		if r == nil || r.GetQuantity() != c.q || r.GetAmountUsdMicros() != c.amt {
			t.Fatalf("report %s %v = %v", c.org, c.meter, r)
		}
	}
	for _, meter := range []ownsandv1.BillingMeter{classA, classB} {
		if s, _ := f.outbox(t, org1, meter, t0); !s.reported || s.attempts != 1 {
			t.Fatalf("outbox row not marked reported: %+v", s)
		}
	}
	// The unattributed report of org2 counts as accepted.
	if s, _ := f.outbox(t, org2, relay, t0); !s.reported {
		t.Fatalf("unattributed row not marked reported: %+v", s)
	}
	if len(sink.seen) != 1 || sink.seen[0].GetSequence() != 7 {
		t.Fatalf("statuses = %v", sink.seen)
	}
	if got := gauge(t, reg, "ownsand_billing_usage_outbox_depth"); got != 0 {
		t.Fatalf("outbox depth after report = %v", got)
	}
	logs := f.logText()
	for _, want := range []string{`"msg":"billing_usage_reported"`, `"organization_id":"` + org1 + `"`, `"meter":"ownsand.class_a_rpc"`, `"window_start":"2026-11-21T10:00:00Z"`, `"result":"unattributed"`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs miss %s", want)
		}
	}
	// A report pass with nothing due sends nothing.
	before, _ := accounts.count()
	if err := m.Report(ctx); err != nil {
		t.Fatal(err)
	}
	if after, _ := accounts.count(); after != before {
		t.Fatal("a pass without due rows sent a request")
	}
}

func gauge(t *testing.T, reg *testMeter, name string) float64 {
	t.Helper()
	v, ok := reg.gauge(t, name)
	if !ok {
		t.Fatalf("metric %s not recorded", name)
	}
	return v
}

// TestReportSurvivesOutageAndRestart covers the outbox across an accounts-api
// outage with exponential back-off and across a process restart: no window
// is lost and none is reported with another amount.
func TestReportSurvivesOutageAndRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(2*time.Minute))
	accounts, client := newFakeAccounts(t)
	ctx := context.Background()
	m := f.metering(client)
	m.Add(org1, classB, t0.Add(time.Minute), 1000)
	// A graceful shutdown of the first process writes its counts.
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { m.Run(runCtx); close(done) }()
	stop()
	<-done
	if got := f.counter(t, org1, classB, t0); got != 1000 {
		t.Fatalf("counts after the shutdown flush = %d", got)
	}

	// The second process seals the window while accounts-api is down.
	accounts.setFailing(connect.NewError(connect.CodeUnavailable, errors.New("accounts-api is down")))
	m2 := f.metering(client)
	f.clock.Set(t0.Add(6 * time.Minute))
	if n, err := m2.Seal(ctx); err != nil || n != 1 {
		t.Fatalf("seal: %d %v", n, err)
	}
	wantNext := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}
	for i, d := range wantNext {
		if err := m2.Report(ctx); connect.CodeOf(err) != connect.CodeUnavailable {
			t.Fatalf("report %d during the outage: %v", i, err)
		}
		s, _ := f.outbox(t, org1, classB, t0)
		if s.reported || s.attempts != i+1 || !s.next.Equal(f.clock.Now().Add(d)) {
			t.Fatalf("after failure %d: %+v (now %s)", i+1, s, f.clock.Now())
		}
		// Not due yet: nothing is sent.
		requests, _ := accounts.count()
		if err := m2.Report(ctx); err != nil {
			t.Fatal(err)
		}
		if again, _ := accounts.count(); again != requests {
			t.Fatal("a row was retried before its back-off ended")
		}
		f.clock.Advance(d)
	}
	if !strings.Contains(f.logText(), `"msg":"billing_usage_report_failed"`) {
		t.Fatal("missing report failure log")
	}

	// A third process reports after accounts-api recovered.
	accounts.setFailing(nil)
	m3 := f.metering(client)
	if err := m3.Report(ctx); err != nil {
		t.Fatal(err)
	}
	r := accounts.report(org1, accountsv1.Meter_METER_OWNSAND_CLASS_B_RPC, t0)
	if r == nil || r.GetQuantity() != 1000 || r.GetAmountUsdMicros() != 360 {
		t.Fatalf("report = %v", r)
	}
	if s, _ := f.outbox(t, org1, classB, t0); !s.reported || s.attempts != 5 {
		t.Fatalf("after recovery: %+v", s)
	}
	// A retry of an accepted window (for example after a lost response) is a
	// duplicate with the same amount, which counts as accepted.
	if _, err := f.db.Pool.Exec(ctx, "UPDATE usage_outbox SET report_time = NULL"); err != nil {
		t.Fatal(err)
	}
	if err := m3.Report(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.outbox(t, org1, classB, t0); !s.reported {
		t.Fatalf("duplicate not accepted: %+v", s)
	}
}

// TestReportDefersOnlyTheRowBelowTheMinimumBalance covers a ReportUsage
// request that accounts-api rejects at one index because the balance would
// fall below its minimum: the rows before it are acknowledged, only the
// rejected row is deferred with its original values, the rows after it are
// sent again without it, the row survives a restart and the retention
// cleanup, and it is acknowledged once accounts-api accepts it.
func TestReportDefersOnlyTheRowBelowTheMinimumBalance(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(30*time.Minute))
	accounts, client := newFakeAccounts(t)
	ctx := context.Background()
	f.seedOutbox(t, org1, classA, t0, 4)
	meter := accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC
	window := func(i int) time.Time { return t0.Add(time.Duration(i) * 5 * time.Minute) }
	accounts.setBelowMinimum(org1, meter, window(2), true)

	m := f.metering(client)
	if err := m.Report(ctx); err != nil {
		t.Fatalf("report with a rejected row: %v", err)
	}
	for i, wantReported := range []bool{true, true, false, true} {
		s, ok := f.outbox(t, org1, classA, window(i))
		if !ok || s.reported != wantReported || s.quantity != 1 || s.amount != 1 {
			t.Fatalf("row %d after the rejection: %+v (found %t), want reported %t with its original values", i, s, ok, wantReported)
		}
		if got := accounts.report(org1, meter, window(i)) != nil; got != (i != 2) {
			t.Fatalf("accounts-api stored row %d = %t", i, got)
		}
		if i == 2 && (s.attempts != 1 || !s.next.After(f.clock.Now())) {
			t.Fatalf("rejected row is not deferred: %+v", s)
		}
		if i != 2 && s.attempts != 1 {
			t.Fatalf("row %d attempts = %d, want 1", i, s.attempts)
		}
	}
	// The reporter sent the rows after the rejected one in a second request.
	if requests, _ := accounts.count(); requests != 2 {
		t.Fatalf("requests = %d, want 2", requests)
	}
	if !strings.Contains(f.logText(), `"msg":"billing_usage_report_rejected"`) {
		t.Error("missing rejected report log")
	}

	// A restart and the retention cleanup keep the unreported row; the
	// deferred row is not sent before its back-off ends.
	janitor.RunOnce(ctx, f.db, f.logger, f.clock.Now().Add(100*24*time.Hour), nil)
	if s, ok := f.outbox(t, org1, classA, window(2)); !ok || s.reported || s.quantity != 1 || s.amount != 1 {
		t.Fatalf("rejected row after the cleanup: %+v (found %t)", s, ok)
	}
	m2 := f.metering(client)
	if err := m2.Report(ctx); err != nil {
		t.Fatal(err)
	}
	if requests, _ := accounts.count(); requests != 2 {
		t.Fatalf("requests = %d after the restart, want 2 (not due yet)", requests)
	}

	// Another rejection after the back-off doubles the delay; accounts-api
	// accepts the row once credit restored headroom.
	f.clock.Advance(time.Second)
	if err := m2.Report(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.outbox(t, org1, classA, window(2)); s.reported || s.attempts != 2 {
		t.Fatalf("rejected row after the second rejection: %+v", s)
	}
	accounts.setBelowMinimum(org1, meter, window(2), false)
	f.clock.Advance(time.Hour)
	if err := m2.Report(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.outbox(t, org1, classA, window(2)); !s.reported || s.attempts != 3 || s.quantity != 1 || s.amount != 1 {
		t.Fatalf("rejected row after accounts-api accepted it: %+v", s)
	}
	if r := accounts.report(org1, meter, window(2)); r == nil || r.GetQuantity() != 1 || r.GetAmountUsdMicros() != 1 {
		t.Fatalf("accounts-api report = %v", r)
	}
}

// TestReportEndsThePassWhenTheRejectedRowCannotBeDeferred covers a retry
// update that fails while reads and acknowledgements still work. The rejected
// row stays due, so the pass must end instead of selecting it again.
func TestReportEndsThePassWhenTheRejectedRowCannotBeDeferred(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(48*time.Hour))
	accounts, client := newFakeAccounts(t)
	ctx := context.Background()
	f.seedOutbox(t, org1, classA, t0, billing.MaxReportBatch)
	meter := accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC
	window := func(i int) time.Time { return t0.Add(time.Duration(i) * 5 * time.Minute) }
	accounts.setBelowMinimum(org1, meter, window(2), true)
	// Only the retry update changes next_attempt_time, before it commits.
	if _, err := f.db.Pool.Exec(ctx, `CREATE FUNCTION fail_retry_update() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'injected retry update failure'; END $$;
		CREATE TRIGGER fail_retry_update BEFORE UPDATE ON usage_outbox FOR EACH ROW
		WHEN (NEW.next_attempt_time IS DISTINCT FROM OLD.next_attempt_time)
		EXECUTE FUNCTION fail_retry_update()`); err != nil {
		t.Fatal(err)
	}

	m := f.metering(client)
	err := m.Report(ctx)
	if err == nil || !strings.Contains(err.Error(), "injected retry update failure") {
		t.Fatalf("report = %v, want the retry update error", err)
	}
	if requests, _ := accounts.count(); requests != 1 {
		t.Fatalf("requests = %d, want 1", requests)
	}
	for i, wantReported := range []bool{true, true, false, false} {
		s, ok := f.outbox(t, org1, classA, window(i))
		if !ok || s.reported != wantReported {
			t.Fatalf("row %d after the failed retry update: %+v (found %t), want reported %t", i, s, ok, wantReported)
		}
		if !wantReported && (s.attempts != 0 || s.next.After(f.clock.Now())) {
			t.Fatalf("row %d is not due for a later pass: %+v", i, s)
		}
	}

	// Once the store accepts the update, a later pass defers only the rejected
	// row and reports the suffix.
	if _, err := f.db.Pool.Exec(ctx, "DROP TRIGGER fail_retry_update ON usage_outbox"); err != nil {
		t.Fatal(err)
	}
	if err := m.Report(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.outbox(t, org1, classA, window(2)); s.reported || s.attempts != 1 || !s.next.After(f.clock.Now()) {
		t.Fatalf("rejected row is not deferred: %+v", s)
	}
	if depth, _, err := m.OutboxStats(ctx); err != nil || depth != 1 {
		t.Fatalf("depth = %d %v, want only the rejected row", depth, err)
	}
}

// TestReportRetriesTheWholeBatchForAnUnsupportedRejectionReason covers a
// failed_precondition rejection whose reason is not BALANCE_BELOW_MINIMUM.
// The contract names the committed rows only for that reason, so the reporter
// keeps every row of the batch eligible for retry, acknowledges nothing and
// returns the original error.
func TestReportRetriesTheWholeBatchForAnUnsupportedRejectionReason(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		reason accountsv1.UsageReportRejectionReason
	}{
		{"unspecified", accountsv1.UsageReportRejectionReason_USAGE_REPORT_REJECTION_REASON_UNSPECIFIED},
		{"unrecognized", accountsv1.UsageReportRejectionReason(99)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, t0.Add(30*time.Minute))
			accounts, client := newFakeAccounts(t)
			ctx := context.Background()
			f.seedOutbox(t, org1, classA, t0, 2)
			meter := accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC
			window := func(i int) time.Time { return t0.Add(time.Duration(i) * 5 * time.Minute) }
			reason := tc.reason
			accounts.rejectionReason = &reason
			accounts.setBelowMinimum(org1, meter, window(1), true)

			err := f.metering(client).Report(ctx)
			if err == nil || connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "the balance would fall below the minimum") {
				t.Fatalf("report error = %v, want the original failed_precondition error", err)
			}
			for i := range 2 {
				s, ok := f.outbox(t, org1, classA, window(i))
				if !ok || s.reported || s.attempts != 1 || !s.next.After(f.clock.Now()) || s.quantity != 1 || s.amount != 1 {
					t.Fatalf("row %d after the unsupported rejection: %+v (found %t), want unreported with one attempt and a back-off", i, s, ok)
				}
			}
			if requests, _ := accounts.count(); requests != 1 {
				t.Fatalf("requests = %d, want 1 (no resend of a suffix)", requests)
			}
			logs := f.logText()
			if strings.Contains(logs, `"msg":"billing_usage_report_rejected"`) || strings.Contains(logs, `"msg":"billing_usage_reported"`) {
				t.Errorf("an unsupported rejection must not log a deferral or an acknowledgement:\n%s", logs)
			}
			if got := strings.Count(logs, `"msg":"billing_usage_report_failed"`); got != 2 {
				t.Errorf("billing_usage_report_failed logs = %d, want 2", got)
			}
		})
	}
}

func TestBackoffCapsAtFiveMinutes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(10*time.Minute))
	accounts, client := newFakeAccounts(t)
	accounts.setFailing(connect.NewError(connect.CodeInternal, errors.New("boom")))
	m := f.metering(client)
	ctx := context.Background()
	if _, err := f.db.Pool.Exec(ctx, `INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, attempts, next_attempt_time)
		VALUES ($1, $2, $3, 1, 5, $4, 20, $4)`, org1, int16(classA), t0, f.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if err := m.Report(ctx); err == nil {
		t.Fatal("report succeeded")
	}
	if s, _ := f.outbox(t, org1, classA, t0); s.attempts != 21 || !s.next.Equal(f.clock.Now().Add(5*time.Minute)) {
		t.Fatalf("capped back-off: %+v", s)
	}
}

func TestReportBatchesAndRejectsMismatchedResults(t *testing.T) {
	t.Parallel()
	f := newStatusFixture(t, t0.Add(24*time.Hour))
	f.addOrg(t, org2)
	linked := f.link(t, org2, accountA)
	accounts, client := newFakeAccounts(t)
	m := f.metering(client, func(o *billing.Options) { o.Statuses = f.statuses })
	ctx := t.Context()
	f.fake.SetAccountStatus(accountA, accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, f.clock.Now())
	blocked := f.fake.Status(org2)
	accounts.statuses = []*accountsv1.OrganizationBillingStatus{blocked}
	// 501 sealed rows, one per window of one organization.
	if _, err := f.db.Pool.Exec(ctx, `INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time)
		SELECT $1, $2, $3::timestamptz + make_interval(mins => 5 * i), 1, 1, $4, $4 FROM generate_series(0, 500) AS i`, org2, int16(classB), t0.Add(-48*time.Hour), f.clock.Now()); err != nil {
		t.Fatal(err)
	}
	accounts.badResults = true
	if err := m.Report(ctx); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("mismatched results: %v", err)
	}
	if got := f.load(t, org2); got.Phase != billing.PhaseAllowed || got.Sequence != linked.Sequence {
		t.Fatalf("mismatched response changed status: %+v", got)
	}
	accounts.mu.Lock()
	accounts.badResults = false
	accounts.mu.Unlock()
	f.clock.Advance(time.Second)
	if err := m.Report(ctx); err != nil {
		t.Fatal(err)
	}
	requests, reports := accounts.count()
	if requests != 3 || reports != 501 {
		t.Fatalf("requests = %d, reports = %d", requests, reports)
	}
	depth, _, err := m.OutboxStats(ctx)
	if err != nil || depth != 0 {
		t.Fatalf("depth = %d %v", depth, err)
	}
	if got := f.load(t, org2); got.Phase != billing.PhaseBlocked || got.Sequence != blocked.GetSequence() {
		t.Fatalf("accepted response did not apply status: %+v", got)
	}

	// The constraint rejects acknowledgements while allowing retry and status writes.
	if _, err := f.db.Pool.Exec(ctx, `ALTER TABLE usage_outbox ADD CONSTRAINT test_acknowledgement_fault
		CHECK (report_time IS NULL) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Pool.Exec(ctx, `INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time)
		VALUES ($1, $2, $3, 2, 3, $4, $4)`, org2, int16(classB), t0, f.clock.Now()); err != nil {
		t.Fatal(err)
	}
	f.fake.SetAccountStatus(accountA, accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, time.Time{})
	allowed := f.fake.Status(org2)
	accounts.mu.Lock()
	accounts.statuses = []*accountsv1.OrganizationBillingStatus{allowed}
	accounts.mu.Unlock()

	accounts.setFailing(connect.NewError(connect.CodeUnavailable, errors.New("accounts unavailable")))
	if err := m.Report(ctx); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("rejected RPC: %v", err)
	}
	if got := f.load(t, org2); got.Phase != billing.PhaseBlocked || got.Sequence != blocked.GetSequence() {
		t.Fatalf("rejected RPC changed status: %+v", got)
	}
	accounts.setFailing(nil)
	f.clock.Advance(time.Second)

	pending, ok := f.outbox(t, org2, classB, t0)
	if !ok || pending.reported {
		t.Fatalf("expected a pending outbox row: %+v, found=%v", pending, ok)
	}
	logsBefore := f.logText()
	var pgErr *pgconn.PgError
	if err := m.Report(ctx); !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "test_acknowledgement_fault" {
		t.Fatalf("expected original acknowledgement error, got %v", err)
	}
	if got := f.load(t, org2); got.Phase != billing.PhaseAllowed || got.Sequence != allowed.GetSequence() {
		t.Fatalf("acknowledgement failure suppressed accepted status: %+v", got)
	}
	if got, ok := f.outbox(t, org2, classB, t0); !ok || got != pending {
		t.Fatalf("acknowledgement failure changed outbox row: %+v, found=%v, want %+v", got, ok, pending)
	}
	if logs := strings.TrimPrefix(f.logText(), logsBefore); strings.Contains(logs, `"msg":"billing_usage_reported"`) {
		t.Fatalf("logged a successful acknowledgement: %s", logs)
	}

	if _, err := f.db.Pool.Exec(ctx, "ALTER TABLE usage_outbox DROP CONSTRAINT test_acknowledgement_fault"); err != nil {
		t.Fatal(err)
	}
	logsBefore = f.logText()
	if err := m.Report(ctx); err != nil {
		t.Fatal(err)
	}
	if got, ok := f.outbox(t, org2, classB, t0); !ok || !got.reported || got.attempts != pending.attempts+1 {
		t.Fatalf("duplicate retry did not acknowledge the pending row: %+v, found=%v", got, ok)
	}
	if logs := strings.TrimPrefix(f.logText(), logsBefore); !strings.Contains(logs, `"result":"duplicate"`) {
		t.Fatalf("retry did not report the same key as a duplicate: %s", logs)
	}
}

// TestReportRejectsMalformedWindowStartEchoes covers an accounts-api result
// whose echoed window start is missing, out of the valid timestamp range or
// another window: the response fails like a mismatched key, the row stays
// reportable and no status is applied. A valid matching echo still succeeds.
func TestReportRejectsMalformedWindowStartEchoes(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name    string
		window  time.Time
		mutate  func(*accountsv1.UsageReportResult)
		wantErr bool
	}{
		{"missing echo", t0, func(r *accountsv1.UsageReportResult) { r.WindowStart = nil }, true},
		// AsTime reads a missing timestamp as the Unix epoch, which equals
		// this window.
		{"missing echo for the epoch window", time.Unix(0, 0).UTC(), func(r *accountsv1.UsageReportResult) { r.WindowStart = nil }, true},
		{"nanoseconds out of range", t0, func(r *accountsv1.UsageReportResult) {
			// Normalizes to the reported window under AsTime.
			r.WindowStart = &timestamppb.Timestamp{Seconds: r.GetWindowStart().GetSeconds() - 1, Nanos: 1_000_000_000}
		}, true},
		{"negative nanoseconds", t0, func(r *accountsv1.UsageReportResult) {
			r.WindowStart = &timestamppb.Timestamp{Seconds: r.GetWindowStart().GetSeconds() + 1, Nanos: -1}
		}, true},
		{"another window", t0, func(r *accountsv1.UsageReportResult) {
			r.WindowStart = timestamppb.New(r.GetWindowStart().AsTime().Add(5 * time.Minute))
		}, true},
		{"matching echo", t0, func(*accountsv1.UsageReportResult) {}, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			f := newStatusFixture(t, t0.Add(24*time.Hour))
			f.addOrg(t, org2)
			linked := f.link(t, org2, accountA)
			accounts, client := newFakeAccounts(t)
			m := f.metering(client, func(o *billing.Options) { o.Statuses = f.statuses })
			ctx := t.Context()
			f.fake.SetAccountStatus(accountA, accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, f.clock.Now())
			blocked := f.fake.Status(org2)
			accounts.statuses = []*accountsv1.OrganizationBillingStatus{blocked}
			accounts.mutateResult = scenario.mutate
			if _, err := f.db.Pool.Exec(ctx, `INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time)
				VALUES ($1, $2, $3, 2, 3, $4, $4)`, org2, int16(classB), scenario.window, f.clock.Now()); err != nil {
				t.Fatal(err)
			}
			err := m.Report(ctx)
			if !scenario.wantErr {
				if err != nil {
					t.Fatalf("matching echo failed: %v", err)
				}
				if got, ok := f.outbox(t, org2, classB, scenario.window); !ok || !got.reported {
					t.Fatalf("matching echo did not acknowledge the row: %+v, found=%v", got, ok)
				}
				if got := f.load(t, org2); got.Phase != billing.PhaseBlocked || got.Sequence != blocked.GetSequence() {
					t.Fatalf("matching echo did not apply status: %+v", got)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "does not match") {
				t.Fatalf("malformed echo: %v", err)
			}
			got, ok := f.outbox(t, org2, classB, scenario.window)
			if !ok || got.reported || got.attempts != 1 {
				t.Fatalf("malformed echo must keep the row reportable with one failed attempt: %+v, found=%v", got, ok)
			}
			if st := f.load(t, org2); st.Phase != billing.PhaseAllowed || st.Sequence != linked.Sequence {
				t.Fatalf("malformed echo changed status: %+v", st)
			}
		})
	}
}

// TestReportStopsAfterTheLeaseIsLost covers a pass that loses the lease while
// a batch RPC is in flight, whether or not the same instance acquires it again
// before the RPC returns: that RPC finishes and is acknowledged, no later
// batch is sent, and the unsent row stays due and unchanged for the next
// pass. A new acquisition starts a new epoch, so the old pass does not
// continue in it.
func TestReportStopsAfterTheLeaseIsLost(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name string
		// change moves the lease while the first batch RPC is in flight.
		change func(set func(epoch uint64, held bool))
	}{
		{name: "lost", change: func(set func(uint64, bool)) { set(1, false) }},
		{name: "lost and reacquired", change: func(set func(uint64, bool)) { set(1, false); set(2, true) }},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			testReportStopsAfterTheLeaseIsLost(t, scenario.change)
		})
	}
}

func testReportStopsAfterTheLeaseIsLost(t *testing.T, change func(set func(epoch uint64, held bool))) {
	f := newFixture(t, t0.Add(24*time.Hour))
	accounts, client := newFakeAccounts(t)
	ctx := context.Background()
	f.seedOutbox(t, org2, classB, t0.Add(-48*time.Hour), billing.MaxReportBatch+1)
	lastWindow := t0.Add(-48*time.Hour + time.Duration(billing.MaxReportBatch)*5*time.Minute)
	before, ok := f.outbox(t, org2, classB, lastWindow)
	if !ok || before.reported || before.attempts != 0 {
		t.Fatalf("seeded last row: %+v %v", before, ok)
	}

	var ownershipMu sync.Mutex
	epoch, held := uint64(1), true
	setOwnership := func(e uint64, h bool) { ownershipMu.Lock(); epoch, held = e, h; ownershipMu.Unlock() }
	entered := make(chan struct{})
	release := make(chan struct{})
	releaseFirstRequest := sync.OnceFunc(func() { close(release) })
	var calls atomic.Int32
	accounts.beforeRequest = func() {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
	}
	m := f.metering(client, func(o *billing.Options) {
		o.Ownership = func() (uint64, bool) { ownershipMu.Lock(); defer ownershipMu.Unlock(); return epoch, held }
	})

	reportCtx, cancelReport := context.WithCancel(ctx)
	reportDone := make(chan struct{})
	var reportErr error
	// Release the hook before the fake server's cleanup waits for its requests.
	t.Cleanup(func() {
		releaseFirstRequest()
		cancelReport()
		select {
		case <-reportDone:
		case <-time.After(10 * time.Second):
			t.Error("Report did not return during cleanup")
		}
	})
	go func() {
		defer close(reportDone)
		reportErr = m.Report(reportCtx)
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first batch RPC did not start")
	}
	change(setOwnership)
	releaseFirstRequest()
	select {
	case <-reportDone:
		if reportErr != nil {
			t.Fatalf("a pass that lost the lease must end without an error: %v", reportErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Report did not return")
	}

	if requests, reports := accounts.count(); requests != 1 || reports != billing.MaxReportBatch {
		t.Fatalf("requests = %d, reports = %d, want 1 and %d", requests, reports, billing.MaxReportBatch)
	}
	if depth, _, err := m.OutboxStats(ctx); err != nil || depth != 1 {
		t.Fatalf("outbox depth = %d %v, want 1", depth, err)
	}
	after, ok := f.outbox(t, org2, classB, lastWindow)
	if !ok || after != before {
		t.Fatalf("unsent row changed: before %+v, after %+v", before, after)
	}
	if first, ok := f.outbox(t, org2, classB, t0.Add(-48*time.Hour)); !ok || !first.reported {
		t.Fatalf("the acknowledged batch was not marked reported: %+v %v", first, ok)
	}
	if !strings.Contains(f.logText(), "billing_usage_report_lease_lost") {
		t.Fatalf("missing lease-lost log: %s", f.logText())
	}

	// The next pass reports the remaining row.
	next := f.metering(client)
	if err := next.Report(ctx); err != nil {
		t.Fatal(err)
	}
	if requests, reports := accounts.count(); requests != 2 || reports != billing.MaxReportBatch+1 {
		t.Fatalf("after the handover: requests = %d, reports = %d", requests, reports)
	}
	if s, ok := f.outbox(t, org2, classB, lastWindow); !ok || !s.reported {
		t.Fatalf("remaining row not reported: %+v %v", s, ok)
	}
}

func TestReportRecordsFailuresAcrossLeaseHandover(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name        string
		acknowledge bool
	}{
		{name: "overlapping failures"},
		{name: "acknowledgement before late failure", acknowledge: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newFixture(t, t0.Add(time.Hour+1234*time.Nanosecond))
			f.seedOutbox(t, org1, relay, t0, 1)
			initial, ok := f.outbox(t, org1, relay, t0)
			if !ok {
				t.Fatal("missing seeded outbox row")
			}

			var newHolder atomic.Bool
			timing := billing.DefaultTiming()
			timing.Flush = time.Hour
			timing.Tick = time.Hour
			timing.BackoffMin = 1500 * time.Millisecond
			start := func(held func() bool, fail bool) func() {
				fake, client := newFakeAccounts(t)
				if fail {
					fake.setFailing(connect.NewError(connect.CodeUnavailable, errors.New("fixture outage")))
				}
				entered, release := make(chan struct{}), make(chan struct{})
				fake.beforeRequest = func() {
					close(entered)
					select {
					case <-release:
					case <-t.Context().Done():
					}
				}
				m := f.metering(client, func(o *billing.Options) {
					o.Held = held
					o.Timing = &timing
				})
				timer, _ := runWithFakeReportTimer(t, m)
				m.WakeReporter()
				select {
				case <-entered:
				case <-time.After(guardTimeout):
					t.Fatal("report RPC did not start")
				}
				return func() {
					close(release)
					timer.NextReset(t)
				}
			}

			finishOld := start(func() bool { return !newHolder.Load() }, true)
			newHolder.Store(true)
			finishNew := start(newHolder.Load, !scenario.acknowledge)
			firstNext := f.clock.Now().Add(timing.BackoffMin).Truncate(time.Microsecond)
			secondNext := f.clock.Now().Add(2 * timing.BackoffMin).Truncate(time.Microsecond)
			var wantAttempts int
			var wantNext time.Time
			var wantFailureTimes []time.Time
			if scenario.acknowledge {
				finishNew()
				finishOld()
				wantAttempts, wantNext = 1, initial.next
			} else {
				finishOld()
				if first, ok := f.outbox(t, org1, relay, t0); !ok || first.reported || first.attempts != 1 || !first.next.Equal(firstNext) {
					t.Fatalf("first failure stored %+v, want attempt 1 and deadline %s", first, firstNext)
				}
				finishNew()
				wantAttempts, wantNext = 2, secondNext
				wantFailureTimes = []time.Time{firstNext, secondNext}
			}

			row, ok := f.outbox(t, org1, relay, t0)
			if !ok || row.attempts != wantAttempts || row.reported != scenario.acknowledge || !row.next.Equal(wantNext) {
				t.Errorf("final row %+v, want attempts %d, deadline %s, reported %t", row, wantAttempts, wantNext, scenario.acknowledge)
			}
			var failures int
			for line := range strings.SplitSeq(strings.TrimSpace(f.logText()), "\n") {
				var record struct {
					Message string    `json:"msg"`
					Attempt int       `json:"attempt"`
					Next    time.Time `json:"next_attempt_time"`
				}
				if err := json.Unmarshal([]byte(line), &record); err != nil {
					t.Fatal(err)
				}
				if record.Message != "billing_usage_report_failed" {
					continue
				}
				failures++
				if failures > len(wantFailureTimes) || record.Attempt != failures || !record.Next.Equal(wantFailureTimes[failures-1]) {
					t.Errorf("unexpected retry log %s", line)
				}
			}
			if failures != len(wantFailureTimes) {
				t.Errorf("logged %d retry updates, want %d", failures, len(wantFailureTimes))
			}
			t.Logf("stored attempts=%d next_attempt_time=%s reported=%t retry_logs=%d", row.attempts, row.next, row.reported, failures)
		})
	}
}

// TestReportDrainsAllBatchesWhileTheLeaseIsHeld checks that continuous
// ownership still drains every due batch in one pass: 500 rows, then 1.
func TestReportDrainsAllBatchesWhileTheLeaseIsHeld(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(24*time.Hour))
	accounts, client := newFakeAccounts(t)
	ctx := context.Background()
	f.seedOutbox(t, org2, classB, t0.Add(-48*time.Hour), billing.MaxReportBatch+1)
	m := f.metering(client, func(o *billing.Options) { o.Held = func() bool { return true } })
	if err := m.Report(ctx); err != nil {
		t.Fatal(err)
	}
	if requests, reports := accounts.count(); requests != 2 || reports != billing.MaxReportBatch+1 {
		t.Fatalf("requests = %d, reports = %d", requests, reports)
	}
	if depth, _, err := m.OutboxStats(ctx); err != nil || depth != 0 {
		t.Fatalf("depth = %d %v", depth, err)
	}
}

// unknownMeter is a persisted meter value that is not an OwnSand meter, for
// example one that a newer release wrote before a rollback.
const unknownMeter = ownsandv1.BillingMeter(99)

// seedOutbox inserts n unreported rows of one organization and meter, one per
// window from first, due at the fixture time.
func (f *fixture) seedOutbox(t *testing.T, org string, meter ownsandv1.BillingMeter, first time.Time, n int) {
	t.Helper()
	if _, err := f.db.Pool.Exec(context.Background(), `INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time)
		SELECT $1, $2, $3::timestamptz + make_interval(mins => 5 * i), 1, 1, $4, $4 FROM generate_series(0, $5 - 1) AS i`,
		org, int16(meter), first, f.clock.Now(), n); err != nil {
		t.Fatal(err)
	}
}

// TestReportSkipsUnknownMeterRows covers an outbox row whose meter value is
// not an OwnSand meter: it must not fail the supported rows of its batch,
// and it must stay unchanged and unreported.
func TestReportSkipsUnknownMeterRows(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Hour))
	accounts, client := newFakeAccounts(t)
	reg := newTestMeter(t)
	m := f.metering(client, func(o *billing.Options) { o.Metrics = reg })
	ctx := context.Background()
	// The unknown row has the oldest window, so it would sort first in a batch.
	f.seedOutbox(t, org1, unknownMeter, t0.Add(-time.Hour), 1)
	f.seedOutbox(t, org1, relay, t0, 2)
	f.seedOutbox(t, org2, classA, t0, 1)
	before, ok := f.outbox(t, org1, unknownMeter, t0.Add(-time.Hour))
	if !ok {
		t.Fatal("unknown row not seeded")
	}

	for pass := 0; pass < 2; pass++ {
		f.clock.Advance(time.Minute)
		if err := m.Report(ctx); err != nil {
			t.Fatalf("pass %d: report: %v", pass, err)
		}
		if _, reports := accounts.count(); reports != 3 {
			t.Fatalf("pass %d: reported %d rows, want the 3 supported rows", pass, reports)
		}
		after, ok := f.outbox(t, org1, unknownMeter, t0.Add(-time.Hour))
		if !ok || after.reported || after.attempts != before.attempts || !after.next.Equal(before.next) {
			t.Fatalf("pass %d: unknown row changed: %+v -> %+v (present %v)", pass, before, after, ok)
		}
	}
	// Supported rows are reported once; the second pass had nothing due.
	if requests, _ := accounts.count(); requests != 1 {
		t.Fatalf("requests = %d, want 1", requests)
	}
	for _, c := range []struct {
		org   string
		meter ownsandv1.BillingMeter
		w     time.Time
	}{{org1, relay, t0}, {org1, relay, t0.Add(5 * time.Minute)}, {org2, classA, t0}} {
		if s, _ := f.outbox(t, c.org, c.meter, c.w); !s.reported || s.attempts != 1 {
			t.Fatalf("supported row %v %v = %+v", c.org, c.meter, s)
		}
	}
	if err := m.RefreshMetrics(ctx); err != nil {
		t.Fatal(err)
	}
	if got := gauge(t, reg, "ownsand_billing_usage_outbox_depth"); got != 0 {
		t.Fatalf("outbox depth = %v, want 0 for the supported meters", got)
	}
	if got := gauge(t, reg, "ownsand_billing_usage_report_lag"); got != 0 {
		t.Fatalf("report lag = %v, want 0", got)
	}
	if got := gauge(t, reg, "ownsand_billing_usage_outbox_unsupported_depth"); got != 1 {
		t.Fatalf("unsupported depth = %v, want 1", got)
	}
	if n := strings.Count(f.logText(), `"msg":"billing_usage_unknown_meter_unsent"`); n != 2 {
		t.Fatalf("billing_usage_unknown_meter_unsent logged %d times, want once per pass (2)", n)
	}
	if strings.Contains(f.logText(), `"msg":"billing_usage_report_failed"`) {
		t.Fatal("a report failed")
	}
}

// TestReportUnknownMeterRowsDoNotStarveSupportedRows covers a full batch of
// unknown-meter rows that sort before a supported row: the supported row is
// still reported, and the idle reporter does not spin on the unknown rows.
func TestReportUnknownMeterRowsDoNotStarveSupportedRows(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Hour))
	accounts, client := newFakeAccounts(t)
	m := f.metering(client)
	ctx := context.Background()
	f.seedOutbox(t, org1, unknownMeter, t0.Add(-48*time.Hour), billing.MaxReportBatch+1)
	f.seedOutbox(t, org2, relay, t0, 1)

	if err := m.Report(ctx); err != nil {
		t.Fatal(err)
	}
	if requests, reports := accounts.count(); requests != 1 || reports != 1 {
		t.Fatalf("requests = %d, reports = %d, want 1 and 1", requests, reports)
	}
	if s, _ := f.outbox(t, org2, relay, t0); !s.reported {
		t.Fatalf("supported row not reported: %+v", s)
	}
	var untouched int
	if err := f.db.Pool.QueryRow(ctx, `SELECT count(*) FROM usage_outbox WHERE meter = $1 AND report_time IS NULL AND attempts = 0 AND next_attempt_time = $2`,
		int16(unknownMeter), f.clock.Now()).Scan(&untouched); err != nil {
		t.Fatal(err)
	}
	if untouched != billing.MaxReportBatch+1 {
		t.Fatalf("%d unknown rows untouched, want %d", untouched, billing.MaxReportBatch+1)
	}
	// Only unknown rows are left: nothing is due and nothing is sent.
	f.clock.Advance(time.Hour)
	if err := m.Report(ctx); err != nil {
		t.Fatal(err)
	}
	if requests, _ := accounts.count(); requests != 1 {
		t.Fatalf("requests = %d after only unknown rows were left, want 1", requests)
	}
}

// TestRunDoesNotSpinOnUnknownMeterRows checks that the report worker does not
// wake up at every back-off interval for an unknown-meter row that is due but
// is never reported.
func TestRunDoesNotSpinOnUnknownMeterRows(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Hour))
	_, client := newFakeAccounts(t)
	timing := billing.Timing{Flush: time.Hour, Tick: 10 * time.Millisecond, Report: time.Hour, BackoffMin: 10 * time.Millisecond, BackoffMax: time.Hour}
	m := f.metering(client, func(o *billing.Options) { o.Timing = &timing })
	f.seedOutbox(t, org1, unknownMeter, t0.Add(-time.Hour), 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	stop := func() {
		cancel()
		<-done
	}
	t.Cleanup(stop)
	eventually(t, "the first report pass", func() bool {
		return strings.Contains(f.logText(), `"msg":"billing_usage_unknown_meter_unsent"`)
	})
	time.Sleep(300 * time.Millisecond)
	stop()
	// One pass at the start; a spin would add one per BackoffMin.
	if n := strings.Count(f.logText(), `"msg":"billing_usage_unknown_meter_unsent"`); n > 2 {
		t.Fatalf("the reporter ran %d passes for a row it never reports", n)
	}
}

func TestReportingDisabledKeepsTheOutbox(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Minute))
	m := f.metering(nil)
	ctx := context.Background()
	m.Add(org1, classA, t0, 1)
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(t0.Add(6 * time.Minute))
	if n, err := m.Seal(ctx); err != nil || n != 1 {
		t.Fatalf("seal: %d %v", n, err)
	}
	if err := m.Report(ctx); !errors.Is(err, billing.ErrReportingDisabled) {
		t.Fatalf("report: %v", err)
	}
	if s, ok := f.outbox(t, org1, classA, t0); !ok || s.reported || s.amount != 5 {
		t.Fatalf("outbox = %+v %v", s, ok)
	}
	// Run logs the idle reporter once.
	ctx2, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { m.Run(ctx2); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(f.logText(), "billing_usage_reporter_disabled") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if strings.Count(f.logText(), "billing_usage_reporter_disabled") != 1 {
		t.Fatal("the idle reporter was not logged exactly once")
	}
}

func TestFlushFailureKeepsCounts(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0)
	m := f.metering(nil)
	m.Add(org1, classA, t0, 3)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.Flush(canceled); err == nil {
		t.Fatal("flush with a canceled context succeeded")
	}
	if m.Pending() != 1 {
		t.Fatalf("pending = %d", m.Pending())
	}
	if err := m.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.counter(t, org1, classA, t0); got != 3 {
		t.Fatalf("counter = %d", got)
	}
}

func TestConcurrentFlushes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0)
	ctx := context.Background()
	instances := make([]*billing.Metering, 4)
	for i := range instances {
		instances[i] = f.metering(nil)
	}
	var wg sync.WaitGroup
	for _, m := range instances {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				for _, org := range []string{org2, org1} {
					m.Add(org, classA, t0, 1)
					m.Add(org, classB, t0, 2)
				}
				if err := m.Flush(ctx); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	if a, b := f.counter(t, org1, classA, t0), f.counter(t, org2, classB, t0); a != 80 || b != 160 {
		t.Fatalf("counters = %d %d", a, b)
	}
}

func TestSealConflictKeepsTheSealedAmount(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(11*time.Minute))
	m := f.metering(nil)
	ctx := context.Background()
	// A row of the window is in the outbox already, and a counter of the same
	// window exists below the seal bound (as an older release could leave).
	if _, err := f.db.Pool.Exec(ctx, `INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time)
		VALUES ($1, $2, $3, 10, 45, $3, $3)`, org1, int16(classA), t0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Pool.Exec(ctx, "INSERT INTO usage_counters (organization_id, meter, window_start, quantity) VALUES ($1, $2, $3, 4)", org1, int16(classA), t0); err != nil {
		t.Fatal(err)
	}
	if n, err := m.Seal(ctx); err != nil || n != 0 {
		t.Fatalf("seal: %d %v", n, err)
	}
	if s, _ := f.outbox(t, org1, classA, t0); s.quantity != 10 || s.amount != 45 {
		t.Fatalf("sealed row changed: %+v", s)
	}
	// The count moved to the oldest open window: [10:05, 10:10) was sealed by
	// this pass too, so it is 10:10.
	if got := f.counter(t, org1, classA, t0.Add(10*time.Minute)); got != 4 {
		t.Fatalf("moved count = %d", got)
	}
}

// insertExport adds an organization with an exported snapshot of parts.
func insertSnapshot(t *testing.T, d *db.DB, org, snapshot string, exportState ownsandv1.SnapshotExportState, parts ...int64) {
	t.Helper()
	ctx := context.Background()
	if _, err := d.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now()) ON CONFLICT DO NOTHING", org); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO snapshots (snapshot_id, organization_id, source_sandbox_id, state, export_state, guest_os, host_os, arch,
		vcpu_count, memory_mib, disk_gib, network_mode, created_by_kind, created_by_id, create_time)
		VALUES ($1, $2, $1, 1, $3, 1, 1, 1, 1, 512, 8, 1, 1, 'u', now())`, snapshot, org, int16(exportState)); err != nil {
		t.Fatal(err)
	}
	for i, size := range parts {
		if _, err := d.Pool.Exec(ctx, "INSERT INTO snapshot_parts (snapshot_id, part_number, size_bytes, sha256) VALUES ($1, $2, $3, '\\x00')", snapshot, i+1, size); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSampleStorage(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(30*time.Second))
	ctx := context.Background()
	insertSnapshot(t, f.db, org1, "0190f3a4-0000-7000-8000-0000000000a1", ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED, gib, gib/2)
	insertSnapshot(t, f.db, org1, "0190f3a4-0000-7000-8000-0000000000a2", ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED, gib/2)
	// Parts of an export that is still running or failed are not stored usage.
	insertSnapshot(t, f.db, org1, "0190f3a4-0000-7000-8000-0000000000a3", ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING, gib)
	insertSnapshot(t, f.db, org2, "0190f3a4-0000-7000-8000-0000000000a4", ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED, gib)
	m := f.metering(nil)
	other := f.metering(nil)
	if ok, err := m.SampleStorage(ctx); err != nil || !ok {
		t.Fatalf("sample: %v %v", ok, err)
	}
	// Each window is sampled once across instances.
	f.clock.Advance(4 * time.Minute)
	if ok, err := other.SampleStorage(ctx); err != nil || ok {
		t.Fatalf("second sample of the window: %v %v", ok, err)
	}
	if got := f.counter(t, org1, r2, t0); got != 2*gib*300 {
		t.Fatalf("org1 byte-seconds = %d", got)
	}
	if got := f.counter(t, org2, r2, t0); got != 0 {
		t.Fatalf("org2 byte-seconds = %d", got)
	}
	f.clock.Advance(time.Minute)
	if ok, err := other.SampleStorage(ctx); err != nil || !ok {
		t.Fatalf("sample of the next window: %v %v", ok, err)
	}
	f.clock.Set(t0.Add(11 * time.Minute))
	if n, err := m.Seal(ctx); err != nil || n != 2 {
		t.Fatalf("seal: %d %v", n, err)
	}
	// 2 GiB for one window: ceil(2 × 300 × 30,000 / (3,600 × 730)) = 7.
	for _, w := range []time.Time{t0, t0.Add(5 * time.Minute)} {
		if s, ok := f.outbox(t, org1, r2, w); !ok || s.quantity != 2*gib*300 || s.amount != 7 {
			t.Fatalf("storage outbox %s = %+v %v", w, s, ok)
		}
	}
}

func TestSampleStorageSkipsWindowSealedBeforeSeal(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(30*time.Second))
	insertSnapshot(t, f.db, org1, "0190f3a4-0000-7000-8000-0000000000a1", ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED, gib)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	// Hold the seal state so the delayed sampler has computed its window
	// (t0) but waits for the seal lock, as a sampler delayed before its
	// transaction does. The holder and the observer below use dedicated
	// connections, so the sampler's own pooled connection is the only one
	// that the test takes from the pool even when pool_max_conns is 2. The
	// cleanup of the holder rolls back a transaction that the test left open.
	holder := beginFixtureLock(t, f.db.Pool)
	if _, err := holder.Exec(ctx, "SELECT sealed_before FROM usage_seal_state WHERE singleton FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	delayed := f.metering(nil)
	type sampleResult struct {
		applied bool
		err     error
	}
	result := make(chan sampleResult, 1)
	go func() {
		applied, err := delayed.SampleStorage(ctx)
		result <- sampleResult{applied, err}
	}()
	holderPID := int32(holder.Conn().PgConn().PID())
	// Observe the wait on a dedicated connection within one bounded deadline,
	// and require exactly one sampler blocked by the holder in this database.
	observeCtx, observeCancel := context.WithTimeout(context.Background(), fixtureLockTimeout)
	defer observeCancel()
	if err := pollFixtureLockWait(observeCtx, t, f.db.Pool, "the delayed sampler to wait for the seal lock", func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		var waiting int
		if err := conn.QueryRow(ctx, `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database()
				AND query LIKE '%FROM usage_seal_state%FOR SHARE%'
				AND $1 = ANY(pg_blocking_pids(pid))
		`, holderPID).Scan(&waiting); err != nil {
			return false, err
		}
		return waiting == 1, nil
	}); err != nil {
		t.Fatal(err)
	}
	// Another instance seals window t0 while the sample waits.
	if _, err := holder.Exec(ctx, "UPDATE usage_seal_state SET sealed_before = $1 WHERE singleton", t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	r := <-result
	if r.err != nil || r.applied {
		t.Fatalf("delayed sample of the sealed window: applied=%v err=%v, want skipped", r.applied, r.err)
	}
	var samples int
	if err := f.db.Pool.QueryRow(ctx, "SELECT count(*) FROM usage_storage_samples").Scan(&samples); err != nil {
		t.Fatal(err)
	}
	if samples != 0 {
		t.Fatalf("sample rows after the skip = %d, want 0", samples)
	}
	// The next window then holds exactly one quantity.
	f.clock.Set(t0.Add(5*time.Minute + 30*time.Second))
	if ok, err := f.metering(nil).SampleStorage(ctx); err != nil || !ok {
		t.Fatalf("sample of the next window: %v %v", ok, err)
	}
	if got := f.counter(t, org1, r2, t0.Add(5*time.Minute)); got != gib*300 {
		t.Fatalf("next window byte-seconds = %d, want %d", got, gib*300)
	}
	if got := f.counter(t, org1, r2, t0); got != 0 {
		t.Fatalf("sealed window byte-seconds = %d, want 0", got)
	}
}

func TestSampleStorageConcurrentWithRepeatableReadDefault(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(30*time.Second))
	insertSnapshot(t, f.db, org1, "0190f3a4-0000-7000-8000-0000000000a1", ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED, gib)

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cfg := f.db.Pool.Config()
	cfg.ConnConfig.RuntimeParams["default_transaction_isolation"] = "repeatable read"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	samplingDB := &db.DB{Pool: pool}

	// Hold both inserts until both samplers have read the seal state.
	holder, err := f.db.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(t.Context()) }()
	if _, err := holder.Exec(ctx, "LOCK TABLE usage_storage_samples IN SHARE MODE"); err != nil {
		t.Fatal(err)
	}

	type sampleResult struct {
		applied bool
		err     error
	}
	results := make(chan sampleResult, 2)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	for range 2 {
		m := f.metering(nil, func(o *billing.Options) { o.DB = samplingDB })
		workers.Go(func() {
			applied, err := m.SampleStorage(ctx)
			results <- sampleResult{applied: applied, err: err}
		})
	}

	holderPID := holder.Conn().PgConn().PID()
	eventually(t, "both samplers blocked at the insert", func() bool {
		var waiting int
		if err := f.db.Pool.QueryRow(ctx, `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database()
				AND query LIKE 'INSERT INTO usage_storage_samples%'
				AND $1 = ANY(pg_blocking_pids(pid))
		`, holderPID).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		return waiting == 2
	})
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	applied := 0
	for range 2 {
		result := <-results
		if result.err != nil {
			t.Fatalf("sample: %v", result.err)
		}
		if result.applied {
			applied++
		}
	}
	if applied != 1 {
		t.Fatalf("applied samples = %d, want 1", applied)
	}
	var samples, counters int
	if err := f.db.Pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM usage_storage_samples), (SELECT count(*) FROM usage_counters)").Scan(&samples, &counters); err != nil {
		t.Fatal(err)
	}
	if samples != 1 || counters != 1 {
		t.Fatalf("stored sample rows = %d, counter rows = %d, want 1 each", samples, counters)
	}
	if got := f.counter(t, org1, r2, t0); got != gib*300 {
		t.Fatalf("storage byte-seconds = %d, want %d", got, gib*300)
	}
}

func TestRunSealsAndReportsOnTheLeaseHolderOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Minute))
	accounts, client := newFakeAccounts(t)
	timing := billing.Timing{Flush: 10 * time.Millisecond, Tick: 10 * time.Millisecond, Report: time.Hour, BackoffMin: 10 * time.Millisecond, BackoffMax: time.Second}
	var held sync.Mutex
	isHeld := false
	// The metering pool counts the completed outbox metrics queries. Each tick
	// ends with that query, and without the lease nothing else runs it.
	var ticks atomic.Int64
	cfg := f.db.Pool.Config()
	cfg.ConnConfig.Tracer = &tracelog.TraceLog{
		LogLevel: tracelog.LogLevelInfo,
		Logger: tracelog.LoggerFunc(func(_ context.Context, level tracelog.LogLevel, msg string, data map[string]any) {
			sql, _ := data["sql"].(string)
			if msg == "Query" && level == tracelog.LogLevelInfo && strings.Contains(sql, "array_agg(DISTINCT meter)") {
				ticks.Add(1)
			}
		}),
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	m := f.metering(client, func(o *billing.Options) {
		o.DB = &db.DB{Pool: pool}
		o.Timing = &timing
		o.Held = func() bool { held.Lock(); defer held.Unlock(); return isHeld }
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	m.Add(org1, classA, t0.Add(time.Minute), 2)
	eventually(t, "counts flushed", func() bool { return f.counter(t, org1, classA, t0) == 2 })
	// The window can be sealed only from here on. A tick that is in progress
	// may have started earlier, so wait for a second completion: that tick
	// started after the flush and the clock change.
	f.clock.Set(t0.Add(7 * time.Minute))
	completed := ticks.Load()
	eventually(t, "tick without the lease completed", func() bool { return ticks.Load() >= completed+2 })
	if _, ok := f.outbox(t, org1, classA, t0); ok {
		t.Fatal("an instance without the lease sealed")
	}
	held.Lock()
	isHeld = true
	held.Unlock()
	eventually(t, "window reported", func() bool {
		return accounts.report(org1, accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC, t0) != nil
	})
	if s, _ := f.outbox(t, org1, classA, t0); s.amount != 9 {
		t.Fatalf("amount = %d", s.amount)
	}
}

func TestRunTickChecksLeaseAfterSampling(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		loseLease    bool
		rejectSample bool
	}{
		{name: "lease lost", loseLease: true},
		{name: "lease retained"},
		{name: "lease retained after sample error", rejectSample: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := t0.Add(7 * time.Minute)
			window := billing.WindowStart(now)
			f := newFixture(t, now)
			ctx := t.Context()
			m := f.metering(nil)
			m.Add(org1, classA, t0, 2)
			if err := m.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			if tc.rejectSample {
				// Reject the sample insert while leaving the seal transaction usable.
				if _, err := f.db.Pool.Exec(ctx, "ALTER TABLE usage_storage_samples ADD CHECK (false) NOT VALID"); err != nil {
					t.Fatal(err)
				}
			}

			holder, err := f.db.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = holder.Rollback(ctx) }()
			var initialCutoff time.Time
			if err := holder.QueryRow(ctx, "SELECT sealed_before FROM usage_seal_state WHERE singleton FOR UPDATE").Scan(&initialCutoff); err != nil {
				t.Fatal(err)
			}
			holderPID := holder.Conn().PgConn().PID()

			metricsDone := make(chan struct{})
			var firstRefresh sync.Once
			var sealQueried atomic.Bool
			cfg := f.db.Pool.Config()
			cfg.ConnConfig.Tracer = &tracelog.TraceLog{
				LogLevel: tracelog.LogLevelInfo,
				Logger: tracelog.LoggerFunc(func(queryCtx context.Context, level tracelog.LogLevel, msg string, data map[string]any) {
					if msg != "Query" {
						return
					}
					sql, _ := data["sql"].(string)
					switch {
					case strings.Contains(sql, "FROM usage_seal_state WHERE singleton FOR UPDATE"):
						sealQueried.Store(true)
					case level == tracelog.LogLevelInfo && strings.Contains(sql, "FROM usage_outbox") && strings.Contains(sql, "array_agg(DISTINCT meter)"):
						firstRefresh.Do(func() { close(metricsDone) })
						// Stop the tick here so any queued tick cannot affect the assertions.
						<-queryCtx.Done()
					}
				}),
			}
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(pool.Close)
			timing := billing.DefaultTiming()
			timing.Tick = 10 * time.Millisecond
			var held atomic.Bool
			held.Store(true)
			m = f.metering(nil, func(o *billing.Options) {
				o.DB = &db.DB{Pool: pool}
				o.Timing = &timing
				o.Held = held.Load
			})
			workerCtx, stop := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() { m.Run(workerCtx); close(done) }()
			defer func() { stop(); <-done }()

			waitCtx, cancelWait := context.WithTimeout(ctx, 10*time.Second)
			defer cancelWait()
			const waitingForSample = `
				SELECT EXISTS (
					SELECT 1 FROM pg_stat_activity
					WHERE datname = current_database()
						AND wait_event_type = 'Lock'
						AND query LIKE '%FROM usage_seal_state%FOR SHARE%'
						AND $1 = ANY(pg_blocking_pids(pid))
				)`
			eventually(t, "sample blocked by the seal-state row lock", func() bool {
				var waiting bool
				if err := f.db.Pool.QueryRow(waitCtx, waitingForSample, holderPID).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				return waiting
			})
			if tc.loseLease {
				held.Store(false)
			}
			if err := holder.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case <-metricsDone:
			case <-waitCtx.Done():
				t.Fatal("tick did not reach the outbox metrics query")
			}

			var sampled bool
			if err := f.db.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM usage_storage_samples WHERE window_start = $1)", window).Scan(&sampled); err != nil {
				t.Fatal(err)
			}
			if want := !tc.rejectSample; sampled != want {
				t.Errorf("sample committed = %v, want %v", sampled, want)
			}
			if want := !tc.loseLease; sealQueried.Load() != want {
				t.Errorf("seal query ran = %v, want %v", sealQueried.Load(), want)
			}
			var cutoff time.Time
			if err := f.db.Pool.QueryRow(ctx, "SELECT sealed_before FROM usage_seal_state WHERE singleton").Scan(&cutoff); err != nil {
				t.Fatal(err)
			}
			var outboxRows, outboxQuantity, outboxAmount int64
			if err := f.db.Pool.QueryRow(ctx, `SELECT count(*), COALESCE(sum(quantity), 0)::bigint, COALESCE(sum(amount_usd_micros), 0)::bigint
				FROM usage_outbox`).Scan(&outboxRows, &outboxQuantity, &outboxAmount); err != nil {
				t.Fatal(err)
			}
			counter := f.counter(t, org1, classA, t0)
			if tc.loseLease {
				if !cutoff.Equal(initialCutoff) || counter != 2 || outboxRows != 0 {
					t.Errorf("after lease loss: cutoff=%v, counter=%d, outbox rows=%d, want %v, 2, 0", cutoff, counter, outboxRows, initialCutoff)
				}
			} else if !cutoff.Equal(window) || counter != 0 || outboxRows != 1 || outboxQuantity != 2 || outboxAmount != 9 {
				t.Errorf("after seal: cutoff=%v, counter=%d, outbox rows=%d, quantity=%d, amount=%d, want %v, 0, 1, 2, 9",
					cutoff, counter, outboxRows, outboxQuantity, outboxAmount, window)
			}
		})
	}
}

// eventuallyTimeout is the observation budget of eventually.
const eventuallyTimeout = 10 * time.Second

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	eventuallyContext(t, what, func(context.Context) bool { return cond() })
}

// eventuallyContext is eventually for a predicate that reads the database. The
// context that it passes ends at the deadline of the whole wait, so every read
// uses the remaining observation budget and a stalled read returns control to
// the test. The cause of the context names the observation.
func eventuallyContext(t *testing.T, what string, cond func(ctx context.Context) bool) {
	t.Helper()
	eventuallyWithin(t, eventuallyTimeout, what, cond)
}

// eventuallyWithin is eventuallyContext with an explicit observation budget.
func eventuallyWithin(t testing.TB, budget time.Duration, what string, cond func(ctx context.Context) bool) {
	t.Helper()
	ctx, cancel := context.WithTimeoutCause(t.Context(), budget, fmt.Errorf("timed out waiting for %s", what))
	defer cancel()
	for !cond(ctx) {
		if ctx.Err() != nil {
			t.Fatalf("%v", context.Cause(ctx))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStorageMinimumSamplingBoundary(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0)
	ctx := t.Context()
	const id = "0190f3a4-0000-7000-8000-0000000000a1"
	insertSnapshot(t, f.db, org1, id, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED, gib, gib)
	if err := f.db.InTx(ctx, func(tx pgx.Tx) error {
		resume, err := billing.ChargeExport(ctx, tx, org1, t0.Add(4*time.Minute), []int64{gib, gib})
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE snapshots SET storage_resume_at=$2 WHERE snapshot_id=$1", id, resume)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	m := f.metering(nil)
	for _, tc := range []struct {
		delta time.Duration
		want  int64
	}{{0, 2 * gib * 86400}, {24*time.Hour - billing.WindowLength, 0}, {24 * time.Hour, 2 * gib * 300}} {
		at := t0.Add(tc.delta)
		f.clock.Set(at)
		if ok, err := m.SampleStorage(ctx); !ok || err != nil {
			t.Fatalf("sample: %v %v", ok, err)
		}
		if got := f.counter(t, org1, r2, at); got != tc.want {
			t.Fatalf("at %s got %d want %d", at, got, tc.want)
		}
	}
}
