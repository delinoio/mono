// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

const (
	surplusBatchSize    = 16
	surplusCheckTimeout = 30 * time.Second
	// surplusDeferredLimit bounds the memory of unacknowledged checks. A
	// check that falls off the oldest end loses its place behind the other
	// checks, and the sweep cursor of surplusDeferrals keeps such checks from
	// outranking checks that no pass has attempted yet.
	surplusDeferredLimit = 1024
)

// surplusDeferrals remembers the checks that a pass could neither process nor
// acknowledge, such as a pool whose worker lock another session holds or whose
// acknowledgment timed out on a locked row. Those rows stay due, so with
// the plain due order the same earliest rows would fill every batch and starve
// later due pools. A deferred check keeps its row and is only tried after
// every check that is not deferred, the least recently attempted one first.
// The state lives in memory: a lease holder that starts without it only repeats
// the attempts. The key includes the generation, so a new delivery makes the
// check ordinary again.
//
// The memory holds surplusDeferredLimit keys. When more checks stay unsettled,
// the oldest keys fall off, and their rows would sort ahead of due rows that no
// pass has attempted, because they keep an earlier due position. The
// deferrals therefore also keep a sweep cursor, the due position of the last
// check that came from the non-deferred part of the queue. While the memory
// is full, that part is served round-robin from the cursor and wraps to the
// start after the last row, so every due check gets an attempt even if more
// than surplusDeferredLimit checks stay unsettled. Below the limit no key has
// to fall off, and the plain due order applies.
type surplusDeferrals struct {
	mu        sync.Mutex
	keys      []string
	cursor    surplusPosition
	cursorSet bool
}

// surplusPosition is the due order of a check: its due time, then its
// generation.
type surplusPosition struct {
	checkAfter time.Time
	generation string
}

// surplusOrder is the snapshot that a pass uses to select its batch.
type surplusOrder struct {
	// keys are the deferred checks, least recently attempted first.
	keys []string
	// sweep reports that the non-deferred checks come in rotation from after
	// cursor, wrapping around to the earliest due check.
	sweep  bool
	cursor surplusPosition
}

func surplusDeferralKey(check surplusCheck) string {
	return check.installationID + ":" + check.profileID + ":" + check.generation
}

// order returns the deferred keys, least recently attempted first, and the
// sweep of the non-deferred checks.
func (d *surplusDeferrals) order() surplusOrder {
	d.mu.Lock()
	defer d.mu.Unlock()
	order := surplusOrder{keys: slices.Clone(d.keys)}
	if d.cursorSet && len(d.keys) >= surplusDeferredLimit {
		order.sweep = true
		order.cursor = d.cursor
	}
	return order
}

// record moves the check to the back of the queue when it was deferred and
// forgets it otherwise. A check that came from the non-deferred part of the
// queue also moves the sweep cursor to its due position.
func (d *surplusDeferrals) record(check surplusCheck, deferred bool) {
	key := surplusDeferralKey(check)
	d.mu.Lock()
	defer d.mu.Unlock()
	if !slices.Contains(d.keys, key) {
		d.cursor = surplusPosition{checkAfter: check.checkAfter, generation: check.generation}
		d.cursorSet = true
	}
	d.keys = slices.DeleteFunc(d.keys, func(k string) bool { return k == key })
	if !deferred {
		return
	}
	d.keys = append(d.keys, key)
	if extra := len(d.keys) - surplusDeferredLimit; extra > 0 {
		d.keys = slices.Delete(d.keys, 0, extra)
	}
}

type surplusCheck struct {
	installationID string
	profileID      string
	organizationID string
	generation     string
	checkAfter     time.Time
	trimSurplus    bool
}

// A new job delivery replaces the generation so a running worker cannot
// acknowledge the new check. Keep any pending completion's trimming request.
func scheduleSurplusCheck(ctx context.Context, tx pgx.Tx, inst *Installation, profileID string, trimSurplus bool) error {
	_, err := tx.Exec(ctx, `INSERT INTO github_surplus_checks (installation_id, runner_profile_id, organization_id, generation, trim_surplus)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (installation_id, runner_profile_id)
		DO UPDATE SET generation = EXCLUDED.generation,
			trim_surplus = github_surplus_checks.trim_surplus OR EXCLUDED.trim_surplus,
			check_after = CASE WHEN EXCLUDED.trim_surplus THEN EXCLUDED.check_after ELSE github_surplus_checks.check_after END`,
		inst.ID, profileID, inst.OrganizationID, api.NewID(), trimSurplus)
	return err
}

// runSurplusChecks checks for work on lease acquisition and while held.
func (l *Layer) runSurplusChecks(ctx context.Context) error {
	t := time.NewTicker(l.timing.SurplusInterval)
	defer t.Stop()
	for {
		l.CheckSurplusOnce(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// CheckSurplusOnce processes a bounded batch of due pool checks. Checks that an
// earlier pass could not settle come after all other due checks, so they
// cannot fill every batch. When more checks stay unsettled than the memory of
// surplusDeferrals holds, the other due checks come in rotation, so a later
// check still gets its attempt. Only the lease component calls it in
// production.
func (l *Layer) CheckSurplusOnce(ctx context.Context) {
	order := l.surplusDeferred.order()
	// The zero position is only a placeholder while the sweep is off.
	cursor := order.cursor
	if !order.sweep {
		cursor = surplusPosition{generation: "00000000-0000-0000-0000-000000000000"}
	}
	rows, err := l.svc.DB.Pool.Query(ctx, `SELECT installation_id::text, runner_profile_id::text, organization_id::text, generation::text, check_after, trim_surplus
		FROM github_surplus_checks WHERE check_after <= now()
		ORDER BY array_position($2::text[], installation_id::text || ':' || runner_profile_id::text || ':' || generation::text) NULLS FIRST,
			($3::boolean AND (check_after, generation) <= ($4::timestamptz, $5::uuid)),
			check_after, generation LIMIT $1`, surplusBatchSize, order.keys, order.sweep, cursor.checkAfter, cursor.generation)
	if err == nil {
		var checks []surplusCheck
		checks, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (surplusCheck, error) {
			var check surplusCheck
			err := row.Scan(&check.installationID, &check.profileID, &check.organizationID, &check.generation, &check.checkAfter, &check.trimSurplus)
			return check, err
		})
		if err == nil {
			for _, check := range checks {
				if ctx.Err() != nil {
					return
				}
				l.processSurplusCheck(ctx, check)
			}
			return
		}
	}
	if ctx.Err() == nil {
		l.svc.Logger.WarnContext(ctx, "github_surplus_list_failed", slog.Any("error", err))
	}
}

const (
	surplusCheckKey       = " WHERE installation_id = $1 AND runner_profile_id = $2"
	surplusClaimExistsSQL = "SELECT EXISTS (SELECT FROM github_surplus_checks WHERE claimed_runner_id = $1)"
)

// lockSurplusPool serializes request insertion with the capacity check.
// Both callers already hold the organization, installation and profile locks.
func lockSurplusPool(ctx context.Context, tx pgx.Tx, installationID, profileID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(
		hashtextextended('sandrun.github-surplus-pool:' || $1::text || ':' || $2::text, 0))`, installationID, profileID)
	return err
}

// processSurplusCheck records whether the pass settled the check: acknowledged
// it, or moved or removed its row. An unsettled check goes behind the other due
// checks of the next pass.
func (l *Layer) processSurplusCheck(ctx context.Context, check surplusCheck) {
	settled := l.checkSurplus(ctx, check)
	if ctx.Err() == nil {
		l.surplusDeferred.record(check, !settled)
	}
}

func (l *Layer) checkSurplus(ctx context.Context, check surplusCheck) bool {
	checkCtx, cancel := context.WithTimeout(ctx, surplusCheckTimeout)
	defer cancel()

	// A session lock prevents overlapping checks from issuing GitHub calls
	// for the same claim, including across a lease handover. Separate it
	// from the transaction lock used by request insertion. Use a dedicated
	// session so closing it releases the lock and provider I/O takes no pool
	// slot or row lock. The session endpoint keeps the lock on one server
	// session, which a transaction pooler does not.
	conn, err := l.svc.DB.ConnectSession(checkCtx)
	if err != nil {
		l.logSurplusError(checkCtx, check, "github_surplus_failed", "", err)
		return false
	}
	defer l.closeSurplusSession(ctx, check, conn)
	var locked bool
	err = conn.QueryRow(checkCtx, `SELECT pg_try_advisory_lock(
		hashtextextended('sandrun.github-surplus-worker:' || $1::text || ':' || $2::text, 0))`, check.installationID, check.profileID).Scan(&locked)
	if err != nil {
		l.logSurplusError(checkCtx, check, "github_surplus_failed", "", err)
		return false
	}
	if !locked {
		// Another session holds the claim and acknowledges it. Keep the row,
		// which this pass must not change, but try it after the other checks.
		return false
	}
	complete := l.removeSurplus(checkCtx, conn, check) && checkCtx.Err() == nil

	// A job delivery can replace the generation while provider I/O runs.
	// Neither acknowledgment nor delay may change that newer check.
	const key = surplusCheckKey + " AND generation = $3"
	args := []any{check.installationID, check.profileID, check.generation}
	query := "DELETE FROM github_surplus_checks" + key
	if !complete {
		// Move a failing pool past other due pools so it cannot monopolize
		// the batch. A new completion makes the check due immediately.
		query = "UPDATE github_surplus_checks SET check_after = now() + $4::bigint * interval '1 microsecond'" + key
		args = append(args, l.timing.SurplusInterval.Microseconds())
	}
	// Bound the statement by a child of the lease context, not checkCtx, so it
	// still runs after the check used its whole budget. A row locked by
	// another session then leaves the generation queued for a later pass
	// instead of stalling every pool behind this one.
	ackCtx, ackCancel := context.WithTimeout(ctx, l.timing.SurplusAckTimeout)
	defer ackCancel()
	if err := l.acknowledgeSurplus(ackCtx, conn, query, args); err != nil {
		l.logSurplusError(ctx, check, "github_surplus_update_failed", "", err)
		return false
	}
	return true
}

// closeSurplusSession closes the claim session, which releases its advisory
// lock. pgx writes a Terminate message before it closes the socket, and that
// write can block on a stalled connection. The check context can already be
// expired here and the lease context canceled, so bound the close by its own
// deadline, detached from their cancellation. pgx closes the socket when that
// deadline passes.
func (l *Layer) closeSurplusSession(ctx context.Context, check surplusCheck, conn *pgx.Conn) {
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l.timing.SurplusCloseTimeout)
	defer cancel()
	err := conn.Close(closeCtx)
	if closeCtx.Err() != nil {
		l.svc.Logger.WarnContext(closeCtx, "github_surplus_session_close_timed_out", slog.String("organization_id", check.organizationID),
			slog.String("runner_profile_id", check.profileID), slog.Any("error", err))
	}
}

// acknowledgeSurplus runs the generation-checked statement on the claim
// session. A timed-out or terminated check closes that session, and the
// statement would then fail and leave the check first in line for every later
// batch. The statement needs no advisory lock, so a closed session falls back
// to the pool; the generation predicate still protects a newer check.
func (l *Layer) acknowledgeSurplus(ctx context.Context, conn *pgx.Conn, query string, args []any) error {
	if !conn.IsClosed() {
		_, err := conn.Exec(ctx, query, args...)
		if err == nil || !conn.IsClosed() {
			return err
		}
	}
	_, err := l.svc.DB.Pool.Exec(ctx, query, args...)
	return err
}

func (l *Layer) logSurplusError(ctx context.Context, check surplusCheck, event, runnerID string, err error) {
	if ctx.Err() == nil {
		l.svc.Logger.WarnContext(ctx, event, slog.String("organization_id", check.organizationID),
			slog.String("runner_profile_id", check.profileID), slog.String("runner_id", runnerID), slog.Any("error", err))
	}
}

type surplusRemoval struct {
	installation   *Installation
	runnerID       string
	registrationID int64
	recover        bool
}

// removeSurplus returns true once the check can be acknowledged.
func (l *Layer) removeSurplus(ctx context.Context, conn *pgx.Conn, check surplusCheck) bool {
	inst, err := l.installation(ctx, conn, check.organizationID, check.installationID, lockNone)
	if connect.CodeOf(err) == connect.CodeNotFound || (err == nil && !inst.Active()) {
		return true
	}
	if err != nil {
		l.logSurplusError(ctx, check, "github_surplus_failed", "", err)
		return false
	}
	// Keep old-label retirement independent. Resolve an existing claim even
	// if a rename prevents us from claiming more surplus on this pass.
	renameComplete := l.retireRenamed(ctx, check.organizationID, check.profileID, inst.PoolKey())
	refused := []string{}
	for ctx.Err() == nil {
		removal, err := l.claimSurplus(ctx, conn, check, check.trimSurplus && renameComplete, refused)
		if err != nil {
			l.logSurplusError(ctx, check, "github_surplus_failed", "", err)
			return false
		}
		if removal == nil {
			return renameComplete
		}
		if removal.registrationID == 0 {
			// No registration was recorded under the row lock. The
			// transaction already moved the runner to DELETING.
			l.surplusRunnerChanged(check, removal.runnerID)
			continue
		}
		busy, err := l.removeSurplusRegistration(ctx, conn, check, removal)
		if err != nil {
			l.logSurplusError(ctx, check, "github_surplus_delete_failed", removal.runnerID, err)
			return false
		}
		if busy {
			refused = append(refused, removal.runnerID)
		}
		if removal.recover && !busy && renameComplete {
			// The first scan skipped the claimed runner. Recovery can clear
			// its claim without deleting it when queued demand has changed.
			renameComplete = l.retireRenamed(ctx, check.organizationID, check.profileID, inst.PoolKey())
		}
	}
	return false
}

func (l *Layer) lockSurplusProfile(ctx context.Context, tx pgx.Tx, check surplusCheck, inst *Installation) (*profile.Profile, error) {
	if err := profile.LockShare(ctx, tx, check.organizationID, check.profileID); err != nil {
		if connect.CodeOf(err) != connect.CodeNotFound {
			l.logSurplusError(ctx, check, "github_surplus_profile_read_failed", "", err)
		}
		return nil, err
	}
	if err := lockSurplusPool(ctx, tx, inst.ID, check.profileID); err != nil {
		return nil, err
	}
	p, err := l.profiles.Get(ctx, tx, check.organizationID, check.profileID)
	if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
		l.logSurplusError(ctx, check, "github_surplus_profile_read_failed", "", err)
	}
	return p, err
}

var surplusIdleStates = []int16{
	int16(sandrunv1.RunnerState_RUNNER_STATE_CREATING),
	int16(sandrunv1.RunnerState_RUNNER_STATE_PREPARING),
	int16(sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK),
}

// surplusCapacity locks the eligible idle runners in ID order and measures
// capacity against all queued demand. A runner with a committed removal marker
// cannot take a job, so it is not spare capacity, with or without a recorded
// GitHub runner ID: a first JIT attempt whose ID write failed commits the
// marker without one, and the runner stays idle until the start failure is
// recorded. Unlink can also commit a marker after the rename scan and before
// this claim. Counting such a runner would let the claim remove the only
// runner that can still take a job. A runner that GitHub refused to remove
// during this pass took a job, so it is not spare capacity either: leave it locked
// but out of the count so it cannot justify removing another runner. The
// caller holds the pool lock until it commits any claim, so matching
// insertion cannot change that decision.
func surplusCapacity(ctx context.Context, tx pgx.Tx, inst *Installation, p *profile.Profile, refused []string) (candidate string, spare int, err error) {
	err = tx.QueryRow(ctx, `WITH idle AS MATERIALIZED (
		SELECT r.runner_id, r.create_time FROM runners r LEFT JOIN github_runners g USING (runner_id)
		WHERE r.organization_id = $1 AND r.runner_profile_id = $2 AND r.pool_key = $3
		  AND r.request_id IS NULL AND r.state = ANY($4)
		  AND (g.runner_id IS NULL OR lower(g.github_label) = lower($5))
		  AND (g.runner_id IS NULL OR g.registered_runner_group_id IN (0, $8))
		  AND NOT EXISTS (SELECT FROM github_surplus_checks WHERE claimed_runner_id = r.runner_id)
		  AND NOT EXISTS (SELECT FROM github_runners d
			WHERE d.runner_id = r.runner_id AND d.registration_removed)
		ORDER BY r.runner_id FOR UPDATE OF r
	)
	SELECT COALESCE((SELECT runner_id::text FROM idle WHERE runner_id::text <> ALL($6)
		ORDER BY create_time DESC, runner_id DESC LIMIT 1), ''),
		(SELECT count(*) FROM idle WHERE runner_id::text <> ALL($6)) - (SELECT count(*) FROM requests
			WHERE organization_id = $1 AND runner_profile_id = $2 AND pool_key = $3 AND state = $7)`,
		inst.OrganizationID, p.ID, inst.PoolKey(), surplusIdleStates, p.GitHubLabel(), refused,
		int16(sandrunv1.RequestState_REQUEST_STATE_QUEUED), inst.RunnerGroupID).Scan(&candidate, &spare)
	return candidate, spare, err
}

func (l *Layer) claimSurplus(ctx context.Context, conn *pgx.Conn, check surplusCheck, allowNew bool, refused []string) (*surplusRemoval, error) {
	var removal *surplusRemoval
	err := db.InTxWithContexts(ctx, ctx, conn.Begin, func(tx pgx.Tx) error {
		inst, err := l.lockIdleRunnerInstallation(ctx, tx, check.organizationID, &Installation{ID: check.installationID})
		if err != nil || inst == nil || !inst.Active() {
			return err
		}
		next := surplusRemoval{installation: inst}
		err = tx.QueryRow(ctx, `SELECT COALESCE(claimed_runner_id::text, ''), COALESCE(claimed_registration_id, 0)
			FROM github_surplus_checks`+surplusCheckKey+" AND generation = $3",
			check.installationID, check.profileID, check.generation).Scan(&next.runnerID, &next.registrationID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if next.runnerID != "" {
			next.recover = true
			removal = &next
			return nil
		}
		if !allowNew {
			return nil
		}
		p, err := l.lockSurplusProfile(ctx, tx, check, inst)
		if err != nil {
			return err
		}
		id, spare, err := surplusCapacity(ctx, tx, inst, p, refused)
		if err != nil || id == "" || spare <= int(p.WarmCount) {
			return err
		}
		next.runnerID = id
		reg, err := l.registration(ctx, tx, id)
		if err != nil {
			return err
		}
		if reg == nil || reg.removed || reg.githubRunnerID == 0 {
			r, err := l.engine.DeleteIdleRunnerTx(ctx, tx, check.organizationID, id, sandrunv1.RunnerEndReason_RUNNER_END_REASON_SURPLUS)
			if r != nil {
				removal = &next
			}
			return err
		}
		if !l.Configured() || reg.githubInstallationID != inst.GitHubID {
			return nil
		}
		next.registrationID = reg.githubRunnerID
		tag, err := tx.Exec(ctx, "UPDATE github_surplus_checks SET claimed_runner_id = $4, claimed_registration_id = $5"+
			surplusCheckKey+" AND generation = $3", check.installationID, check.profileID, check.generation, id, next.registrationID)
		if tag.RowsAffected() == 1 {
			removal = &next
		}
		return err
	})
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil, nil
	}
	return removal, err
}

// removeSurplusRegistration makes provider calls after the claim commits. A
// recovered claim first checks the exact registration. If it still exists,
// the worker must commit a fresh capacity check before trying to remove it.
func (l *Layer) removeSurplusRegistration(ctx context.Context, conn *pgx.Conn, check surplusCheck, removal *surplusRemoval) (bool, error) {
	if !l.Configured() {
		return false, errors.New("the GitHub App is not configured")
	}
	inst := removal.installation
	if removal.recover {
		found, err := l.runnerRegistered(ctx, inst, removal.registrationID)
		if err != nil {
			return false, err
		}
		if !found {
			return false, l.finishSurplusRemoval(ctx, conn, check, removal, true)
		}
		retry, err := l.retrySurplusRemoval(ctx, conn, check, removal)
		if err != nil || !retry {
			return false, err
		}
	}
	err := l.deleteRunnerByID(ctx, inst, removal.registrationID)
	if errors.Is(err, githubapi.ErrRunnerRefused) {
		l.svc.Logger.InfoContext(ctx, "github_runner_removal_refused", slog.String("organization_id", check.organizationID),
			slog.String("runner_id", removal.runnerID), slog.Int64("github_runner_id", removal.registrationID))
		return true, l.finishSurplusRemoval(ctx, conn, check, removal, false)
	}
	if err != nil {
		return false, err
	}
	return false, l.finishSurplusRemoval(ctx, conn, check, removal, true)
}

func (l *Layer) retrySurplusRemoval(ctx context.Context, conn *pgx.Conn, check surplusCheck, removal *surplusRemoval) (bool, error) {
	retry := false
	err := db.InTxWithContexts(ctx, ctx, conn.Begin, func(tx pgx.Tx) error {
		inst, err := l.lockIdleRunnerInstallation(ctx, tx, check.organizationID, removal.installation)
		if err != nil || inst == nil || !inst.Active() {
			return err
		}
		p, err := l.lockSurplusProfile(ctx, tx, check, inst)
		if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
			return err
		}
		if p != nil {
			_, spare, err := surplusCapacity(ctx, tx, inst, p, []string{})
			if err != nil {
				return err
			}
			if spare >= int(p.WarmCount) {
				idle, same, err := l.lockClaimedRunner(ctx, tx, check, removal)
				if err != nil {
					return err
				}
				if idle && same {
					removal.installation = inst
					retry = true
					return nil
				}
			}
		}
		return clearSurplusClaim(ctx, tx, check, removal)
	})
	return retry, err
}

// lockClaimedRunner uses the lock that registration publication and job
// assignment take. Only the claimed registration may authorize deletion.
func (l *Layer) lockClaimedRunner(ctx context.Context, tx pgx.Tx, check surplusCheck, removal *surplusRemoval) (idle, same bool, err error) {
	err = tx.QueryRow(ctx, `SELECT request_id IS NULL AND state = ANY($5) FROM runners
		WHERE runner_id = $1 AND organization_id = $2 AND runner_profile_id = $3 AND pool_key = $4 FOR UPDATE`,
		removal.runnerID, check.organizationID, check.profileID, removal.installation.PoolKey(), surplusIdleStates).Scan(&idle)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	reg, err := l.registration(ctx, tx, removal.runnerID)
	same = reg != nil && reg.githubInstallationID == removal.installation.GitHubID && reg.githubRunnerID == removal.registrationID
	return idle, same, err
}

func clearSurplusClaim(ctx context.Context, tx pgx.Tx, check surplusCheck, removal *surplusRemoval) error {
	// A newer completion may replace the check generation but keeps the
	// same claim. Clear the claim by its identity without acknowledging it.
	_, err := tx.Exec(ctx, "UPDATE github_surplus_checks SET claimed_runner_id = NULL, claimed_registration_id = NULL"+
		surplusCheckKey+" AND claimed_runner_id = $3 AND claimed_registration_id = $4",
		check.installationID, check.profileID, removal.runnerID, removal.registrationID)
	return err
}

func (l *Layer) finishSurplusRemoval(ctx context.Context, conn *pgx.Conn, check surplusCheck, removal *surplusRemoval, removed bool) error {
	deleting := false
	err := db.InTxWithContexts(ctx, ctx, conn.Begin, func(tx pgx.Tx) error {
		inst, err := l.lockIdleRunnerInstallation(ctx, tx, check.organizationID, removal.installation)
		if err != nil || inst == nil || !inst.Active() {
			return err
		}
		if removed {
			idle, same, err := l.lockClaimedRunner(ctx, tx, check, removal)
			if err != nil {
				return err
			}
			if same {
				if _, err := tx.Exec(ctx, "UPDATE github_runners SET registration_removed = true WHERE runner_id = $1 AND github_runner_id = $2",
					removal.runnerID, removal.registrationID); err != nil {
					return err
				}
				if idle {
					r, err := l.engine.DeleteIdleRunnerTx(ctx, tx, check.organizationID, removal.runnerID, sandrunv1.RunnerEndReason_RUNNER_END_REASON_SURPLUS)
					if err != nil {
						return err
					}
					deleting = r != nil
				}
			}
		}
		return clearSurplusClaim(ctx, tx, check, removal)
	})
	if err == nil && deleting {
		l.surplusRunnerChanged(check, removal.runnerID)
	}
	return err
}

func (l *Layer) surplusRunnerChanged(check surplusCheck, runnerID string) {
	// The lease-scoped reconciler finishes sandbox deletion even if this
	// instance stops after committing DELETING.
	l.engine.RunnerChanged(runnerID)
	l.svc.WorkChanged(check.organizationID)
	l.svc.Logger.Info("github_surplus_runner_removed", slog.String("organization_id", check.organizationID), slog.String("runner_id", runnerID))
}
