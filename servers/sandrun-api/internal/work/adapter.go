// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

// Adapter is the per-workload part of the queue and the runner lifecycle.
// The engine owns the queue order, the dispatch, the sandbox lifecycle, the
// retries and the state changes; an adapter decides what the contract leaves
// to the workload kind and vendor. Register one adapter per workload kind
// with Engine.RegisterAdapter (a later layer for GITHUB_JOB, one for
// AGENT_SESSION that dispatches by vendor, and the dev session layer for
// DEV_SESSION). A request of a kind without an adapter stays QUEUED until
// its maximum queue wait.
//
// A layer that receives demand creates requests with Engine.CreateRequest
// (unique per organization, source and source key), and reports the
// progress of its runner with Engine.MarkBusy and Engine.EndRequest (for
// example when a GitHub workflow_job event arrives).
type Adapter interface {
	// Kind is the workload kind of the adapter.
	Kind() sandrunv1.WorkloadKind

	// BindsAtDispatch reports whether the dispatcher binds one runner to one
	// request when it dispatches it (AGENT_SESSION, DEV_SESSION). Such a
	// request is STARTING from the assignment until its runner is BUSY.
	// When false (GITHUB_JOB), the dispatcher starts runners for a runner
	// pool (Request.PoolKey and Runner.PoolKey, for example the GitHub
	// installation), the source binds work to a runner later, and the
	// oldest QUEUED requests of a pool count as covered while the pool has
	// as many runners in CREATING, PREPARING or WAITING_FOR_WORK.
	BindsAtDispatch() bool

	// Prepare runs in PREPARING (lifecycle step 2) when the sandbox is
	// RUNNING: check the runner program and install it when it is missing,
	// or (DEV_SESSION) create the workspace. An error other than
	// ErrPreparationExpired is a start failure.
	Prepare(ctx context.Context, g *Guest) error

	// Start runs in lifecycle step 3 when the runner has its request (or,
	// without BindsAtDispatch, right after Prepare): write the runner
	// credential to a guest file that only the runner process reads and
	// start the runner program with an OwnSand exec whose stream carries
	// only the exit result. An error is a start failure.
	Start(ctx context.Context, g *Guest) (StartResult, error)

	// ProgramExited reports how the request of a runner ends when its
	// program exits; the engine then deletes the sandbox (WORK_DONE).
	// keep=true leaves the request unchanged (for example, GitHub sends the
	// completed event).
	ProgramExited(req *Request, res *ownsand.ExecResult) (end RequestEnd, keep bool)

	// SandboxEnded maps an end of the sandbox that SandRun did not ask for
	// (TTL, device removal, LOST_ON_DEVICE) to the runner and request
	// outcome (lifecycle step 6). req is nil for a runner without a request.
	SandboxEnded(req *Request, reason ownsandv1.SandboxEndReason) SandboxOutcome

	// RunnerDeleted reports how the request of a runner ends when a user, a
	// membership end or a clean-up deletes the runner.
	RunnerDeleted(req *Request, cause DeleteCause) (end RequestEnd, keep bool)

	// ReleaseClaim runs after SandRun ended a request before a runner took its
	// session (cancellation, maximum queue wait, failures, clean-up), for
	// example to release a Cursor or Devin claim. Errors are logged.
	ReleaseClaim(ctx context.Context, req *Request) error
}

// ErrPreparationExpired tells the driver to expire a bound request before
// guest preparation and clean up its sandbox.
var ErrPreparationExpired = errors.New("the work order expired before runner preparation")

// RegistrationRemover is an optional interface of an Adapter whose runners
// have a registration outside OwnSand (GITHUB_JOB: the GitHub runner
// registration). The engine calls RemoveRegistration before it deletes the
// sandbox of a runner of the kind: in DELETING, after a start failure and
// in the clean-ups. An error keeps the sandbox, and the driver (or the
// caller of the clean-up) repeats the deletion, so RemoveRegistration
// returns an error only for a failure that a retry can fix and gives up by
// itself otherwise. A start failure deletes the sandbox after a logged
// error.
type RegistrationRemover interface {
	RemoveRegistration(ctx context.Context, r *Runner) error
}

// DispatchChecker verifies that an external prerequisite for a queued
// request still holds. The dispatcher skips the request when the result
// is false or the check fails. The checker may end a request whose source
// confirms cancellation.
type DispatchChecker interface {
	CheckDispatch(ctx context.Context, req *Request) (bool, error)
}

// RemoteDispatchChecker is an optional interface of an Adapter with a
// DispatchChecker whose check can wait for a remote service. When
// ChecksRemotely reports true, a dispatcher pass leaves the expiry of the
// adapter's overdue requests to the expiry loop, because the source check that
// precedes an expiry must not delay the pass of any organization.
type RemoteDispatchChecker interface {
	ChecksRemotely() bool
}

// WarmPooler is an optional interface of an Adapter without
// BindsAtDispatch. WarmPools lists the runner pools of an organization in
// which the dispatcher keeps the warm count of each profile of the kind
// (GITHUB_JOB: the ACTIVE GitHub installations). In a pool, the runners in
// CREATING, PREPARING or WAITING_FOR_WORK without a request beyond the
// pool's QUEUED requests count as warm. Without WarmPooler, profiles of the
// kind get no warm runners.
type WarmPooler interface {
	WarmPools(ctx context.Context, orgID string) ([]string, error)
}

// WarmPoolLocker is an optional interface of a WarmPooler. The dispatcher
// reads WarmPools before it reserves a warm runner, so a pool can end in
// between (GITHUB_JOB: an unlink or a suspension of the installation).
// LockWarmPool runs in the reservation transaction, after the organization
// share lock, and takes a share lock on the pool's source row when the pool
// is still active. It reports false when the pool ended; the dispatcher then
// reserves no runner. A change that ends a pool takes the exclusive lock of
// the same row, so a reservation either commits before the change (and the
// clean-up of the change retires it) or sees the ended pool.
type WarmPoolLocker interface {
	LockWarmPool(ctx context.Context, tx pgx.Tx, orgID, pool string) (bool, error)
}

// WarmReclaimer is an optional interface of a WarmPooler. When OwnSand has
// no capacity for a request, the dispatcher may reclaim a warm runner of a
// runner pool of another profile; ReclaimWarm deletes that runner r with
// RUNNER_END_REASON_WARM_RECLAIMED after it removed its registration
// outside OwnSand, and reports whether it deleted it (false: the runner
// took work meanwhile or its registration stays). Without WarmReclaimer,
// the warm runners of the kind are not reclaimed.
type WarmReclaimer interface {
	ReclaimWarm(ctx context.Context, r *Runner) (bool, error)
}

// RequestDecorator is an optional interface of an Adapter that adds
// kind-specific fields (GITHUB_JOB: the GitHub job) to the API form of its
// requests. WorkService calls it for every response; an error is logged and
// the requests stay without the fields.
type RequestDecorator interface {
	DecorateRequests(ctx context.Context, q db.Querier, orgID string, reqs []*sandrunv1.Request) error
}

// StartResult is the outcome of Adapter.Start.
type StartResult struct {
	// Busy: the runner serves its request at once (DEV_SESSION). The runner
	// becomes BUSY and the request RUNNING.
	Busy bool
	// ProgramExecID is the exec of the runner program, which the engine
	// follows with AttachExec. The runner becomes WAITING_FOR_WORK.
	ProgramExecID string
}

// RequestEnd is a terminal request state and its end reason.
type RequestEnd struct {
	State  sandrunv1.RequestState
	Reason sandrunv1.RequestEndReason
	// RunnerID records a verified association in request history if the
	// request has no runner ID yet. The runner itself does not change.
	RunnerID string
}

// SandboxOutcome is the outcome of an unexpected sandbox end.
type SandboxOutcome struct {
	// RunnerState is DELETED or FAILED, with RunnerReason.
	RunnerState  sandrunv1.RunnerState
	RunnerReason sandrunv1.RunnerEndReason
	// Request is the end of the runner's request; KeepRequest leaves it.
	Request     RequestEnd
	KeepRequest bool
}

// DeleteCause is why SandRun deletes a runner that has a request.
type DeleteCause int

const (
	DeleteByUser DeleteCause = iota + 1
	DeleteMemberRemoved
	DeleteCleanUp
	DeleteOwnSandUnlink
)

// Guest is the sandbox of a runner during Prepare and Start.
type Guest struct {
	Client  ownsandclient.Client
	Runner  *Runner
	Request *Request // nil for a runner without a request
	// Profile is the runner's profile, or nil when it was deleted.
	Profile *profile.Profile
	// SandboxMaxTTL is the stored creation-time TTL for an agent session
	// at Start, or zero if it could not be read.
	SandboxMaxTTL time.Duration
	// ProgramExecID is the reserved program exec ID of a Claude Code, Cursor,
	// OpenAI Codex or Devin start, which the engine reserves before Start.
	ProgramExecID string
	// ReserveProgramExec is set for an adapter that reserves the exec ID
	// itself right before it sends the exec (GITHUB_JOB). It stores the ID
	// durably and returns it, or fails with ErrProgramStartNotReserved when
	// this driver does not own the start anymore.
	ReserveProgramExec func(ctx context.Context) (string, error)
}

// ErrProgramStartNotReserved reports that Guest.ReserveProgramExec lost the
// start to another driver or a state change. Start returns it unwrapped
// (errors.Is) and the engine retries without failing the runner.
var ErrProgramStartNotReserved = errors.New("the program start reservation is not held")

// ErrStartDeferred reports that Start cannot continue yet and that failing
// the runner would be wrong: the runner may already hold a job (GITHUB_JOB:
// GitHub refused to remove the stored registration of a retried start
// because the runner took a job). Start returns it (errors.Is) before it
// sends an exec. The engine keeps the sandbox and the runner state, waits for
// the sandbox poll interval and calls Start again, unless a webhook settles
// the runner first.
var ErrStartDeferred = errors.New("the runner start is deferred")

// Exec runs one command in the guest and waits for its result.
func (g *Guest) Exec(ctx context.Context, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
	return g.Client.Exec(ctx, g.Runner.SandboxID, p)
}

// BaseAdapter has the default behavior of the lifecycle: a program exit
// ends the request with ENDED COMPLETED, an unexpected sandbox end fails the
// runner and the request (RUNNER_LOST), a deletion fails the request and no
// claim exists. Adapters embed it and replace what they need.
type BaseAdapter struct{}

func (BaseAdapter) ProgramExited(*Request, *ownsand.ExecResult) (RequestEnd, bool) {
	return RequestEnd{State: reqEnded, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED}, false
}

func (BaseAdapter) SandboxEnded(_ *Request, _ ownsandv1.SandboxEndReason) SandboxOutcome {
	return SandboxOutcome{
		RunnerState: runFailed, RunnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_SANDBOX_ENDED,
		Request: RequestEnd{State: reqFailed, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST},
	}
}

func (BaseAdapter) RunnerDeleted(_ *Request, cause DeleteCause) (RequestEnd, bool) {
	if cause == DeleteMemberRemoved {
		return RequestEnd{State: reqEnded, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_MEMBER_REMOVED}, false
	}
	return RequestEnd{State: reqFailed, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST}, false
}

func (BaseAdapter) ReleaseClaim(context.Context, *Request) error { return nil }
