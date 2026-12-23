// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// rowQuerier is the part of a pgx pool that the SQL observations use.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// The observations below read fixture state from PostgreSQL inside an
// eventually or stays condition. They run on observeCtx, so the connection
// checkout and the query end at the polling deadline and the helper reports
// the fixture condition instead of waiting for a busy pool. Outside a polling
// helper observeCtx is the test context. A SQL error, including the deadline,
// is reported through observeFatal, which names the condition inside a polling
// helper.

// lateRegistrationCleanupPending reports whether GitHub recorded the late
// registration of the runner and the runner still has to remove it.
func lateRegistrationCleanupPending(t pollT, q rowQuerier, runnerID string) bool {
	t.Helper()
	var pending bool
	if err := q.QueryRow(observeCtx(t), `SELECT r.sandbox_cleanup AND g.github_runner_id IS NOT NULL AND NOT g.registration_removed
			FROM runners r JOIN github_runners g USING (runner_id) WHERE r.runner_id = $1`, runnerID).Scan(&pending); err != nil {
		observeFatal(t, err)
	}
	return pending
}

// lateRegistrationCleanupState reads the cleanup records of a runner whose
// GitHub registration arrives late. The GitHub runner ID is 0 until the late
// result is committed.
func lateRegistrationCleanupState(t pollT, q rowQuerier, runnerID string) (githubID int64, pending, removed bool) {
	t.Helper()
	if err := q.QueryRow(observeCtx(t), `SELECT COALESCE(g.github_runner_id, 0), r.sandbox_cleanup, g.registration_removed
			FROM runners r JOIN github_runners g USING (runner_id) WHERE r.runner_id = $1`, runnerID).Scan(&githubID, &pending, &removed); err != nil {
		observeFatal(t, err)
	}
	return githubID, pending, removed
}

// finalDeletionWaitsForRequestLock reports whether the statement of the final
// organization deletion transaction that locks open requests waits for the
// backend blockerPID.
func finalDeletionWaitsForRequestLock(t pollT, q rowQuerier, blockerPID uint32) bool {
	t.Helper()
	var waiting int
	if err := q.QueryRow(observeCtx(t), `SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))
			AND query LIKE '%FROM requests WHERE organization_id%ORDER BY request_id FOR UPDATE%'`, blockerPID).Scan(&waiting); err != nil {
		observeFatal(t, err)
	}
	return waiting > 0
}

// registrationHasLabel reports whether the runner registered with a GitHub ID
// under label. A missing row or an incomplete registration is an ordinary
// miss that the caller retries while time remains.
func registrationHasLabel(t pollT, q rowQuerier, runnerID, label string) bool {
	t.Helper()
	var stored string
	var githubID *int64
	err := q.QueryRow(observeCtx(t), "SELECT github_label, github_runner_id FROM github_runners WHERE runner_id = $1", runnerID).Scan(&stored, &githubID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if err != nil {
		observeFatal(t, err)
	}
	return stored == label && githubID != nil
}

// lateRegistrationRemoved reports whether the runner recorded the late GitHub
// registration and removed it.
func lateRegistrationRemoved(t pollT, q rowQuerier, runnerID string) bool {
	t.Helper()
	var removed bool
	if err := q.QueryRow(observeCtx(t), "SELECT github_runner_id IS NOT NULL AND registration_removed FROM github_runners WHERE runner_id = $1", runnerID).
		Scan(&removed); err != nil {
		observeFatal(t, err)
	}
	return removed
}

// surplusChecksPending reports whether the organization still has a surplus
// check that no reconciliation acknowledged.
func surplusChecksPending(t pollT, q rowQuerier, organizationID string) bool {
	t.Helper()
	var pending bool
	if err := q.QueryRow(observeCtx(t), "SELECT EXISTS (SELECT FROM github_surplus_checks WHERE organization_id = $1)", organizationID).Scan(&pending); err != nil {
		observeFatal(t, err)
	}
	return pending
}

// pendingSurplusGenerationOf returns the generation of the pending surplus
// check of the organization, or "" when no check is pending.
func pendingSurplusGenerationOf(t pollT, q rowQuerier, organizationID string) string {
	t.Helper()
	var id string
	err := q.QueryRow(observeCtx(t), "SELECT generation::text FROM github_surplus_checks WHERE organization_id = $1", organizationID).Scan(&id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		observeFatal(t, err)
	}
	return id
}

// surplusCheckDue reports whether the surplus check of the generation is due
// for its retry.
func surplusCheckDue(t pollT, q rowQuerier, generation string) bool {
	t.Helper()
	var due bool
	if err := q.QueryRow(observeCtx(t), "SELECT check_after <= now() FROM github_surplus_checks WHERE generation = $1", generation).Scan(&due); err != nil {
		observeFatal(t, err)
	}
	return due
}
