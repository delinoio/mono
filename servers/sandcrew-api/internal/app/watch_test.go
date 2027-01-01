// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/events"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
)

// list collects what one WatchSessions stream receives.
type list struct {
	mu       sync.Mutex
	sessions []*pb.Session
	deleted  []string
	alive    int
	done     chan error
}

func (e *env) watchList(user, org string) *list {
	e.t.Helper()
	w := &list{done: make(chan error, 1)}
	stream, err := e.as(user).WatchSessions(e.t.Context(), connect.NewRequest(&pb.WatchSessionsRequest{OrganizationId: org}))
	if err != nil {
		e.t.Fatal(err)
	}
	go func() {
		for stream.Receive() {
			w.mu.Lock()
			switch v := stream.Msg().Event.(type) {
			case *pb.WatchSessionsResponse_Session:
				w.sessions = append(w.sessions, v.Session)
			case *pb.WatchSessionsResponse_SessionDeleted:
				w.deleted = append(w.deleted, v.SessionDeleted.SessionId)
			case *pb.WatchSessionsResponse_Keepalive:
				w.alive++
			}
			w.mu.Unlock()
		}
		w.done <- stream.Err()
	}()
	e.eventually("the live stream", func() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.alive > 0 })
	return w
}

func TestWatchFreshness(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"not_found", "unavailable", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t).setup()
			s, m := e.idleSession(e.manual())
			one := e.watch(alice, s.SessionId, 0)
			all := e.watchList(alice, e.org)
			e.eventually("the viewer", func() bool { return e.count("session_viewers") == 1 })
			// Events and keepalives continue across several directory checks.
			for range 4 {
				time.Sleep(100 * time.Millisecond)
				m.emit(says("live"))
			}
			total := e.sequence(s.SessionId)
			e.eventually("the live events", func() bool { total = e.sequence(s.SessionId); return total == 15 && one.count() == 15 })
			e.eventually("keepalives", func() bool {
				one.mu.Lock()
				defer one.mu.Unlock()
				all.mu.Lock()
				defer all.mu.Unlock()
				return one.alive > 2 && all.alive > 3
			})
			want := connect.CodeUnavailable

			switch mode {
			case "not_found":
				want = connect.CodeNotFound
				e.fake.SetMember(e.org, alice, 0)
			default:
				e.fake.Before("CheckProductAccess", func(ctx context.Context, c sandrunfake.Call) error {

					if mode == "timeout" {
						<-ctx.Done()
					}
					return connect.NewError(connect.CodeUnavailable, errors.New("down"))
				})
				// Each stream has its own grant deadline. Wait until both have expired.
				time.Sleep(e.options.Watch.Recheck)
				m.emit(says("too late"), activity(working))
			}
			start := time.Now()
			for _, done := range []chan error{one.done, all.done} {
				select {
				case err := <-done:
					if connect.CodeOf(err) != want {
						t.Fatal(err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the stream is still open")
				}
			}
			if d := time.Since(start); mode != "timeout" && d > time.Second {
				t.Fatal(d)
			}
			if one.count() != total {
				t.Fatal("an event after the failed check")
			}
			e.eventually("the removed viewer", func() bool { return e.count("session_viewers") == 0 })
		})
	}
}

func TestWatchSession(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	last := e.sequence(s.SessionId)
	w := e.watch(alice, s.SessionId, 4)
	if w.count() != last-4 {
		t.Fatal(w.events)
	}
	m.emit(activity(working), says("a"), turnEnded(), activity(idle))
	e.eventually("the live events", func() bool { return w.count() == last })
	for i, n := range w.events {
		if n != uint64(i+5) {
			t.Fatal(w.events)
		}
	}
	e.eventually("the state changes", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return len(w.states) == 0 || w.states[len(w.states)-1] == waiting
	})
	call(t, e.as(alice).DeleteSession, &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: s.SessionId})
	if err := <-w.done; connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal(err)
	}
}

// The viewer heartbeat runs while a deletion of its session is not committed.
func TestWatchSessionDeletedDuringHeartbeat(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, _ := e.idleSession(e.manual())
	w := e.watch(alice, s.SessionId, 0)
	tx, err := e.db.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), "DELETE FROM sessions WHERE session_id=$1", s.SessionId); err != nil {
		t.Fatal(err)
	}
	if err := events.Send(t.Context(), tx, events.Change{SessionID: s.SessionId, OrganizationID: e.org, Metadata: true, Deleted: true}); err != nil {
		t.Fatal(err)
	}
	e.eventually("the blocked heartbeat", func() bool {
		return scalar[int](e, "SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE 'INSERT INTO session_viewers%'") > 0
	})
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-w.done; connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal(err)
	}
}

func TestWatchSessions(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.manual()
	w := e.watchList(carol, e.org)
	s, _ := e.idleSession(c)
	e.eventually("WAITING_FOR_INPUT", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return slices.ContainsFunc(w.sessions, func(v *pb.Session) bool { return v.SessionId == s.SessionId && v.State == waiting })
	})
	call(t, e.as(alice).DeleteSession, &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: s.SessionId})
	e.eventually("the deletion", func() bool { w.mu.Lock(); defer w.mu.Unlock(); return len(w.deleted) == 1 })
	w.mu.Lock()
	for _, v := range w.sessions {
		if v.Agent != nil {
			t.Fatal("owner-only field")
		}
	}
	w.mu.Unlock()
	// Another organization stays invisible.
	other := dbtest.ID(t)
	e.fake.SetMember(other, dave, sandrunv1.Role_ROLE_OWNER)
	foreign := e.watchList(dave, other)
	n := len(w.sessions)
	e.create(carol, "hi")
	e.eventually("the new session", func() bool { w.mu.Lock(); defer w.mu.Unlock(); return len(w.sessions) > n })
	foreign.mu.Lock()
	if len(foreign.sessions) != 0 {
		t.Fatal(foreign.sessions)
	}
	foreign.mu.Unlock()
	// A lost listener can hide changes, so the client must read the list again.
	e.exec("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname=current_database() AND query LIKE 'LISTEN%'")
	if err := <-w.done; connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatal(err)
	}
	e.watchList(carol, e.org)
}

func TestWatchRotation(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(e *env) { e.options.Watch.Rotation = 300 * time.Millisecond }).setup()
	s, _ := e.idleSession(e.manual())
	w, all := e.watch(alice, s.SessionId, 0), e.watchList(alice, e.org)
	if err := <-w.done; err != nil {
		t.Fatal(err)
	}
	if err := <-all.done; err != nil {
		t.Fatal(err)
	}
	// A stopping server ends the streams in the same way.
	e.stop()
	e.options.Watch.Rotation = time.Minute
	e.start()
	w, all = e.watch(alice, s.SessionId, 0), e.watchList(alice, e.org)
	go e.stop()
	if err := <-w.done; err != nil {
		t.Fatal(err)
	}
	if err := <-all.done; err != nil {
		t.Fatal(err)
	}
}

// Changes that commit while the listener is down, also after the stream read on
// the loss signal, reach the open stream when the listener is back. Nothing
// else wakes the stream here, and its rotation is far away.
func TestWatchSessionListenerLoss(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"none", "events", "deletion"} {
		t.Run(change, func(t *testing.T) {
			var gate *dbtest.ListenGate
			e := newEnv(t, func(e *env) { e.db, gate = dbtest.GateListen(t, e.db, events.Channel) }).setup()
			s, m := e.idleSession(e.manual())
			last := e.sequence(s.SessionId)
			w := e.watch(alice, s.SessionId, uint64(last))
			received := func() ([]uint64, []pb.SessionState) {
				w.mu.Lock()
				defer w.mu.Unlock()
				return slices.Clone(w.events), slices.Clone(w.states)
			}
			gate.Hold()
			e.exec("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname=current_database() AND query LIKE 'LISTEN%'")
			select {
			case <-gate.Held():
			case <-time.After(15 * time.Second):
				t.Fatal("no new LISTEN")
			}
			// The read that follows the loss signal ends before the commit.
			e.quiet("a frame without a change", func() bool { events, states := received(); return len(events)+len(states) > 0 })
			switch change {
			case "events":
				m.emit(activity(working), says("in the gap"))
				e.eventually("the commit", func() bool { return e.sequence(s.SessionId) == last+2 })
				e.quiet("a frame without the listener", func() bool { return w.count() > 0 })
			case "deletion":
				call(t, e.as(alice).DeleteSession, &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: s.SessionId})
				select {
				case err := <-w.done:
					t.Fatal("the stream ended without the listener", err)
				case <-time.After(250 * time.Millisecond):
				}
			}
			gate.Release()
			if change == "deletion" {
				select {
				case err := <-w.done:
					if connect.CodeOf(err) != connect.CodeNotFound {
						t.Fatal(err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the stream is still open")
				}
				if events, states := received(); len(events)+len(states) > 0 {
					t.Fatal("frames of a deleted session", events, states)
				}
				return
			}
			var want []uint64
			if change == "events" {
				want = []uint64{uint64(last + 1), uint64(last + 2)}
				e.eventually("the events of the gap", func() bool {
					events, states := received()
					return len(events) == 2 && slices.Contains(states, running)
				})
			} else {
				e.quiet("a frame after the listener is back", func() bool { events, states := received(); return len(events)+len(states) > 0 })
			}
			// The stream stays open and follows the next notification.
			m.emit(says("after"))
			want = append(want, uint64(last+len(want)+1))
			e.eventually("the next event", func() bool { return w.count() >= len(want) })
			e.quiet("a repeated event", func() bool { return w.count() > len(want) })
			if events, _ := received(); !slices.Equal(events, want) {
				t.Fatal(events, want)
			}
			select {
			case err := <-w.done:
				t.Fatal("the stream ended", err)
			default:
			}
		})
	}
}

// seedTranscript inserts count events with a text payload after the sequence
// before, so a stream needs several pages to catch up.
func (e *env) seedTranscript(id string, before, count int) {
	e.t.Helper()
	e.exec(`INSERT INTO transcript_tail(session_id,sequence,event,size)
SELECT $1, s, event, octet_length(event) FROM (
 SELECT gs::bigint AS s, convert_to(format('{"sequence":"%s","agentMessageChunk":{"content":{"text":"%s"}}}', gs, repeat('x', 2048)), 'UTF8') AS event
 FROM generate_series($2::bigint, $3::bigint) AS gs
) t`, id, before+1, before+count)
}

// watchStalled opens a stream whose client reads no message.
func (e *env) watchStalled(ctx context.Context, user, id string, after uint64) {
	e.t.Helper()
	if _, err := e.as(user).WatchSession(ctx, connect.NewRequest(&pb.WatchSessionRequest{OrganizationId: e.org, SessionId: id, AfterSequence: after})); err != nil {
		e.t.Fatal(err)
	}
}

// The heartbeat runs while the stream is still in the catch-up of a long
// transcript and the client reads no message. Canceling the stream then
// removes the viewer row for good.
func TestWatchViewerHeartbeatDuringCatchUp(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, _ := e.idleSession(e.manual())
	before := e.sequence(s.SessionId)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// The stream has caught up and waits. The client reads no message.
	e.watchStalled(ctx, alice, s.SessionId, uint64(before))
	e.eventually("the viewer", func() bool { return e.count("session_viewers") == 1 })
	e.seedTranscript(s.SessionId, before, 3000)
	// The lock holds the next page read of the catch-up, so the stream enters
	// the catch-up and stays there.
	tx, err := e.db.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), "LOCK TABLE transcript_tail IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	e.exec("SELECT pg_notify('sandcrew_events', json_build_object('s',$1::text,'o',$2::text,'m',true)::text)", s.SessionId, e.org)
	e.eventually("the blocked page read", func() bool {
		return scalar[int](e, "SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE '%FROM transcript_tail%'") > 0
	})
	first := scalar[time.Time](e, "SELECT heartbeat_at FROM session_viewers WHERE session_id=$1", s.SessionId)
	e.eventually("the heartbeat during the catch-up", func() bool {
		return scalar[time.Time](e, "SELECT heartbeat_at FROM session_viewers WHERE session_id=$1", s.SessionId).After(first)
	})
	cancel()
	e.eventually("the removed viewer", func() bool { return e.count("session_viewers") == 0 })
	_ = tx.Rollback(context.Background())
	e.quiet("the viewer row after the stream ended", func() bool { return e.count("session_viewers") != 0 })
}

// A failed removal of the viewer row records one warning with only the
// session ID and the stream ID.
func TestWatchViewerDeleteFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, _ := e.idleSession(e.manual())
	e.exec(`CREATE FUNCTION refuse_viewer_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'viewer-delete-canary'; END $$`)
	e.exec(`CREATE TRIGGER refuse_viewer_delete BEFORE DELETE ON session_viewers FOR EACH ROW EXECUTE FUNCTION refuse_viewer_delete()`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream, err := e.as(alice).WatchSession(ctx, connect.NewRequest(&pb.WatchSessionRequest{OrganizationId: e.org, SessionId: s.SessionId}))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for stream.Receive() {
		}
	}()
	e.eventually("the viewer", func() bool { return e.count("session_viewers") == 1 })
	streamID := scalar[string](e, "SELECT stream_id::text FROM session_viewers WHERE session_id=$1", s.SessionId)
	cancel()
	e.eventually("the failed removal", func() bool { return len(e.logs.records("session_viewer_delete_failed")) == 1 })
	r := e.logs.records("session_viewer_delete_failed")[0]
	if r["level"] != "WARN" || r["session_id"] != s.SessionId || r["stream_id"] != streamID {
		t.Fatal(r)
	}
	if _, ok := r["error"]; ok {
		t.Fatal(r)
	}
	if strings.Contains(e.logs.String(), "viewer-delete-canary") {
		t.Fatal("the error text in the log")
	}
	e.quiet("a repeated removal warning", func() bool { return len(e.logs.records("session_viewer_delete_failed")) != 1 })
}

// A failed heartbeat ends the stream with the internal error and removes the
// viewer row.
func TestWatchHeartbeatFailureEndsStream(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, _ := e.idleSession(e.manual())
	e.exec(`CREATE FUNCTION refuse_viewer_heartbeat() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF EXISTS (SELECT 1 FROM session_viewers WHERE instance_id = NEW.instance_id AND stream_id = NEW.stream_id) THEN
  RAISE EXCEPTION 'viewer-heartbeat-canary';
 END IF;
 RETURN NEW;
END $$`)
	e.exec(`CREATE TRIGGER refuse_viewer_heartbeat BEFORE INSERT ON session_viewers FOR EACH ROW EXECUTE FUNCTION refuse_viewer_heartbeat()`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream, err := e.as(alice).WatchSession(ctx, connect.NewRequest(&pb.WatchSessionRequest{OrganizationId: e.org, SessionId: s.SessionId}))
	if err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 1)
	go func() {
		for stream.Receive() {
		}
		errs <- stream.Err()
	}()
	select {
	case err := <-errs:
		if connect.CodeOf(err) != connect.CodeInternal {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream is still open")
	}
	e.eventually("the removed viewer", func() bool { return e.count("session_viewers") == 0 })
}
