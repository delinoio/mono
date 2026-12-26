// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
)

// errRunnerAbsenceUnconfirmed is the answer for a runner whose endpoint answers
// 404 although an authenticated listing of the organization still holds its
// ID. It is neither a confirmed removal nor a confirmed absence, so cleanup
// stays pending and runs again later.
var errRunnerAbsenceUnconfirmed = errors.New("github answered 404 for a runner that the organization still lists")

// errInstallationAccountChanged stops a removal whose installation reports
// another account than the stored link: the stored organization identity does
// not describe the account that owns the runners any more.
var errInstallationAccountChanged = errors.New("the GitHub installation reports another account than the stored link")

// errInstallationAccountUnknown stops a removal whose stored link has no
// account ID: nothing then proves that the installation still belongs to the
// linked account.
var errInstallationAccountUnknown = errors.New("the stored GitHub installation link has no account ID")

// currentRunnerLogin returns the login that GitHub currently gives the
// organization of the installation. It reads the installation with the app JWT
// by its numeric ID, and checks that the account is still the one that the
// link stored by its numeric ID, so a renamed organization resolves to its new
// login and an account that merely took over the old login does not. A link
// without an account ID resolves no login.
func (l *Layer) currentRunnerLogin(ctx context.Context, inst *Installation) (string, error) {
	if inst.AccountID <= 0 {
		l.svc.Logger.WarnContext(ctx, "github_installation_account_id_unknown", slog.String("organization_id", inst.OrganizationID),
			slog.Int64("github_installation_id", inst.GitHubID))
		return "", errInstallationAccountUnknown
	}
	lookupCtx, cancel := context.WithTimeout(ctx, installationStateTimeout)
	defer cancel()
	state, err := l.gh.InstallationState(lookupCtx, inst.GitHubID)
	if err != nil {
		return "", fmt.Errorf("resolve the GitHub organization login: %w", err)
	}
	if state.AccountID != inst.AccountID {
		return "", errInstallationAccountChanged
	}
	return state.Login, nil
}

// listsRunner reads the whole runner listing of the organization under login
// and reports whether it holds the ID. A listing that fails or is incomplete
// returns an error and never reports absence.
func (l *Layer) listsRunner(ctx context.Context, inst *Installation, login string, runnerID int64) (bool, error) {
	runners, err := l.gh.ListRunners(ctx, inst.GitHubID, login)
	if err != nil {
		return false, err
	}
	for _, r := range runners {
		if r.ID == runnerID {
			return true, nil
		}
	}
	return false, nil
}

// errRunnerRefusalUnconfirmed is the answer for a removal that GitHub refused
// with 422 while the runner is not confirmed busy: GitHub documents 422 for
// other validation failures and for endpoint spam too, and the runner can have
// finished its job or left the organization since. It is neither a confirmed
// removal nor a confirmed busy runner, so the removal stays pending and a retry
// decides again. It never matches githubapi.ErrRunnerRefused.
var errRunnerRefusalUnconfirmed = errors.New("github refused the runner removal and did not confirm that the runner is busy")

// deleteRunnerByID removes the registration with the exact ID. It returns nil
// only when GitHub accepted the removal or when absence is confirmed, so a
// caller can advance its removal marker. A runner endpoint 404 under the stored
// login proves nothing: GitHub answers the former login of a renamed
// organization with 404, and the login can belong to another organization by
// now. SandRun therefore resolves the current login of the installation, tries
// the removal under it, and confirms an absence that remains with an
// authenticated organization listing. GitHub's refusal of the removal returns
// githubapi.ErrRunnerRefused, as DeleteRunner does, and is not read as proof
// that the runner took a job. Any other result leaves the removal pending.
func (l *Layer) deleteRunnerByID(ctx context.Context, inst *Installation, runnerID int64) error {
	return l.deleteRunnerByIDWith(ctx, inst, runnerID, false)
}

// deleteRunnerByIDWith is deleteRunnerByID. When confirmBusy is true, a refusal
// returns githubapi.ErrRunnerRefused only after GitHub's documented busy flag
// of the runner (GET /orgs/{org}/actions/runners/{runner_id}) confirms that
// the runner took a job, under the same login as the refused DELETE. A refusal
// that this read does not confirm, or whose read fails, returns an error
// that is not githubapi.ErrRunnerRefused, so the removal stays pending.
func (l *Layer) deleteRunnerByIDWith(ctx context.Context, inst *Installation, runnerID int64, confirmBusy bool) error {
	remove := func(login string) error {
		err := l.gh.DeleteRunner(ctx, inst.GitHubID, login, runnerID)
		if confirmBusy && errors.Is(err, githubapi.ErrRunnerRefused) {
			return l.confirmRunnerBusy(ctx, inst, login, runnerID)
		}
		return err
	}
	err := remove(inst.Login)
	if !errors.Is(err, githubapi.ErrRunnerNotFound) {
		return err
	}
	login, err := l.currentRunnerLogin(ctx, inst)
	if err != nil {
		return err
	}
	if !strings.EqualFold(login, inst.Login) {
		l.svc.Logger.InfoContext(ctx, "github_runner_login_resolved", slog.String("organization_id", inst.OrganizationID),
			slog.Int64("github_installation_id", inst.GitHubID))
		err = remove(login)
		if !errors.Is(err, githubapi.ErrRunnerNotFound) {
			return err
		}
	}
	listed, err := l.listsRunner(ctx, inst, login, runnerID)
	if err != nil {
		return err
	}
	if listed {
		return errRunnerAbsenceUnconfirmed
	}
	return nil
}

// confirmRunnerBusy decides what a 422 from the runner DELETE means. It returns
// githubapi.ErrRunnerRefused only when GitHub reports the runner busy.
func (l *Layer) confirmRunnerBusy(ctx context.Context, inst *Installation, login string, runnerID int64) error {
	runner, err := l.gh.GetRunner(ctx, inst.GitHubID, login, runnerID)
	if err != nil {
		l.svc.Logger.WarnContext(ctx, "github_runner_busy_check_failed", slog.String("organization_id", inst.OrganizationID),
			slog.Int64("github_runner_id", runnerID), slog.Any("error", err))
		return fmt.Errorf("confirm the busy runner after GitHub refused its removal: %w", err)
	}
	if runner == nil || !runner.Busy {
		l.svc.Logger.WarnContext(ctx, "github_runner_removal_refused_not_busy", slog.String("organization_id", inst.OrganizationID),
			slog.Int64("github_runner_id", runnerID), slog.Bool("runner_listed", runner != nil))
		return errRunnerRefusalUnconfirmed
	}
	return githubapi.ErrRunnerRefused
}

// runnerRegistered reports whether GitHub still has the registration with the
// exact ID. It reports false only when the runner read under the current login
// of the installation and the authenticated organization listing agree on the
// absence; a runner that the listing holds counts as present.
func (l *Layer) runnerRegistered(ctx context.Context, inst *Installation, runnerID int64) (bool, error) {
	found, err := l.gh.RunnerExists(ctx, inst.GitHubID, inst.Login, runnerID)
	if err != nil || found {
		return found, err
	}
	login, err := l.currentRunnerLogin(ctx, inst)
	if err != nil {
		return false, err
	}
	if !strings.EqualFold(login, inst.Login) {
		found, err = l.gh.RunnerExists(ctx, inst.GitHubID, login, runnerID)
		if err != nil || found {
			return found, err
		}
	}
	return l.listsRunner(ctx, inst, login, runnerID)
}
