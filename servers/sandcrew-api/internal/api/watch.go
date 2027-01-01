// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/events"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
)

// watch is the state that both streams share: the membership recheck, the
// keepalive and the rotation.
type watch struct {
	s         *Service
	ctx       context.Context
	keepalive func() error

	recheck      *time.Timer
	idle         *time.Timer
	rotation     *time.Timer
	checkedUntil time.Time
}

func (s *Service) newWatch(ctx context.Context, keepalive func() error) *watch {
	return &watch{s: s, ctx: ctx, keepalive: keepalive,
		recheck: time.NewTimer(0), idle: time.NewTimer(s.Watch.Keepalive), rotation: time.NewTimer(s.Watch.Rotation)}
}
func (w *watch) close() { w.recheck.Stop(); w.idle.Stop(); w.rotation.Stop() }

// check renews the grant for the same membership before sending more events.
func (w *watch) check() error {
	if time.Now().Before(w.checkedUntil) {
		return nil
	}
	w.checkedUntil = time.Now().Add(w.s.Watch.Recheck)
	ctx, cancel := context.WithTimeout(w.ctx, w.s.Watch.Deadline)
	defer cancel()
	if err := w.s.require(ctx, membership.Member); err != nil {
		return err
	}
	w.recheck.Reset(time.Until(w.checkedUntil))
	return nil
}

// send checks the membership and then sends one message.
func (w *watch) send(fn func() error) error {
	if err := w.check(); err != nil {
		return err
	}
	w.idle.Reset(w.s.Watch.Keepalive)
	return fn()
}

var errRotated = errors.New("stream rotation")

// wait returns when a change is ready. It keeps the stream alive meanwhile.
func (w *watch) wait(changed <-chan struct{}) error {
	for {
		select {
		case <-w.ctx.Done():
			return w.ctx.Err()
		case <-w.rotation.C:
			return errRotated
		case <-w.s.Draining:
			return errRotated
		case <-w.recheck.C:
			if err := w.check(); err != nil {
				return err
			}
		case <-w.idle.C:
			if err := w.send(w.keepalive); err != nil {
				return err
			}
		case <-changed:
			return nil
		}
	}
}

func rotated(err error) error {
	if errors.Is(err, errRotated) {
		return nil
	}
	return err
}

const watchPage = 1000

func (s sessionAPI) WatchSession(ctx context.Context, r *connect.Request[pb.WatchSessionRequest], out *connect.ServerStream[pb.WatchSessionResponse]) (err error) {
	cur, err := s.session(ctx, r.Msg.OrganizationId, r.Msg.SessionId, true)
	if err != nil {
		return err
	}
	if err := validSequence(r.Msg.AfterSequence); err != nil {
		return err
	}
	if err := s.ready(ctx); err != nil {
		return err
	}
	user, id := cur.OwnerUserID, cur.ID
	sub := s.Hub.Subscribe(func(c events.Change) bool { return c.SessionID == id })
	defer sub.Close()
	// The baseline is as new as the subscription, so no change in between is
	// lost and none is reported twice.
	if cur, err = s.Sessions.Load(ctx, id); err != nil {
		return err
	}
	last := cur.Proto(user)

	stream, err := uuidv7.NewString()
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	// A heartbeat error ends the stream with that error instead of the
	// cancellation that wakes the stream reads.
	defer func() {
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) && !errors.Is(cause, context.DeadlineExceeded) {
			err = cause
		}
	}()
	// The row lock waits for a concurrent deletion of the session, and then
	// writes nothing. Without it, the foreign key check of this insert fails,
	// and the stream ends with internal instead of not_found.
	heartbeat := func(ctx context.Context) error {
		_, err := s.DB.Pool.Exec(ctx, `INSERT INTO session_viewers(instance_id,stream_id,session_id,user_id) SELECT $1,$2,session_id,$4 FROM sessions WHERE session_id=$3 FOR KEY SHARE
 ON CONFLICT(instance_id,stream_id) DO UPDATE SET heartbeat_at=now()`, s.InstanceID, stream, id, user)
		return err
	}
	if err := heartbeat(ctx); err != nil {
		return err
	}
	// The heartbeat runs for the whole stream, also while a page loop does not
	// reach the wait. It stops before the row is removed, so it cannot insert
	// the row again.
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		tick := time.NewTicker(s.Watch.Heartbeat)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := heartbeat(ctx); err != nil {
					if ctx.Err() == nil {
						stop(err)
					}
					return
				}
			}
		}
	}()
	defer func() {
		stop(nil)
		<-heartbeatDone
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := s.DB.Pool.Exec(end, "DELETE FROM session_viewers WHERE instance_id=$1 AND stream_id=$2", s.InstanceID, stream); err != nil {
			s.Log.WarnContext(end, "session_viewer_delete_failed", "session_id", id, "stream_id", stream)
		}
	}()
	w := s.newWatch(ctx, func() error {
		return out.Send(&pb.WatchSessionResponse{Event: &pb.WatchSessionResponse_Keepalive{Keepalive: &pb.Keepalive{}}})
	})
	defer w.close()

	after, caughtUp := r.Msg.AfterSequence, false
	for {
		for more := true; more; {
			var page []*pb.TranscriptEvent
			if page, more, err = s.Reader.Read(ctx, id, after, watchPage); err != nil {
				return s.readError(ctx, id, err)
			}
			for _, e := range page {
				if err := w.send(func() error {
					return out.Send(&pb.WatchSessionResponse{Event: &pb.WatchSessionResponse_TranscriptEvent{TranscriptEvent: e}})
				}); err != nil {
					return err
				}
				after = e.Sequence
			}
			select {
			case <-w.rotation.C:
				return nil
			case <-s.Draining:
				return nil
			default:
			}
		}
		if !caughtUp {
			caughtUp = true
			if err := w.send(func() error {
				return out.Send(&pb.WatchSessionResponse{Event: &pb.WatchSessionResponse_CaughtUp{CaughtUp: &pb.CaughtUp{}}})
			}); err != nil {
				return err
			}
		}
		cur, err := s.Sessions.Load(ctx, id)
		if err != nil {
			return err
		}
		if next := cur.Proto(user); !proto.Equal(next, last) {
			if err := w.send(func() error {
				return out.Send(&pb.WatchSessionResponse{Event: &pb.WatchSessionResponse_Session{Session: next}})
			}); err != nil {
				return err
			}
			last = next
		}
		if cur.LastSequence > after {
			// An event was stored after the page and before the session.
			continue
		}
		if err := w.wait(sub.C()); err != nil {
			return rotated(err)
		}
		// The next reads start at the cursor of this stream, so they see every
		// change that led to the signal. A lost listener needs no other
		// handling: the hub signals again once it listens, and the reads then
		// also see the changes that committed without a notification.
		sub.Take()
	}
}

// ready waits until the listener runs, because a subscription alone does not
// receive the changes.
func (s *Service) ready(ctx context.Context) error {
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.Hub.Ready(wait); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errWatchLost
	}
	return nil
}

var errWatchLost = connect.NewError(connect.CodeUnavailable, errors.New("The stream was interrupted. Connect again."))

func (s sessionAPI) WatchSessions(ctx context.Context, r *connect.Request[pb.WatchSessionsRequest], out *connect.ServerStream[pb.WatchSessionsResponse]) error {
	user, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Member)
	if err != nil {
		return err
	}
	if err := s.ready(ctx); err != nil {
		return err
	}
	sub := s.Hub.Subscribe(func(c events.Change) bool { return c.Metadata && c.OrganizationID == org })
	defer sub.Close()
	keepalive := func() error {
		return out.Send(&pb.WatchSessionsResponse{Event: &pb.WatchSessionsResponse_Keepalive{Keepalive: &pb.Keepalive{}}})
	}
	w := s.newWatch(ctx, keepalive)
	defer w.close()
	// The first message tells the client that the subscription is live, so that
	// it can read the current sessions.
	if err := w.send(keepalive); err != nil {
		return err
	}
	for {
		if err := w.wait(sub.C()); err != nil {
			return rotated(err)
		}
		changes, lost := sub.Take()
		if lost {
			// This stream has no cursor, so the client must read the list again.
			return errWatchLost
		}
		for id, c := range changes {
			var res *pb.WatchSessionsResponse
			cur, err := s.Sessions.Load(ctx, id)
			switch {
			case c.Deleted || errors.Is(err, sessions.ErrGone):
				res = &pb.WatchSessionsResponse{Event: &pb.WatchSessionsResponse_SessionDeleted{SessionDeleted: &pb.SessionDeleted{SessionId: id}}}
			case err != nil:
				return err
			default:
				res = &pb.WatchSessionsResponse{Event: &pb.WatchSessionsResponse_Session{Session: cur.Proto(user)}}
			}
			if err := w.send(func() error { return out.Send(res) }); err != nil {
				return err
			}
		}
	}
}
