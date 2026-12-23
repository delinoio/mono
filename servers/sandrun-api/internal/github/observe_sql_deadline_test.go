// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// observationQuery is one SQL observation of the GitHub fixtures, run through
// the helper that the fixtures use.
type observationQuery struct {
	// condition names the fixture condition that the polling helper reports.
	condition string
	run       func(t pollT, q rowQuerier) bool
}

func observationQueries() []observationQuery {
	runnerID, generation, organizationID := api.NewID(), api.NewID(), api.NewID()
	return []observationQuery{
		{"late registration ID and cleanup request", func(t pollT, q rowQuerier) bool { return lateRegistrationCleanupPending(t, q, runnerID) }},
		{"registration with the current label", func(t pollT, q rowQuerier) bool { return registrationHasLabel(t, q, runnerID, renamedLabel) }},
		{"recording and removal of the late GitHub registration", func(t pollT, q rowQuerier) bool { return lateRegistrationRemoved(t, q, runnerID) }},
		{"initial cleanup checks acknowledged", func(t pollT, q rowQuerier) bool { return !surplusChecksPending(t, q, organizationID) }},
		{"surplus generation acknowledged", func(t pollT, q rowQuerier) bool { return pendingSurplusGenerationOf(t, q, organizationID) == "" }},
		{"late registration and cleanup mark committed", func(t pollT, q rowQuerier) bool {
			githubID, pending, _ := lateRegistrationCleanupState(t, q, runnerID)
			return githubID != 0 && pending
		}},
		{"final deletion transaction waiting for the request lock", func(t pollT, q rowQuerier) bool { return finalDeletionWaitsForRequestLock(t, q, 1) }},
		{"same surplus check due for retry", func(t pollT, q rowQuerier) bool { return surplusCheckDue(t, q, generation) }},
	}
}

// onlyConnectionPool returns a pool with one connection to the database of
// pool, so a test can hold the only checkout.
func onlyConnectionPool(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config()
	cfg.MaxConns, cfg.MinConns = 1, 0
	one, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(one.Close)
	return one
}

// TestSQLObservationsReportDeadlineWhileCheckoutIsHeld holds the only
// connection of the pool past a short polling window. Each SQL observation of
// the fixtures must end at the window, with a diagnostic that names the
// condition and the deadline, while the parent test context is still live.
func TestSQLObservationsReportDeadlineWhileCheckoutIsHeld(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	for _, tc := range observationQueries() {
		t.Run(tc.condition, func(t *testing.T) {
			t.Parallel()
			pool := onlyConnectionPool(t, database.Pool)
			held, err := pool.Acquire(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			// The release is registered after the pool's Close, so it runs
			// first and a failed assertion cannot block the pool teardown.
			released := false
			release := func() {
				if !released {
					released = true
					held.Release()
				}
			}
			t.Cleanup(release)
			defer release()

			rt := &recordT{ctx: t.Context(), failed: make(chan string, 1)}
			msg, took := runPoll(t, rt, 10*time.Second, func() {
				eventuallyWithin(rt, 300*time.Millisecond, tc.condition, func() bool { return tc.run(rt, pool) })
			})
			if !strings.Contains(msg, tc.condition) || !strings.Contains(msg, "deadline exceeded") {
				t.Fatalf("diagnostic %q does not name the condition %q and the deadline", msg, tc.condition)
			}
			if took > 3*time.Second {
				t.Fatalf("polling returned after %v, want about the 300ms window", took)
			}
			if err := t.Context().Err(); err != nil {
				t.Fatalf("the parent test context ended: %v", err)
			}
		})
	}
}

// TestSQLObservationsWithoutPollingUseTestContext checks the fallback of the
// helpers outside a polling helper: they run on the test context and report
// a failure as an observation failure.
func TestSQLObservationsWithoutPollingUseTestContext(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	pool := onlyConnectionPool(t, database.Pool)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rt := &recordT{ctx: ctx, failed: make(chan string, 1)}
	msg, _ := runPoll(t, rt, 10*time.Second, func() {
		surplusCheckDue(rt, pool, api.NewID())
	})
	if !strings.Contains(msg, "observation failed") || !strings.Contains(msg, "context canceled") {
		t.Fatalf("diagnostic %q does not report the canceled test context", msg)
	}
}

// TestSQLObservationsKeepRowState seeds the rows that the fixtures read and
// checks that a timely read evaluates the same state as before: an absent or
// incomplete registration keeps polling until the expected one appears, an
// absent surplus check is an empty generation, and a retry becomes due.
func TestSQLObservationsKeepRowState(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	pool := w.env.DB.Pool
	exec := func(t pollT, sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			observeFatal(t, err)
		}
	}
	runnerID, profileID := api.NewID(), api.NewID()
	var installationID string
	if err := pool.QueryRow(t.Context(), "SELECT installation_id::text FROM github_installations WHERE github_installation_id = 501").Scan(&installationID); err != nil {
		t.Fatal(err)
	}

	t.Run("registration retries until the expected label and ID", func(t *testing.T) {
		t.Parallel()
		rt := &recordT{ctx: t.Context(), failed: make(chan string, 1)}
		calls := 0
		var absentBefore bool
		msg, _ := runPoll(t, rt, 15*time.Second, func() {
			absentBefore = registrationHasLabel(rt, pool, runnerID, renamedLabel)
			exec(rt, `INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state, idempotency_key, create_request, create_time, update_time, change_seq)
				VALUES ($1, $2, $3, 1, 1, 1, $4, '\x', now(), now(), 0)`, runnerID, w.org.ID, profileID, api.NewID())
			// The first registration has the former label and no GitHub ID.
			exec(rt, "INSERT INTO github_runners (runner_id, organization_id, github_installation_id, github_label) VALUES ($1, $2, 501, $3)", runnerID, w.org.ID, reusedGitHubLabel)
			eventuallyWithin(rt, 10*time.Second, "registration with the current label", func() bool {
				calls++
				if registrationHasLabel(rt, pool, runnerID, renamedLabel) {
					return true
				}
				if calls == 1 {
					// The label alone is incomplete without the GitHub ID.
					exec(rt, "UPDATE github_runners SET github_label = $2 WHERE runner_id = $1", runnerID, renamedLabel)
				} else if calls == 2 {
					exec(rt, "UPDATE github_runners SET github_runner_id = 77 WHERE runner_id = $1", runnerID)
				}
				return false
			})
		})
		if msg != "" || absentBefore || calls != 3 {
			t.Fatalf("failure %q, absent row observed as registered = %v, polls = %d, want an empty miss and three polls", msg, absentBefore, calls)
		}
	})

	t.Run("late registration cleanup and removal", func(t *testing.T) {
		t.Parallel()
		id := api.NewID()
		exec(t, `INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state, idempotency_key, create_request, create_time, update_time, change_seq)
			VALUES ($1, $2, $3, 1, 1, 1, $4, '\x', now(), now(), 0)`, id, w.org.ID, profileID, api.NewID())
		exec(t, "INSERT INTO github_runners (runner_id, organization_id, github_installation_id, github_label) VALUES ($1, $2, 501, $3)", id, w.org.ID, reusedGitHubLabel)
		if lateRegistrationCleanupPending(t, pool, id) || lateRegistrationRemoved(t, pool, id) {
			t.Fatal("a registration without a GitHub ID was reported as late")
		}
		exec(t, "UPDATE github_runners SET github_runner_id = 78 WHERE runner_id = $1", id)
		exec(t, "UPDATE runners SET sandbox_cleanup = true WHERE runner_id = $1", id)
		if !lateRegistrationCleanupPending(t, pool, id) || lateRegistrationRemoved(t, pool, id) {
			t.Fatal("a recorded late registration was not pending cleanup")
		}
		exec(t, "UPDATE github_runners SET registration_removed = true WHERE runner_id = $1", id)
		if lateRegistrationCleanupPending(t, pool, id) || !lateRegistrationRemoved(t, pool, id) {
			t.Fatal("a removed late registration was still pending cleanup")
		}
	})

	t.Run("surplus acknowledgment and retry", func(t *testing.T) {
		t.Parallel()
		generation := api.NewID()
		if got := pendingSurplusGenerationOf(t, pool, w.org.ID); got != "" || surplusChecksPending(t, pool, w.org.ID) {
			t.Fatalf("pending generation %q before any check, want an empty generation", got)
		}
		exec(t, "INSERT INTO github_surplus_checks (installation_id, runner_profile_id, organization_id, generation, check_after) VALUES ($1, $2, $3, $4, now() + interval '1 hour')",
			installationID, profileID, w.org.ID, generation)
		if got := pendingSurplusGenerationOf(t, pool, w.org.ID); got != generation || !surplusChecksPending(t, pool, w.org.ID) {
			t.Fatalf("pending generation %q, want %q", got, generation)
		}
		if surplusCheckDue(t, pool, generation) {
			t.Fatal("a check with a future check_after was due")
		}
		exec(t, "UPDATE github_surplus_checks SET check_after = now() - interval '1 second' WHERE generation = $1", generation)
		if !surplusCheckDue(t, pool, generation) {
			t.Fatal("a check with a past check_after was not due")
		}
		exec(t, "DELETE FROM github_surplus_checks WHERE generation = $1", generation)
		if got := pendingSurplusGenerationOf(t, pool, w.org.ID); got != "" || surplusChecksPending(t, pool, w.org.ID) {
			t.Fatalf("pending generation %q after the acknowledgment, want an empty generation", got)
		}
	})
}
