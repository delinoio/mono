// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"strconv"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/prototime"
)

// WaitTimer is the timer of one driver wait. The driver creates one timer per
// wait and stops it when the wait ends, whatever ended it.
type WaitTimer interface {
	// C delivers the expiry of the wait.
	C() <-chan time.Time
	// Stop releases the timer. It is safe to call after expiry.
	Stop()
}

// WaitTimerFactory creates a WaitTimer that expires after d. Integration
// fixtures use it to observe the requested duration and to deliver the expiry
// at a chosen moment.
type WaitTimerFactory func(d time.Duration) WaitTimer

// systemWaitTimer is the production WaitTimer, a time.Timer.
type systemWaitTimer struct{ t *time.Timer }

func (s systemWaitTimer) C() <-chan time.Time { return s.t.C }
func (s systemWaitTimer) Stop()               { s.t.Stop() }

// defaultWaitTimer is the factory that production uses.
func defaultWaitTimer(d time.Duration) WaitTimer { return systemWaitTimer{t: time.NewTimer(d)} }

// Source is who sent the demand of a request. Together with the source key
// it is unique per organization.
type Source int16

const (
	SourceUnspecified Source = iota
	SourceDevSession
	SourceGitHub
)

// Request is a stored request.
type Request struct {
	ID             string
	OrganizationID string
	ProfileID      string
	Kind           sandrunv1.WorkloadKind
	Source         Source
	SourceKey      string
	State          sandrunv1.RequestState
	EndReason      sandrunv1.RequestEndReason
	Priority       sandrunv1.Priority
	QueueTime      time.Time
	QueueDeadline  time.Time
	StartTime      *time.Time
	EndTime        *time.Time
	RunnerID       string
	StartAttempts  int32
	OwnerUserID    string
	Label          string
	PoolKey        string
	CreateTime     time.Time
	UpdateTime     time.Time
	ChangeSeq      int64
	// PauseTime is the time of the last completed pause of a dev session.
	PauseTime *time.Time
	// ResumeQueueTime and ResumeQueueDeadline are set while a resume of a dev
	// session is in the queue or in progress (RESUME_QUEUED and RESUMING).
	ResumeQueueTime     *time.Time
	ResumeQueueDeadline *time.Time
	// QueueOrderTime orders the request in the ListRequests open list and its
	// page tokens. A resume sets it to the resume time and it stays set when
	// the resume starts and ends, so the position of a request does not move
	// backward between pages. NULL means that an older instance wrote the row.
	QueueOrderTime *time.Time
}

// queueDeadline is when the maximum queue wait of a request in the queue ends:
// the one of its resume in RESUME_QUEUED, the one of its creation otherwise.
func (r *Request) queueDeadline() time.Time {
	if r.State == reqResumeQueued && r.ResumeQueueDeadline != nil {
		return *r.ResumeQueueDeadline
	}
	return r.QueueDeadline
}

// effectiveQueueTime is the time that orders a request in the open list: the
// stored queue order time, or for a row of an older instance the resume queue
// time, then the queue time. It matches effectiveQueueTimeSQL.
func (r *Request) effectiveQueueTime() time.Time {
	if r.QueueOrderTime != nil {
		return *r.QueueOrderTime
	}
	if r.ResumeQueueTime != nil {
		return *r.ResumeQueueTime
	}
	return r.QueueTime
}

// Runner is a stored runner.
type Runner struct {
	ID               string
	OrganizationID   string
	ProfileID        string
	Kind             sandrunv1.WorkloadKind
	GuestOS          sandrunv1.GuestOs
	State            sandrunv1.RunnerState
	EndReason        sandrunv1.RunnerEndReason
	RequestID        string
	PoolKey          string
	IdempotencyKey   string
	SandboxID        string
	DeviceID         string
	OwnSandEndReason string
	WorkspacePath    string
	// DeviceState is the state of the device as of the last sandbox check. It is
	// recorded for dev sessions only.
	DeviceState   sandrunv1.DeviceState
	ProgramExecID string
	CreateTime    time.Time
	ReadyTime     *time.Time
	EndTime       *time.Time
	UpdateTime    time.Time
	ChangeSeq     int64
	// A GitHub runner program may have started before its outcome was recorded.
	pendingProgramExecID string
	legacyProgramStart   bool
	// A pool runner can have a queued sponsor before GitHub assigns work.
	sponsorRequestID string
	// A pending surplus removal, or a GitHub registration that is already
	// removed while the runner is still idle (for example after a failed
	// unlink retirement commit), makes a pool runner unavailable to dispatch.
	removalPending bool
	// staleGroup is set when the registration of a pool runner used a GitHub
	// runner group other than the one its installation uses now. Such a runner
	// can still take and finish work, but it no longer covers queued requests
	// of its pool, because a job that only the current group serves cannot
	// run on it. Unknown groups (0) are never stale.
	staleGroup bool
	// staleLabel is set when the registration label of a pool runner differs
	// from the current label of its profile (the profile was renamed). GitHub
	// schedules jobs by label, so such a runner cannot take a queued job of the
	// current label. It can still finish work that it already has. SandRun
	// neither removes it here nor registers it again.
	staleLabel bool
	// The revisions are set only for runners created by warm fill.
	warmProfileRevision string
	warmLinkRevision    string
	// A CreateSandbox call ended without an answer that proves its key
	// created nothing. Typed billing rejections record a retry time; the
	// driver sends no CreateSandbox before it.
	createUncertain         bool
	createBillingFailures   int16
	createBillingRetryAfter *time.Time
}

// Request states.
const (
	reqQueued   = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	reqStarting = sandrunv1.RequestState_REQUEST_STATE_STARTING
	reqRunning  = sandrunv1.RequestState_REQUEST_STATE_RUNNING
	reqEnded    = sandrunv1.RequestState_REQUEST_STATE_ENDED
	reqCanceled = sandrunv1.RequestState_REQUEST_STATE_CANCELED
	reqExpired  = sandrunv1.RequestState_REQUEST_STATE_EXPIRED
	reqFailed   = sandrunv1.RequestState_REQUEST_STATE_FAILED
	// The pause states of a dev session. Its runner stays BUSY in each of them.
	reqPausing      = sandrunv1.RequestState_REQUEST_STATE_PAUSING
	reqPaused       = sandrunv1.RequestState_REQUEST_STATE_PAUSED
	reqResumeQueued = sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED
	reqResuming     = sandrunv1.RequestState_REQUEST_STATE_RESUMING
)

// Runner states.
const (
	runCreating = sandrunv1.RunnerState_RUNNER_STATE_CREATING
	runPrep     = sandrunv1.RunnerState_RUNNER_STATE_PREPARING
	runWarm     = sandrunv1.RunnerState_RUNNER_STATE_WARM
	runWaiting  = sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	runBusy     = sandrunv1.RunnerState_RUNNER_STATE_BUSY
	runDeleting = sandrunv1.RunnerState_RUNNER_STATE_DELETING
	runDeleted  = sandrunv1.RunnerState_RUNNER_STATE_DELETED
	runFailed   = sandrunv1.RunnerState_RUNNER_STATE_FAILED
)

// RequestTerminal reports whether a request state is terminal.
func RequestTerminal(s sandrunv1.RequestState) bool {
	return s == reqEnded || s == reqCanceled || s == reqExpired || s == reqFailed
}

// RunnerTerminal reports whether a runner state is terminal.
func RunnerTerminal(s sandrunv1.RunnerState) bool { return s == runDeleted || s == runFailed }

// openRequestStates are the non-terminal request states.
var openRequestStates = append([]int16{int16(reqQueued)}, startedRequestStates...)

// startedRequestStates are the non-terminal request states of a request that a
// runner serves.
var startedRequestStates = []int16{
	int16(reqStarting), int16(reqRunning), int16(reqPausing), int16(reqPaused), int16(reqResumeQueued), int16(reqResuming),
}

// openRunnerStates are the non-terminal runner states.
var openRunnerStates = []int16{int16(runCreating), int16(runPrep), int16(runWarm), int16(runWaiting), int16(runBusy), int16(runDeleting)}

const requestColumns = `request_id::text, organization_id::text, runner_profile_id::text, kind, source, source_key, state, end_reason, priority,
	queue_time, queue_deadline, start_time, end_time, COALESCE(runner_id::text, ''), start_attempts, owner_user_id, label, COALESCE(pool_key, ''),
	create_time, update_time, change_seq, pause_time, resume_queue_time, resume_queue_deadline, queue_order_time`

type scanner interface{ Scan(dest ...any) error }

// RequestColumns is the column list that ScanRequest reads.
const RequestColumns = requestColumns

// RunnerColumns is the column list that ScanRunner reads.
const RunnerColumns = runnerColumns

// ScanRequest reads a row of RequestColumns.
func ScanRequest(row interface{ Scan(dest ...any) error }) (*Request, error) { return scanRequest(row) }

// ScanRunner reads a row of RunnerColumns.
func ScanRunner(row interface{ Scan(dest ...any) error }) (*Runner, error) { return scanRunner(row) }

// OpenRequestStates are the non-terminal request states as stored.
func OpenRequestStates() []int16 { return append([]int16(nil), openRequestStates...) }

func scanRequest(row scanner) (*Request, error) {
	var r Request
	var kind, source, state, reason, priority int16
	if err := row.Scan(&r.ID, &r.OrganizationID, &r.ProfileID, &kind, &source, &r.SourceKey, &state, &reason, &priority,
		&r.QueueTime, &r.QueueDeadline, &r.StartTime, &r.EndTime, &r.RunnerID, &r.StartAttempts, &r.OwnerUserID, &r.Label, &r.PoolKey,
		&r.CreateTime, &r.UpdateTime, &r.ChangeSeq, &r.PauseTime, &r.ResumeQueueTime, &r.ResumeQueueDeadline, &r.QueueOrderTime); err != nil {
		return nil, err
	}
	r.Kind, r.Source, r.State = sandrunv1.WorkloadKind(kind), Source(source), sandrunv1.RequestState(state)
	r.EndReason, r.Priority = sandrunv1.RequestEndReason(reason), sandrunv1.Priority(priority)
	return &r, nil
}

const runnerColumns = `runner_id::text, organization_id::text, runner_profile_id::text, kind, guest_os, state, end_reason, COALESCE(request_id::text, ''),
	COALESCE(pool_key, ''), idempotency_key::text, COALESCE(ownsand_sandbox_id::text, ''), ownsand_device_id, ownsand_end_reason, workspace_path,
	COALESCE(program_exec_id::text, ''), COALESCE(pending_program_exec_id::text, ''), legacy_cursor_start,
	create_time, ready_time, end_time, update_time, change_seq,
	COALESCE(warm_profile_revision::text, ''), COALESCE(warm_link_revision::text, ''), COALESCE(sponsor_request_id::text, ''),
	EXISTS (SELECT FROM github_surplus_checks WHERE claimed_runner_id = runners.runner_id)
		OR EXISTS (SELECT FROM github_runners g WHERE g.runner_id = runners.runner_id AND g.registration_removed AND g.github_runner_id IS NOT NULL),
	create_uncertain, create_billing_failures, create_billing_retry_after,
	runner_group_stale(runner_id), runner_label_stale(runner_id), device_state`

// coversQueue reports whether the runner, when it is a pool runner without a
// request, may count as capacity for queued requests of its pool. A pending
// removal, a runner group change and a profile rename each rule it out.
func (r *Runner) coversQueue() bool {
	return !r.removalPending && !r.staleGroup && !r.staleLabel
}

func scanRunner(row scanner, extra ...any) (*Runner, error) {
	var r Runner
	var kind, guest, state, reason int16
	var device *int16
	columns := []any{&r.ID, &r.OrganizationID, &r.ProfileID, &kind, &guest, &state, &reason, &r.RequestID, &r.PoolKey, &r.IdempotencyKey,
		&r.SandboxID, &r.DeviceID, &r.OwnSandEndReason, &r.WorkspacePath, &r.ProgramExecID, &r.pendingProgramExecID, &r.legacyProgramStart,
		&r.CreateTime, &r.ReadyTime, &r.EndTime, &r.UpdateTime, &r.ChangeSeq, &r.warmProfileRevision, &r.warmLinkRevision, &r.sponsorRequestID, &r.removalPending,
		&r.createUncertain, &r.createBillingFailures, &r.createBillingRetryAfter, &r.staleGroup, &r.staleLabel, &device}
	if err := row.Scan(append(columns, extra...)...); err != nil {
		return nil, err
	}
	r.Kind, r.GuestOS, r.State, r.EndReason = sandrunv1.WorkloadKind(kind), sandrunv1.GuestOs(guest), sandrunv1.RunnerState(state), sandrunv1.RunnerEndReason(reason)
	if device != nil {
		r.DeviceState = sandrunv1.DeviceState(*device)
	}
	return &r, nil
}

// Proto returns the API form of a request.
func (r *Request) Proto() *sandrunv1.Request {
	out := &sandrunv1.Request{
		RequestId: r.ID, OrganizationId: r.OrganizationID, RunnerProfileId: r.ProfileID, Kind: r.Kind, State: r.State, EndReason: r.EndReason,
		Priority: r.Priority, QueuedAt: prototime.Timestamp(r.QueueTime), StartedAt: prototime.TimestampPtr(r.StartTime), EndedAt: prototime.TimestampPtr(r.EndTime),
		RunnerId: r.RunnerID, OwnerUserId: r.OwnerUserID, StartAttempts: r.StartAttempts,
	}
	if r.Source != SourceDevSession {
		out.SourceKey = r.SourceKey
	}
	return out
}

// Proto returns the API form of a runner. The runner pool of a GITHUB_JOB
// runner is the GitHub numeric installation ID in decimal.
func (r *Runner) Proto() *sandrunv1.Runner {
	out := &sandrunv1.Runner{
		RunnerId: r.ID, OrganizationId: r.OrganizationID, RunnerProfileId: r.ProfileID, Kind: r.Kind, State: r.State, EndReason: r.EndReason,
		OwnsandSandboxId: r.SandboxID, OwnsandDeviceId: r.DeviceID, RequestId: r.RequestID, CreatedAt: prototime.Timestamp(r.CreateTime),
		EndedAt: prototime.TimestampPtr(r.EndTime), OwnsandEndReason: r.OwnSandEndReason, GuestOs: r.GuestOS,
	}
	if r.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB {
		out.GithubInstallationId, _ = strconv.ParseInt(r.PoolKey, 10, 64)
	}
	return out
}
