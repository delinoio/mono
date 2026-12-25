// SPDX-License-Identifier: FSL-1.1-ALv2

// Package work implements the queue, the dispatcher, the runner lifecycle
// and WorkService. The owning contract is the Queue and dispatch and Runner
// lifecycle sections of docs/servers-sandrun-api-foundation.md.
//
// The engine runs on the lease holder as three lease components: the
// dispatcher (one pass per organization when its work changes and at least
// every 15 seconds), the runner reconciler (one driver goroutine per runner
// that is not ended) and the gauge collector. RPCs and the hooks of the
// other layers change requests and runners on any instance with
// compare-and-set updates; the lease holder picks the changes up at its next
// pass, or at once when the change happened on the lease holder.
//
// Workload-specific behavior is in adapters (adapter.go). This package
// implements no adapter; the dev session layer registers the DEV_SESSION
// adapter, and the GitHub and vendor layers add theirs.
package work

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/link"
	"github.com/delinoio/mono/servers/sandrun-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

// Timing holds the intervals of the engine.
type Timing struct {
	// PassInterval is the longest time between two dispatcher passes of an
	// organization (15 seconds).
	PassInterval time.Duration
	// ReconcileInterval is the interval of the runner reconciler.
	ReconcileInterval time.Duration
	// SandboxPoll is the interval of the sandbox state checks of a driver.
	SandboxPoll time.Duration
	// StartTimeout bounds the wait for a CREATING sandbox to be RUNNING.
	StartTimeout time.Duration
	// GaugeInterval is the interval of the gauge collector.
	GaugeInterval time.Duration
	// CreateTimeout bounds one CreateSandbox call and one sandbox status read
	// of an active runner (15 seconds when zero). A create call that reaches
	// it leaves the outcome uncertain. The runner keeps its key and the driver
	// resolves the create. A status read that reaches it is a transient
	// failure and ends nothing.
	CreateTimeout time.Duration
	// DeleteTimeout bounds one DeleteSandbox call for a DELETING runner
	// (15 seconds when zero). The driver retries after a timeout.
	DeleteTimeout time.Duration
	// TerminalCleanupTimeout bounds one attempt to clean up an ended runner.
	TerminalCleanupTimeout time.Duration
	// ResumeConfirmTimeout is how long a RESUMING dev session waits for its
	// sandbox to run before it returns to the queue (90 seconds when zero).
	ResumeConfirmTimeout time.Duration
}

// claimReleaseTimeout leaves time for up to two 30-second vendor calls,
// claim lookups, lock acquisition, and settlement.
const claimReleaseTimeout = 65 * time.Second

// defaultCreateTimeout is the CreateTimeout of a zero Timing field.
const defaultCreateTimeout = 15 * time.Second

// defaultDeleteTimeout is the DeleteTimeout of a zero Timing field.
const defaultDeleteTimeout = 15 * time.Second

// OwnSand can wait 60 seconds for the agent to confirm DeleteSandbox.
const defaultTerminalCleanupTimeout = 75 * time.Second

func (t Timing) createTimeout() time.Duration {
	if t.CreateTimeout > 0 {
		return t.CreateTimeout
	}
	return defaultCreateTimeout
}

func (t Timing) deleteTimeout() time.Duration {
	if t.DeleteTimeout > 0 {
		return t.DeleteTimeout
	}
	return defaultDeleteTimeout
}

func (t Timing) terminalCleanupTimeout() time.Duration {
	if t.TerminalCleanupTimeout > 0 {
		return t.TerminalCleanupTimeout
	}
	return defaultTerminalCleanupTimeout
}

// DefaultTiming returns the production intervals.
func DefaultTiming() Timing {
	return Timing{
		PassInterval:           15 * time.Second,
		ReconcileInterval:      5 * time.Second,
		SandboxPoll:            10 * time.Second,
		StartTimeout:           30 * time.Minute,
		GaugeInterval:          15 * time.Second,
		CreateTimeout:          defaultCreateTimeout,
		DeleteTimeout:          defaultDeleteTimeout,
		TerminalCleanupTimeout: defaultTerminalCleanupTimeout,
	}
}

// MaxStartAttempts is the number of failed runner starts after which a
// request ends with RUNNER_START_FAILED.
const MaxStartAttempts = 3

// Engine is the queue, the dispatcher and the runner lifecycle.
type Engine struct {
	svc      *api.Service
	links    *link.Links
	profiles *profile.Profiles
	m        *metrics.Metrics
	timing   Timing
	adapters map[sandrunv1.WorkloadKind]Adapter

	queryWorkIDs func(context.Context, string, ...any) (pgx.Rows, error)

	observeReconcileDriverDecision func(runnerID string, registered bool)
	// newWaitTimer creates the timer of a driver wait. Nil selects
	// defaultWaitTimer. Fixtures set it with SetWaitTimerFactory.
	newWaitTimer WaitTimerFactory

	kicks chan string

	mu      sync.Mutex
	drivers map[string]chan struct{}
	// expiring holds the organizations whose queue expiry is running. It
	// bounds the concurrent expiry work (maxExpiryOrganizations) and keeps one
	// round per organization.
	expiring map[string]struct{}
	// expiryLine holds the organizations of the latest expiry scan in the order
	// in which they get free slots (see admitExpiry).
	expiryLine []string
	// initialCreates holds runner IDs while the dispatcher calls CreateSandbox.
	initialCreates sync.Map
	// resumeCalls holds the IDs of the dev session requests whose resume the
	// dispatcher sends to OwnSand (see reserveResume).
	resumeCalls sync.Map
	// runCtx and runWG belong to the running reconciler component.
	runCtx context.Context
	runWG  *sync.WaitGroup
}

// New returns an engine. Register adapters before the app runs.
func New(svc *api.Service, links *link.Links, profiles *profile.Profiles, m *metrics.Metrics, timing Timing) *Engine {
	e := &Engine{svc: svc, links: links, profiles: profiles, m: m, timing: timing,
		queryWorkIDs: svc.DB.Pool.Query,
		adapters:     map[sandrunv1.WorkloadKind]Adapter{}, kicks: make(chan string, 1024), drivers: map[string]chan struct{}{}}
	svc.OnWorkChange = e.Kick
	return e
}

// RegisterAdapter registers the adapter of a workload kind.
func (e *Engine) RegisterAdapter(a Adapter) { e.adapters[a.Kind()] = a }

// Links returns the OwnSand links.
func (e *Engine) Links() *link.Links { return e.links }

// Profiles returns the runner profiles.
func (e *Engine) Profiles() *profile.Profiles { return e.profiles }

// Metrics returns the metrics.
func (e *Engine) Metrics() *metrics.Metrics { return e.m }

// Kick asks the dispatcher of this instance for a pass of the organization.
// It never blocks; a full queue drops the kick, and the periodic pass runs.
func (e *Engine) Kick(orgID string) {
	select {
	case e.kicks <- orgID:
	default:
	}
}

// kickRunner wakes the driver of a runner on this instance.
func (e *Engine) kickRunner(runnerID string) {
	e.mu.Lock()
	ch := e.drivers[runnerID]
	e.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// label returns the stable short name of an enum value for metric labels
// and logs, for example DEV_SESSION for WORKLOAD_KIND_DEV_SESSION.
func label(v fmt.Stringer, prefix string) string { return strings.TrimPrefix(v.String(), prefix) }

func kindLabel(k sandrunv1.WorkloadKind) string     { return label(k, "WORKLOAD_KIND_") }
func reqStateLabel(s sandrunv1.RequestState) string { return label(s, "REQUEST_STATE_") }
func reqReasonLabel(r sandrunv1.RequestEndReason) string {
	if r == 0 {
		return "NONE"
	}
	return label(r, "REQUEST_END_REASON_")
}
func runStateLabel(s sandrunv1.RunnerState) string { return label(s, "RUNNER_STATE_") }
func guestLabel(g sandrunv1.GuestOs) string        { return label(g, "GUEST_OS_") }
func priorityLabel(p sandrunv1.Priority) string    { return label(p, "PRIORITY_") }

// decorate runs the RequestDecorator of each kind on the API form of
// requests of one organization.
func (e *Engine) decorate(ctx context.Context, q db.Querier, orgID string, reqs ...*sandrunv1.Request) error {
	byKind := map[sandrunv1.WorkloadKind][]*sandrunv1.Request{}
	for _, r := range reqs {
		byKind[r.GetKind()] = append(byKind[r.GetKind()], r)
	}
	var decorateErr error
	for kind, list := range byKind {
		d, ok := e.adapters[kind].(RequestDecorator)
		if !ok {
			continue
		}
		if err := d.DecorateRequests(ctx, q, orgID, list); err != nil {
			decorateErr = errors.Join(decorateErr, fmt.Errorf("decorate %s requests: %w", kindLabel(kind), err))
		}
	}
	return decorateErr
}

// decorateBestEffort preserves the base request response for unary RPCs.
func (e *Engine) decorateBestEffort(ctx context.Context, q db.Querier, orgID string, reqs ...*sandrunv1.Request) {
	if err := e.decorate(ctx, q, orgID, reqs...); err != nil && ctx.Err() == nil {
		e.svc.Logger.WarnContext(ctx, "request_decorate_failed", slog.String("organization_id", orgID), slog.Any("error", err))
	}
}

// GetRequest loads a request of the organization (not_found otherwise).
func (e *Engine) GetRequest(ctx context.Context, q db.Querier, orgID, id string) (*Request, error) {
	r, err := scanRequest(q.QueryRow(ctx, "SELECT "+requestColumns+" FROM requests WHERE organization_id = $1 AND request_id = $2", orgID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, api.ErrNotFound("request")
	}
	return r, err
}

// LockRequest loads and locks a request by its ID in the caller's transaction.
// When a transition needs both locks, take the runner lock first.
func (e *Engine) LockRequest(ctx context.Context, tx pgx.Tx, id string) (*Request, error) {
	r, err := scanRequest(tx.QueryRow(ctx, "SELECT "+requestColumns+" FROM requests WHERE request_id = $1 FOR UPDATE", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, api.ErrNotFound("request")
	}
	return r, err
}

// LockRequestShare loads a request by its ID and holds a shared row lock
// until the caller's transaction ends. A concurrent end of the request takes
// the exclusive lock, so it waits for the transaction; once the end has
// committed, this read sees the terminal state.
func (e *Engine) LockRequestShare(ctx context.Context, tx pgx.Tx, id string) (*Request, error) {
	r, err := scanRequest(tx.QueryRow(ctx, "SELECT "+requestColumns+" FROM requests WHERE request_id = $1 FOR SHARE", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, api.ErrNotFound("request")
	}
	return r, err
}

// GetRunner loads a runner of the organization (not_found otherwise).
func (e *Engine) GetRunner(ctx context.Context, q db.Querier, orgID, id string) (*Runner, error) {
	r, err := scanRunner(q.QueryRow(ctx, "SELECT "+runnerColumns+" FROM runners WHERE organization_id = $1 AND runner_id = $2", orgID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, api.ErrNotFound("runner")
	}
	return r, err
}

// LockOrganizationRunner loads and locks a runner of the organization.
func (e *Engine) LockOrganizationRunner(ctx context.Context, tx pgx.Tx, orgID, id string) (*Runner, error) {
	r, err := scanRunner(tx.QueryRow(ctx, "SELECT "+runnerColumns+" FROM runners WHERE organization_id = $1 AND runner_id = $2 FOR UPDATE", orgID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, api.ErrNotFound("runner")
	}
	return r, err
}

func (e *Engine) lockRunner(ctx context.Context, tx pgx.Tx, id string) (*Runner, error) {
	r, err := scanRunner(tx.QueryRow(ctx, "SELECT "+runnerColumns+" FROM runners WHERE runner_id = $1 FOR UPDATE", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, api.ErrNotFound("runner")
	}
	return r, err
}

// observeRequestTransition captures the log fields and measurements before
// the request can change again in the same transaction.
func (e *Engine) observeRequestTransition(ctx context.Context, tx pgx.Tx, r *Request, prev sandrunv1.RequestState, now time.Time) {
	kind, state, reason := kindLabel(r.Kind), reqStateLabel(r.State), reqReasonLabel(r.EndReason)
	attrs := []slog.Attr{
		slog.String("organization_id", r.OrganizationID), slog.String("request_id", r.ID), slog.String("runner_profile_id", r.ProfileID),
		slog.String("runner_id", r.RunnerID), slog.String("kind", kind), slog.String("previous_state", reqStateLabel(prev)),
		slog.String("state", state), slog.String("end_reason", reason),
	}
	ended := RequestTerminal(r.State)
	leftQueue := prev == reqQueued && r.State != reqQueued
	queueTime := r.QueueTime
	if prev == reqResumeQueued && r.State != reqResumeQueued && r.ResumeQueueTime != nil {
		// A resume waits in the queue from its own queue time.
		leftQueue, queueTime = true, *r.ResumeQueueTime
	}
	priority, waitSeconds := priorityLabel(r.Priority), now.Sub(queueTime).Seconds()
	db.AfterCommit(tx, func() {
		e.svc.Logger.LogAttrs(ctx, slog.LevelInfo, "request_state_changed", attrs...)
		if ended {
			e.m.RequestEnded(kind, state, reason)
		}
		if leftQueue {
			e.m.QueueWait(kind, priority, waitSeconds)
		}
	})
}

func (e *Engine) observeRunnerTransition(ctx context.Context, tx pgx.Tx, r *Runner, prev sandrunv1.RunnerState, now time.Time, firstReady bool) {
	reason := "NONE"
	if r.EndReason != 0 {
		reason = label(r.EndReason, "RUNNER_END_REASON_")
	}
	kind, guestOS := kindLabel(r.Kind), guestLabel(r.GuestOS)
	attrs := []slog.Attr{
		slog.String("organization_id", r.OrganizationID), slog.String("runner_id", r.ID), slog.String("runner_profile_id", r.ProfileID),
		slog.String("request_id", r.RequestID), slog.String("sandbox_id", r.SandboxID), slog.String("kind", kind),
		slog.String("previous_state", runStateLabel(prev)), slog.String("state", runStateLabel(r.State)), slog.String("end_reason", reason),
		slog.String("ownsand_end_reason", r.OwnSandEndReason),
	}
	startSeconds := now.Sub(r.CreateTime).Seconds()
	db.AfterCommit(tx, func() {
		e.svc.Logger.LogAttrs(ctx, slog.LevelInfo, "runner_state_changed", attrs...)
		if firstReady {
			e.m.RunnerStart(kind, guestOS, startSeconds)
		}
	})
}

// NewRequest describes a new request.
type NewRequest struct {
	Profile   *profile.Profile
	Source    Source
	SourceKey string
	// OwnerUserID and Label are set for DEV_SESSION.
	OwnerUserID string
	Label       string
	// PoolKey names the runner pool of a request whose runners the source
	// binds (see Adapter.BindsAtDispatch).
	PoolKey string
	// RequestID is the ID of the new request; empty selects a new UUID v7.
	RequestID string
	// QueueTime is when the demand reached SandRun, when that is earlier
	// than the insert of the request (for example, the Claude Code spawn
	// request that waited in intake). Zero, or a time after the insert,
	// selects the insert time. It becomes the queue time of the request.
	QueueTime time.Time
	// MaxQueueWait, when greater than zero, caps the queue wait of this
	// request (for example, the lifetime of a Claude Code work order). The
	// cap runs from QueueTime, so time that the demand already spent before
	// the insert counts. The profile's maximum queue wait still runs from the
	// insert; the earlier deadline of the two applies.
	MaxQueueWait time.Duration
}

// CreateRequest creates a QUEUED request in tx, or returns the existing
// request of the same organization, source and source key (created is then
// false), so a repeated event or claim never creates a second request. The
// caller holds the organization and profile share locks, in that order,
// and kicks the dispatcher after the commit (Service.WorkChanged).
func (e *Engine) CreateRequest(ctx context.Context, tx pgx.Tx, n NewRequest) (*Request, bool, error) {
	p := n.Profile
	id := n.RequestID
	if id == "" {
		id = api.NewID()
	}
	key := n.SourceKey
	if key == "" {
		key = id
	}
	now := e.svc.NowUTC()
	queueTime := now
	if !n.QueueTime.IsZero() && n.QueueTime.Before(now) {
		queueTime = n.QueueTime.UTC()
	}
	deadline := now.Add(p.MaxQueueWait)
	if n.MaxQueueWait > 0 {
		if capped := queueTime.Add(n.MaxQueueWait); capped.Before(deadline) {
			deadline = capped
		}
	}
	var pool any
	if n.PoolKey != "" {
		pool = n.PoolKey
	}
	// A dev session keeps the profile details that its reads report after the
	// profile is deleted; devsession.Handler.complete reads them.
	var devName, devGuest, devWorkspace any
	if p.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION {
		devName, devGuest, devWorkspace = p.Name, int16(p.GuestOS), p.WorkspacePath
	}
	r, err := scanRequest(tx.QueryRow(ctx, `INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key, state, priority,
		queue_time, queue_deadline, owner_user_id, label, pool_key, dev_profile_name, dev_guest_os, dev_workspace_path, create_time, update_time)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $17, $10, $11, $12, $13, $14, $15, $16, $9, $9)
		ON CONFLICT (organization_id, source, source_key) DO NOTHING RETURNING `+requestColumns,
		id, p.OrganizationID, p.ID, int16(p.Kind), int16(n.Source), key, int16(reqQueued), int16(p.Priority),
		now, deadline, n.OwnerUserID, n.Label, pool, devName, devGuest, devWorkspace, queueTime))
	if errors.Is(err, pgx.ErrNoRows) {
		existing, err := scanRequest(tx.QueryRow(ctx, "SELECT "+requestColumns+" FROM requests WHERE organization_id = $1 AND source = $2 AND source_key = $3",
			p.OrganizationID, int16(n.Source), key))
		return existing, false, err
	}
	if err != nil {
		return nil, false, err
	}
	e.observeRequestTransition(ctx, tx, r, sandrunv1.RequestState_REQUEST_STATE_UNSPECIFIED, now)
	return r, true, nil
}

// endRequestTx ends an open request of tx. It returns the ended request, or
// nil when the request was already terminal. It queues telemetry for commit
// and clears the stored work order. Call releaseClaim after commit when
// the request ended before a runner took its work.
func (e *Engine) endRequestTx(ctx context.Context, tx pgx.Tx, id string, end RequestEnd) (*Request, sandrunv1.RequestState, error) {
	r, err := e.LockRequest(ctx, tx, id)
	if err != nil {
		return nil, 0, err
	}
	if RequestTerminal(r.State) {
		return nil, r.State, nil
	}
	prev := r.State
	now := e.svc.NowUTC()
	r, err = scanRequest(tx.QueryRow(ctx, `UPDATE requests SET state = $2, end_reason = $3, end_time = $4, update_time = $4,
		runner_id = COALESCE(runner_id, $5), work_order_key_id = NULL, work_order_ciphertext = NULL
		WHERE request_id = $1 RETURNING `+requestColumns, id, int16(end.State), int16(end.Reason), now, nullable(end.RunnerID)))
	if err != nil {
		return nil, 0, err
	}
	e.observeRequestTransition(ctx, tx, r, prev, now)
	return r, prev, nil
}

// EndRequestTx ends an open request in the caller's transaction and returns
// it, or nil when it was already terminal. The caller releases a vendor
// claim itself when it needs to.
func (e *Engine) EndRequestTx(ctx context.Context, tx pgx.Tx, id string, end RequestEnd) (*Request, error) {
	r, _, err := e.endRequestTx(ctx, tx, id, end)
	return r, err
}

// EndRequest ends an open request in its own transaction (for example, when
// a source reports that the work completed). It returns nil when the
// request was already terminal. A runner of the request is not changed.
func (e *Engine) EndRequest(ctx context.Context, orgID, id string, end RequestEnd) (*Request, error) {
	return e.endRequest(ctx, orgID, id, end, true)
}

// EndAgentRequestForClaimPoller ends a request within the caller's context.
// The agent claim poller releases the held claim after the transaction commits.
func (e *Engine) EndAgentRequestForClaimPoller(ctx context.Context, orgID, id string, end RequestEnd) (*Request, error) {
	return e.endRequest(ctx, orgID, id, end, false)
}

func (e *Engine) endRequest(ctx context.Context, orgID, id string, end RequestEnd, releaseClaim bool) (*Request, error) {
	var out *Request
	var prev sandrunv1.RequestState
	err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		r, err := e.GetRequest(ctx, tx, orgID, id)
		if err != nil {
			return err
		}
		out, prev, err = e.endRequestTx(ctx, tx, r.ID, end)
		return err
	})
	if err != nil {
		return nil, err
	}
	if releaseClaim && out != nil && prev != reqRunning {
		e.releaseClaim(context.WithoutCancel(ctx), out)
	}
	e.Kick(orgID)
	return out, nil
}

// releaseClaim bounds one post-commit attempt. Lease workers pass their
// own context. RPCs can detach cancellation for best-effort cleanup.
func (e *Engine) releaseClaim(ctx context.Context, r *Request) {
	a := e.adapters[r.Kind]
	if a == nil {
		return
	}
	releaseCtx, cancel := context.WithTimeout(ctx, claimReleaseTimeout)
	defer cancel()
	if err := a.ReleaseClaim(releaseCtx, r); err != nil {
		e.svc.Logger.WarnContext(ctx, "request_claim_release_failed", slog.String("organization_id", r.OrganizationID), slog.String("request_id", r.ID), slog.Any("error", err))
	}
}

// setRunnerTx changes the state of a runner from one of from. It returns
// nil when the runner is in none of them. fields are extra assignments
// (`column = $n` with n from 4) and their values.
func (e *Engine) setRunnerTx(ctx context.Context, tx pgx.Tx, id string, from []sandrunv1.RunnerState, to sandrunv1.RunnerState, fields string, args ...any) (*Runner, error) {
	r, err := e.lockRunner(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	ok := false
	for _, s := range from {
		if r.State == s {
			ok = true
		}
	}
	if !ok {
		return nil, nil
	}
	return e.updateLockedRunnerTx(ctx, tx, r, to, fields, args...)
}

// updateLockedRunnerTx changes the state of a runner already locked by tx.
func (e *Engine) updateLockedRunnerTx(ctx context.Context, tx pgx.Tx, r *Runner, to sandrunv1.RunnerState, fields string, args ...any) (*Runner, error) {
	prev := r.State
	id := r.ID
	set := "state = $2, update_time = $3"
	if RunnerTerminal(to) {
		set += ", end_time = $3"
	}
	if fields != "" {
		set += ", " + fields
	}
	now := e.svc.NowUTC()
	r, err := scanRunner(tx.QueryRow(ctx, "UPDATE runners SET "+set+" WHERE runner_id = $1 RETURNING "+runnerColumns, append([]any{id, int16(to), now}, args...)...))
	if err != nil {
		return nil, err
	}
	firstReady := prev != to && (to == runWarm || to == runWaiting || to == runBusy) && r.ReadyTime == nil
	if firstReady {
		if _, err := tx.Exec(ctx, "UPDATE runners SET ready_time = $2 WHERE runner_id = $1", id, now); err != nil {
			return nil, err
		}
	}
	e.observeRunnerTransition(ctx, tx, r, prev, now, firstReady)
	return r, nil
}

// MarkBusy changes a runner that waits for work to BUSY and its request to
// RUNNING (for example, when GitHub reports that the runner took a job).
// requestID binds the request to the runner when the source binds work
// later (GITHUB_JOB); empty keeps the runner's request.
func (e *Engine) MarkBusy(ctx context.Context, orgID, runnerID, requestID string) error {
	err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error { return e.MarkBusyTx(ctx, tx, orgID, runnerID, requestID) })
	if err == nil {
		e.kickRunner(runnerID)
	}
	return err
}

// MarkBusyTx is MarkBusy in the caller's transaction, for a webhook that
// stores its delivery with the change. After the commit, call
// RunnerChanged. A runner that does not wait for work fails with
// failed_precondition.
func (e *Engine) MarkBusyTx(ctx context.Context, tx pgx.Tx, orgID, runnerID, requestID string) error {
	_, err := e.MarkBusyStartedTx(ctx, tx, orgID, runnerID, requestID, time.Time{})
	return err
}

// MarkBusyStartedTx is MarkBusyTx for a source that reports when the work
// started. A zero startedAt starts the request without a deadline check.
// Otherwise a request that is still QUEUED and whose queue deadline is at or
// before startedAt ends with EXPIRED and MAX_QUEUE_WAIT instead of RUNNING:
// the work started after its maximum queue wait, so the result must not
// depend on whether this call or the expiry sweep locks the request first.
// The runner still changes to BUSY with its request, because the source
// runs the work on it; the runner's normal cleanup follows the work. It
// reports whether the request expired. The caller wakes the dispatcher after
// the commit when it did (Service.WorkChanged), and calls RunnerChanged.
func (e *Engine) MarkBusyStartedTx(ctx context.Context, tx pgx.Tx, orgID, runnerID, requestID string, startedAt time.Time) (bool, error) {
	r, err := e.GetRunner(ctx, tx, orgID, runnerID)
	if err != nil {
		return false, err
	}
	if requestID == "" {
		requestID = r.RequestID
	}
	r, err = e.setRunnerTx(ctx, tx, r.ID, []sandrunv1.RunnerState{runWaiting, runPrep, runWarm}, runBusy, "request_id = $4", nullable(requestID))
	if err != nil || r == nil {
		if err == nil {
			err = api.ErrPrecondition("the runner does not wait for work")
		}
		return false, err
	}
	if requestID == "" {
		return false, nil
	}
	if !startedAt.IsZero() {
		// The runner lock is held; the request lock follows it, as in every
		// other path that locks both.
		req, err := e.LockRequest(ctx, tx, requestID)
		if err != nil {
			return false, err
		}
		if req.State == reqQueued && !startedAt.Before(req.QueueDeadline) {
			ended, _, err := e.endRequestTx(ctx, tx, req.ID, RequestEnd{State: reqExpired, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT, RunnerID: r.ID})
			return ended != nil, err
		}
	}
	return false, e.startRequestTx(ctx, tx, requestID, r.ID, []sandrunv1.RequestState{reqQueued, reqStarting}, reqRunning)
}

// MarkBusyForEndedRequestTx changes a runner that waits for work to BUSY for
// a request that already ended, because the source reports that the runner
// took the work after the request ended (for example, a GitHub job whose
// queue wait the expiry sweep ended before the start event arrived). The
// source runs the work on the runner, so the dispatcher must not count it as
// idle capacity for other requests; the runner's normal cleanup follows the
// work, as when the start event gets the request first (MarkBusyStartedTx).
// The request keeps its terminal state and times. It records the runner ID
// when the request has none. The caller already holds the request lock; the
// runner is idle and holds no request, so no path that locks a runner and then
// this request can wait for it. A runner that does not wait for work fails
// with failed_precondition. After the commit, call RunnerChanged.
//
// The runner is checked without a lock first. A runner that already holds a
// request (the program-exit cleanup locks such a runner and then its request,
// terminal or not) is never locked here: locking it under the caller's
// request lock would reverse that order and could deadlock. A runner without
// a request cannot become bound to this ended request, so no other path
// holds its lock while it waits for the request lock.
func (e *Engine) MarkBusyForEndedRequestTx(ctx context.Context, tx pgx.Tx, orgID, runnerID, requestID string) error {
	seen, err := e.GetRunner(ctx, tx, orgID, runnerID)
	if err != nil {
		return err
	}
	if seen.RequestID != "" {
		return api.ErrPrecondition("the runner already has a request")
	}
	cur, err := e.lockRunner(ctx, tx, runnerID)
	if err != nil {
		return err
	}
	if cur.RequestID != "" {
		return api.ErrPrecondition("the runner already has a request")
	}
	r, err := e.setRunnerTx(ctx, tx, cur.ID, []sandrunv1.RunnerState{runWaiting, runPrep, runWarm}, runBusy, "request_id = $4", requestID)
	if err != nil {
		return err
	}
	if r == nil {
		return api.ErrPrecondition("the runner does not wait for work")
	}
	_, err = tx.Exec(ctx, "UPDATE requests SET runner_id = $2 WHERE request_id = $1 AND runner_id IS NULL", requestID, r.ID)
	return err
}

// RunnerChanged wakes the driver of a runner on this instance after a
// change that a transaction of another layer made (MarkBusyTx,
// DeleteRunnerTx). On another instance, the next reconciler step picks the
// change up.
func (e *Engine) RunnerChanged(runnerID string) { e.kickRunner(runnerID) }

// DeleteIdleRunnerTx deletes a runner with reason in the caller's
// transaction only while it is still in CREATING, PREPARING or
// WAITING_FOR_WORK without a request (a surplus or clean-up of a runner
// pool). It returns nil when the runner changed meanwhile, for example
// because it took work. After the commit, call RunnerChanged (or
// DeleteSandboxOf) for the runner.
func (e *Engine) DeleteIdleRunnerTx(ctx context.Context, tx pgx.Tx, orgID, runnerID string, reason sandrunv1.RunnerEndReason) (*Runner, error) {
	if _, err := e.GetRunner(ctx, tx, orgID, runnerID); err != nil {
		return nil, err
	}
	cur, err := e.lockRunner(ctx, tx, runnerID)
	if err != nil || cur.RequestID != "" {
		return nil, err
	}
	return e.setRunnerTx(ctx, tx, cur.ID, []sandrunv1.RunnerState{runCreating, runPrep, runWaiting, runWarm}, runDeleting, "end_reason = $4", int16(reason))
}

// startRequestTx moves a request to STARTING or RUNNING with its runner.
func (e *Engine) startRequestTx(ctx context.Context, tx pgx.Tx, requestID, runnerID string, from []sandrunv1.RequestState, to sandrunv1.RequestState) error {
	req, err := e.LockRequest(ctx, tx, requestID)
	if err != nil {
		return err
	}
	ok := false
	for _, s := range from {
		ok = ok || req.State == s
	}
	if !ok {
		return nil
	}
	prev := req.State
	now := e.svc.NowUTC()
	extra := ""
	if to == reqRunning {
		extra = ", start_time = $4, work_order_key_id = NULL, work_order_ciphertext = NULL"
	}
	req, err = scanRequest(tx.QueryRow(ctx, "UPDATE requests SET state = $2, runner_id = $3, update_time = $4"+extra+" WHERE request_id = $1 RETURNING "+requestColumns,
		requestID, int16(to), runnerID, now))
	if err != nil {
		return err
	}
	e.observeRequestTransition(ctx, tx, req, prev, now)
	return nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// isCode reports whether err has the Connect code.
func isCode(err error, code connect.Code) bool { return err != nil && connect.CodeOf(err) == code }
