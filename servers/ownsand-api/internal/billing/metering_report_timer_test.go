// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/attribute"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

// guardTimeout only bounds how long a broken test waits; a passing test never
// waits for it.
const guardTimeout = 30 * time.Second

// fakeReportTimer is a reporter idle timer that fires only when the test says
// so and reports every Reset to the test. It uses no clock.
type fakeReportTimer struct {
	// initial is the delay that the reporter asked for when it created the
	// timer. It is set once, before runWithFakeReportTimer returns.
	initial time.Duration
	fire    chan time.Time
	resets  chan time.Duration
	// done is the Done channel of the run context. A Reset that the test does
	// not consume returns when the run is canceled, so cleanup, which joins
	// the run, cannot stay blocked.
	done <-chan struct{}
	// overflow, if not nil, receives when a Reset finds resets full.
	overflow chan struct{}
}

func (t *fakeReportTimer) C() <-chan time.Time { return t.fire }
func (t *fakeReportTimer) Stop() bool          { return true }
func (t *fakeReportTimer) Reset(d time.Duration) bool {
	select {
	case t.resets <- d:
		return true
	default:
	}
	select {
	case t.overflow <- struct{}{}:
	default:
	}
	select {
	case t.resets <- d:
	case <-t.done:
	}
	return true
}

// Fire fires the timer. The channel holds one tick, so the reporter does not need
// to wait for it at that moment.
func (t *fakeReportTimer) Fire(tb testing.TB) {
	tb.Helper()
	select {
	case t.fire <- time.Time{}:
	default:
		tb.Fatal("the previous timer tick was not consumed")
	}
}

// NextReset waits until the reporter finished a pass and armed the timer.
func (t *fakeReportTimer) NextReset(tb testing.TB) time.Duration {
	tb.Helper()
	select {
	case d := <-t.resets:
		return d
	case <-time.After(guardTimeout):
		tb.Fatal("timed out waiting for the reporter to re-arm its timer")
		return 0
	}
}

func runWithFakeReportTimer(t *testing.T, m *billing.Metering) (*fakeReportTimer, func()) {
	t.Helper()
	timer := &fakeReportTimer{fire: make(chan time.Time, 1), resets: make(chan time.Duration, 8)}
	created := make(chan struct{})
	billing.SetReportTimerForTest(m, func(d time.Duration) billing.TestReportTimer {
		timer.initial = d
		close(created)
		return timer
	})
	ctx, cancel := context.WithCancel(t.Context())
	timer.done = ctx.Done()
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	select {
	case <-created:
	case <-time.After(guardTimeout):
		t.Fatal("timed out waiting for the reporter to create its timer")
	}
	return timer, stop
}

// A test that leaves resets unconsumed, for example after a failed assertion,
// must still be able to cancel and join the reporter.
func TestRunStopsWithUnconsumedResets(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0)
	_, client := newFakeAccounts(t)
	timing := billing.Timing{Flush: time.Hour, Tick: time.Hour, Report: 2 * time.Hour, BackoffMin: time.Second, BackoffMax: time.Minute}
	m := f.metering(client, func(o *billing.Options) {
		o.Timing = &timing
		o.Held = func() bool { return false }
	})
	timer, stop := runWithFakeReportTimer(t, m)
	timer.overflow = make(chan struct{}, 1)
	for range cap(timer.resets) {
		timer.resets <- 0
	}
	timer.Fire(t)
	select {
	case <-timer.overflow:
	case <-time.After(guardTimeout):
		t.Fatal("timed out waiting for the reset that overflows the channel")
	}
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(guardTimeout):
		t.Fatal("the reporter did not stop while a reset was unconsumed")
	}
}

// A new lease holder reports the due rows that another instance sealed, even
// when it seals no window itself, on the first idle timer pass after the
// lease handover. The test replaces the idle timer of the reporter with a
// fake that it fires explicitly, so the order of the steps does not depend on
// elapsed time. The Tick and Report intervals are long and differ, so the
// real tickers of the other workers never fire and the initial and Reset
// durations show which interval the reporter chose.
func TestRunReportsDueRowsAfterLeaseHandover(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Minute))
	accounts, client := newFakeAccounts(t)
	ctx := context.Background()

	// A previous holder sealed the window and never reported it.
	previous := f.metering(nil)
	previous.Add(org1, classA, t0.Add(time.Minute), 2)
	if err := previous.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(t0.Add(7 * time.Minute))
	if n, err := previous.Seal(ctx); err != nil || n != 1 {
		t.Fatalf("seal: %d %v", n, err)
	}

	timing := billing.Timing{Flush: time.Hour, Tick: time.Hour, Report: 2 * time.Hour, BackoffMin: time.Second, BackoffMax: time.Minute}
	var held atomic.Bool
	m := f.metering(client, func(o *billing.Options) {
		o.Timing = &timing
		o.Held = held.Load
	})
	timer, _ := runWithFakeReportTimer(t, m)
	if timer.initial != timing.Tick {
		t.Fatalf("initial timer delay = %s, want the Tick %s", timer.initial, timing.Tick)
	}

	// Without the lease a pass reports nothing and checks the lease again
	// after one Tick. The reporter arms the timer after the lease check, so
	// the report count is final when the Reset arrives.
	timer.Fire(t)
	if d := timer.NextReset(t); d != timing.Tick {
		t.Fatalf("idle reset without the lease = %s, want the Tick %s", d, timing.Tick)
	}
	if _, reports := accounts.count(); reports != 0 {
		t.Fatalf("an instance without the lease reported %d rows", reports)
	}
	if s, ok := f.outbox(t, org1, classA, t0); !ok || s.reported {
		t.Fatalf("class A row after a pass without the lease: %+v %v", s, ok)
	}

	// Acquiring the lease drains the sealed row on the next pass and the
	// reporter then waits the configured idle Report interval.
	held.Store(true)
	timer.Fire(t)
	if d := timer.NextReset(t); d != timing.Report {
		t.Fatalf("idle reset of the lease holder = %s, want the Report %s", d, timing.Report)
	}
	if accounts.report(org1, accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC, t0) == nil {
		t.Fatal("the sealed row was not reported after the handover")
	}
	if s, _ := f.outbox(t, org1, classA, t0); !s.reported {
		t.Fatal("the reported row is not marked reported")
	}

	// A due row that appears without a kick waits for the idle timer. The
	// timer is held, so no pass can run until the test fires it.
	_, before := accounts.count()
	if _, err := f.db.Pool.Exec(ctx, `INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time)
		SELECT organization_id, $1, window_start, quantity, amount_usd_micros, seal_time, seal_time FROM usage_outbox WHERE organization_id = $2 AND meter = $3 AND window_start = $4`,
		int16(classB), org1, int16(classA), t0); err != nil {
		t.Fatal(err)
	}
	if _, after := accounts.count(); after != before {
		t.Fatalf("the holder reported %d rows before its idle timer fired", after-before)
	}
	if s, ok := f.outbox(t, org1, classB, t0); !ok || s.reported {
		t.Fatalf("class B row before the idle timer fired: %+v %v", s, ok)
	}

	// When the idle timer fires, the holder reports the new row.
	timer.Fire(t)
	timer.NextReset(t)
	if accounts.report(org1, accountsv1.Meter_METER_OWNSAND_CLASS_B_RPC, t0) == nil {
		t.Fatal("the due row was not reported when the idle timer fired")
	}
	if s, _ := f.outbox(t, org1, classB, t0); !s.reported {
		t.Fatal("the class B row is not marked reported")
	}
}

func TestRunReportsDueRowsAfterLeaseReacquisition(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Minute))
	accounts, client := newFakeAccounts(t)
	ctx := t.Context()
	timing := billing.Timing{Flush: time.Hour, Tick: time.Hour, Report: 2 * time.Hour, BackoffMin: time.Second, BackoffMax: time.Minute}
	opts := app.Options{DB: f.db, Logger: f.logger, Now: f.clock.Now, BillingTiming: &timing}
	b, err := app.NewFixture(opts)
	if err != nil {
		t.Fatal(err)
	}
	opts.UsageClient = client
	a, err := app.NewFixture(opts)
	if err != nil {
		t.Fatal(err)
	}

	takeLease := func(instance *app.App) func() {
		t.Helper()
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { instance.Lease.Run(runCtx); close(done) }()
		stop := func() { cancel(); <-done }
		t.Cleanup(stop)
		waitCtx, cancelWait := context.WithTimeout(ctx, guardTimeout)
		defer cancelWait()
		if err := instance.Lease.Wait(waitCtx); err != nil {
			t.Fatalf("wait for lease: %v", err)
		}
		return stop
	}
	seal := func(window time.Time) {
		t.Helper()
		release := takeLease(b)
		defer release()
		b.Metering.Add(org1, classA, window.Add(time.Minute), 2)
		if err := b.Metering.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		f.clock.Set(window.Add(7 * time.Minute))
		if n, err := b.Metering.Seal(ctx); err != nil || n != 1 {
			t.Fatalf("seal: %d %v", n, err)
		}
	}

	// Use the timer for the first pass so A reaches its long idle wait
	// regardless of whether the acquisition callback wakes the reporter.
	onAcquire := a.Lease.OnAcquire
	a.Lease.OnAcquire = a.Control.LeaseAcquired
	timer, stopReporter := runWithFakeReportTimer(t, a.Metering)
	release := takeLease(a)
	timer.Fire(t)
	if d := timer.NextReset(t); d != timing.Report {
		t.Fatalf("initial holder reset = %s, want %s", d, timing.Report)
	}
	release()
	a.Lease.OnAcquire = onAcquire
	seal(t0)

	// Keep the old idle timer unfired. Only the production lease callback can
	// wake the reporter because A has sealed nothing.
	//
	// The table lock holds the control event cursor read of the callback. The
	// report pass does not read that table, so it must finish while the read
	// waits: the callback wakes the reporter before the read, not after it.
	cursorLock := beginFixtureLock(t, f.db.Pool)
	if _, err := cursorLock.Exec(ctx, "LOCK TABLE control_events IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	acquired := make(chan struct{})
	a.Lease.OnAcquire = func(ctx context.Context) {
		defer close(acquired)
		onAcquire(ctx)
	}
	release = takeLease(a)
	if d := timer.NextReset(t); d != timing.Report {
		t.Fatalf("reset after reacquisition = %s, want %s", d, timing.Report)
	}
	select {
	case <-acquired:
		t.Fatal("the lease callback returned before the reporter pass was observed, so the cursor read did not wait during the pass")
	default:
	}
	waitForFixtureLockWaiter(t, f.db.Pool, "a control event cursor read that the table lock holds",
		`SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND locktype = 'relation'
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND relation = 'control_events'::regclass)`)
	if err := cursorLock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if requests, reports := accounts.count(); requests != 1 || reports != 1 {
		t.Fatalf("requests = %d, reports = %d after reacquisition, want 1 and 1", requests, reports)
	}
	if s, ok := f.outbox(t, org1, classA, t0); !ok || !s.reported {
		t.Fatalf("sealed row after reacquisition: %+v %v", s, ok)
	}
	release()
	stopReporter()
	a.Lease.OnAcquire = onAcquire

	// Queue an acquisition wake while A's reporter is stopped. Release the
	// lease before starting the reporter so it consumes the wake as a nonholder.
	window := t0.Add(5 * time.Minute)
	seal(window)
	before, ok := f.outbox(t, org1, classA, window)
	if !ok || before.reported || before.attempts != 0 {
		t.Fatalf("second sealed row: %+v %v", before, ok)
	}
	release = takeLease(a)
	release()
	timer, _ = runWithFakeReportTimer(t, a.Metering)
	if d := timer.NextReset(t); d != timing.Tick {
		t.Fatalf("reset after a stale wake = %s, want %s", d, timing.Tick)
	}
	if requests, reports := accounts.count(); requests != 1 || reports != 1 {
		t.Fatalf("requests = %d, reports = %d after a stale wake, want 1 and 1", requests, reports)
	}
	if after, ok := f.outbox(t, org1, classA, window); !ok || after != before {
		t.Fatalf("unsent row changed: before %+v, after %+v", before, after)
	}
}

func TestReportRecordsCommittedAcknowledgementsAcrossLeaseHandover(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Hour))
	accounts, client := newFakeAccounts(t)
	ctx := t.Context()
	f.seedOutbox(t, org1, classA, t0, 1)
	f.seedOutbox(t, org2, classB, t0, 1)
	if _, err := f.db.Pool.Exec(ctx, "UPDATE usage_outbox SET attempts = 1 WHERE organization_id = $1", org2); err != nil {
		t.Fatal(err)
	}
	accounts.unattributed[org2] = true
	accounts.statuses = []*accountsv1.OrganizationBillingStatus{{OrganizationId: org1}}
	sink := &statusRecorder{}
	metrics := newTestMeter(t)
	timing := billing.DefaultTiming()
	timing.Flush, timing.Tick = time.Hour, time.Hour

	entered, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	accounts.beforeRequest = func() {
		if requests.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}
	var newHolder atomic.Bool
	start := func(held func() bool) *fakeReportTimer {
		t.Helper()
		m := f.metering(client, func(o *billing.Options) {
			o.Held, o.Timing, o.Metrics, o.Statuses = held, &timing, metrics, sink
		})
		timer, _ := runWithFakeReportTimer(t, m)
		timer.Fire(t)
		return timer
	}
	oldTimer := start(func() bool { return !newHolder.Load() })
	select {
	case <-entered:
	case <-time.After(guardTimeout):
		t.Fatal("the old holder did not start its report")
	}

	// The new holder's first report fails. The two rows have different
	// attempts, so only the first row is due when the new holder retries.
	newHolder.Store(true)
	accounts.setFailing(connect.NewError(connect.CodeUnavailable, errors.New("fixture outage")))
	newTimer := start(newHolder.Load)
	// The manual timer fires at any time, so the retry below does not show
	// when the reporter wanted to wake. The failed pass must arm the timer
	// for the persisted retry of the first row, not for the Report interval.
	if d := newTimer.NextReset(t); d != timing.BackoffMin {
		t.Fatalf("reset after the failed pass = %s, want the retry delay %s", d, timing.BackoffMin)
	}
	f.clock.Advance(timing.BackoffMin)
	accounts.setFailing(nil)
	newTimer.Fire(t)
	newTimer.NextReset(t)

	first, ok := f.outbox(t, org1, classA, t0)
	if !ok || !first.reported || first.attempts != 2 {
		t.Fatalf("first row after the new holder's retry: %+v, found=%t", first, ok)
	}
	if second, ok := f.outbox(t, org2, classB, t0); !ok || second.reported || second.attempts != 2 {
		t.Fatalf("second row before the old holder finishes: %+v, found=%t", second, ok)
	}

	// The old holder receives a duplicate for the first row and an
	// unattributed result for the second. Only the second row is still pending.
	close(release)
	if d := oldTimer.NextReset(t); d != timing.Tick {
		t.Errorf("reset of the old holder after it lost the lease during a report = %s, want the Tick %s", d, timing.Tick)
	}
	if after, ok := f.outbox(t, org1, classA, t0); !ok || after != first {
		t.Errorf("the late response changed the first row: before %+v, after %+v, found=%t", first, after, ok)
	}
	if second, ok := f.outbox(t, org2, classB, t0); !ok || !second.reported || second.attempts != 3 {
		t.Errorf("second row after the old holder finishes: %+v, found=%t", second, ok)
	}
	if requests, keys := accounts.count(); requests != 3 || keys != 2 {
		t.Errorf("Accounts received %d requests and %d unique keys, want 3 and 2", requests, keys)
	}
	sink.mu.Lock()
	appliedStatuses := len(sink.seen)
	sink.mu.Unlock()
	if appliedStatuses != 2 {
		t.Errorf("applied %d report statuses, want 2", appliedStatuses)
	}

	type reportLog struct {
		Message string `json:"msg"`
		Org     string `json:"organization_id"`
		Result  string `json:"result"`
		Account string `json:"billing_account_id"`
		Attempt int    `json:"attempt"`
	}
	var logs []reportLog
	for line := range strings.SplitSeq(strings.TrimSpace(f.logText()), "\n") {
		var record reportLog
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record.Message == "billing_usage_reported" {
			logs = append(logs, record)
		}
	}
	wantLogs := []reportLog{
		{Message: "billing_usage_reported", Org: org1, Result: "charged", Account: "0190f3a4-0000-7000-8000-0000000000ba", Attempt: 2},
		{Message: "billing_usage_reported", Org: org2, Result: "unattributed", Attempt: 3},
	}
	if !slices.Equal(logs, wantLogs) {
		t.Errorf("report logs = %+v, want %+v", logs, wantLogs)
	}
	for result, want := range map[string]int64{"charged": 1, "duplicate": 0, "unattributed": 1} {
		got := metrics.counter(t, "ownsand_billing_usage_reports", attribute.String("result", result))
		if got != want {
			t.Errorf("report metric for %s = %d, want %d", result, got, want)
		}
		t.Logf("report metric for %s = %d", result, got)
	}
	t.Logf("acknowledgement logs: %+v", logs)
}

// TestRunSchedulesNextPassAtEarliestDeadline covers the wait that the lease
// holder arms after a report pass. A retry deadline in the future wakes the
// reporter at that deadline, because the persisted deadline already includes
// the back-off. A due-now or overdue row that the pass could not advance keeps
// the BackoffMin pacing. Without an earlier eligible row the Report interval
// applies.
func TestRunSchedulesNextPassAtEarliestDeadline(t *testing.T) {
	t.Parallel()
	timing := billing.Timing{Flush: time.Hour, Tick: time.Hour, Report: 2 * time.Hour, BackoffMin: time.Second, BackoffMax: time.Minute}
	tests := []struct {
		name string
		// rows are the offsets of the next attempt time from the fixture
		// time, one unreported outbox row each. No offset means no row.
		rows []time.Duration
		// leaseEpochChanges makes the report pass skip its due rows, as a
		// lease handover in the middle of a pass does, so the rows stay due.
		leaseEpochChanges bool
		want              time.Duration
	}{
		{name: "future deadline below BackoffMin", rows: []time.Duration{750 * time.Millisecond}, want: 750 * time.Millisecond},
		{name: "future deadline above BackoffMin", rows: []time.Duration{30 * time.Second}, want: 30 * time.Second},
		{name: "earliest of several future deadlines", rows: []time.Duration{time.Minute, 750 * time.Millisecond, 10 * time.Second}, want: 750 * time.Millisecond},
		{name: "future deadline after the Report interval", rows: []time.Duration{3 * time.Hour}, want: timing.Report},
		{name: "future deadline at the Report interval", rows: []time.Duration{timing.Report}, want: timing.Report},
		{name: "due now", rows: []time.Duration{0}, leaseEpochChanges: true, want: timing.BackoffMin},
		{name: "overdue", rows: []time.Duration{-5 * time.Minute}, leaseEpochChanges: true, want: timing.BackoffMin},
		{name: "overdue before a future deadline", rows: []time.Duration{-time.Second, 750 * time.Millisecond}, leaseEpochChanges: true, want: timing.BackoffMin},
		{name: "idle without rows", want: timing.Report},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, t0.Add(time.Hour))
			accounts, client := newFakeAccounts(t)
			ctx := t.Context()
			for i, offset := range tc.rows {
				// One window per row; the next attempt time sets the deadline.
				if _, err := f.db.Pool.Exec(ctx, `INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time)
					VALUES ($1, $2, $3, 1, 1, $4, $5)`,
					org1, int16(classA), t0.Add(time.Duration(i)*5*time.Minute), f.clock.Now(), f.clock.Now().Add(offset)); err != nil {
					t.Fatal(err)
				}
			}
			m := f.metering(client, func(o *billing.Options) {
				o.Timing = &timing
				if tc.leaseEpochChanges {
					// Every sample returns another epoch, so the lease
					// check before the batch fails and the pass sends nothing.
					var epoch atomic.Uint64
					o.Ownership = func() (uint64, bool) { return epoch.Add(1), true }
				}
			})
			timer, _ := runWithFakeReportTimer(t, m)
			timer.Fire(t)
			if d := timer.NextReset(t); d != tc.want {
				t.Fatalf("reset after the pass = %s, want %s", d, tc.want)
			}
			if _, reports := accounts.count(); reports != 0 {
				t.Fatalf("the pass reported %d rows, want 0 (no row is both due and eligible to send)", reports)
			}
		})
	}
}

// A lease loss and reacquisition while the diagnostic read of a pass waits ends
// that pass: it began in the earlier lease period, so it sends nothing and
// leaves the due rows unchanged for the next pass.
func TestReportStopsWhenTheLeaseChangesDuringTheDiagnosticRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Hour))
	accounts, client := newFakeAccounts(t)
	ctx := t.Context()
	f.seedOutbox(t, org1, classA, t0, 1)
	before, ok := f.outbox(t, org1, classA, t0)
	if !ok {
		t.Fatal("the seeded row is missing")
	}
	var epoch atomic.Uint64
	m := f.metering(client, func(o *billing.Options) {
		o.Ownership = func() (uint64, bool) { return epoch.Load(), true }
	})

	// The diagnostic query is the first read of the outbox in a pass, so the
	// table lock holds the pass there.
	lock := beginFixtureLock(t, f.db.Pool)
	if _, err := lock.Exec(ctx, "LOCK TABLE usage_outbox IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- m.Report(ctx) }()
	waitForFixtureLockWaiter(t, f.db.Pool, "a diagnostic outbox read that the table lock holds",
		`SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND locktype = 'relation'
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND relation = 'usage_outbox'::regclass)`)
	// The same instance loses the lease and acquires it again.
	epoch.Add(1)
	if err := lock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(guardTimeout):
		t.Fatal("the held pass did not end")
	}
	if requests, _ := accounts.count(); requests != 0 {
		t.Fatalf("the pass of the earlier lease period sent %d requests", requests)
	}
	if after, ok := f.outbox(t, org1, classA, t0); !ok || after != before {
		t.Fatalf("unsent row changed: before %+v, after %+v", before, after)
	}
	if !strings.Contains(f.logText(), "billing_usage_report_lease_lost") {
		t.Fatal("the pass did not log billing_usage_report_lease_lost")
	}

	// A new pass of the new lease period sends the row.
	if err := m.Report(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.outbox(t, org1, classA, t0); !s.reported {
		t.Fatal("the next pass did not report the due row")
	}
}
