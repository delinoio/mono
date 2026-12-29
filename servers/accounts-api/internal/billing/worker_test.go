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

func TestRunOnceCompletesMaintenanceBeforeBlockedTopUpLookups(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	grant := f.grant(f.account(), LedgerManualTopUp, 25*usd)
	org := f.link(f.account(), "Due for suspension")
	f.wantStatus(org, StatusBlocked, ReasonNoActiveSubscription)
	f.clock.Set(GrantExpireTime(f.clock.Now()).Add(time.Minute))

	acct := f.account()
	orders := []polar.Order{
		{ID: f.polar.NewID(), Status: polar.OrderStatusDraft},
		{ID: f.polar.NewID(), Status: polar.OrderStatusPaid},
	}
	for i, order := range orders {
		id, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		stale := f.clock.Now().Add(-TopUpTimeout - time.Duration(len(orders)-i)*time.Minute)
		if _, err := f.db.Pool.Exec(t.Context(), `INSERT INTO top_ups
			(top_up_id, billing_account_id, kind, idempotency_key, amount_usd_micros, status, provider_order_id, create_time, update_time)
			VALUES ($1, $2, 'manual', $1, $3, 'unknown', $4, $5, $5)`, id, acct, 25*usd, order.ID, stale); err != nil {
			t.Fatal(err)
		}
		f.polar.SetOrder(order)
	}

	lookupStarted := make(chan string, len(orders))
	blocked := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		lookupStarted <- r.Method + " " + r.URL.Path
		<-r.Context().Done()
	}))
	defer blocked.Close()
	normalPolar := f.s.polar
	f.s.polar = polar.New(polar.Config{BaseURL: blocked.URL, AccessToken: polartest.AccessToken})

	// Cancel at the blocked lookup so the pass ends before it can write an
	// outcome, without depending on how long the database tasks take.
	passCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	passDone := make(chan struct{})
	go func() {
		defer close(passDone)
		f.s.RunOnce(passCtx)
	}()
	select {
	case lookup := <-lookupStarted:
		if want := "GET /v1/orders/" + orders[0].ID; lookup != want {
			t.Fatalf("blocked request = %q, want %q", lookup, want)
		}
	case <-passDone:
		t.Fatal("pass ended before the first Polar order lookup")
	case <-time.After(10 * time.Second):
		t.Fatal("first Polar order lookup did not start")
	}
	cancel()
	select {
	case <-passDone:
	case <-time.After(5 * time.Second):
		t.Fatal("pass did not stop after cancellation")
	}

	if got := f.remaining(grant); got != 0 {
		t.Errorf("expired grant remaining credit = %d, want 0", got)
	}
	f.wantStatus(org, StatusSuspended, ReasonNoActiveSubscription)
	wantStatuses(t, "canceled pass", f.topUpStatuses(acct), "unknown", "unknown")

	f.s.polar = normalPolar
	f.s.RunOnce(t.Context())
	wantStatuses(t, "next pass", f.topUpStatuses(acct), "failed:payment_failed", "failed:timed_out")
	isPaymentFailed := func(msg email.Message) bool { return msg.Kind == email.KindPaymentFailed }
	if slices.ContainsFunc(f.email.Messages(), isPaymentFailed) {
		t.Error("payment failure notice was sent in the same pass as the timeout")
	}
	f.s.RunOnce(t.Context())
	if !slices.ContainsFunc(f.email.Messages(), isPaymentFailed) {
		t.Error("payment failure notice was not sent in the following pass")
	}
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
