// SPDX-License-Identifier: FSL-1.1-ALv2

// Package github is the GitHub App layer of sandrun-api: GitHubService (the
// installation links), POST /webhooks/github (workflow_job and installation
// events), the GITHUB_JOB workload adapter (the GitHub Actions runner in the
// guest with a JIT configuration) and the lease components for webhook
// redelivery and surplus runner checks. The owning contract is the
// GitHub App integration, Webhooks, Runner lifecycle and Runner
// installation sections of docs/servers-sandrun-api-foundation.md.
//
// A runner pool is one pair of a GitHub installation and a GITHUB_JOB
// runner profile. The pool key of requests and runners
// (work.Request.PoolKey, work.Runner.PoolKey) is the GitHub numeric
// installation ID in decimal.
//
// Without a GitHub App configuration (config.GitHubApp), the layer still
// registers its service, endpoint and adapter: the RPCs that need GitHub
// fail with failed_precondition, the webhook answers 503, and no runner
// starts, so development setups without a GitHub App work.
package github

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/jobs"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// Timing holds the intervals of the layer.
type Timing struct {
	// SurplusInterval is the interval between passes over pending surplus checks.
	SurplusInterval time.Duration
	// RedeliveryInterval is the interval of the redelivery job (5 minutes).
	// A negative value turns the job off: the lease component then runs
	// no scan, not even the one at the start of the lease, and only
	// RedeliverOnce scans. Tests use it to run the scan explicitly.
	// Production never sets it.
	RedeliveryInterval time.Duration
	// RedeliveryWindow is how far back the job looks (24 hours).
	RedeliveryWindow time.Duration
	// PrepareTimeout bounds the runner installation exec.
	PrepareTimeout time.Duration
	// RegistrationGiveUp is how long cleanup retries GitHub registration
	// removal for a DELETING or DELETED runner.
	RegistrationGiveUp time.Duration
	// LabelClaimTimeout bounds the removal of old registrations before a
	// profile claims a GitHub label (30 seconds; zero selects the default).
	LabelClaimTimeout time.Duration
	// SurplusAckTimeout bounds the SQL that acknowledges or delays one
	// surplus check, so a row locked by another session cannot stall the
	// pass (5 seconds; zero selects the default).
	SurplusAckTimeout time.Duration
	// SurplusCloseTimeout bounds closing the dedicated session of one
	// surplus check, so a blocked Terminate write cannot stall the pass
	// (5 seconds; zero selects the default).
	SurplusCloseTimeout time.Duration
	// WarmReclaimRemovalTimeout bounds the provider call of a warm reclaim,
	// including the installation token request. The reclaim holds the pool
	// lock of the candidate through the call, and a job delivery for that
	// pool waits for the lock, so the bound leaves time within GitHub's
	// ten-second delivery window (5 seconds; zero selects the default).
	WarmReclaimRemovalTimeout time.Duration
}

// DefaultTiming returns the production intervals.
func DefaultTiming() Timing {
	return Timing{SurplusInterval: 5 * time.Second, RedeliveryInterval: 5 * time.Minute, RedeliveryWindow: 24 * time.Hour, PrepareTimeout: 15 * time.Minute, RegistrationGiveUp: 10 * time.Minute, LabelClaimTimeout: 30 * time.Second, SurplusAckTimeout: 5 * time.Second, SurplusCloseTimeout: 5 * time.Second, WarmReclaimRemovalTimeout: 5 * time.Second}
}

// Options configures the layer.
type Options struct {
	// Client calls GitHub as the app; nil turns the layer off.
	Client *githubapi.Client
	// WebhookSecret is the app webhook secret.
	WebhookSecret string
	Timing        Timing
}

// installStateLifetime is the validity of a CreateGitHubInstallUrl state.
const installStateLifetime = 10 * time.Minute

// Layer is the wired GitHub layer.
type Layer struct {
	svc      *api.Service
	engine   *work.Engine
	profiles *profile.Profiles
	m        *metrics.Metrics
	gh       *githubapi.Client
	secret   []byte
	timing   Timing

	// surplusDeferred orders the surplus checks that a pass left queued.
	surplusDeferred surplusDeferrals

	// bg tracks the callbacks that run after a webhook answer.
	bg sync.WaitGroup
}

// Register wires the layer: GitHubService, POST /webhooks/github, the
// GITHUB_JOB adapter, the GitHub lease components and the daily
// deletion of expired installation states.
func Register(r *app.Registry, engine *work.Engine, m *metrics.Metrics, opts Options) *Layer {
	if opts.Timing.RedeliveryInterval == 0 {
		opts.Timing = DefaultTiming()
	}
	if opts.Timing.SurplusInterval == 0 {
		opts.Timing.SurplusInterval = DefaultTiming().SurplusInterval
	}
	if opts.Timing.WarmReclaimRemovalTimeout == 0 {
		opts.Timing.WarmReclaimRemovalTimeout = DefaultTiming().WarmReclaimRemovalTimeout
	}
	if opts.Timing.SurplusAckTimeout == 0 {
		opts.Timing.SurplusAckTimeout = DefaultTiming().SurplusAckTimeout
	}
	if opts.Timing.SurplusCloseTimeout == 0 {
		opts.Timing.SurplusCloseTimeout = DefaultTiming().SurplusCloseTimeout
	}
	l := &Layer{svc: r.Service, engine: engine, profiles: engine.Profiles(), m: m, gh: opts.Client, secret: []byte(opts.WebhookSecret), timing: opts.Timing}
	if l.gh == nil {
		l.secret = nil
	}
	r.Handle(sandrunv1connect.NewGitHubServiceHandler(&Handler{l: l}, r.HandlerOptions()...))
	r.Handle("POST /webhooks/github", WebhookHandler{l: l})
	engine.RegisterAdapter(&Adapter{l: l})
	l.profiles.OnGitHubLabelClaim(profile.GitHubLabelClaim{
		Prepare: l.prepareLabelClaim,
		Check:   l.checkLabelClaim,
	})
	r.AddDailyJob(jobs.SQLJob(r.Service.DB, "github_install_states", "DELETE FROM github_install_states WHERE expire_time < $1::timestamptz"))
	if l.gh != nil {
		r.AddLeaseComponent(lease.ComponentFunc{ComponentName: "github_redelivery", RunFunc: l.runRedelivery})
		r.AddLeaseComponent(lease.ComponentFunc{ComponentName: "github_surplus", RunFunc: l.runSurplusChecks})
	}
	return l
}

// Configured reports whether the GitHub App is configured.
func (l *Layer) Configured() bool { return l.gh != nil }

// Wait waits for the callbacks that webhooks started (tests).
func (l *Layer) Wait() { l.bg.Wait() }

var errNotConfigured = api.ErrPrecondition("the GitHub App is not configured on this server")

// Installation is a stored installation link.
type Installation struct {
	ID              string
	OrganizationID  string
	GitHubID        int64
	Login           string
	AccountID       int64
	State           sandrunv1.GitHubInstallationState
	RunnerGroupID   int64
	RunnerGroupName string
	CreateTime      time.Time
}

// PoolKey is the runner pool key of the installation.
func (i *Installation) PoolKey() string { return strconv.FormatInt(i.GitHubID, 10) }

// Active reports an ACTIVE installation.
func (i *Installation) Active() bool {
	return i.State == sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE
}

func (i *Installation) proto() *sandrunv1.GitHubInstallation {
	return &sandrunv1.GitHubInstallation{
		InstallationId: i.ID, OrganizationId: i.OrganizationID, GithubInstallationId: i.GitHubID, GithubAccountLogin: i.Login,
		GithubAccountId: i.AccountID, State: i.State, GithubRunnerGroupId: i.RunnerGroupID, RunnerGroupName: i.RunnerGroupName,
		CreateTime: prototime.Timestamp(i.CreateTime),
	}
}

const installationColumns = `installation_id::text, organization_id::text, github_installation_id, github_account_login, github_account_id, state,
	github_runner_group_id, runner_group_name, create_time`

func scanInstallation(row pgx.Row) (*Installation, error) {
	var i Installation
	var state int16
	if err := row.Scan(&i.ID, &i.OrganizationID, &i.GitHubID, &i.Login, &i.AccountID, &state, &i.RunnerGroupID, &i.RunnerGroupName, &i.CreateTime); err != nil {
		return nil, err
	}
	i.State = sandrunv1.GitHubInstallationState(state)
	return &i, nil
}

// installation loads an installation link of an organization by its SandRun ID
// (not_found otherwise).
func (l *Layer) installation(ctx context.Context, q db.Querier, orgID, id string, lock rowLock) (*Installation, error) {
	sql := "SELECT " + installationColumns + " FROM github_installations WHERE organization_id = $1 AND installation_id = $2" + lock.clause()
	i, err := scanInstallation(q.QueryRow(ctx, sql, orgID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, api.ErrNotFound("GitHub installation")
	}
	return i, err
}

// rowLock is the lock taken when reading an installation.
type rowLock int

const (
	// lockNone reads the row without a lock.
	lockNone rowLock = iota
	// lockShare lets workflow_job deliveries and JIT registrations share the
	// link while excluding changes to it.
	lockShare
	// lockUpdate serializes a change of the link (an installation event or
	// an RPC) with every other lock of the row.
	lockUpdate
)

func (lock rowLock) clause() string {
	switch lock {
	case lockShare:
		return " FOR SHARE"
	case lockUpdate:
		return " FOR UPDATE"
	default:
		return ""
	}
}

// The transaction lock orders lifecycle deliveries and links even when there
// is no link row. Both paths take it before any organization or installation
// row lock. Links can share it because the unique constraint resolves conflicts.
const installationLifecycleKey = "hashtextextended('sandrun.github-installation-lifecycle:' || $1::bigint::text, 0)"

// installationStateTimeout leaves time for database work within GitHub's
// 10-second delivery limit and bounds the lookup in the link transaction.
const installationStateTimeout = 3 * time.Second

// byGitHubID loads the link of a GitHub installation ID, or nil, with the
// requested row lock.
func (l *Layer) byGitHubID(ctx context.Context, q db.Querier, githubID int64, lock rowLock) (*Installation, error) {
	sql := "SELECT " + installationColumns + " FROM github_installations WHERE github_installation_id = $1" + lock.clause()
	i, err := scanInstallation(q.QueryRow(ctx, sql, githubID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return i, err
}

// poolInstallation loads the installation of a runner pool of an
// organization, or nil.
func (l *Layer) poolInstallation(ctx context.Context, q db.Querier, orgID, poolKey string) (*Installation, error) {
	id, err := strconv.ParseInt(poolKey, 10, 64)
	if err != nil {
		return nil, nil
	}
	i, err := l.byGitHubID(ctx, q, id, lockNone)
	if err != nil || i == nil || i.OrganizationID != orgID {
		return nil, err
	}
	return i, nil
}

// deactivateTx ends the work of an installation's runner pools in tx: its
// QUEUED requests end with CANCELED and INTEGRATION_REMOVED, its STARTING
// and RUNNING requests with ENDED and INTEGRATION_REMOVED (SandRun gets no
// further events for them), and its runners that wait for a job are
// deleted (CLEAN_UP). Busy runners finish their job. skip lists runners to
// keep (GitHub refused their removal because they took a job). It returns
// the deleted runners for RunnerChanged after the commit.
func (l *Layer) deactivateTx(ctx context.Context, tx pgx.Tx, inst *Installation, skip map[string]bool) ([]string, error) {
	pool := inst.PoolKey()
	// Match profile deletion's lock order and decide how to end each
	// request from its locked state.
	rows, err := tx.Query(ctx, `SELECT request_id::text, state FROM requests
		WHERE organization_id = $1 AND kind = $2 AND pool_key = $3 AND state = ANY($4)
		ORDER BY requests.request_id FOR UPDATE`,
		inst.OrganizationID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB), pool, work.OpenRequestStates())
	if err != nil {
		return nil, err
	}
	type open struct {
		id    string
		state sandrunv1.RequestState
	}
	reqs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (open, error) {
		var o open
		var state int16
		if err := row.Scan(&o.id, &state); err != nil {
			return open{}, err
		}
		o.state = sandrunv1.RequestState(state)
		return o, nil
	})
	if err != nil {
		return nil, err
	}
	for _, o := range reqs {
		end := work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_ENDED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED}
		if o.state == sandrunv1.RequestState_REQUEST_STATE_QUEUED {
			end.State = sandrunv1.RequestState_REQUEST_STATE_CANCELED
		}
		if _, err := l.engine.EndRequestTx(ctx, tx, o.id, end); err != nil {
			return nil, err
		}
	}
	idle, err := l.idleRunners(ctx, tx, inst.OrganizationID, pool)
	if err != nil {
		return nil, err
	}
	var deleted []string
	for _, r := range idle {
		if skip[r.ID] {
			continue
		}
		d, err := l.engine.DeleteIdleRunnerTx(ctx, tx, inst.OrganizationID, r.ID, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP)
		if err != nil {
			return nil, err
		}
		if d != nil {
			deleted = append(deleted, d.ID)
		}
	}
	return deleted, nil
}

var idleRunnerStates = []int16{
	int16(sandrunv1.RunnerState_RUNNER_STATE_CREATING),
	int16(sandrunv1.RunnerState_RUNNER_STATE_PREPARING),
	int16(sandrunv1.RunnerState_RUNNER_STATE_WARM),
	int16(sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK),
}

// idleRunners returns the GITHUB_JOB runners of a pool that wait for a job
// (CREATING, PREPARING, WARM or WAITING_FOR_WORK without a request).
// The scan is unlocked so unlink can commit each registered runner's
// retirement separately. ID order lets deactivateTx match profile deletion
// when it locks the remaining runners.
func (l *Layer) idleRunners(ctx context.Context, q db.Querier, orgID, pool string) ([]*work.Runner, error) {
	rows, err := q.Query(ctx, "SELECT "+work.RunnerColumns+` FROM runners WHERE organization_id = $1 AND kind = $2 AND pool_key = $3 AND request_id IS NULL
		AND state = ANY($4) ORDER BY runners.runner_id`, orgID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB), pool, idleRunnerStates)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*work.Runner, error) {
		return work.ScanRunner(row)
	})
}

// registration is the GitHub runner registration of a runner.
type registration struct {
	githubInstallationID int64
	githubRunnerID       int64 // 0 before the JIT configuration exists
	removed              bool
	label                string
	jitNotAttempted      bool // true when no JIT attempt can exist for the reservation
}

func (l *Layer) registration(ctx context.Context, q db.Querier, runnerID string) (*registration, error) {
	var reg registration
	var id *int64
	err := q.QueryRow(ctx, "SELECT github_installation_id, github_runner_id, registration_removed, github_label, jit_not_attempted FROM github_runners WHERE runner_id = $1", runnerID).
		Scan(&reg.githubInstallationID, &id, &reg.removed, &reg.label, &reg.jitNotAttempted)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if id != nil {
		reg.githubRunnerID = *id
	}
	return &reg, nil
}

// removeRegistration removes the GitHub registration of a runner of inst.
// It reports refused=true when GitHub refused because the runner took a
// job.
func (l *Layer) removeRegistration(ctx context.Context, q db.Querier, inst *Installation, runnerID string) (bool, error) {
	reg, err := l.registration(ctx, q, runnerID)
	if err != nil || reg == nil || reg.removed || reg.githubRunnerID == 0 {
		return false, err
	}
	return l.removeKnownRegistration(ctx, q, inst, runnerID, reg)
}

// providerRemovalError marks a failure of the GitHub registration DELETE, as
// opposed to a failure to record the removal marker in the database.
type providerRemovalError struct{ err error }

func (e *providerRemovalError) Error() string { return e.err.Error() }
func (e *providerRemovalError) Unwrap() error { return e.err }

// removeKnownRegistration removes the given registration and marks that same ID as removed.
// A GitHub failure is wrapped in *providerRemovalError; a marker write failure is returned unchanged.
func (l *Layer) removeKnownRegistration(ctx context.Context, q db.Querier, inst *Installation, runnerID string, reg *registration) (bool, error) {
	return l.removeKnownRegistrationWithin(ctx, q, inst, runnerID, reg, registrationRemovalTimeout)
}

// registrationRemovalTimeout bounds the provider call of a registration removal.
const registrationRemovalTimeout = 30 * time.Second

// removeKnownRegistrationWithin is removeKnownRegistration with the deadline of the provider call.
func (l *Layer) removeKnownRegistrationWithin(ctx context.Context, q db.Querier, inst *Installation, runnerID string, reg *registration, timeout time.Duration) (bool, error) {
	refused, err := l.deleteRegistration(ctx, inst, runnerID, reg, timeout, false)
	if err != nil || refused {
		return refused, err
	}
	return false, l.markRegistrationRemoved(ctx, q, inst, runnerID, reg)
}

// deleteRegistration makes the GitHub DELETE of a registration. A nil error
// with refused=false confirms the removal; the caller then records it with
// markRegistrationRemoved. A GitHub failure is wrapped in
// *providerRemovalError. With confirmBusy, refused=true needs GitHub to report
// the runner busy after its refusal (see deleteRunnerByIDWith); any other
// refusal is a failure.
func (l *Layer) deleteRegistration(ctx context.Context, inst *Installation, runnerID string, reg *registration, timeout time.Duration, confirmBusy bool) (bool, error) {
	deleteCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := l.deleteRunnerByIDWith(deleteCtx, inst, reg.githubRunnerID, confirmBusy)
	if errors.Is(err, githubapi.ErrRunnerRefused) {
		l.svc.Logger.InfoContext(ctx, "github_runner_removal_refused", slog.String("organization_id", inst.OrganizationID), slog.String("runner_id", runnerID),
			slog.Int64("github_runner_id", reg.githubRunnerID))
		return true, nil
	}
	if err != nil {
		return false, &providerRemovalError{err: err}
	}
	return false, nil
}

// markRegistrationRemoved records a confirmed removal of the given
// registration.
func (l *Layer) markRegistrationRemoved(ctx context.Context, q db.Querier, inst *Installation, runnerID string, reg *registration) error {
	if _, err := q.Exec(ctx, "UPDATE github_runners SET registration_removed = true WHERE runner_id = $1 AND github_runner_id = $2", runnerID, reg.githubRunnerID); err != nil {
		l.svc.Logger.WarnContext(ctx, "github_registration_update_failed", slog.String("runner_id", runnerID), slog.Any("error", err))
		return err
	}
	l.svc.Logger.InfoContext(ctx, "github_runner_removed", slog.String("organization_id", inst.OrganizationID), slog.String("runner_id", runnerID),
		slog.Int64("github_runner_id", reg.githubRunnerID))
	return nil
}
