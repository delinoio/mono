// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

// stallFixturePool takes every connection of the pool of the fixture, so a
// query on the pool waits for a connection until its context ends. The
// connections go back when the test ends.
func stallFixturePool(t *testing.T, f *statusFixture) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), fixtureReadTimeout)
	defer cancel()
	for range f.db.Pool.Config().MaxConns {
		conn, err := f.db.Pool.Acquire(ctx)
		if err != nil {
			t.Fatalf("acquire a fixture pool connection: %v", err)
		}
		t.Cleanup(conn.Release)
	}
}

// TestStatusFixtureReadsAreBounded checks that the status and pending-unlink
// reads of the fixture return control to the test with a diagnostic when the
// database does not answer, and that normal reads and a missing pending row
// keep their meaning.
func TestStatusFixtureReadsAreBounded(t *testing.T) {
	t.Parallel()
	f := newStatusFixture(t, time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC))
	f.addOrg(t, org1)
	f.addOrg(t, org2)
	f.link(t, org1, accountA)
	f.addPendingUnlink(t, org1)

	t.Run("present and missing rows", func(t *testing.T) {
		if got := f.load(t, org1).OrganizationID; got != org1 {
			t.Fatalf("status organization = %q, want %q", got, org1)
		}
		if attempts, _, ok := f.pendingUnlink(t, org1); !ok || attempts != 0 {
			t.Fatalf("pending unlink attempts=%d present=%t, want 0 present", attempts, ok)
		}
		rec := &failureRecorder{TB: t}
		var ok bool
		runRecorded(func() { _, _, ok = f.pendingUnlinkContext(t.Context(), rec, org2) })
		if rec.failed {
			t.Fatalf("a missing pending row failed the test: %s", rec.message)
		}
		if ok {
			t.Fatal("a missing pending row was reported as present")
		}
	})

	// The subtests run in order. The stall goes last, because it takes every
	// connection of the pool until the test ends.
	t.Run("stalled reads", func(t *testing.T) {
		stallFixturePool(t, f)
		const budget = 100 * time.Millisecond
		const returnWithin = 5 * time.Second
		for _, tc := range []struct {
			name string
			read func(ctx context.Context, rec *failureRecorder)
			want []string
		}{
			{"load", func(ctx context.Context, rec *failureRecorder) { f.loadContext(ctx, rec, org1) }, []string{"load status for " + org1, "context deadline exceeded"}},
			{"pending unlink", func(ctx context.Context, rec *failureRecorder) { f.pendingUnlinkContext(ctx, rec, org1) }, []string{"read pending unlink for " + org1, "context deadline exceeded"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := &failureRecorder{TB: t}
				start := time.Now()
				runRecorded(func() {
					ctx, cancel := context.WithTimeoutCause(t.Context(), budget, context.DeadlineExceeded)
					defer cancel()
					tc.read(ctx, rec)
				})
				if elapsed := time.Since(start); elapsed > returnWithin {
					t.Fatalf("the stalled read returned after %v, want within %v", elapsed, returnWithin)
				}
				if !rec.failed {
					t.Fatal("a stalled read did not fail the test")
				}
				for _, want := range tc.want {
					if !strings.Contains(rec.message, want) {
						t.Fatalf("failure message %q misses %q", rec.message, want)
					}
				}
			})
		}

		t.Run("eventual wait names the observation", func(t *testing.T) {
			rec := &failureRecorder{TB: t}
			start := time.Now()
			runRecorded(func() {
				eventuallyWithin(rec, budget, "the stalled status", func(ctx context.Context) bool {
					return f.loadContext(ctx, rec, org1).Phase == billing.PhaseSuspended
				})
			})
			if elapsed := time.Since(start); elapsed > returnWithin {
				t.Fatalf("the stalled wait returned after %v, want within %v", elapsed, returnWithin)
			}
			if !rec.failed {
				t.Fatal("a stalled eventual read did not fail the test")
			}
			for _, want := range []string{"load status for " + org1, "timed out waiting for the stalled status"} {
				if !strings.Contains(rec.message, want) {
					t.Fatalf("failure message %q misses %q", rec.message, want)
				}
			}
		})
	})
}
