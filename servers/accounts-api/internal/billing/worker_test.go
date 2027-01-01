// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/metrics"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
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

// Block the first task until the pass ends, without using a database.
func tasksWithBlockedFirstTask(s *Service) []workerTask {
	tasks := s.tasks()
	tasks[0].run = func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}
	return tasks
}

func TestRunOnceLogsPassDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		beforeStart bool
		shutdown    bool
	}{
		{name: "during the first task"},
		{name: "before the first task", beforeStart: true},
		{name: "shutdown during the first task", shutdown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var logs bytes.Buffer
				s := New(Config{Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
				parent, stop := context.WithCancel(t.Context())
				defer stop()
				pass, cancel := context.WithTimeout(parent, time.Second)
				defer cancel()
				if tc.beforeStart {
					<-pass.Done()
				}
				if tc.shutdown {
					go func() {
						synctest.Wait()
						stop()
					}()
				}
				s.runOnce(pass, tasksWithBlockedFirstTask(s))

				if tc.shutdown {
					if logs.Len() != 0 {
						t.Fatalf("logs during shutdown = %s", &logs)
					}
					return
				}
				want := workerLogRecord{
					Message: "billing_worker_pass_timed_out",
					Level:   "WARN",
				}
				for _, task := range s.tasks() {
					want.Skipped = append(want.Skipped, task.name)
				}
				if !tc.beforeStart {
					want.Interrupted = "reconcile_pending_account_deletions"
					want.Skipped = want.Skipped[1:]
				}
				if got := readWorkerLogRecords(t, &logs); !reflect.DeepEqual(got, []workerLogRecord{want}) {
					t.Fatalf("pass logs = %+v, want %+v", got, want)
				}
			})
		})
	}
}

func TestRunWorkerLogsWakeDeadline(t *testing.T) {
	t.Parallel()
	for _, shutdown := range []bool{false, true} {
		t.Run(fmt.Sprintf("shutdown=%t", shutdown), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var logs bytes.Buffer
				s := New(Config{Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
				s.Wake()
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				s.elapsed = func() time.Time {
					if !shutdown {
						// Wake processing reads the clock before it
						// checks its context or starts any claim.
						time.Sleep(workerRunTimeout + time.Second)
					}
					stop()
					return time.Now()
				}
				s.runWorker(ctx, time.Hour, tasksWithBlockedFirstTask(s))

				var failures []workerLogRecord
				for _, record := range readWorkerLogRecords(t, &logs) {
					if record.Message == "billing_worker_task_failed" {
						failures = append(failures, record)
					}
				}
				var want []workerLogRecord
				if !shutdown {
					want = []workerLogRecord{{
						Message: "billing_worker_task_failed",
						Level:   "ERROR",
						Task:    "process_auto_top_ups",
						Error:   context.DeadlineExceeded.Error(),
					}}
				}
				if !reflect.DeepEqual(failures, want) {
					t.Fatalf("wake failures = %+v, want %+v", failures, want)
				}
			})
		})
	}
}

func TestDeliverWorkerNotificationsLogsInsufficientPassTime(t *testing.T) {
	t.Parallel()
	for _, shutdown := range []bool{false, true} {
		t.Run(fmt.Sprintf("shutdown=%t", shutdown), func(t *testing.T) {
			var logs bytes.Buffer
			s := New(Config{Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
			pass, cancel := context.WithTimeout(t.Context(), workerMetricsReserve)
			defer cancel()
			if shutdown {
				cancel()
			}
			if err := s.deliverWorkerNotifications(pass); err != nil {
				t.Fatal(err)
			}
			var want []workerLogRecord
			if !shutdown {
				want = []workerLogRecord{{
					Message: "billing_worker_task_skipped",
					Level:   "WARN",
					Task:    "deliver_notifications",
					Reason:  "insufficient_pass_time",
				}}
			}
			if got := readWorkerLogRecords(t, &logs); !reflect.DeepEqual(got, want) {
				t.Fatalf("delivery logs = %+v, want %+v", got, want)
			}
		})
	}
}

type workerLogRecord struct {
	Message     string   `json:"msg"`
	Level       string   `json:"level"`
	Task        string   `json:"task"`
	Error       string   `json:"error"`
	Reason      string   `json:"reason"`
	Interrupted string   `json:"interrupted_task"`
	Skipped     []string `json:"skipped_tasks"`
}

func readWorkerLogRecords(t *testing.T, logs *bytes.Buffer) []workerLogRecord {
	t.Helper()
	decoder := json.NewDecoder(logs)
	var records []workerLogRecord
	for decoder.More() {
		var record workerLogRecord
		if err := decoder.Decode(&record); err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
	return records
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

func TestRunOnceContinuesAfterDataExportLockContention(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, lock, unlockedStatus string
	}{
		{
			name:           "row lock",
			lock:           `SELECT 1 FROM account_data_exports WHERE user_id = 'usr_locked' FOR UPDATE`,
			unlockedStatus: "failed",
		},
		{
			name:           "table lock",
			lock:           `LOCK TABLE account_data_exports IN ACCESS EXCLUSIVE MODE`,
			unlockedStatus: "pending",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			scrape, org := workerMetricsFixture(t, f)
			setWorkerMetricStatus(t, f, org, StatusBlocked)
			_, err := f.db.Pool.Exec(t.Context(), `INSERT INTO account_data_exports
				(export_id, user_id, status, recipient_email, payload, create_time)
				VALUES (gen_random_uuid(), 'usr_locked', 'pending', 'export@example.test', '{}', $1),
				       (gen_random_uuid(), 'usr_unlocked', 'pending', 'export@example.test', '{}', $1)`,
				f.clock.Now().Add(-26*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			tx, err := f.db.Pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(t.Context()) }()
			if _, err := tx.Exec(t.Context(), tc.lock); err != nil {
				t.Fatal(err)
			}

			passCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			f.s.RunOnce(passCtx)
			passErr := passCtx.Err()
			cancel()
			if passErr != nil {
				t.Errorf("worker consumed the pass deadline: %v", passErr)
			}
			wantLinkedOrganizationGauge(t, scrape, StatusBlocked)

			const readExport = `SELECT status, recipient_email = '', payload = '' FROM account_data_exports WHERE user_id = $1`
			assertExport := func(row pgx.Row, userID, wantStatus string) {
				t.Helper()
				var status string
				var emailCleared, payloadCleared bool
				if err := row.Scan(&status, &emailCleared, &payloadCleared); err != nil {
					t.Fatalf("read data export for %s: %v", userID, err)
				}
				wantCleared := wantStatus == "failed"
				if status != wantStatus || emailCleared != wantCleared || payloadCleared != wantCleared {
					t.Errorf("export for %s = %s, email cleared %v, payload cleared %v, want %s with fields cleared %v",
						userID, status, emailCleared, payloadCleared, wantStatus, wantCleared)
				}
			}
			assertExport(tx.QueryRow(t.Context(), readExport, "usr_locked"), "usr_locked", "pending")
			assertExport(tx.QueryRow(t.Context(), readExport, "usr_unlocked"), "usr_unlocked", tc.unlockedStatus)
			if err := tx.Rollback(t.Context()); err != nil {
				t.Fatal(err)
			}
			f.s.RunOnce(t.Context())
			for _, userID := range []string{"usr_locked", "usr_unlocked"} {
				assertExport(f.db.Pool.QueryRow(t.Context(), readExport, userID), userID, "failed")
			}
		})
	}
}

func TestRunOnceFinishesOtherTasksBeforeWaitingOnStaleTopUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusBadGateway, Code: "bad_gateway"})
	var topUpAccounts []string
	for range 2 {
		account := f.account()
		topUpAccounts = append(topUpAccounts, account)
		f.activate(account)
		f.enableAutoTopUp(account, 10*usd, 25*usd, 100*usd)
		f.deduct(account, usd)
		if err := f.s.ProcessAutoTopUps(t.Context()); err != nil {
			t.Fatal(err)
		}
		wantStatuses(t, account, f.topUpStatuses(account), "unknown")
		f.clock.Advance(time.Second)
	}

	grant := f.grant(f.account(), LedgerManualTopUp, 25*usd)
	_, orgs := f.dueLinks(1)
	now := f.clock.Now()
	f.clock.Advance(max(GrantExpireTime(now).Sub(now), SuspendAfter, TopUpTimeout) + time.Second)

	waitCtx, cancelWait := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancelWait()
	tx, holderPID := f.beginDedicatedLockHolder(waitCtx)
	if err := LockAccount(waitCtx, tx, topUpAccounts[0]); err != nil {
		t.Fatal(err)
	}

	logs := f.captureLogs()
	pass := &manualDeadlineContext{Context: t.Context(), done: make(chan struct{})}
	expirePass := sync.OnceFunc(func() { close(pass.done) })
	defer expirePass()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.s.RunOnce(pass)
	}()
	// End the pass only after PostgreSQL confirms that the timeout task is
	// waiting for the first stale top-up's account lock.
	if err := f.observeAccountLockWait(waitCtx, int32(holderPID)); err != nil {
		t.Fatal(err)
	}
	expirePass()
	select {
	case <-done:
	case <-waitCtx.Done():
		t.Fatal("the pass did not stop at its deadline")
	}

	if got := f.remaining(grant); got != 0 {
		t.Errorf("expired grant still has %d micro-USD", got)
	}
	f.wantStatus(orgs[0], StatusSuspended, ReasonNoActiveSubscription)
	var timeouts []workerLogRecord
	for _, record := range readWorkerLogRecords(t, logs) {
		if record.Message == "billing_worker_pass_timed_out" {
			timeouts = append(timeouts, record)
		}
	}
	if len(timeouts) != 1 || timeouts[0].Interrupted != "time_out_top_ups" || len(timeouts[0].Skipped) != 0 {
		t.Errorf("pass timeouts = %+v, want time_out_top_ups interrupted and no skipped tasks", timeouts)
	}
	for _, account := range topUpAccounts {
		wantStatuses(t, account, f.topUpStatuses(account), "unknown")
	}

	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.s.RunOnce(t.Context())
	for _, account := range topUpAccounts {
		wantStatuses(t, account, f.topUpStatuses(account), "failed:timed_out")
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
