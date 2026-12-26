// SPDX-License-Identifier: FSL-1.1-ALv2

package janitor

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

type recordingExec struct {
	mu    sync.Mutex
	calls []string
	// onCall runs inside the call with its zero-based index and may return
	// an error or block until the job context ends.
	onCall func(ctx context.Context, index int) error
}

func (r *recordingExec) exec(ctx context.Context, sql string, _ ...any) (int64, error) {
	r.mu.Lock()
	index := len(r.calls)
	r.calls = append(r.calls, sql)
	r.mu.Unlock()
	if r.onCall == nil {
		return 0, nil
	}
	return 0, r.onCall(ctx, index)
}

type ctxKey struct{}

func TestTimedOutJobIsLoggedAndLaterJobsRun(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	var deadlines int
	r := &recordingExec{onCall: func(ctx context.Context, index int) error {
		if ctx.Value(ctxKey{}) != "worker" {
			t.Error("job context is not derived from the worker context")
		}
		if _, ok := ctx.Deadline(); ok {
			deadlines++
		}
		if index == 0 {
			// A stalled statement: wait until the job deadline ends it.
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}}
	ctx := context.WithValue(t.Context(), ctxKey{}, "worker")
	cursor := func() (int64, bool) { return 7, true }
	runOnce(ctx, r.exec, logger, time.Now(), cursor, 20*time.Millisecond)

	want := len(jobs(time.Now())) + 1 // every job plus the control event job
	if len(r.calls) != want {
		t.Fatalf("executed %d jobs, want %d after the first one timed out", len(r.calls), want)
	}
	if deadlines != want {
		t.Errorf("%d of %d jobs ran under a deadline", deadlines, want)
	}
	if !strings.Contains(logs.String(), "janitor_job_timed_out") || !strings.Contains(logs.String(), "job=consumed_nonces") {
		t.Errorf("the timed-out job was not logged: %s", logs.String())
	}
	if strings.Contains(logs.String(), "janitor_job_failed") {
		t.Errorf("a timeout was logged as a plain failure: %s", logs.String())
	}
}

// TestEachJobGetsAFreshDeadline checks, on the simulated clock of synctest,
// that every job starts with its full timeout budget and finishes without a
// context error. Each job takes less than the timeout, but the whole pass
// takes longer than one timeout, so jobs that shared one deadline would see it
// expire part-way through the pass even though the worker context stays live.
func TestEachJobGetsAFreshDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const timeout = 200 * time.Millisecond
		const work = timeout / 4
		var (
			mu      sync.Mutex
			budgets []time.Duration
			errs    []error
		)
		r := &recordingExec{onCall: func(ctx context.Context, _ int) error {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Error("job context has no deadline")
				return nil
			}
			mu.Lock()
			budgets = append(budgets, deadline.Sub(time.Now()))
			mu.Unlock()
			var err error
			select {
			case <-time.After(work):
			case <-ctx.Done():
				err = ctx.Err()
			}
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
			return err
		}}
		start := time.Now()
		runOnce(t.Context(), r.exec, slog.New(slog.DiscardHandler), start, nil, timeout)

		want := len(jobs(start))
		if len(r.calls) != want {
			t.Fatalf("executed %d jobs, want %d", len(r.calls), want)
		}
		if elapsed := time.Since(start); elapsed <= timeout {
			t.Errorf("the pass took %v, want more than one timeout (%v) so a shared deadline would expire", elapsed, timeout)
		}
		for i, budget := range budgets {
			if budget != timeout {
				t.Errorf("job %d started with a %v budget, want the full %v", i, budget, timeout)
			}
		}
		for i, err := range errs {
			if err != nil {
				t.Errorf("job %d ended with %v, want nil", i, err)
			}
		}
	})
}

func TestWorkerCancellationStopsLaterJobs(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &recordingExec{onCall: func(_ context.Context, index int) error {
		if index == 1 {
			cancel()
			return context.Canceled
		}
		return nil
	}}
	runOnce(ctx, r.exec, slog.New(slog.DiscardHandler), time.Now(), func() (int64, bool) { return 1, true }, time.Minute)
	if len(r.calls) != 2 {
		t.Fatalf("executed %d jobs, want 2 (the canceled job and none after it)", len(r.calls))
	}

	// A context that is already canceled dispatches nothing.
	r = &recordingExec{}
	runOnce(ctx, r.exec, slog.New(slog.DiscardHandler), time.Now(), nil, time.Minute)
	if len(r.calls) != 0 {
		t.Fatalf("executed %d jobs on a canceled context, want 0", len(r.calls))
	}
}

// TestCancellationErrorIsNotLoggedAsJobFailure checks that the error a job
// returns because the worker context ended is not logged as a job failure,
// that the control cursor is not read after cancellation, and that a failure
// under a live context is still logged once while later jobs run.
func TestCancellationErrorIsNotLoggedAsJobFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"canceled", context.Canceled},
		{"wrapped deadline", errors.Join(errors.New("exec"), context.DeadlineExceeded)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var logs bytes.Buffer
			r := &recordingExec{onCall: func(_ context.Context, index int) error {
				if index == 1 {
					cancel()
					return tc.err
				}
				return nil
			}}
			cursorReads := 0
			cursor := func() (int64, bool) { cursorReads++; return 1, true }
			runOnce(ctx, r.exec, slog.New(slog.NewTextHandler(&logs, nil)), time.Now(), cursor, time.Minute)
			if len(r.calls) != 2 {
				t.Fatalf("executed %d jobs, want 2", len(r.calls))
			}
			if strings.Contains(logs.String(), "janitor_job_failed") {
				t.Errorf("a cancellation error was logged as a job failure: %s", logs.String())
			}
			if cursorReads != 0 {
				t.Errorf("the control cursor was read %d times after cancellation", cursorReads)
			}
		})
	}

	// The last job finishes normally and the worker is canceled during it:
	// the control cursor must not be read afterwards.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	total := len(jobs(time.Now()))
	r := &recordingExec{onCall: func(_ context.Context, index int) error {
		if index == total-1 {
			cancel()
		}
		return nil
	}}
	cursorReads := 0
	runOnce(ctx, r.exec, slog.New(slog.DiscardHandler), time.Now(), func() (int64, bool) { cursorReads++; return 1, true }, time.Minute)
	if cursorReads != 0 || len(r.calls) != total {
		t.Errorf("after cancellation during the last job: %d cursor reads, %d jobs, want 0 and %d", cursorReads, len(r.calls), total)
	}

	// A failure while the worker context is live is still logged once, and
	// the later jobs still run.
	var logs bytes.Buffer
	r = &recordingExec{onCall: func(_ context.Context, index int) error {
		if index == 0 {
			return errors.New("boom")
		}
		return nil
	}}
	runOnce(t.Context(), r.exec, slog.New(slog.NewTextHandler(&logs, nil)), time.Now(), nil, time.Minute)
	if got := strings.Count(logs.String(), "janitor_job_failed"); got != 1 {
		t.Errorf("logged %d job failures, want 1: %s", got, logs.String())
	}
	if len(r.calls) != total {
		t.Errorf("executed %d jobs, want %d", len(r.calls), total)
	}
}

func TestFailedJobDoesNotStopLaterJobs(t *testing.T) {
	t.Parallel()
	r := &recordingExec{onCall: func(_ context.Context, index int) error {
		if index == 0 {
			return errors.New("boom")
		}
		return nil
	}}
	runOnce(t.Context(), r.exec, slog.New(slog.DiscardHandler), time.Now(), nil, time.Minute)
	if want := len(jobs(time.Now())); len(r.calls) != want {
		t.Fatalf("executed %d jobs, want %d", len(r.calls), want)
	}
}

// TestBlockedTableTimesOutAndLaterJobsRun holds an exclusive lock on one
// table so that its job stalls, then checks that the job times out and the
// next jobs of the same pass still delete their expired rows.
func TestBlockedTableTimesOutAndLaterJobsRun(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := d.Pool.Exec(ctx, `INSERT INTO audit_events (audit_event_id, organization_id, action, actor_kind, actor_id, target_kind, target_id, request_id, create_time)
		VALUES ('01900000-0000-7000-8000-000000000001', '01900000-0000-7000-8000-000000000000', 1, 1, 'a', 1, 'x', 'r', $1)`,
		now.Add(-91*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, "INSERT INTO usage_storage_samples VALUES ($1, $1)", now.Add(-25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Hold the lock in a transaction until the end of the test.
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, "LOCK TABLE audit_events IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}

	// Every job of the pass gets this deadline, not only the blocked one, so
	// it must also fit the healthy deletes on a server that other tests load
	// with CREATE DATABASE and DROP DATABASE, where one row can take more than
	// 300ms to delete. The blocked job always waits for all of it.
	const jobTimeout = 5 * time.Second
	var logs bytes.Buffer
	start := time.Now()
	runOnce(ctx, poolExec(d), slog.New(slog.NewTextHandler(&logs, nil)), now, nil, jobTimeout)
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Fatalf("the pass took %s, the blocked job did not time out", elapsed)
	}
	if !strings.Contains(logs.String(), "janitor_job_timed_out") || !strings.Contains(logs.String(), "job=audit_events") {
		t.Errorf("the blocked job was not logged as timed out: %s", logs.String())
	}
	var samples int
	if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM usage_storage_samples").Scan(&samples); err != nil {
		t.Fatal(err)
	}
	if samples != 0 {
		t.Fatalf("the expired storage sample survived; later jobs did not run after the timeout: %s", logs.String())
	}
}
