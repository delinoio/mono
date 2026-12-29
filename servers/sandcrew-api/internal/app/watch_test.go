// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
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
	for _, mode := range []string{"not_found", "unavailable", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t).setup()
			s, m := e.idleSession(e.manual())
			one := e.watch(alice, s.SessionId, 0)
			all := e.watchList(alice, e.org)
			e.eventually("the viewer", func() bool { return e.count("session_viewers") == 1 })
			// Events and keepalives go on past the cache lifetime of 150 ms.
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
			var asked sync.Once
			revoked := make(chan struct{})
			switch mode {
			case "not_found":
				want = connect.CodeNotFound
				e.fake.SetMember(e.org, alice, 0)
			default:
				e.fake.Before("GetOrganization", func(ctx context.Context, c sandrunfake.Call) error {
					asked.Do(func() { close(revoked) })
					if mode == "timeout" {
						<-ctx.Done()
					}
					return connect.NewError(connect.CodeUnavailable, errors.New("down"))
				})
				// Events that come after the expired entry are never sent.
				<-revoked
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

// stalledWatchWriter models a client whose response write blocks during catch-up.
type stalledWatchWriter struct {
	http.ResponseWriter
	ctx     context.Context
	stalled chan struct{}
	aborted chan struct{}
	flushed bool
}

func (w *stalledWatchWriter) SetWriteDeadline(deadline time.Time) error {
	if !deadline.IsZero() && !deadline.After(time.Now()) {
		close(w.aborted)
	}
	return http.NewResponseController(w.ResponseWriter).SetWriteDeadline(deadline)
}

func (w *stalledWatchWriter) Flush() {
	_ = http.NewResponseController(w.ResponseWriter).Flush()
	if !w.flushed {
		w.flushed = true
		close(w.stalled)
		select {
		case <-w.ctx.Done():
		case <-w.aborted:
		}
	}
}

func stallWatchSession(t *testing.T) (*env, string, <-chan struct{}, context.CancelFunc) {
	t.Helper()
	stalled := make(chan struct{})
	ended := make(chan struct{})
	e := newEnv(t, func(e *env) {
		e.wrapHandler = func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == rpc.SessionServiceWatchSessionProcedure {
					defer close(ended)
					w = &stalledWatchWriter{ResponseWriter: w, ctx: r.Context(), stalled: stalled, aborted: make(chan struct{})}
				}
				next.ServeHTTP(w, r)
			})
		}
	}).setup()
	id := e.sessionWithCatchUp()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	stream, err := e.as(alice).WatchSession(ctx, connect.NewRequest(&pb.WatchSessionRequest{OrganizationId: e.org, SessionId: id}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	if !stream.Receive() || stream.Msg().GetTranscriptEvent() == nil {
		t.Fatalf("expected first transcript event: %v", stream.Err())
	}
	select {
	case <-stalled:
	case <-ctx.Done():
		t.Fatal("response write did not stall")
	}
	return e, id, ended, cancel
}

func (e *env) sessionWithCatchUp() string {
	e.t.Helper()
	s, _ := e.idleSession(e.manual())
	// Leave several pages behind the first response.
	last := e.sequence(s.SessionId)
	e.exec(`INSERT INTO transcript_tail(session_id,sequence,event,size)
SELECT $1,n,event,octet_length(event) FROM generate_series($2::bigint+1,$2+3000) AS n
CROSS JOIN LATERAL (SELECT convert_to(json_build_object('sequence',n,'agentMessageChunk',json_build_object('content',json_build_object('text','catch-up')))::text,'UTF8') AS event) AS msg`, s.SessionId, last)
	e.exec("UPDATE sessions SET last_sequence=$2 WHERE session_id=$1", s.SessionId, last+3000)
	return s.SessionId
}

func TestWatchSessionHeartbeatDuringCatchUp(t *testing.T) {
	e, id, _, cancel := stallWatchSession(t)
	heartbeat := func() time.Time {
		return scalar[time.Time](e, "SELECT heartbeat_at FROM session_viewers WHERE session_id=$1", id)
	}
	for range 2 {
		previous := heartbeat()
		until := time.Now().Add(time.Second)
		for !heartbeat().After(previous) {
			if time.Now().After(until) {
				t.Fatal("viewer heartbeat did not advance during catch-up")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	tx, err := e.db.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), "SELECT 1 FROM session_viewers WHERE session_id=$1 FOR UPDATE", id); err != nil {
		t.Fatal(err)
	}
	e.eventually("the blocked heartbeat", func() bool {
		return scalar[int](e, "SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE 'UPDATE session_viewers%'") > 0
	})
	cancel()
	e.eventually("the blocked removal", func() bool {
		return scalar[int](e, "SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE 'DELETE FROM session_viewers%'") > 0
	})
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.eventually("the removed viewer", func() bool { return e.count("session_viewers") == 0 })
	e.quiet("the viewer returned", func() bool { return e.count("session_viewers") != 0 })
}

func TestWatchSessionEndsWhileWriteIsBlocked(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		end        func(*env, string)
	}{
		{"pruned viewer", "unavailable", func(e *env, id string) {
			e.exec("DELETE FROM session_viewers WHERE session_id=$1", id)
		}},
		{"revoked membership", "not_found", func(e *env, _ string) {
			e.fake.SetMember(e.org, alice, 0)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, id, ended, _ := stallWatchSession(t)
			tc.end(e, id)
			select {
			case <-ended:
			case <-time.After(2 * time.Second):
				t.Fatal("the watch handler did not end while its write was blocked")
			}
			if got := e.count("session_viewers"); got != 0 {
				t.Fatalf("got %d viewers after the watch ended, want 0", got)
			}
			for _, record := range e.logs.records("rpc") {
				if record["procedure"] == rpc.SessionServiceWatchSessionProcedure {
					if record["code"] != tc.code {
						t.Fatalf("got watch status %v, want %s", record["code"], tc.code)
					}
					return
				}
			}
			t.Fatal("missing watch status")
		})
	}
}

func TestWatchSessionInterruptsHTTP2FlowControl(t *testing.T) {
	var handler http.Handler
	e := newEnv(t, func(e *env) {
		e.wrapHandler = func(next http.Handler) http.Handler {
			handler = next
			return next
		}
	}).setup()
	id := e.sessionWithCatchUp()
	ended := make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(ended)
		handler.ServeHTTP(w, r)
	}))
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	srv.Config.Protocols = &protocols
	srv.Start()
	t.Cleanup(srv.Close)
	transport := &http.Transport{Protocols: &protocols, HTTP2: &http.HTTP2Config{MaxReceiveBufferPerStream: 128}}
	t.Cleanup(transport.CloseIdleConnections)
	client := rpc.NewSessionServiceClient(&http.Client{Transport: transport}, srv.URL)
	req := connect.NewRequest(&pb.WatchSessionRequest{OrganizationId: e.org, SessionId: id})
	req.Header().Set("Authorization", "Bearer "+e.token(alice))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stream, err := client.WatchSession(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Receive() || stream.Msg().GetTranscriptEvent() == nil {
		t.Fatalf("expected first transcript event: %v", stream.Err())
	}
	// The transcript exceeds the client window. Leave it unread while a
	// heartbeat completes, then prune the viewer without resuming reads.
	initial := scalar[time.Time](e, "SELECT heartbeat_at FROM session_viewers WHERE session_id=$1", id)
	e.eventually("a heartbeat during HTTP/2 flow control", func() bool {
		return scalar[time.Time](e, "SELECT heartbeat_at FROM session_viewers WHERE session_id=$1", id).After(initial)
	})
	e.exec("DELETE FROM session_viewers WHERE session_id=$1", id)
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP/2 flow control kept the handler blocked")
	}
	if got := e.count("session_viewers"); got != 0 {
		t.Fatalf("got %d viewers after the watch ended, want 0", got)
	}
}

func TestWatchSessionHeartbeatAndRemovalFailure(t *testing.T) {
	e := newEnv(t).setup()
	s, _ := e.idleSession(e.manual())
	w := e.watch(alice, s.SessionId, 0)
	id := scalar[string](e, "SELECT stream_id::text FROM session_viewers WHERE session_id=$1", s.SessionId)
	e.exec(`CREATE FUNCTION fail_viewer_write() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'viewer write failed'; END
$$`)
	e.exec(`CREATE TRIGGER fail_viewer_write BEFORE UPDATE OR DELETE ON session_viewers
FOR EACH ROW EXECUTE FUNCTION fail_viewer_write()`)
	select {
	case err := <-w.done:
		if connect.CodeOf(err) != connect.CodeInternal {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("heartbeat failure did not end the stream")
	}
	records := e.logs.records("session_viewer_remove_failed")
	if len(records) != 1 || records[0]["level"] != "WARN" || records[0]["session_id"] != s.SessionId || records[0]["stream_id"] != id || len(records[0]) != 5 {
		t.Fatalf("unexpected viewer removal logs: %v", records)
	}
}

func TestWatchSessionPrunedViewerReconnects(t *testing.T) {
	e := newEnv(t).setup()
	s, _ := e.idleSession(e.manual())
	w := e.watch(alice, s.SessionId, 0)
	e.exec("DELETE FROM session_viewers WHERE session_id=$1", s.SessionId)
	select {
	case err := <-w.done:
		if connect.CodeOf(err) != connect.CodeUnavailable {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pruned viewer did not end the stream")
	}
	e.watch(alice, s.SessionId, uint64(e.sequence(s.SessionId)))
	if got := e.count("session_viewers"); got != 1 {
		t.Fatalf("got %d viewers after reconnect, want 1", got)
	}
}

// The viewer heartbeat runs while a deletion of its session is not committed.
func TestWatchSessionDeletedDuringHeartbeat(t *testing.T) {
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
		return scalar[int](e, "SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE 'UPDATE session_viewers%'") > 0
	})
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-w.done; connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal(err)
	}
}

func TestWatchSessions(t *testing.T) {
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
