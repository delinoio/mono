// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// retireRenamed deletes the runners of a pool that wait for a job and whose
// registration has another label than the profile now (the profile was
// renamed): jobs with the new label never go to them, but the dispatcher
// counts them as runners of the pool, so the new jobs would wait. They are
// removed with removeIdleRunner (CLEAN_UP), and the dispatcher starts
// runners with the current label. Finish any committed deregistration even
// if the profile label has since changed back. A runner whose removal GitHub
// refuses took a job of the old label and stays. A false result defers surplus
// cleanup until a later attempt.
func (l *Layer) retireRenamed(ctx context.Context, orgID, profileID, pool string) bool {
	p, err := l.profiles.Get(ctx, l.svc.DB.Pool, orgID, profileID)
	if connect.CodeOf(err) == connect.CodeNotFound {
		return true
	}
	if err != nil {
		l.svc.Logger.WarnContext(ctx, "github_renamed_runners_failed", slog.String("organization_id", orgID), slog.Any("error", err))
		return false
	}
	rows, err := l.svc.DB.Pool.Query(ctx, `SELECT r.runner_id::text FROM runners r JOIN github_runners g ON g.runner_id = r.runner_id
		WHERE r.organization_id = $1 AND r.runner_profile_id = $2 AND r.pool_key = $3 AND r.request_id IS NULL AND r.state = ANY($4)
		AND (lower(g.github_label) <> lower($5) OR (g.registration_removed AND g.github_runner_id IS NOT NULL))
		ORDER BY r.create_time, r.runner_id`, orgID, profileID, pool,
		[]int16{int16(sandrunv1.RunnerState_RUNNER_STATE_CREATING), int16(sandrunv1.RunnerState_RUNNER_STATE_PREPARING), int16(sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)},
		p.GitHubLabel())
	if err != nil {
		l.svc.Logger.WarnContext(ctx, "github_renamed_runners_failed", slog.String("organization_id", orgID), slog.Any("error", err))
		return false
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		l.svc.Logger.WarnContext(ctx, "github_renamed_runners_failed", slog.String("organization_id", orgID), slog.Any("error", err))
		return false
	}
	if len(ids) == 0 {
		return true
	}
	inst, err := l.poolInstallation(ctx, l.svc.DB.Pool, orgID, pool)
	if err != nil {
		l.svc.Logger.WarnContext(ctx, "github_renamed_runners_failed", slog.String("organization_id", orgID), slog.Any("error", err))
		return false
	}
	complete := true
	rename := &renamePool{profileID: profileID, key: pool}
	for _, id := range ids {
		deleted, err := l.removeIdleRunner(ctx, inst, orgID, id, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP, rename)
		if err != nil {
			l.svc.Logger.WarnContext(ctx, "github_renamed_runner_delete_failed", slog.String("organization_id", orgID), slog.String("runner_id", id), slog.Any("error", err))
			complete = false
			continue
		}
		if deleted {
			l.svc.Logger.InfoContext(ctx, "github_renamed_runner_removed", slog.String("organization_id", orgID), slog.String("runner_id", id))
		}
	}
	return complete
}

// renamePool identifies the profile and pool used to select rename candidates.
type renamePool struct {
	profileID    string
	key          string
	claimedLabel string // Set when a profile is trying to reuse this label.
}

// removeIdleRunner deletes a GITHUB_JOB runner of inst's pool with reason
// while it is in CREATING, PREPARING or WAITING_FOR_WORK without a request,
// and reports whether it did. It decides on the current state, not on an
// earlier snapshot: under the runner row lock that recordRegistration also
// takes, a runner with a recorded registration keeps it until GitHub
// accepted its removal (a refusal means that the runner took a job, and it
// stays), and a runner without one changes to DELETING, so its start
// records the registration later, removes it and does not start the runner
// program. Without an ACTIVE installation (or a GitHub App configuration),
// a registered runner stays.
func (l *Layer) removeIdleRunner(ctx context.Context, inst *Installation, orgID, runnerID string, reason sandrunv1.RunnerEndReason, rename *renamePool) (bool, error) {
	// Two rounds: the registration removal, then the deletion.
	for range 2 {
		registered := false
		var d *work.Runner
		err := l.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
			current, err := l.lockIdleRunnerInstallation(ctx, tx, orgID, inst)
			if err != nil {
				return err
			}
			if reason == sandrunv1.RunnerEndReason_RUNNER_END_REASON_SURPLUS && (current == nil || !current.Active()) {
				return nil
			}
			if reason == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED {
				// The dispatcher chose this runner from a snapshot taken
				// before its provider calls. Queued demand can have arrived
				// since, so decide on the current demand.
				needed, err := l.warmRunnerCoversDemand(ctx, tx, current, orgID, runnerID)
				if err != nil || needed {
					return err
				}
			}
			reg, idle, err := l.idleRunnerRegistration(ctx, tx, orgID, runnerID, lockUpdate, rename)
			if err != nil || !idle {
				return err
			}
			var claimed bool
			if err := tx.QueryRow(ctx, surplusClaimExistsSQL, runnerID).Scan(&claimed); err != nil || claimed {
				return err
			}
			if reg != nil && !reg.removed && reg.githubRunnerID != 0 {
				registered = true
				return nil
			}
			d, err = l.engine.DeleteIdleRunnerTx(ctx, tx, orgID, runnerID, reason)
			return err
		})
		if connect.CodeOf(err) == connect.CodeNotFound {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !registered {
			if d == nil {
				return false, nil
			}
			l.engine.RunnerChanged(d.ID)
			// The lease-scoped reconciler can finish surplus deletion even
			// if this instance stops after committing DELETING.
			if reason != sandrunv1.RunnerEndReason_RUNNER_END_REASON_SURPLUS {
				l.engine.DeleteSandboxOf(ctx, orgID, d.ID)
			}
			l.svc.WorkChanged(orgID)
			return true, nil
		}
		if !l.Configured() || inst == nil {
			return false, nil
		}
		// Keep the installation active during GitHub I/O. Job deliveries
		// can still take the installation share lock and update the runner.
		removed := false
		err = l.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
			current, err := l.lockIdleRunnerInstallation(ctx, tx, orgID, inst)
			if err != nil || current == nil || !current.Active() {
				return err
			}
			var claimed bool
			if err := tx.QueryRow(ctx, surplusClaimExistsSQL, runnerID).Scan(&claimed); err != nil || claimed {
				return err
			}
			if rename != nil {
				// Recheck under the profile lock, which stays held through
				// deregistration. Job deliveries can still update the runner.
				reg, idle, err := l.idleRunnerRegistration(ctx, tx, orgID, runnerID, lockNone, rename)
				if err != nil || !idle || reg.githubRunnerID == 0 {
					return err
				}
				if !reg.removed {
					refused, err := l.removeKnownRegistration(ctx, tx, current, runnerID, reg)
					if err != nil || refused {
						return err
					}
				}
				removed = true
				return nil
			}
			if reason == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED {
				// The first transaction released the pool lock before this
				// provider call, so a job can have queued since. Decide again
				// under the profile and pool locks that request insertion takes,
				// and keep the pool lock through the bounded provider call and
				// the removal marker, so no job of the pool can slip in between
				// the decision and the removal. Unrelated pools stay unlocked.
				// The runner row stays unlocked: job assignment can still take
				// it, and GitHub then refuses the removal.
				needed, err := l.warmRunnerCoversDemand(ctx, tx, current, orgID, runnerID)
				if err != nil || needed {
					return err
				}
				if _, idle, err := l.idleRunnerRegistration(ctx, tx, orgID, runnerID, lockNone, nil); err != nil || !idle {
					return err
				}
				reg, err := l.registration(ctx, tx, runnerID)
				if err != nil {
					return err
				}
				if reg == nil || reg.removed || reg.githubRunnerID == 0 {
					removed = true
					return nil
				}
				refused, err := l.removeKnownRegistrationWithin(ctx, tx, current, runnerID, reg, l.timing.WarmReclaimRemovalTimeout)
				removed = !refused
				return err
			}
			refused, err := l.removeRegistration(ctx, tx, current, runnerID)
			removed = !refused
			return err
		})
		if connect.CodeOf(err) == connect.CodeNotFound {
			return false, nil
		}
		if err != nil || !removed {
			return false, err
		}
	}
	return false, nil
}

// warmRunnerCoversDemand reports whether the idle runner is needed for the
// queued requests of its own pool (profile and pool key). It takes the
// profile and pool locks that request insertion takes, so no matching
// request can be inserted until tx ends. The runner is needed when the other
// eligible idle runners of the pool number fewer than the queued requests, so
// that the runners that remain after its removal still cover the demand. A
// runner with a surplus claim, a removed GitHub registration, a registration
// in a former runner group or one with a former profile label is not eligible:
// it cannot take a queued job of the current group and label, as the
// dispatcher's coverage rules say. The runner itself is never counted, so its own removal marker, which a
// first reclaim round commits, does not change the outcome of the second
// round. A runner that is gone or not idle is not needed here: the caller's
// idle check decides on it. A runner whose own removal marker and GitHub runner
// ID are committed is not needed either, whatever demand arrived since: GitHub
// no longer has its registration, so it cannot take a job, and the reclaim must
// finish moving it to DELETING and release its sandbox.
func (l *Layer) warmRunnerCoversDemand(ctx context.Context, tx pgx.Tx, inst *Installation, orgID, runnerID string) (bool, error) {
	var profileID, pool string
	err := tx.QueryRow(ctx, `SELECT runner_profile_id::text, coalesce(pool_key, '')
		FROM runners WHERE organization_id = $1 AND runner_id = $2`, orgID, runnerID).Scan(&profileID, &pool)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Take the profile lock before the pool lock and the runner lock, as
	// request insertion and surplus claims do.
	if err := profile.LockShare(ctx, tx, orgID, profileID); err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return false, nil
		}
		return false, err
	}
	if inst != nil {
		if err := lockSurplusPool(ctx, tx, inst.ID, profileID); err != nil {
			return false, err
		}
	}
	var deregistered bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM github_runners
		WHERE runner_id = $1 AND registration_removed AND github_runner_id IS NOT NULL)`, runnerID).Scan(&deregistered); err != nil || deregistered {
		return false, err
	}
	var others, queued int
	err = tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM runners r
			WHERE r.organization_id = $1 AND r.runner_profile_id = $2 AND r.pool_key = $3
			  AND r.runner_id::text <> $6
			  AND r.request_id IS NULL AND r.state = ANY($4)
			  AND NOT EXISTS (SELECT FROM github_surplus_checks WHERE claimed_runner_id = r.runner_id)
			  AND NOT EXISTS (SELECT FROM github_runners g
				WHERE g.runner_id = r.runner_id AND g.registration_removed AND g.github_runner_id IS NOT NULL)
			  AND NOT runner_group_stale(r.runner_id) AND NOT runner_label_stale(r.runner_id)),
		(SELECT count(*) FROM requests
			WHERE organization_id = $1 AND runner_profile_id = $2 AND pool_key = $3 AND state = $5)`,
		orgID, profileID, pool, surplusIdleStates, int16(sandrunv1.RequestState_REQUEST_STATE_QUEUED), runnerID).Scan(&others, &queued)
	return others < queued, err
}

// idleRunnerRegistration rechecks a rename candidate using the current profile
// label. Take the profile lock before the runner lock, as label publication does.
func (l *Layer) idleRunnerRegistration(ctx context.Context, tx pgx.Tx, orgID, runnerID string, lock rowLock, rename *renamePool) (*registration, bool, error) {
	var label string
	if rename != nil {
		if err := profile.LockShare(ctx, tx, orgID, rename.profileID); err != nil {
			return nil, false, err
		}
		p, err := l.profiles.Get(ctx, tx, orgID, rename.profileID)
		if err != nil {
			return nil, false, err
		}
		label = p.GitHubLabel()
	}

	var state int16
	var bound bool
	var profileID, pool string
	err := tx.QueryRow(ctx, `SELECT state, request_id IS NOT NULL, runner_profile_id::text, coalesce(pool_key, '')
		FROM runners WHERE organization_id = $1 AND runner_id = $2`+lock.clause(), orgID, runnerID).
		Scan(&state, &bound, &profileID, &pool)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	switch sandrunv1.RunnerState(state) {
	case sandrunv1.RunnerState_RUNNER_STATE_CREATING, sandrunv1.RunnerState_RUNNER_STATE_PREPARING, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK:
	default:
		return nil, false, nil
	}
	if bound || (rename != nil && (profileID != rename.profileID || pool != rename.key)) {
		return nil, false, nil
	}
	reg, err := l.registration(ctx, tx, runnerID)
	if err != nil {
		return nil, false, err
	}
	if rename != nil {
		if reg == nil || (rename.claimedLabel != "" && !strings.EqualFold(reg.label, rename.claimedLabel)) {
			return nil, false, nil
		}
		// Completion can resume after a lease handover. A new registration
		// clears the removal flag under the runner row lock.
		confirmed := reg.removed && reg.githubRunnerID != 0
		if !confirmed && strings.EqualFold(reg.label, label) {
			return nil, false, nil
		}
	}
	return reg, true, nil
}

// lockIdleRunnerInstallation uses the organization deletion lock order.
// The caller's installation is a snapshot and might have changed.
func (l *Layer) lockIdleRunnerInstallation(ctx context.Context, tx pgx.Tx, orgID string, inst *Installation) (*Installation, error) {
	if err := api.LockOrganizationShare(ctx, tx, orgID); err != nil {
		return nil, err
	}
	if inst == nil {
		return nil, nil
	}
	current, err := l.installation(ctx, tx, orgID, inst.ID, lockShare)
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil, nil
	}
	return current, err
}
