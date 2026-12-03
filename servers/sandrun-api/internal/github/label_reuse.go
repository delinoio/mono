// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

const labelClaimCandidates = `
	FROM github_runners g JOIN runners r USING (runner_id)
	WHERE g.organization_id = $1 AND lower(g.github_label) = lower($2)
		AND NOT g.registration_removed AND r.runner_profile_id <> $3`

// The unique name is already written. A previous owner had to release it
// before that write succeeded. Its profile row lock serialized the release
// with label publication, and this statement sees those committed labels.
func (l *Layer) checkLabelClaim(ctx context.Context, tx pgx.Tx, p *profile.Profile) error {
	var held bool
	err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1"+labelClaimCandidates+")",
		p.OrganizationID, p.GitHubLabel(), p.ID).Scan(&held)
	if err != nil {
		return err
	}
	if held {
		return api.ErrPrecondition("a previous runner profile still holds this GitHub label; retry after its runners finish or are removed")
	}
	return nil
}

// prepareLabelClaim tries to retire the old registration in each affected
// installation. The final check also covers starts or renames that race this
// scan. Run provider calls outside the profile write transaction.
func (l *Layer) prepareLabelClaim(callerCtx context.Context, p *profile.Profile) error {
	if !l.Configured() {
		return nil
	}
	ctx, cancel := context.WithTimeout(callerCtx, l.labelClaimTimeout())
	defer cancel()
	// failed classifies an error of the cleanup. Cancellation or a deadline of
	// the caller keeps its own code. The internal budget expiring while the
	// caller still waits is a provider-side failure, so the caller can retry.
	failed := func(err error) error {
		if callerCtx.Err() != nil {
			return callerCtx.Err()
		}
		if ctx.Err() == nil {
			return err
		}
		l.svc.Logger.WarnContext(callerCtx, "github_label_cleanup_timed_out", slog.String("organization_id", p.OrganizationID),
			slog.Duration("timeout", l.labelClaimTimeout()), slog.Any("error", err))
		return api.ErrUnavailable("removing a previous runner registration from GitHub timed out; try again")
	}
	rows, err := l.svc.DB.Pool.Query(ctx, `SELECT r.runner_id::text, r.runner_profile_id::text, g.github_installation_id`+labelClaimCandidates+`
		AND NOT EXISTS (SELECT 1 FROM runner_profiles WHERE organization_id = $1 AND name = $4)
		ORDER BY r.runner_id`, p.OrganizationID, p.GitHubLabel(), p.ID, p.Name)
	if err != nil {
		return failed(err)
	}
	type candidate struct {
		RunnerID, ProfileID string
		InstallationID      int64
	}
	candidates, err := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
	if err != nil {
		return failed(err)
	}
	for _, c := range candidates {
		if err := l.retireForLabelClaim(ctx, p, c.RunnerID, c.ProfileID, c.InstallationID); err != nil {
			if ctx.Err() != nil {
				return failed(err)
			}
			l.svc.Logger.WarnContext(ctx, "github_label_retirement_failed", slog.String("organization_id", p.OrganizationID),
				slog.String("runner_id", c.RunnerID), slog.Int64("github_installation_id", c.InstallationID), slog.Any("error", err))
			return api.ErrUnavailable("a previous runner registration could not be removed from GitHub; try again")
		}
	}
	return nil
}

// labelClaimTimeout is the budget of one label claim cleanup.
func (l *Layer) labelClaimTimeout() time.Duration {
	if l.timing.LabelClaimTimeout > 0 {
		return l.timing.LabelClaimTimeout
	}
	return DefaultTiming().LabelClaimTimeout
}

func (l *Layer) retireForLabelClaim(ctx context.Context, p *profile.Profile, runnerID, profileID string, installationID int64) error {
	inst, err := l.byGitHubID(ctx, l.svc.DB.Pool, installationID, lockNone)
	if err != nil || inst == nil || inst.OrganizationID != p.OrganizationID || !inst.Active() {
		return err
	}
	// The rename path rechecks the current profile label and preserves
	// runners that took work before their registration could be removed.
	_, err = l.removeIdleRunner(ctx, inst, p.OrganizationID, runnerID, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP,
		&renamePool{profileID: profileID, key: inst.PoolKey(), claimedLabel: p.GitHubLabel()})
	if err != nil {
		return err
	}

	return l.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		current, err := l.lockIdleRunnerInstallation(ctx, tx, p.OrganizationID, inst)
		if err != nil || current == nil || !current.Active() {
			return err
		}
		// If a start is still publishing, leave its reservation in place.
		// The late response records its ID and schedules terminal cleanup.
		var locked bool
		if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock("+registrationStartKey+")", runnerID).Scan(&locked); err != nil || !locked {
			return err
		}
		reg, err := l.registration(ctx, tx, runnerID)
		if err != nil || reg == nil || reg.removed || reg.githubInstallationID != inst.GitHubID || !strings.EqualFold(reg.label, p.GitHubLabel()) {
			return err
		}
		var state int16
		err = tx.QueryRow(ctx, "SELECT state FROM runners WHERE runner_id = $1", runnerID).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		runnerState := sandrunv1.RunnerState(state)
		if !deletionStarted(runnerState) && runnerState != sandrunv1.RunnerState_RUNNER_STATE_FAILED {
			return nil
		}

		// A terminated runner can have an unsettled registration after cleanup
		// gives up or a JIT response is lost. The start lock makes a lookup by
		// name safe: no start can publish a JIT configuration while we check.
		deleted, err := l.deleteStoredRegistration(ctx, current, runnerID, reg)
		if errors.Is(err, githubapi.ErrRunnerRefused) {
			return nil
		} else if err != nil {
			return err
		}
		// An empty name lookup can miss a JIT attempt whose response was lost.
		// Keep the reservation unless GitHub confirmed the deletion or the row
		// proves that no JIT attempt exists.
		if !deleted && !(reg.githubRunnerID == 0 && reg.jitNotAttempted) {
			return nil
		}
		_, err = tx.Exec(ctx, "UPDATE github_runners SET registration_removed = true WHERE runner_id = $1", runnerID)
		return err
	})
}

// The transaction lock coordinates starts and name-based settlement even
// when the database connection uses a transaction pooler.
const registrationStartKey = "hashtextextended('sandrun.github-registration-start:' || $1::text, 0)"

func lockRegistrationStart(ctx context.Context, tx pgx.Tx, runnerID string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock("+registrationStartKey+")", runnerID)
	return err
}

// deleteStoredRegistration uses the name when the JIT response could not
// commit a runner ID. It reports whether GitHub confirmed deletion by ID.
// An empty name lookup can miss an attempt whose response was lost. The
// caller holds the registration start lock.
func (l *Layer) deleteStoredRegistration(ctx context.Context, inst *Installation, runnerID string, reg *registration) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	id := reg.githubRunnerID
	if id == 0 {
		found, err := l.gh.FindRunner(ctx, inst.GitHubID, inst.Login, RunnerNamePrefix+runnerID)
		if err != nil {
			return false, err
		}
		if found == nil {
			return false, nil
		}
		id = found.ID
		if id == 0 {
			return false, errors.New("GitHub returned a registration without an ID")
		}
	}
	err := l.gh.DeleteRunner(ctx, inst.GitHubID, inst.Login, id)
	return err == nil, err
}
