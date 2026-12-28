// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// jitFileMode lets only the owner (the user of the guest exec that starts
// the runner) read the JIT configuration file. Windows guests ignore modes;
// the installation restricts the runner directory there.
const jitFileMode = 0o600

// Adapter is the GITHUB_JOB adapter of the work engine. The dispatcher
// starts runners per runner pool; GitHub assigns jobs to them, and the
// workflow_job events bind a job's request to the runner that took it.
type Adapter struct {
	work.BaseAdapter
	l *Layer
}

var (
	_ work.Adapter             = (*Adapter)(nil)
	_ work.RegistrationRemover = (*Adapter)(nil)
	_ work.DispatchChecker     = (*Adapter)(nil)
	_ work.WarmPooler          = (*Adapter)(nil)
	_ work.WarmReclaimer       = (*Adapter)(nil)
	_ work.RequestDecorator    = (*Adapter)(nil)
)

func (*Adapter) Kind() sandrunv1.WorkloadKind { return sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB }

func (*Adapter) BindsAtDispatch() bool { return false }

// Prepare checks for the GitHub Actions runner in the guest and installs
// the pinned version from the official release archive, with checksum
// verification, when it is missing (InstallCommand).
func (a *Adapter) Prepare(ctx context.Context, g *work.Guest) error {
	if !a.l.Configured() {
		return errors.New("the GitHub App is not configured")
	}
	// Give OwnSand time to stop the command and deliver the timeout result.
	ctx, cancel := context.WithTimeout(ctx, a.l.timing.PrepareTimeout+30*time.Second)
	defer cancel()
	res, err := g.Exec(ctx, ownsand.ExecParams{ExecID: api.NewID(), Command: InstallCommand(g.Runner.GuestOS), Timeout: a.l.timing.PrepareTimeout})
	if err != nil {
		return err
	}
	if res == nil {
		return errors.New("the GitHub Actions runner installation returned no exec result")
	}
	if res.TimedOut {
		return errors.New("the GitHub Actions runner installation timed out")
	}
	if res.Kind != ownsand.ExecResultExited || res.ExitCode == nil || *res.ExitCode != 0 {
		code := int64(-1)
		if res.ExitCode != nil {
			code = *res.ExitCode
		}
		return fmt.Errorf("the GitHub Actions runner installation failed (%s, exit code %d)", res.Kind, code)
	}
	return nil
}

// errStarted ends the start exec stream after the started event; the
// runner program keeps running and the engine follows it with AttachExec.
var errStarted = errors.New("runner program started")

// Start creates the JIT configuration right before the start (it is never
// stored), writes it to a guest file that only the runner process reads and
// starts the runner with StartCommand.
func (a *Adapter) Start(ctx context.Context, g *work.Guest) (work.StartResult, error) {
	l := a.l
	r := g.Runner
	if !l.Configured() {
		return work.StartResult{}, errors.New("the GitHub App is not configured")
	}
	if l.svc.Billing != nil {
		if err := l.svc.Billing.Allow(ctx, r.OrganizationID); err != nil {
			return work.StartResult{}, err
		}
	}
	jit, err := l.startRegistration(ctx, r)
	if err != nil {
		return work.StartResult{}, err
	}
	cfg := []byte(jit.EncodedJITConfig)
	jit.EncodedJITConfig = ""
	fw, err := g.Client.OpenFileWrite(r.SandboxID, ownsand.FileWriteParams{WriteID: api.NewID(), Path: JITFilePath(r.GuestOS)})
	if err != nil {
		return work.StartResult{}, err
	}
	_, err = fw.Finish(ctx, 0, cfg, int64(len(cfg)), jitFileMode)
	clear(cfg)
	if err != nil {
		return work.StartResult{}, fmt.Errorf("write the JIT configuration file: %w", err)
	}
	// Reserve the exec ID durably right before the exec, so a successor can
	// attach to this exec if the holder stops before it saves the ID. Before
	// this point a stopped holder leaves no exec, and a retry can start over.
	execID := api.NewID()
	if g.ReserveProgramExec != nil {
		if execID, err = g.ReserveProgramExec(ctx); err != nil {
			return work.StartResult{}, err
		}
	}
	res, err := g.Exec(ctx, ownsand.ExecParams{ExecID: execID, Command: StartCommand(r.GuestOS), OnEvent: func(ev ownsand.ExecEvent) error {
		if ev.Kind == ownsand.ExecEventStarted {
			if ev.StartTime == nil && g.ReserveProgramExec != nil {
				// A paused attach can acknowledge an admitted exec before
				// the guest starts it. The reserved exec stays pending
				// until the pending follower sees a timestamped start.
				return work.ErrStartUnconfirmed
			}
			return errStarted
		}
		return nil
	}})
	if err := startExecError(res, err); err != nil {
		return work.StartResult{}, err
	}
	return work.StartResult{ProgramExecID: execID}, nil
}

func startExecError(res *ownsand.ExecResult, err error) error {
	switch {
	case errors.Is(err, errStarted):
		return nil
	case err != nil:
		return err
	case res == nil:
		return errors.New("the runner program did not start (no exec result)")
	}

	switch res.Kind {
	case ownsand.ExecResultExited:
		// AttachExec returns the exit result so the engine can delete the runner.
		return nil
	case ownsand.ExecResultFailed:
		return fmt.Errorf("the runner program did not start (%s)", res.FailureReason)
	case ownsand.ExecResultSandboxEnded:
		return fmt.Errorf("the sandbox ended before the runner program started (%s)", res.EndReason)
	default:
		return fmt.Errorf("the runner program did not start (unexpected exec result %s)", res.Kind)
	}
}

// errDeletedWhileStarting fails a start whose runner was deleted (for
// example as a surplus runner) before its registration was recorded.
var errDeletedWhileStarting = errors.New("the runner was deleted while it started")

// errUnsettledRegistration fails a start retry that cannot confirm the
// earlier JIT attempt while the profile label changed. The start fails and a
// later attempt or the terminal cleanup can settle the registration. Until
// then the row keeps the former label reserved.
var errUnsettledRegistration = errors.New("the previous GitHub registration of the runner is unsettled and the runner profile label changed")

// errBusyRegistration defers a start retry whose stored registration GitHub
// refuses to remove because the runner took a job. The runner keeps its
// sandbox, its registration and its state until the in_progress or completed
// webhook settles it, and the retry sends no second runner program.
var errBusyRegistration = fmt.Errorf("%w: GitHub refused to remove the previous registration of the runner because it took a job", work.ErrStartDeferred)

// errSettledWhileStarting defers a start retry whose runner a webhook already
// moved to BUSY. GitHub bound the job to the runner, so the earlier start
// reached the guest. The runner is not deleted: the retry stops without a
// failure log and leaves the runner to the webhooks.
var errSettledWhileStarting = fmt.Errorf("%w: a webhook already bound the runner to its job", work.ErrStartDeferred)

// startStateError maps a runner state that cannot publish a registration to
// the error that ends the start retry.
func startStateError(state sandrunv1.RunnerState) error {
	if state == sandrunv1.RunnerState_RUNNER_STATE_BUSY {
		return errSettledWhileStarting
	}
	return errDeletedWhileStarting
}

var errPoolInstallationUnavailable = errors.New("the GitHub installation of the runner pool is not linked or not active")

// startRegistration holds a share lock on the installation until it publishes
// the runner ID. Unlink holds the exclusive lock before reading runner IDs.
func (l *Layer) startRegistration(ctx context.Context, r *work.Runner) (*githubapi.JITConfig, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	inst, err := l.poolInstallation(ctx, l.svc.DB.Pool, r.OrganizationID, r.PoolKey)
	if err != nil {
		return nil, err
	}
	if inst == nil || !inst.Active() {
		return nil, errPoolInstallationUnavailable
	}
	label, err := l.publishRegistrationLabel(ctx, r, inst)
	if err != nil {
		return nil, err
	}

	var jit *githubapi.JITConfig
	var state sandrunv1.RunnerState
	// settledErr is the start error after the transaction settled a rolled back
	// registration and committed its removal marker.
	var settledErr error
	err = l.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		cur, err := l.byGitHubID(ctx, tx, inst.GitHubID, lockShare)
		if err != nil {
			return err
		}
		if cur == nil || cur.ID != inst.ID || !cur.Active() {
			return errPoolInstallationUnavailable
		}
		inst = cur

		if err := lockRegistrationStart(ctx, tx, r.ID); err != nil {
			return err
		}
		// Retirement can settle the reservation between the two transactions.
		// Never send JIT unless the published label is still reserved.
		pending, err := l.registration(ctx, tx, r.ID)
		if err != nil {
			return err
		}
		if pending == nil || pending.removed || pending.githubRunnerID != 0 || pending.label != label {
			return errDeletedWhileStarting
		}
		firstAttempt := pending.jitNotAttempted
		if firstAttempt {
			if err := l.markJITAttempt(ctx, r.ID); err != nil {
				return err
			}
		}
		jit, err = l.generateJITConfig(ctx, inst, r.ID, label)
		if err != nil {
			return err
		}

		// A savepoint lets us undo a failed write and remove the GitHub
		// registration before releasing the installation lock.
		err = pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error {
			var writeErr error
			state, writeErr = recordRegistration(ctx, tx, r.ID, label, jit.Runner.ID, inst.RunnerGroupID)
			return writeErr
		})
		if err != nil {
			removed := l.rollbackRegistration(ctx, inst, r.ID, jit.Runner.ID)
			jit = nil
			if !removed || !firstAttempt {
				// GitHub did not confirm the removal, or an earlier attempt
				// may still hold a registration: keep the reservation.
				return err
			}
			// This was the first JIT attempt of the reservation and GitHub
			// confirmed that it removed the returned registration. Commit the
			// removal marker under the start lock, so that the label is not
			// reserved until the runner row is purged. The row keeps no
			// runner ID. The savepoint rollback left the transaction usable.
			if _, markErr := tx.Exec(ctx, `UPDATE github_runners SET registration_removed = true
				WHERE runner_id = $1 AND github_runner_id IS NULL AND NOT registration_removed AND github_label = $2`, r.ID, label); markErr != nil {
				l.svc.Logger.WarnContext(ctx, "github_registration_settlement_failed", slog.String("organization_id", inst.OrganizationID),
					slog.String("runner_id", r.ID), slog.Any("error", markErr))
				return err
			}
			settledErr = err
			return nil
		}
		if canPublishRegistration(state) {
			return nil
		}
		if _, err := l.removeRegistration(ctx, tx, inst, r.ID); err != nil {
			l.svc.Logger.WarnContext(ctx, "github_runner_removal_failed", slog.String("organization_id", inst.OrganizationID), slog.String("runner_id", r.ID), slog.Any("error", err))
			if (deletionStarted(state) || state == sandrunv1.RunnerState_RUNNER_STATE_FAILED) && retryRegistrationRemoval(err) {
				// Commit the cleanup mark with the ID while the runner row is locked.
				if _, err := tx.Exec(ctx, "UPDATE runners SET sandbox_cleanup = true, update_time = $2 WHERE runner_id = $1", r.ID, l.svc.NowUTC()); err != nil {
					l.rollbackRegistration(ctx, inst, r.ID, jit.Runner.ID)
					jit = nil
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		if jit != nil && (pgconn.SafeToRetry(err) || db.CommitRejected(err)) {
			l.rollbackRegistration(ctx, inst, r.ID, jit.Runner.ID)
		}
		return nil, err
	}
	if settledErr != nil {
		return nil, settledErr
	}
	if !canPublishRegistration(state) {
		return nil, errDeletedWhileStarting
	}
	l.svc.Logger.InfoContext(ctx, "github_runner_registered", slog.String("organization_id", r.OrganizationID), slog.String("runner_id", r.ID),
		slog.Int64("github_installation_id", inst.GitHubID), slog.Int64("github_runner_id", jit.Runner.ID), slog.Int64("github_runner_group_id", inst.RunnerGroupID))
	return jit, nil
}

// Commit before contacting GitHub so a lost response or a rollback of the
// registration transaction cannot make an attempted JIT look unstarted.
// The caller holds the installation and start locks. A pooled connection
// could wait behind requests blocked on those locks.
func (l *Layer) markJITAttempt(ctx context.Context, runnerID string) error {
	conn, err := l.svc.DB.ConnectSession(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	tag, err := conn.Exec(ctx, "UPDATE github_runners SET jit_not_attempted = false WHERE runner_id = $1 AND NOT registration_removed", runnerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errDeletedWhileStarting
	}
	return nil
}

// publishRegistrationLabel serializes the label read and write with profile
// updates. A rename that follows this commit can see the old label while
// the GitHub request is still in flight.
func (l *Layer) publishRegistrationLabel(ctx context.Context, r *work.Runner, inst *Installation) (string, error) {
	var label string
	err := l.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := api.LockOrganizationShare(ctx, tx, r.OrganizationID); err != nil {
			return err
		}
		current, err := l.byGitHubID(ctx, tx, inst.GitHubID, lockShare)
		if err != nil {
			return err
		}
		if current == nil || current.ID != inst.ID || !current.Active() {
			return errPoolInstallationUnavailable
		}
		if err := lockRegistrationStart(ctx, tx, r.ID); err != nil {
			return err
		}
		// A lease handover can retry a start. Keep the previous label
		// reserved until we confirm removal, even when the profile changed.
		prev, err := l.registration(ctx, tx, r.ID)
		if err != nil {
			return err
		}
		jitNotAttempted := true
		unsettled := false
		if prev != nil && !prev.removed {
			var state int16
			if err := tx.QueryRow(ctx, "SELECT state FROM runners WHERE runner_id = $1", r.ID).Scan(&state); err != nil {
				return err
			}
			if !canPublishRegistration(sandrunv1.RunnerState(state)) {
				return startStateError(sandrunv1.RunnerState(state))
			}
			if !prev.jitNotAttempted {
				jitNotAttempted, err = l.deleteStoredRegistration(ctx, current, r.ID, prev)
				if errors.Is(err, githubapi.ErrRunnerRefused) {
					// The runner took a job, so the earlier start reached the
					// guest. Failing the start would delete its sandbox.
					l.svc.Logger.InfoContext(ctx, "github_runner_removal_refused", slog.String("organization_id", r.OrganizationID), slog.String("runner_id", r.ID),
						slog.Int64("github_runner_id", prev.githubRunnerID))
					return errBusyRegistration
				}
				if err != nil {
					return fmt.Errorf("remove the previous registration: %w", err)
				}
				// An empty name lookup cannot prove that no JIT attempt exists.
				unsettled = !jitNotAttempted
			}
		}
		if err := profile.LockShare(ctx, tx, r.OrganizationID, r.ProfileID); err != nil {
			return err
		}
		p, err := l.profiles.Get(ctx, tx, r.OrganizationID, r.ProfileID)
		if err != nil {
			return err
		}
		state, err := lockRunnerForRegistration(ctx, tx, r.ID)
		if err != nil {
			return err
		}
		if !canPublishRegistration(state) {
			return startStateError(state)
		}
		label = p.GitHubLabel()
		if unsettled && !strings.EqualFold(prev.label, label) {
			// Writing the new label would release the former one while the
			// first attempt can still hold a registration. Leave the row as it
			// is so the label claim check keeps the former label reserved.
			return errUnsettledRegistration
		}
		_, err = tx.Exec(ctx, `INSERT INTO github_runners (runner_id, organization_id, github_installation_id, github_label, jit_not_attempted) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (runner_id) DO UPDATE SET github_label = EXCLUDED.github_label, github_runner_id = NULL, registration_removed = false, registered_runner_group_id = 0`,
			r.ID, r.OrganizationID, inst.GitHubID, label, jitNotAttempted)
		if err == nil && prev != nil && jitNotAttempted {
			// The reset trigger clears the marker on an existing row so older
			// processes cannot issue JIT with a marker left by this version.
			_, err = tx.Exec(ctx, "UPDATE github_runners SET jit_not_attempted = true WHERE runner_id = $1", r.ID)
		}
		return err
	})
	return label, err
}

func (l *Layer) generateJITConfig(ctx context.Context, inst *Installation, runnerID, label string) (*githubapi.JITConfig, error) {
	name := RunnerNamePrefix + runnerID
	labels := []string{label}
	jit, err := l.gh.GenerateJITConfig(ctx, inst.GitHubID, inst.Login, name, inst.RunnerGroupID, labels)
	if !errors.Is(err, githubapi.ErrRunnerNameTaken) {
		return jit, err
	}
	// GitHub does not document why it returns 409. A previous registration
	// with the same name can cause it. Remove that registration and retry once.
	found, err := l.gh.FindRunner(ctx, inst.GitHubID, inst.Login, name)
	if err != nil {
		return nil, err
	}
	if found != nil {
		if err := l.deleteRunnerByID(ctx, inst, found.ID); err != nil {
			return nil, err
		}
	}
	return l.gh.GenerateJITConfig(ctx, inst.GitHubID, inst.Login, name, inst.RunnerGroupID, labels)
}

// recordRegistration locks the runner row in the same order as surplus
// removal. If deletion has already started, the caller removes the late
// registration and skips starting the runner program.
func recordRegistration(ctx context.Context, tx pgx.Tx, runnerID, label string, githubRunnerID, runnerGroupID int64) (sandrunv1.RunnerState, error) {
	state, err := lockRunnerForRegistration(ctx, tx, runnerID)
	if err != nil {
		return state, err
	}
	_, err = tx.Exec(ctx, "UPDATE github_runners SET github_runner_id = $2, github_label = $3, registration_removed = false, registered_runner_group_id = $4 WHERE runner_id = $1",
		runnerID, githubRunnerID, label, runnerGroupID)
	return state, err
}

func lockRunnerForRegistration(ctx context.Context, tx pgx.Tx, runnerID string) (sandrunv1.RunnerState, error) {
	var state int16
	err := tx.QueryRow(ctx, "SELECT state FROM runners WHERE runner_id = $1 FOR UPDATE", runnerID).Scan(&state)
	return sandrunv1.RunnerState(state), err
}

func canPublishRegistration(state sandrunv1.RunnerState) bool {
	return state == sandrunv1.RunnerState_RUNNER_STATE_PREPARING || state == sandrunv1.RunnerState_RUNNER_STATE_WARM
}

func deletionStarted(state sandrunv1.RunnerState) bool {
	return state == sandrunv1.RunnerState_RUNNER_STATE_DELETING || state == sandrunv1.RunnerState_RUNNER_STATE_DELETED
}

func retryRegistrationRemoval(err error) bool {
	// Only a response from the runner DELETE can settle removal. A 401 is an
	// installation token error, not an answer about the runner: the token
	// expired or was revoked after the client checked it, and the client
	// drops it, so the next attempt uses a new token.
	status := githubapi.RunnerDeletionStatus(err)
	return status < 400 || status >= 500 || status == http.StatusUnauthorized || githubapi.IsRateLimited(err) ||
		githubapi.IsUnclassifiedForbidden(err)
}

// rollbackRegistration removes a registration whose ID could not be written. It
// reports whether GitHub confirmed the removal, by accepting the DELETE or by
// answering that the registration is absent.
func (l *Layer) rollbackRegistration(ctx context.Context, inst *Installation, runnerID string, githubRunnerID int64) bool {
	// Normal sandbox cleanup cannot look up a runner ID that did not commit.
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := l.deleteRunnerByID(cleanupCtx, inst, githubRunnerID); err != nil {
		l.svc.Logger.WarnContext(cleanupCtx, "github_runner_removal_failed",
			slog.String("organization_id", inst.OrganizationID), slog.String("runner_id", runnerID),
			slog.Int64("github_installation_id", inst.GitHubID), slog.Int64("github_runner_id", githubRunnerID), slog.Any("error", err))
		return false
	}
	return true
}

// ProgramExited keeps the request: GitHub ends it with the completed event.
func (*Adapter) ProgramExited(*work.Request, *ownsand.ExecResult) (work.RequestEnd, bool) {
	return work.RequestEnd{}, true
}

// SandboxEnded fails the runner and keeps its request: a GITHUB_JOB request
// ends when GitHub sends the completed event (lifecycle step 6).
func (*Adapter) SandboxEnded(*work.Request, ownsandv1.SandboxEndReason) work.SandboxOutcome {
	return work.SandboxOutcome{RunnerState: sandrunv1.RunnerState_RUNNER_STATE_FAILED, RunnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_SANDBOX_ENDED, KeepRequest: true}
}

// RunnerDeleted keeps the request of a deleted busy runner: its job fails in
// GitHub, which then sends the completed event.
func (*Adapter) RunnerDeleted(*work.Request, work.DeleteCause) (work.RequestEnd, bool) {
	return work.RequestEnd{}, true
}

// RemoveRegistration removes the GitHub registration during runner cleanup.
// Cleanup proceeds if the installation is gone or inactive, or if GitHub
// returns a permanent runner DELETE 4xx. A refusal for a busy runner also
// proceeds, except for a FAILED runner: its start failed without a decision to
// stop the job, so cleanup keeps the sandbox and returns errBusyRegistration
// until the registration disappears or RegistrationGiveUp passes.
// Rate limits and token errors are retryable. DELETING and DELETED runners
// give up after RegistrationGiveUp.
// GitHub removes a JIT runner that never connects by itself.
func (a *Adapter) RemoveRegistration(ctx context.Context, r *work.Runner) error {
	l := a.l
	if !l.Configured() {
		return nil
	}
	inst, err := l.poolInstallation(ctx, l.svc.DB.Pool, r.OrganizationID, r.PoolKey)
	if err != nil {
		return err
	}
	if inst == nil || !inst.Active() {
		return nil
	}
	refused, err := l.removeRegistration(ctx, l.svc.DB.Pool, inst, r.ID)
	if err == nil && refused && r.State == sandrunv1.RunnerState_RUNNER_STATE_FAILED &&
		l.svc.NowUTC().Sub(r.UpdateTime) <= l.timing.RegistrationGiveUp {
		// A failed start must not delete the sandbox of a runner that took a
		// job. Keep it until the job ends and the registration disappears, or
		// until RegistrationGiveUp passes.
		return errBusyRegistration
	}
	if err == nil || !retryRegistrationRemoval(err) {
		return nil
	}
	if deletionStarted(r.State) && l.svc.NowUTC().Sub(r.UpdateTime) > l.timing.RegistrationGiveUp {
		l.svc.Logger.WarnContext(ctx, "github_runner_removal_given_up", slog.String("organization_id", r.OrganizationID), slog.String("runner_id", r.ID))
		return nil
	}
	return err
}

// CheckDispatch holds queued requests back while the GitHub App is not
// configured: Prepare and Start fail without the App, so a runner created
// for a request would only fail and be replaced on every pass. The
// requests stay queued and still end at their maximum queue wait.
func (a *Adapter) CheckDispatch(ctx context.Context, req *work.Request) (bool, error) {
	if !a.l.Configured() {
		return false, nil
	}
	if a.l.svc.Billing != nil {
		err := a.l.svc.Billing.Allow(ctx, req.OrganizationID)
		return err == nil, err
	}
	return true, nil
}

// WarmPools returns the ACTIVE installations of the organization, the
// runner pools of the warm runners of its GITHUB_JOB profiles.
func (a *Adapter) WarmPools(ctx context.Context, orgID string) ([]string, error) {
	if !a.l.Configured() {
		return nil, nil
	}
	if a.l.svc.Billing != nil {
		if err := a.l.svc.Billing.Allow(ctx, orgID); err != nil {
			return nil, err
		}
	}
	rows, err := a.l.svc.DB.Pool.Query(ctx, "SELECT github_installation_id FROM github_installations WHERE organization_id = $1 AND state = $2 ORDER BY github_installation_id",
		orgID, int16(sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (string, error) {
		var id int64
		if err := row.Scan(&id); err != nil {
			return "", err
		}
		return strconv.FormatInt(id, 10), nil
	})
}

// LockWarmPool share-locks the ACTIVE installation of a pool in the warm
// reservation transaction. Unlink and suspension lock the row exclusively
// and retire the idle runners in their own transaction, so a reservation
// that this lock admits commits before that clean-up and is retired by it.
// The lock follows the order of a workflow_job delivery: organization, then
// installation, then profile.
func (a *Adapter) LockWarmPool(ctx context.Context, tx pgx.Tx, orgID, pool string) (bool, error) {
	id, err := strconv.ParseInt(pool, 10, 64)
	if err != nil {
		return false, nil
	}
	var locked int64
	err = tx.QueryRow(ctx, `SELECT github_installation_id FROM github_installations
		WHERE organization_id = $1 AND github_installation_id = $2 AND state = $3 FOR SHARE`,
		orgID, id, int16(sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE)).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ReclaimWarm deletes a warm runner of a pool for the capacity of a request
// of another profile (WARM_RECLAIMED). Like a surplus runner, it first
// loses its GitHub registration, and a runner whose removal GitHub refuses
// took a job and stays.
func (a *Adapter) ReclaimWarm(ctx context.Context, r *work.Runner) (bool, error) {
	l := a.l
	inst, err := l.poolInstallation(ctx, l.svc.DB.Pool, r.OrganizationID, r.PoolKey)
	if err != nil {
		return false, err
	}
	return l.removeIdleRunner(ctx, inst, r.OrganizationID, r.ID, sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED, nil)
}

// DecorateRequests adds the GitHub job to GITHUB_JOB requests.
func (a *Adapter) DecorateRequests(ctx context.Context, q db.Querier, orgID string, reqs []*sandrunv1.Request) error {
	ids := make([]string, 0, len(reqs))
	byID := map[string]*sandrunv1.Request{}
	for _, r := range reqs {
		ids = append(ids, r.GetRequestId())
		byID[r.GetRequestId()] = r
	}
	rows, err := q.Query(ctx, `SELECT request_id::text, github_installation_id, github_job_id, github_workflow_run_id, repository_full_name, job_name
		FROM github_jobs WHERE organization_id = $1 AND request_id = ANY($2::uuid[])`, orgID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		j := &sandrunv1.GitHubJob{}
		if err := rows.Scan(&id, &j.GithubInstallationId, &j.GithubJobId, &j.GithubWorkflowRunId, &j.RepositoryFullName, &j.JobName); err != nil {
			return err
		}
		if r := byID[id]; r != nil {
			r.GithubJob = j
		}
	}
	return rows.Err()
}
