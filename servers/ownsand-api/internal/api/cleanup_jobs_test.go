// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

// cleanupJobsTestBound is the lookup bound that the stall tests use instead of
// cleanupJobsLookupTimeout, so that they stay quick. cleanupJobsTestLimit is
// how long a stall test waits for the lookup to give up before it reports
// that the lookup ignored its bound.
const (
	cleanupJobsTestBound = 200 * time.Millisecond
	cleanupJobsTestLimit = 5 * time.Second
)

// stalledQuerier blocks in Query until the context ends.
type stalledQuerier struct{}

func (stalledQuerier) Query(ctx context.Context, _ string, _ ...any) (pgx.Rows, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// stalledRows returns no row and blocks in Next until the context ends, like
// a connection that stops sending rows. The embedded nil interface stands for
// the pgx.Rows methods that the lookup does not call.
type stalledRows struct {
	pgx.Rows
	ctx context.Context
	err error
}

func (r *stalledRows) Next() bool {
	<-r.ctx.Done()
	r.err = r.ctx.Err()
	return false
}
func (r *stalledRows) Err() error { return r.err }
func (r *stalledRows) Close()     {}

type stalledRowsQuerier struct{}

func (stalledRowsQuerier) Query(ctx context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return &stalledRows{ctx: ctx}, nil
}

// requireBoundedFailure runs lookup with a short bound and requires that it
// fails with the deadline error before cleanupJobsTestLimit.
func requireBoundedFailure(t *testing.T, lookup func(ctx context.Context) (map[string]time.Time, error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), cleanupJobsTestBound)
	defer cancel()
	type result struct {
		jobs map[string]time.Time
		err  error
	}
	done := make(chan result, 1)
	start := time.Now()
	go func() {
		jobs, err := lookup(ctx)
		done <- result{jobs, err}
	}()
	select {
	case r := <-done:
		if !errors.Is(r.err, context.DeadlineExceeded) {
			t.Fatalf("lookup error = %v (jobs %v), want the deadline error", r.err, r.jobs)
		}
		if elapsed := time.Since(start); elapsed < cleanupJobsTestBound {
			t.Fatalf("lookup failed after %s, before its bound %s", elapsed, cleanupJobsTestBound)
		}
	case <-time.After(cleanupJobsTestLimit):
		t.Fatalf("lookup did not give up %s after its bound of %s", cleanupJobsTestLimit, cleanupJobsTestBound)
	}
}

func TestCleanupJobsLookupStalledQueryFails(t *testing.T) {
	t.Parallel()
	requireBoundedFailure(t, func(ctx context.Context) (map[string]time.Time, error) {
		return cleanupJobsFrom(ctx, stalledQuerier{})
	})
}

func TestCleanupJobsLookupStalledRowReadFails(t *testing.T) {
	t.Parallel()
	requireBoundedFailure(t, func(ctx context.Context) (map[string]time.Time, error) {
		return cleanupJobsFrom(ctx, stalledRowsQuerier{})
	})
}

// TestCleanupJobsLookupBlockedByTableLockFails stalls the real query: another
// session holds the table lock that the lookup needs.
func TestCleanupJobsLookupBlockedByTableLockFails(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	holdFixtureLock(t, d.Pool, "LOCK TABLE r2_cleanup_jobs IN ACCESS EXCLUSIVE MODE")
	requireBoundedFailure(t, func(ctx context.Context) (map[string]time.Time, error) {
		return cleanupJobsFrom(ctx, d.Pool)
	})
}

func TestCleanupJobsLookupReturnsPrefixesAndSweepTimes(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), cleanupJobsLookupTimeout)
	defer cancel()
	now := time.Now().UTC().Truncate(time.Microsecond)
	want := map[string]time.Time{
		"org-a/export-1/": now.Add(time.Hour),
		"org-b/export-2/": now.Add(2 * time.Hour),
	}
	for prefix, after := range want {
		if _, err := d.Pool.Exec(ctx, `INSERT INTO r2_cleanup_jobs (job_id, organization_id, prefix, create_time, final_sweep_after, next_attempt_time)
			VALUES (gen_random_uuid(), gen_random_uuid(), $1, $2, $3, $2)`, prefix, now, after); err != nil {
			t.Fatal(err)
		}
	}
	got, err := cleanupJobsFrom(ctx, d.Pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("jobs = %v, want %v", got, want)
	}
	for prefix, after := range want {
		if !got[prefix].Equal(after) {
			t.Fatalf("final sweep of %q = %v, want %v", prefix, got[prefix], after)
		}
	}
}

func TestCleanupJobsLookupWithoutJobsIsEmpty(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), cleanupJobsLookupTimeout)
	defer cancel()
	got, err := cleanupJobsFrom(ctx, d.Pool)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("jobs = %#v, want an empty map", got)
	}
}
