// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

const cleanupFixtureID = "018e0000-0000-7000-8000-000000000001"

type cleanupFixtureStore struct {
	objectstore.Store
	deletePrefix func(context.Context, string) (int, error)
}

func (s cleanupFixtureStore) DeletePrefix(ctx context.Context, prefix string) (int, error) {
	return s.deletePrefix(ctx, prefix)
}

func newCleanupFixture(t *testing.T, deletePrefix func(context.Context, string) (int, error)) (*api.Control, *testenv.Clock) {
	t.Helper()
	database := dbtest.New(t)
	clock := testenv.NewClock()
	_, err := database.Pool.Exec(t.Context(), `INSERT INTO r2_cleanup_jobs
		(job_id, organization_id, prefix, create_time, final_sweep_after, next_attempt_time)
		VALUES ($1, $1, 'fixture/', $2, $3, $2)`, cleanupFixtureID, clock.Now(), clock.Now().Add(15*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return api.NewControl(&api.Service{
		DB:      database,
		Now:     clock.Now,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		Objects: cleanupFixtureStore{deletePrefix: deletePrefix},
	}), clock
}

func TestR2CleanupReleasesConnectionAndRowLockDuringDelete(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	worker, _ := newCleanupFixture(t, func(ctx context.Context, _ string) (int, error) {
		close(started)
		<-ctx.Done()
		return 0, ctx.Err()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.RunCleanupOnce(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("cleanup did not reach the object store")
	}
	if got := worker.S.DB.Pool.Stat().AcquiredConns(); got != 0 {
		t.Errorf("acquired database connections during R2 delete = %d, want 0", got)
	}
	err := worker.S.DB.InTx(ctx, func(tx pgx.Tx) error {
		var id string
		return tx.QueryRow(ctx, "SELECT job_id::text FROM r2_cleanup_jobs WHERE job_id = $1 FOR UPDATE NOWAIT", cleanupFixtureID).Scan(&id)
	})
	if err != nil {
		t.Fatalf("lock cleanup row during R2 delete: %v", err)
	}
}

func TestR2CleanupRetriesAfterAbandonedClaim(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	worker, clock := newCleanupFixture(t, func(ctx context.Context, _ string) (int, error) {
		calls++
		if calls == 1 {
			cancel()
			return 0, ctx.Err()
		}
		return 0, nil
	})
	worker.RunCleanupOnce(ctx)
	clock.Advance(10*time.Minute - time.Second)
	worker.RunCleanupOnce(t.Context())
	if calls != 1 {
		t.Fatalf("delete calls before the claim expires = %d, want 1", calls)
	}
	clock.Advance(time.Second)
	worker.RunCleanupOnce(t.Context())
	if calls != 2 {
		t.Fatalf("delete calls at claim expiry = %d, want 2", calls)
	}
	clock.Advance(5 * time.Minute)
	worker.RunCleanupOnce(t.Context())
	var retained bool
	if err := worker.S.DB.Pool.QueryRow(t.Context(), "SELECT true FROM r2_cleanup_jobs WHERE job_id = $1", cleanupFixtureID).Scan(&retained); !errors.Is(err, pgx.ErrNoRows) || calls != 3 {
		t.Fatalf("after the final sweep: delete calls = %d, lookup error = %v, want 3 calls and no job", calls, err)
	}
}

func assertCleanupSchedule(t *testing.T, worker *api.Control, wantAttempts int, wantFirstDone bool, wantNext time.Time) {
	t.Helper()
	var attempts int
	var firstDone bool
	var next time.Time
	err := worker.S.DB.Pool.QueryRow(t.Context(), `SELECT attempts, first_sweep_done, next_attempt_time
		FROM r2_cleanup_jobs WHERE job_id = $1`, cleanupFixtureID).Scan(&attempts, &firstDone, &next)
	if err != nil || attempts != wantAttempts || firstDone != wantFirstDone || !next.Equal(wantNext) {
		t.Fatalf("cleanup job = (%d, %t, %v, %v), want (%d, %t, %v, nil)", attempts, firstDone, next, err, wantAttempts, wantFirstDone, wantNext)
	}
}

func TestR2CleanupContinuesPartialSweepsInLaterPasses(t *testing.T) {
	t.Parallel()
	calls := 0
	worker, clock := newCleanupFixture(t, func(ctx context.Context, _ string) (int, error) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 9*time.Minute || time.Until(deadline) < 8*time.Minute {
			t.Errorf("delete deadline = %v, want the 9-minute budget", deadline)
		}
		calls++
		switch calls {
		case 1:
			return 0, context.DeadlineExceeded
		case 2, 4:
			return 1, fmt.Errorf("fixture delete: %w", objectstore.ErrSweepBudget)
		default:
			return 1, nil
		}
	})
	ctx := t.Context()
	finalAfter := clock.Now().Add(15 * time.Minute)
	worker.RunCleanupOnce(ctx)
	assertCleanupSchedule(t, worker, 1, false, clock.Now().Add(2*time.Second))
	clock.Advance(2 * time.Second)
	worker.RunCleanupOnce(ctx)
	assertCleanupSchedule(t, worker, 1, false, clock.Now().Add(time.Microsecond))
	clock.Advance(time.Microsecond)
	worker.RunCleanupOnce(ctx)
	assertCleanupSchedule(t, worker, 0, true, finalAfter)
	clock.Advance(finalAfter.Sub(clock.Now()))
	worker.RunCleanupOnce(ctx)
	assertCleanupSchedule(t, worker, 0, true, clock.Now().Add(time.Microsecond))
	clock.Advance(time.Microsecond)
	worker.RunCleanupOnce(ctx)
	var retained bool
	if err := worker.S.DB.Pool.QueryRow(ctx, "SELECT true FROM r2_cleanup_jobs WHERE job_id = $1", cleanupFixtureID).Scan(&retained); !errors.Is(err, pgx.ErrNoRows) || calls != 5 {
		t.Fatalf("after the final sweep: delete calls = %d, lookup error = %v, want 5 calls and no job", calls, err)
	}
}

func TestR2CleanupOldClaimCannotDeleteJobAfterReclaim(t *testing.T) {
	t.Parallel()
	t.Run("failed reclaim", func(t *testing.T) {
		testR2CleanupOldClaim(t, 0, context.DeadlineExceeded, 1, 2*time.Second)
	})
	t.Run("partial reclaim at the old expiration", func(t *testing.T) {
		testR2CleanupOldClaim(t, 1, objectstore.ErrSweepBudget, 0, time.Microsecond)
	})
}

func testR2CleanupOldClaim(t *testing.T, deleted int, reclaimErr error, wantAttempts int, retryDelay time.Duration) {
	t.Helper()
	started := make(chan struct{})
	release := make(chan struct{})
	calls := 0
	worker, clock := newCleanupFixture(t, func(ctx context.Context, _ string) (int, error) {
		calls++
		if calls == 1 {
			close(started)
			select {
			case <-release:
				return 1, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		}
		return deleted, reclaimErr
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := worker.S.DB.Pool.Exec(ctx, "UPDATE r2_cleanup_jobs SET first_sweep_done = true WHERE job_id = $1", cleanupFixtureID); err != nil {
		t.Fatal(err)
	}
	clock.Advance(15 * time.Minute)
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.RunCleanupOnce(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("cleanup did not reach the object store")
	}
	worker.RunCleanupOnce(ctx)
	if calls != 1 {
		t.Fatalf("delete calls with a live claim = %d, want 1", calls)
	}
	clock.Advance(10 * time.Minute)
	worker.RunCleanupOnce(ctx)
	if calls != 2 {
		t.Fatalf("delete calls after reclaim = %d, want 2", calls)
	}
	close(release)
	<-done
	assertCleanupSchedule(t, worker, wantAttempts, true, clock.Now().Add(retryDelay))
}

func TestR2CleanupBacksOffAfterRequestTimeoutWithProgress(t *testing.T) {
	t.Parallel()
	worker, clock := newCleanupFixture(t, func(ctx context.Context, _ string) (int, error) {
		if ctx.Err() != nil {
			t.Fatalf("sweep context ended before the fixture request timed out: %v", ctx.Err())
		}
		return 1, fmt.Errorf("fixture HTTP timeout: %w", context.DeadlineExceeded)
	})
	var logs bytes.Buffer
	worker.S.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	worker.RunCleanupOnce(t.Context())
	assertCleanupSchedule(t, worker, 1, false, clock.Now().Add(2*time.Second))
	if !strings.Contains(logs.String(), `"msg":"r2_cleanup_failed"`) {
		t.Fatal("cleanup did not log the request timeout")
	}
}
