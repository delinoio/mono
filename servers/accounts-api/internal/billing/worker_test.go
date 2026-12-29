// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/metrics"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
	"github.com/delinoio/mono/servers/internal/telemetry"
)

func TestRunWorkerSkipsPreCanceledStartup(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	service := New(Config{Logger: logger})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	service.RunWorker(ctx, time.Second)

	if logs.Len() != 0 {
		t.Errorf("worker logs after canceled startup = %q, want no logs", logs.String())
	}
}

func (f *fixture) staleWorkerTopUp(acct string, kind TopUpKind, status polar.OrderStatus, agePastTimeout time.Duration) string {
	f.t.Helper()
	order := polar.Order{ID: f.polar.NewID(), Status: status}
	id, err := uuidv7.NewString()
	if err != nil {
		f.t.Fatal(err)
	}
	stale := f.clock.Now().Add(-TopUpTimeout - agePastTimeout)
	if _, err := f.db.Pool.Exec(f.t.Context(), `INSERT INTO top_ups
		(top_up_id, billing_account_id, kind, idempotency_key, amount_usd_micros, status, provider_order_id, create_time, update_time)
		VALUES ($1, $2, $3, CASE WHEN $3 = 'manual' THEN $1::uuid END, $4, 'unknown', $5, $6, $6)`,
		id, acct, kind, 25*usd, order.ID, stale); err != nil {
		f.t.Fatal(err)
	}
	f.polar.SetOrder(order)
	return order.ID
}

func TestRunOnceLeavesTimeForMaintenanceDuringBlockedTopUpLookups(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	grant := f.grant(f.account(), LedgerManualTopUp, 25*usd)
	org := f.link(f.account(), "Due for suspension")
	f.wantStatus(org, StatusBlocked, ReasonNoActiveSubscription)
	f.clock.Set(GrantExpireTime(f.clock.Now()).Add(time.Minute))

	acct := f.account()
	firstOrder := f.staleWorkerTopUp(acct, TopUpManual, polar.OrderStatusDraft, 2*time.Minute)
	f.staleWorkerTopUp(acct, TopUpManual, polar.OrderStatusPaid, time.Minute)
	const getOrders = "GET /v1/orders/"
	f.polar.Fail(getOrders, &polartest.Failure{Hang: true})
	passCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	f.s.RunOnce(passCtx)
	if err := passCtx.Err(); err != nil {
		t.Errorf("blocked order lookup exhausted the pass: %v", err)
	}
	if calls := f.polar.Requests(); len(calls) != 1 || calls[0].Method != http.MethodGet || calls[0].Path != "/v1/orders/"+firstOrder {
		t.Fatalf("Polar requests during the blocked pass = %v, want one GET for the oldest order", calls)
	}

	if got := f.remaining(grant); got != 0 {
		t.Errorf("expired grant remaining credit = %d, want 0", got)
	}
	f.wantStatus(org, StatusSuspended, ReasonNoActiveSubscription)
	wantStatuses(t, "interrupted timeout task", f.topUpStatuses(acct), "unknown", "unknown")

	f.polar.Fail(getOrders, nil)
	f.s.RunOnce(t.Context())
	wantStatuses(t, "next pass", f.topUpStatuses(acct), "failed:payment_failed", "failed:timed_out")
	if got := f.workerPaymentFailureCount(); got != 2 {
		t.Errorf("payment failure emails in the completed pass = %d, want one per billing manager", got)
	}
	f.s.RunOnce(t.Context())
	if got := f.workerPaymentFailureCount(); got != 2 {
		t.Errorf("payment failure emails after another pass = %d, want no duplicate", got)
	}
}

func TestRunOnceTimesOutTopUpsDuringAnUnrelatedExpiryLock(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	expiringAccount := f.account()
	grant := f.grant(expiringAccount, LedgerManualTopUp, 25*usd)
	f.clock.Set(GrantExpireTime(f.clock.Now()).Add(time.Minute))

	topUpAccount := f.account()
	f.staleWorkerTopUp(topUpAccount, TopUpAuto, polar.OrderStatusDraft, time.Minute)
	release := f.holdLockOnDedicatedConn(`SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`, expiringAccount)
	for pass := 1; pass <= 2; pass++ {
		passCtx, cancel := context.WithTimeout(t.Context(), time.Second)
		f.s.RunOnce(passCtx)
		err := passCtx.Err()
		cancel()
		if err != context.DeadlineExceeded {
			t.Fatalf("pass %d ended with context error %v, want the expiry lock to hold it until the deadline", pass, err)
		}
		if got := f.topUpStatuses(topUpAccount); !slices.Equal(got, []string{"failed:payment_failed"}) {
			t.Errorf("top-up statuses after locked pass %d = %v, want [failed:payment_failed]", pass, got)
		}
		if got := f.workerPaymentFailureCount(); got != 0 {
			t.Errorf("payment failure emails after locked pass %d = %d, want 0", pass, got)
		}
	}
	if got := f.remaining(grant); got != 25*usd {
		t.Errorf("credit on the locked account = %d, want %d", got, 25*usd)
	}
	if calls := f.polar.Requests(); len(calls) != 1 {
		t.Errorf("Polar requests after the locked passes = %d, want 1", len(calls))
	}

	release()
	f.s.RunOnce(t.Context())
	if got := f.remaining(grant); got != 0 {
		t.Errorf("credit on the unlocked account = %d, want 0", got)
	}
	settings, err := loadSettings(t.Context(), f.db.Pool, topUpAccount)
	if err != nil || settings.ConsecutiveFailures != 1 {
		t.Errorf("recorded auto top-up failures = %d, error = %v, want one failure", settings.ConsecutiveFailures, err)
	}
	if got := f.workerPaymentFailureCount(); got != 2 {
		t.Errorf("payment failure emails after the unlocked pass = %d, want one per billing manager", got)
	}
}

func TestRunOnceCancelsTheTopUpTimeoutTaskWithThePass(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	grant := f.grant(f.account(), LedgerManualTopUp, 25*usd)
	f.clock.Set(GrantExpireTime(f.clock.Now()).Add(time.Minute))
	acct := f.account()
	order := f.staleWorkerTopUp(acct, TopUpManual, polar.OrderStatusDraft, time.Minute)
	passCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	lookups := 0
	f.s.polar = polar.New(polar.Config{
		BaseURL: f.polar.URL,
		Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet || req.URL.Path != "/v1/orders/"+order {
				t.Errorf("unexpected Polar request %s %s", req.Method, req.URL.Path)
			}
			lookups++
			cancel()
			if err := req.Context().Err(); err != context.Canceled {
				t.Errorf("lookup context error = %v, want context canceled", err)
			}
			return nil, context.Canceled
		})},
	})
	f.s.RunOnce(passCtx)
	if lookups != 1 {
		t.Errorf("order lookups = %d, want 1", lookups)
	}
	if got := f.remaining(grant); got != 25*usd {
		t.Errorf("credit after cancellation = %d, want %d", got, 25*usd)
	}
	wantStatuses(t, "canceled pass", f.topUpStatuses(acct), "unknown")
}

func (f *fixture) workerPaymentFailureCount() int {
	count := 0
	for _, msg := range f.email.Messages() {
		if msg.Kind == email.KindPaymentFailed {
			count++
		}
	}
	return count
}

func TestRunOnceRefreshesMetricsWithDueNotifications(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scrape, org := workerMetricsFixture(t, f)
	f.s.RunOnce(t.Context())
	wantLinkedOrganizationGauge(t, scrape, StatusAllowed)

	acct := f.account()
	var notices []string
	for range 3 {
		notice, _ := f.queueNotice(acct)
		notices = append(notices, notice)
		f.clock.Advance(time.Second)
	}
	// The delivery budget of each interrupted pass ends on the second send,
	// not after a fixed wall-clock time: under CI load a short real budget
	// could end before the first recipient was recorded.
	var expireDelivery func()
	f.s.notificationDeliveryContext = func(parent context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
		ctx := &manualDeadlineContext{Context: parent, done: make(chan struct{})}
		expireDelivery = sync.OnceFunc(func() { close(ctx.done) })
		return ctx, expireDelivery
	}
	for i, status := range []LinkStatus{StatusBlocked, StatusSuspended} {
		// Stop each pass on its second send. The next due notice should
		// still be in the queue when the pass refreshes the gauge.
		sends := 0
		f.s.email = &hookSender{next: f.email, before: func(ctx context.Context, _ email.Message) error {
			sends++
			if sends == 2 {
				expireDelivery()
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}}
		setWorkerMetricStatus(t, f, org, status)
		passCtx, cancel := context.WithTimeout(t.Context(), workerRunTimeout)
		f.s.RunOnce(passCtx)
		cancel()

		wantLinkedOrganizationGauge(t, scrape, status)
		if st := f.noticeState(notices[i]); st.Sent || st.Attempts != 0 || len(st.Recipients) != 1 ||
			!st.Next.Equal(f.clock.Now().Add(notificationDeferDelay)) {
			t.Fatalf("pass %d interrupted notice: %+v", i+1, st)
		}
		if st := f.noticeState(notices[i+1]); st.Sent || st.Next.After(f.clock.Now()) || len(st.Recipients) != 0 {
			t.Fatalf("pass %d remaining due notice: %+v", i+1, st)
		}
	}

	// The retry pass uses the default delivery budget, so all three notices
	// are delivered however slowly the sends run.
	f.s.email = f.email
	f.s.notificationDeliveryContext = context.WithTimeout
	f.clock.Advance(notificationDeferDelay)
	f.s.RunOnce(t.Context())
	for _, notice := range notices {
		if st := f.noticeState(notice); !st.Sent || st.Attempts != 1 || len(st.Recipients) != 2 {
			t.Fatalf("notice after retry: %+v", st)
		}
	}
	var keys []string
	for _, msg := range f.email.Messages() {
		keys = append(keys, msg.IdempotencyKey)
	}
	slices.Sort(keys)
	if len(keys) != 6 || len(slices.Compact(keys)) != 6 {
		t.Fatalf("successful delivery keys = %v, want one per recipient and notice", keys)
	}
}

func TestRunOnceCancellationKeepsNotificationProgressAndStopsLaterTasks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scrape, org := workerMetricsFixture(t, f)
	f.s.RunOnce(t.Context())
	wantLinkedOrganizationGauge(t, scrape, StatusAllowed)
	setWorkerMetricStatus(t, f, org, StatusBlocked)

	notice, _ := f.queueNotice(f.account())
	passCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sends := 0
	f.s.email = &hookSender{next: f.email, before: func(ctx context.Context, _ email.Message) error {
		sends++
		if sends == 2 {
			cancel()
			return ctx.Err()
		}
		return nil
	}}
	f.s.RunOnce(passCtx)
	if st := f.noticeState(notice); st.Sent || st.Attempts != 0 || len(st.Recipients) != 1 ||
		!st.Next.Equal(f.clock.Now().Add(notificationDeferDelay)) {
		t.Fatalf("canceled notice: %+v", st)
	}
	wantLinkedOrganizationGauge(t, scrape, StatusAllowed)
}

func workerMetricsFixture(t *testing.T, f *fixture) (http.Handler, string) {
	t.Helper()
	tel, err := telemetry.New(t.Context(), telemetry.Options{
		ServiceName: "accounts-api",
		Stdout:      io.Discard,
		LookupEnv:   func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tel.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	f.s.metrics, err = metrics.New(tel.MeterProvider)
	if err != nil {
		t.Fatal(err)
	}
	acct := f.account()
	f.activate(acct)
	f.credit(acct, 1000)
	return tel.MetricsHandler(nil), f.link(acct, "Worker metrics")
}

func setWorkerMetricStatus(t *testing.T, f *fixture, org string, status LinkStatus) {
	t.Helper()
	now := f.s.timestamp()
	_, err := f.db.Pool.Exec(t.Context(), `UPDATE organization_links
		SET billing_status = $2, status_reason = $3, blocked_since = $4, suspend_time = $5
		WHERE organization_id = $1`, org, status, ReasonNonPositiveBalance, now, now.Add(SuspendAfter))
	if err != nil {
		t.Fatal(err)
	}
}

func wantLinkedOrganizationGauge(t *testing.T, scrape http.Handler, active LinkStatus) {
	t.Helper()
	response := httptest.NewRecorder()
	scrape.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	want := map[LinkStatus]int{StatusAllowed: 0, StatusBlocked: 0, StatusSuspended: 0}
	want[active] = 1
	body := response.Body.String()
	for status, count := range want {
		line := fmt.Sprintf("accounts_linked_organizations{status=%q} %d\n", status, count)
		if !strings.Contains(body, line) {
			t.Errorf("metrics status %d, missing %q in %s", response.Code, line, body)
		}
	}
}
