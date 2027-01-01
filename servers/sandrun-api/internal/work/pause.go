// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

// This file pauses and resumes dev sessions. The owning contract is the Dev
// session pause and resume section of
// docs/servers-sandrun-api-foundation.md.
//
// The RPCs only store what the owner asked for (PauseRequestTx and
// ResumeRequestTx). The driver of the runner pauses the sandbox and follows its
// state, and the dispatcher resumes it in queue order. Every state change is
// a compare-and-set under the request lock, so a deletion that runs meanwhile
// wins. The runner stays BUSY in every state.

// resumeConfirmTimeout is how long a RESUMING dev session waits while OwnSand
// still reports its sandbox as PAUSED. OwnSand waits at most 60 seconds for the
// device to confirm a resume. After this time the resume did not take effect,
// and the dev session returns to the queue.
const resumeConfirmTimeout = 90 * time.Second

func (t Timing) resumeConfirmTimeout() time.Duration {
	if t.ResumeConfirmTimeout > 0 {
		return t.ResumeConfirmTimeout
	}
	return resumeConfirmTimeout
}

// transitionPauseTx changes the state of a started dev session request that tx
// has locked. fields are extra assignments with parameters from $4.
func (e *Engine) transitionPauseTx(ctx context.Context, tx pgx.Tx, r *Request, to sandrunv1.RequestState, fields string, args ...any) (*Request, error) {
	now := e.svc.NowUTC()
	set := "state = $2, update_time = $3"
	if fields != "" {
		set += ", " + fields
	}
	out, err := scanRequest(tx.QueryRow(ctx, "UPDATE requests SET "+set+" WHERE request_id = $1 RETURNING "+requestColumns, append([]any{r.ID, int16(to), now}, args...)...))
	if err != nil {
		return nil, err
	}
	// The transition can clear the queue time of the resume, which the queue
	// wait metric needs.
	observed := *out
	observed.ResumeQueueTime = r.ResumeQueueTime
	e.observeRequestTransition(ctx, tx, &observed, r.State, now)
	return out, nil
}

// PauseRequestTx starts the pause of a RUNNING dev session in the caller's
// transaction. It reports whether the state changed: a PAUSING or PAUSED dev
// session stays as it is, and every other state fails with
// failed_precondition. After the commit, call RunnerChanged for the runner of
// the returned request.
func (e *Engine) PauseRequestTx(ctx context.Context, tx pgx.Tx, id string) (*Request, bool, error) {
	r, err := e.LockRequest(ctx, tx, id)
	if err != nil {
		return nil, false, err
	}
	switch r.State {
	case reqPausing, reqPaused:
		return r, false, nil
	case reqRunning:
		r, err = e.transitionPauseTx(ctx, tx, r, reqPausing, "")
		return r, err == nil, err
	}
	return nil, false, api.ErrPrecondition("only a RUNNING dev session can be paused")
}

// resumeAssignments are the assignments that start a resume. The right sides
// read the row before the update, so creation_priority gets the priority of the
// creation at the first resume and keeps it at the later ones. queue_order_time
// stores the resume time as the open-list order of the request.
const resumeAssignments = `creation_priority = COALESCE(creation_priority, priority),
	priority = COALESCE($4::smallint, creation_priority, priority), resume_queue_time = $5, resume_queue_deadline = $6, queue_order_time = $5`

// ResumeRequestTx puts a PAUSED dev session into the queue in the caller's
// transaction, with the current priority and maximum queue wait of its runner
// profile. It reports whether the state changed: a RESUME_QUEUED, RESUMING or
// RUNNING dev session stays as it is, and every other state fails with
// failed_precondition. After the commit, wake the dispatcher
// (Service.WorkChanged).
func (e *Engine) ResumeRequestTx(ctx context.Context, tx pgx.Tx, id string) (*Request, bool, error) {
	r, err := e.LockRequest(ctx, tx, id)
	if err != nil {
		return nil, false, err
	}
	switch r.State {
	case reqResumeQueued, reqResuming, reqRunning:
		return r, false, nil
	case reqPausing:
		return nil, false, api.ErrPrecondition("the dev session is still PAUSING; resume it when it is PAUSED")
	case reqPaused:
	default:
		return nil, false, api.ErrPrecondition("only a PAUSED dev session can be resumed")
	}
	// A dev session outlives its runner profile. Without the profile, the
	// resume uses the values that the request got at its creation: a nil
	// priority selects the stored one, because an earlier resume can have
	// replaced r.Priority.
	var priority *int16
	wait := r.QueueDeadline.Sub(r.QueueTime)
	p, err := e.profiles.Get(ctx, tx, r.OrganizationID, r.ProfileID)
	switch {
	case err == nil:
		current := int16(p.Priority)
		priority, wait = &current, p.MaxQueueWait
	case !isCode(err, connect.CodeNotFound):
		return nil, false, err
	}
	now := e.svc.NowUTC()
	r, err = e.transitionPauseTx(ctx, tx, r, reqResumeQueued, resumeAssignments, priority, now, now.Add(wait))
	return r, err == nil, err
}

// clearResume are the assignments that end a resume. queue_order_time stays, so
// the position of the request in an open list does not move backward between
// page reads.
const clearResume = "resume_queue_time = NULL, resume_queue_deadline = NULL"

// casRequest changes the dev session of a runner from one state to another. It
// reports whether it did: a deletion, an expiry or another change that
// committed first wins.
func (e *Engine) casRequest(ctx context.Context, runnerID, requestID string, from, to sandrunv1.RequestState, fields string, args ...any) (bool, error) {
	changed := false
	err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		changed = false
		r, err := e.LockRequest(ctx, tx, requestID)
		if err != nil {
			return err
		}
		if r.State != from || r.RunnerID != runnerID {
			return nil
		}
		_, err = e.transitionPauseTx(ctx, tx, r, to, fields, args...)
		changed = err == nil
		return err
	})
	if err != nil && ctx.Err() == nil {
		e.svc.Logger.WarnContext(ctx, "request_update_failed", slog.String("request_id", requestID), slog.String("state", reqStateLabel(to)), slog.Any("error", err))
	}
	return changed && err == nil, err
}

// recordDeviceState stores whether the device of a dev session's sandbox is
// reachable. The runner has no recorded state until a check finds the device
// offline, so the usual check writes nothing.
func (e *Engine) recordDeviceState(ctx context.Context, r *Runner, sb *ownsandv1.Sandbox) {
	state := sandrunv1.DeviceState_DEVICE_STATE_ONLINE
	if sb.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE {
		state = sandrunv1.DeviceState_DEVICE_STATE_OFFLINE
	}
	if r.ReportedDeviceState() == state {
		return
	}
	if _, err := e.svc.DB.Pool.Exec(ctx, "UPDATE runners SET device_state = $2 WHERE runner_id = $1 AND state = ANY($3)", r.ID, int16(state), openRunnerStates); err != nil {
		if ctx.Err() == nil {
			e.svc.Logger.WarnContext(ctx, "runner_update_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		}
		return
	}
	r.DeviceState = state
	e.svc.Logger.InfoContext(ctx, "runner_device_state_changed", slog.String("runner_id", r.ID), slog.String("request_id", r.RequestID),
		slog.String("ownsand_device_id", r.DeviceID), slog.String("device_state", label(state, "DEVICE_STATE_")))
}

// ReportedDeviceState is the device state of a runner that is not ended: the
// recorded state, or ONLINE while no check found the device offline.
func (r *Runner) ReportedDeviceState() sandrunv1.DeviceState {
	if r.DeviceState == sandrunv1.DeviceState_DEVICE_STATE_UNSPECIFIED {
		return sandrunv1.DeviceState_DEVICE_STATE_ONLINE
	}
	return r.DeviceState
}

// stepDevSession moves a dev session through its pause states after the driver
// read its live sandbox sb, and returns the wait before the next check.
//
// The driver is the only writer that reports a sandbox as paused, and it reads
// the request after the sandbox. A RUNNING sandbox of a dev session that is
// PAUSED or waits for its resume was therefore resumed after the pause: by a
// call whose answer was lost, or by another OwnSand caller. The dev session then
// follows its sandbox. SandRun does not pause it again, because it pauses only
// for the owner.
func (e *Engine) stepDevSession(ctx context.Context, client ownsandclient.Client, r *Runner, sb *ownsandv1.Sandbox) time.Duration {
	poll := e.timing.SandboxPoll
	e.recordDeviceState(ctx, r, sb)
	if r.State != runBusy || r.RequestID == "" {
		return poll
	}
	req, err := e.GetRequest(ctx, e.svc.DB.Pool, r.OrganizationID, r.RequestID)
	if err != nil {
		if ctx.Err() == nil && !isCode(err, connect.CodeNotFound) {
			e.svc.Logger.WarnContext(ctx, "runner_request_load_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		}
		return poll
	}
	soon := min(poll, 2*time.Second)
	running := sb.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
	switch req.State {
	case reqPausing:
		if sb.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE {
			// The pause continues when the device is back.
			return poll
		}
		return e.pauseSandbox(ctx, client, r, req)
	case reqPaused, reqResumeQueued, reqResuming:
		if running {
			if _, err := e.casRequest(ctx, r.ID, req.ID, req.State, reqRunning, clearResume); err != nil {
				return poll
			}
			return 0
		}
		if req.State != reqResuming {
			return poll
		}
		if sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
			return poll
		}
		if e.svc.NowUTC().Sub(req.UpdateTime) < e.timing.resumeConfirmTimeout() {
			return soon
		}
		requeued, err := e.casRequest(ctx, r.ID, req.ID, reqResuming, reqResumeQueued, "")
		if err != nil {
			return poll
		}
		if requeued {
			e.svc.Logger.WarnContext(ctx, "dev_session_resume_unconfirmed", slog.String("request_id", req.ID), slog.String("runner_id", r.ID), slog.String("sandbox_id", r.SandboxID))
			e.Kick(r.OrganizationID)
		}
	}
	return poll
}

// pauseSandbox asks OwnSand for the pause of a PAUSING dev session and stores
// PAUSED when OwnSand confirms it. It sends the call also when the sandbox is
// already paused: OwnSand then keeps the sandbox paused for this caller, also
// when its own billing suspension paused it.
//
// The call has the limit of a status read, so a slow device cannot hold the
// driver. The pause continues in OwnSand after the limit, and the next call
// confirms it.
func (e *Engine) pauseSandbox(ctx context.Context, client ownsandclient.Client, r *Runner, req *Request) time.Duration {
	callCtx, cancel := context.WithTimeout(ctx, e.timing.createTimeout())
	sb, err := client.PauseSandbox(callCtx, r.SandboxID)
	cancel()
	switch {
	case ctx.Err() != nil:
		return 0
	case errors.Is(err, context.DeadlineExceeded), isCode(err, connect.CodeDeadlineExceeded):
		return min(e.timing.SandboxPoll, 2*time.Second)
	case err != nil:
		e.svc.Logger.WarnContext(ctx, "dev_session_pause_failed", slog.String("request_id", req.ID), slog.String("runner_id", r.ID),
			slog.String("sandbox_id", r.SandboxID), slog.Any("error", err))
		return e.timing.SandboxPoll
	case sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED:
		return min(e.timing.SandboxPoll, 2*time.Second)
	}
	if _, err := e.casRequest(ctx, r.ID, req.ID, reqPausing, reqPaused, "pause_time = $4", e.svc.NowUTC()); err != nil {
		return e.timing.SandboxPoll
	}
	// The pause can free capacity of the device.
	e.Kick(r.OrganizationID)
	return e.timing.SandboxPoll
}

// requestRunner returns the runner that serves req.
func requestRunner(runners []*Runner, req *Request) *Runner {
	for _, r := range runners {
		if r.RequestID == req.ID && r.ID == req.RunnerID {
			return r
		}
	}
	return nil
}

// reserveResume checks under the request lock that the resume of req can still
// start, and reserves it for one OwnSand call. A pass reads its queue once and
// can reach a resume much later, after its maximum queue wait ended or the dev
// session was deleted. While the reservation is held, expireResume leaves the
// resume in the queue, because a pause in the database cannot take back a
// ResumeSandbox call that is in progress.
//
// The dispatcher and the queue expiry run on the lease holder, so the reservation
// is in memory: both sides read or write it only under the request lock. release
// is nil when the resume must not start.
func (e *Engine) reserveResume(ctx context.Context, req *Request, r *Runner) (release func(), err error) {
	reserved := false
	err = e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		reserved = false
		cur, err := e.LockRequest(ctx, tx, req.ID)
		if err != nil {
			return err
		}
		if cur.State != reqResumeQueued || cur.RunnerID != r.ID || !e.svc.NowUTC().Before(cur.queueDeadline()) {
			return nil
		}
		e.resumeCalls.Store(req.ID, struct{}{})
		reserved = true
		return nil
	})
	if !reserved {
		return nil, err
	}
	release = func() { e.resumeCalls.Delete(req.ID) }
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// dispatchResume asks OwnSand to resume the sandbox of a RESUME_QUEUED dev
// session. OwnSand answers at once when the device has no free capacity or is
// offline (createUnavailable): the dev session then stays in the queue. It
// answers a resume that it accepted only when the sandbox runs again, so a call
// that reaches its limit (createStalled) counts as accepted; the driver returns
// the dev session to the queue when the resume did not take effect.
func (e *Engine) dispatchResume(ctx context.Context, client ownsandclient.Client, req *Request, r *Runner) createResult {
	if r == nil || r.State != runBusy || r.SandboxID == "" {
		return createSkipped
	}
	release, err := e.reserveResume(ctx, req, r)
	if err != nil {
		if ctx.Err() == nil {
			e.svc.Logger.WarnContext(ctx, "dev_session_resume_reserve_failed", slog.String("request_id", req.ID), slog.String("runner_id", r.ID), slog.Any("error", err))
		}
		return createSkipped
	}
	if release == nil {
		return createSkipped
	}
	defer release()
	callCtx, cancel := context.WithTimeout(ctx, e.timing.createTimeout())
	sb, err := client.ResumeSandbox(callCtx, r.SandboxID)
	cancel()
	stalled := errors.Is(err, context.DeadlineExceeded) || isCode(err, connect.CodeDeadlineExceeded)
	switch {
	case ctx.Err() != nil:
		return createSkipped
	case err == nil && !ownsand.IsTerminal(sb.GetState()), stalled:
		if _, err := e.casRequest(ctx, r.ID, req.ID, reqResumeQueued, reqResuming, ""); err != nil {
			return createFailed
		}
		e.kickRunner(r.ID)
		if stalled {
			e.Kick(req.OrganizationID)
			return createStalled
		}
		return createOK
	case rejected(err, connect.CodeUnavailable):
		e.svc.Logger.InfoContext(ctx, "dev_session_resume_waiting", slog.String("request_id", req.ID), slog.String("runner_id", r.ID),
			slog.String("sandbox_id", r.SandboxID), slog.Any("error", err))
		return createUnavailable
	}
	// The sandbox can have ended, for example because its state could not be
	// restored. The driver reads the end and its reason.
	e.svc.Logger.WarnContext(ctx, "dev_session_resume_failed", slog.String("request_id", req.ID), slog.String("runner_id", r.ID),
		slog.String("sandbox_id", r.SandboxID), slog.Any("error", err))
	e.kickRunner(r.ID)
	return createFailed
}

// reclaimWarmForResume reclaims a warm runner on the device of r after that
// device had no capacity for the resume of req. A warm runner on another device
// cannot help. An offline device rejects a resume with the same code, and a
// deletion there frees nothing for it.
func (e *Engine) reclaimWarmForResume(ctx context.Context, orgID string, req *Request, queued []*Request, runners []*Runner, r *Runner) reclaimResult {
	if r.DeviceID == "" || r.ReportedDeviceState() == sandrunv1.DeviceState_DEVICE_STATE_OFFLINE {
		return reclaimNone
	}
	return e.reclaimWarmForDemand(ctx, orgID, req, queued, runners, func(w *Runner) bool { return w.DeviceID == r.DeviceID })
}

// expireResume returns a RESUME_QUEUED dev session whose maximum queue wait
// ended to PAUSED. The dev session does not end, and its owner can ask for the
// resume again. A resume whose OwnSand call is in progress (reserveResume) stays:
// the result of the call decides, and the next expiry round returns a resume that
// OwnSand could not place.
func (e *Engine) expireResume(ctx context.Context, id string) error {
	return e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		r, err := e.LockRequest(ctx, tx, id)
		if err != nil || r.State != reqResumeQueued || e.svc.NowUTC().Before(r.queueDeadline()) {
			return err
		}
		if _, calling := e.resumeCalls.Load(id); calling {
			return nil
		}
		_, err = e.transitionPauseTx(ctx, tx, r, reqPaused, clearResume)
		return err
	})
}
