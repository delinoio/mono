// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/notify"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

// Terminal reports whether SandRun ended the dev session.
func Terminal(state sandrunv1.RequestState) bool {
	switch state {
	case sandrunv1.RequestState_REQUEST_STATE_ENDED, sandrunv1.RequestState_REQUEST_STATE_CANCELED,
		sandrunv1.RequestState_REQUEST_STATE_EXPIRED, sandrunv1.RequestState_REQUEST_STATE_FAILED:
		return true
	}
	return false
}

func endReason(dev *sandrunv1.DevSession) pb.SessionEndReason {
	switch dev.EndReason {
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED, sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE:
		return pb.SessionEndReason_SESSION_END_REASON_START_FAILED
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT:
		return pb.SessionEndReason_SESSION_END_REASON_QUEUE_EXPIRED
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST:
		return pb.SessionEndReason_SESSION_END_REASON_DEVICE_LOST
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_RESTORE_FAILED:
		return pb.SessionEndReason_SESSION_END_REASON_RESTORE_FAILED
	}
	return pb.SessionEndReason_SESSION_END_REASON_EXECUTOR_ENDED
}

// End ends the session once. The worker of the session then deletes the dev
// session, when SandRun did not end it, and flushes the tail.
func (t *Tx) End(ctx context.Context, reason pb.SessionEndReason) error {
	if t.EndReason != nil {
		return nil
	}
	if _, err := t.Exec(ctx, "DELETE FROM pending_inputs WHERE session_id=$1", t.ID); err != nil {
		return err
	}
	if _, err := t.Exec(ctx, "DELETE FROM bridge_control_keys WHERE session_id=$1", t.ID); err != nil {
		return err
	}
	t.Pending = 0
	now := t.Now
	t.EndReason, t.EndedAt, t.ScheduledDeletion = &reason, &now, nil
	t.DevCleanup = t.SandboxOwned && !Terminal(t.DevState)
	t.Runtime.PauseRequested, t.Runtime.ResumeAfterPause, t.Runtime.Permissions = false, false, nil
	t.Runtime.AcceptedPermissionMode = nil
	switch reason {
	case pb.SessionEndReason_SESSION_END_REASON_DEVICE_LOST:
		t.Notify(notify.DeviceLost)
	case pb.SessionEndReason_SESSION_END_REASON_RESTORE_FAILED:
		t.Notify(notify.RestoreFailed)
	case pb.SessionEndReason_SESSION_END_REASON_PAUSED_RETENTION_EXPIRED:
		t.Notify(notify.RetentionExpired)
	case pb.SessionEndReason_SESSION_END_REASON_BRIDGE_UNSUPPORTED:
		t.Notify(notify.BridgeUnsupported)
	}
	return nil
}

// applyDev stores a newer SandRun view of the dev session.
func (t *Tx) applyDev(ctx context.Context, dev *sandrunv1.DevSession) error {
	if t.Ended() {
		if Terminal(dev.State) {
			t.DevState, t.DevCleanup = dev.State, false
		}
		return nil
	}
	if t.ExecutorKind == direct && dev.State == sandrunv1.RequestState_REQUEST_STATE_RUNNING && pb.GuestOs(dev.GuestOs) != t.GuestOS {
		// A snapshot or template can resolve to a different OS than the requested bridge.
		return t.End(ctx, pb.SessionEndReason_SESSION_END_REASON_START_FAILED)
	}
	if t.ExecutorKind == attach && dev.State == sandrunv1.RequestState_REQUEST_STATE_PAUSED {
		// External pauses belong to the sandbox owner. Wait for an external resume.
		dev.State = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		dev.DeviceState = sandrunv1.DeviceState_DEVICE_STATE_OFFLINE
	}
	if dev.OwnsandDeviceId != "" {
		t.Runtime.OwnSandDeviceID = dev.OwnsandDeviceId
	}
	if dev.WorkspacePath != "" {
		t.WorkspacePath = dev.WorkspacePath
	}
	offline := dev.DeviceState == sandrunv1.DeviceState_DEVICE_STATE_OFFLINE
	prev := t.DevState
	if prev == dev.State && offline == t.Runtime.Offline {
		return nil
	}
	r := &t.Runtime
	r.DevRevision++
	r.Offline = offline
	t.DevState = dev.State
	if Terminal(dev.State) {
		return t.End(ctx, endReason(dev))
	}
	if prev == dev.State {
		return nil
	}
	svc := t.svc
	switch dev.State {
	case sandrunv1.RequestState_REQUEST_STATE_RUNNING:
		if prev == sandrunv1.RequestState_REQUEST_STATE_QUEUED || prev == sandrunv1.RequestState_REQUEST_STATE_STARTING {
			break
		}
		// The sandbox was paused, or can have been, since the last read.
		r.CatchingUp, r.PauseRequested, r.ResumeAfterPause, r.ResumeWaitExpired = true, false, false, false
		t.ScheduledDeletion = nil
		if from := r.ResumeQueuedAt; from != nil {
			wait := t.Now.Sub(*from)
			r.ResumeQueuedAt = nil
			t.OnCommit(func() { svc.Metrics.QueueWait(context.WithoutCancel(ctx), metrics.Resume, max(wait, 0)) })
		}
	case sandrunv1.RequestState_REQUEST_STATE_PAUSED:
		r.PauseRequested = false
		at := t.Now
		if dev.PausedAt != nil {
			at = dev.PausedAt.AsTime()
		}
		waited := prev == sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED || prev == sandrunv1.RequestState_REQUEST_STATE_RESUMING
		r.ResumeWaitExpired, r.ResumeQueuedAt = waited, nil
		if waited {
			// The input that asked for this resume does not start another one.
			r.ResumeAfterPause = false
		}
		shown := t.ScheduledDeletion
		if !waited {
			shown = nil
		}
		t.PausedAt = &at
		return t.schedule(ctx, shown, !waited)
	case sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED, sandrunv1.RequestState_REQUEST_STATE_RESUMING:
		r.PauseRequested, r.ResumeAfterPause, r.ResumeWaitExpired = false, false, false
		if r.ResumeQueuedAt == nil {
			from := t.Now
			if dev.ResumeQueuedAt != nil {
				from = dev.ResumeQueuedAt.AsTime()
			}
			r.ResumeQueuedAt = &from
		}
	}
	if t.StartedAt == nil && prev == sandrunv1.RequestState_REQUEST_STATE_QUEUED && dev.State != prev {
		wait := t.Now.Sub(t.CreatedAt)
		if dev.StartedAt != nil && dev.StartedAt.AsTime().After(t.CreatedAt) {
			wait = dev.StartedAt.AsTime().Sub(t.CreatedAt)
		}
		t.OnCommit(func() { svc.Metrics.QueueWait(context.WithoutCancel(ctx), metrics.Create, max(wait, 0)) })
	}
	if t.StartedAt == nil && dev.State == sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		at := t.Now
		if dev.StartedAt != nil {
			at = dev.StartedAt.AsTime()
		}
		t.StartedAt = &at
	}
	return nil
}

// schedule sets the scheduled deletion time of a paused session. A time that
// was already shown stays, unless the current retention makes it earlier.
func (t *Tx) schedule(ctx context.Context, shown *time.Time, fresh bool) error {
	days := new(int)
	*days = DefaultRetentionDays
	err := t.QueryRow(ctx, "SELECT paused_session_retention_days FROM organization_settings WHERE organization_id=$1", t.OrganizationID).Scan(&days)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	t.ScheduledDeletion = shown
	if days == nil || shown == nil && !fresh {
		return nil
	}
	if at := t.PausedAt.Add(time.Duration(*days) * 24 * time.Hour); shown == nil || at.Before(*shown) {
		t.ScheduledDeletion = &at
	}
	return nil
}

// Defaults of the organization settings.
const (
	DefaultRetentionDays = 30
	DefaultPauseDelay    = 10 * time.Minute
)

// Poll reads the dev session from SandRun and applies it. A read that started
// before a newer change is dropped and repeated.
func (s *Service) Poll(ctx context.Context, id string) (*Session, error) {
	for range 5 {
		cur, err := s.Load(ctx, id)
		if err != nil || cur.Ended() && !cur.DevCleanup {
			return cur, err
		}
		dev, err := s.Executor(cur).GetDevSession(sandrun.WithOrigin(ctx, cur.Runtime.OriginClientID), cur.OwnerUserID, cur.OrganizationID, cur.DevSessionID)
		if sandrun.Code(err) == connect.CodeNotFound && err != nil {
			// Access loss ends collection. OwnSand enforces the lifetime
			// membership independently, even if this user cannot delete.
			// Attachments have no lifetime binding from SandCrew.
			dev, err = &sandrunv1.DevSession{State: sandrunv1.RequestState_REQUEST_STATE_ENDED}, nil
		}
		if err != nil {
			return nil, err
		}
		next, applied, err := s.applyNewer(ctx, cur, dev)
		if err != nil || applied {
			return next, err
		}
	}
	return s.Load(ctx, id)
}

// applyNewer stores dev when no other result replaced the view that seen has.
func (s *Service) applyNewer(ctx context.Context, seen *Session, dev *sandrunv1.DevSession) (*Session, bool, error) {
	applied := false
	next, err := s.Mutate(ctx, seen.ID, func(t *Tx) error {
		if applied = t.Runtime.DevRevision == seen.Runtime.DevRevision; !applied {
			return nil
		}
		t.Runtime.Stale = false
		return t.applyDev(ctx, dev)
	})
	return next, applied, err
}

// PauseSession requests a pause without the idle delay. The row lock orders
// this change with input delivery. A retry must preserve any queued resume.
func (s *Service) PauseSession(ctx context.Context, id string) (*Session, error) {
	return s.Mutate(ctx, id, func(t *Tx) error {
		if t.ExecutorKind == attach {
			return precondition("An attached sandbox cannot be paused.")
		}
		switch t.derive(t.Pending) {
		case pb.SessionState_SESSION_STATE_PAUSING, pb.SessionState_SESSION_STATE_PAUSED:
			return nil
		case pb.SessionState_SESSION_STATE_WAITING_FOR_INPUT:
			t.Runtime.PauseRequested, t.Runtime.ResumeAfterPause = true, false
			return nil
		default:
			return precondition("Only a session waiting for input can pause.")
		}
	})
}

// BeginPause changes the session to PAUSING when it waited for the pause delay
// and no input arrived. It reports whether the session is PAUSING.
func (s *Service) BeginPause(ctx context.Context, id string) (bool, error) {
	next, err := s.Mutate(ctx, id, func(t *Tx) error {
		if t.ExecutorKind == attach {
			return nil
		}
		delay, err := pauseDelay(ctx, t, t.OrganizationID)
		if err != nil {
			return err
		}
		if t.State == pb.SessionState_SESSION_STATE_WAITING_FOR_INPUT && t.Pending == 0 && !t.Now.Before(t.WaitingSince.Add(delay)) {
			t.Runtime.PauseRequested, t.Runtime.ResumeAfterPause = true, false
		}
		return nil
	})
	return err == nil && next.Runtime.PauseRequested, err
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func pauseDelay(ctx context.Context, q querier, org string) (time.Duration, error) {
	var seconds int64
	err := q.QueryRow(ctx, "SELECT pause_delay_seconds FROM organization_settings WHERE organization_id=$1", org).Scan(&seconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultPauseDelay, nil
	}
	return time.Duration(seconds) * time.Second, err
}

// PauseDue returns how long the session must still wait before its pause.
func (s *Service) PauseDue(ctx context.Context, cur *Session) (time.Duration, error) {
	delay, err := pauseDelay(ctx, s.DB.Pool, cur.OrganizationID)
	if err != nil {
		return 0, err
	}
	var waited float64
	if err := s.DB.Pool.QueryRow(ctx, "SELECT extract(epoch FROM clock_timestamp()-$1::timestamptz)::float8", cur.WaitingSince).Scan(&waited); err != nil {
		return 0, err
	}
	return delay - time.Duration(waited*float64(time.Second)), nil
}

// Pause asks SandRun to pause a session that is PAUSING.
func (s *Service) Pause(ctx context.Context, cur *Session) error {
	dev, err := s.Executor(cur).PauseDevSession(ctx, cur.OwnerUserID, cur.OrganizationID, cur.DevSessionID)
	if err == nil {
		_, _, err = s.applyNewer(ctx, cur, dev)
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.Metrics.PauseFailure(ctx, sandrun.Code(err))
	switch sandrun.Code(err) {
	case connect.CodeFailedPrecondition, connect.CodeNotFound, connect.CodeInvalidArgument, connect.CodePermissionDenied:
		// SandRun rejected the pause. A dev session that still runs goes on, and
		// the pause delay starts again.
		next, pollErr := s.Poll(ctx, cur.ID)
		if pollErr != nil || next.DevState != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
			return err
		}
		_, _ = s.Mutate(ctx, cur.ID, func(t *Tx) error {
			if t.DevState == sandrunv1.RequestState_REQUEST_STATE_RUNNING {
				t.Runtime.PauseRequested, t.Runtime.ResumeAfterPause = false, false
			}
			return nil
		})
	}
	return err
}

// Resume asks SandRun for the resume of a paused dev session and stores the
// result.
func (s *Service) Resume(ctx context.Context, cur *Session) (*Session, error) {
	ctx = sandrun.WithOrigin(ctx, cur.Runtime.OriginClientID)
	dev, err := s.Executor(cur).ResumeDevSession(ctx, cur.OwnerUserID, cur.OrganizationID, cur.DevSessionID)
	if err != nil {
		if ctx.Err() == nil {
			s.Metrics.ResumeFailure(ctx, sandrun.Code(err))
			if c := sandrun.Code(err); c == connect.CodeFailedPrecondition || c == connect.CodeNotFound {
				// The stored state is behind SandRun. Correct it for the next try.
				_, _ = s.Poll(ctx, cur.ID)
			} else {
				// SandRun can have accepted the call.
				_, _ = s.Mutate(ctx, cur.ID, func(t *Tx) error { t.Runtime.Stale = true; return nil })
			}
		}
		return nil, err
	}
	next, applied, err := s.applyNewer(ctx, cur, dev)
	if err != nil || applied {
		return next, err
	}
	return s.Poll(ctx, cur.ID)
}

// DeleteDev deletes the dev session of a session that SandCrew ended.
func (s *Service) DeleteDev(ctx context.Context, cur *Session) error {
	ctx = sandrun.WithOrigin(ctx, cur.Runtime.OriginClientID)
	if err := s.deleteDev(ctx, cur.ExecutorKind, cur.OwnerUserID, cur.OrganizationID, cur.DevSessionID); err != nil {
		return err
	}
	_, err := s.Mutate(ctx, cur.ID, func(t *Tx) error {
		t.DevState, t.DevCleanup = sandrunv1.RequestState_REQUEST_STATE_ENDED, false
		return nil
	})
	return err
}
func (s *Service) deleteDev(ctx context.Context, kind pb.ExecutorKind, user, org, dev string) error {
	if kind == attach {
		return nil
	}
	_, err := s.executor(kind).DeleteDevSession(ctx, user, org, dev)
	if err != nil && sandrun.Code(err) == connect.CodeNotFound {
		return nil
	}
	return err
}

// ExpirePaused shortens scheduled deletions to the current retention and ends
// the sessions whose time came. The lease holder calls it every minute.
func (s *Service) ExpirePaused(ctx context.Context) error {
	const paused = "state<>10 AND dev_state=9 AND scheduled_deletion_at IS NOT NULL"
	due, err := s.Query(ctx, paused+` AND (scheduled_deletion_at<=now() OR EXISTS(SELECT 1 FROM organization_settings o
 WHERE o.organization_id=sessions.organization_id AND paused_at+o.paused_session_retention_days*interval '24 hours'<scheduled_deletion_at))`)
	if err != nil {
		return err
	}
	var failed error
	for _, cur := range due {
		_, err := s.Mutate(ctx, cur.ID, func(t *Tx) error {
			if t.Ended() || t.DevState != sandrunv1.RequestState_REQUEST_STATE_PAUSED || t.ScheduledDeletion == nil {
				return nil
			}
			if err := t.schedule(ctx, t.ScheduledDeletion, false); err != nil {
				return err
			}
			if t.Now.Before(*t.ScheduledDeletion) {
				return nil
			}
			return t.End(ctx, pb.SessionEndReason_SESSION_END_REASON_PAUSED_RETENTION_EXPIRED)
		})
		if err != nil && !errors.Is(err, ErrGone) {
			failed = err
		}
	}
	return failed
}
