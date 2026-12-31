// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
)

const maxLine = 4 << 20

// position is what a stdout-only event must not change.
func (e *env) position(id string) string {
	e.t.Helper()
	return scalar[string](e, `SELECT format('%s/%s/%s/%s',last_sequence,log_end_offset,state,(SELECT coalesce(max(sequence),0) FROM transcript_tail t WHERE t.session_id=s.session_id)) FROM sessions s WHERE session_id=$1`, id)
}
func (e *env) sequence(id string) int {
	return scalar[int](e, "SELECT last_sequence FROM sessions WHERE session_id=$1", id)
}
func (e *env) offset(id string) int64 {
	return scalar[int64](e, "SELECT stdout_offset FROM sessions WHERE session_id=$1", id)
}

// sized returns an agent message whose line has the size.
func (m manual) sized(t *testing.T, size int) *pb.BridgeEvent {
	t.Helper()
	n := size - len(m.g.Next(m.x, says("")))
	for range 5 {
		ev := says(strings.Repeat("L", n))
		got := len(m.g.Next(m.x, ev))
		if got == size {
			return ev
		}
		n += size - got
	}
	t.Fatal("size")
	return nil
}

func TestLineLimit(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	for _, path := range []string{"STREAM", "REPLAY"} {
		for _, kind := range []string{"exact", "LINE_TOO_LONG", "UNPARSABLE"} {
			t.Run(path+"/"+kind, func(t *testing.T) {
				e := newEnv(t, captureDefaultLogs).setup()
				c := e.manual()
				s, m := e.idleSession(c)
				last := e.sequence(s.SessionId)
				offset := e.offset(s.SessionId)
				if path == "REPLAY" {
					e.stop()
					// The stream alone would not show the line.
					offset = scalar[int64](e, "SELECT log_end_offset FROM sessions WHERE session_id=$1", s.SessionId)
				}
				var line []byte
				switch kind {
				case "exact":
					m.emit(m.sized(t, maxLine))
				case "LINE_TOO_LONG":
					line = m.g.Next(m.x, m.sized(t, maxLine+1))
				default:
					line = []byte("canary-garbage {\n")
				}
				if line != nil {
					m.g.Log(line)
					if path == "STREAM" {
						m.g.Stdout(m.x, line)
					}
				}
				if path == "REPLAY" {
					e.start()
				}
				if kind == "exact" {
					e.eventually("the event", func() bool { return e.sequence(s.SessionId) == last+1 })
					m.emit(says("after"), turnEnded())
					e.eventually("the next events", func() bool { return e.sequence(s.SessionId) == last+3 })
					events := e.events(alice, s.SessionId)
					if got := len(events[last].GetAgentMessageChunk().Content.GetText()); got < maxLine-300 {
						t.Fatal(got)
					}
					return
				}
				if got := e.reason(s.SessionId); got != pb.SessionEndReason_SESSION_END_REASON_BRIDGE_UNSUPPORTED {
					t.Fatal(got)
				}
				e.eventually("the dev session end", func() bool {
					return m.g.State() == sandrunv1.RequestState_REQUEST_STATE_ENDED && !scalar[bool](e, "SELECT dev_cleanup FROM sessions")
				})
				e.restart()
				e.quiet("a second end", func() bool { return e.metric("session_ends", "BRIDGE_UNSUPPORTED") != 1 })
				if n := e.metric("bridge_unprocessable_lines", kind, path); n != 1 || e.metric("bridge_unprocessable_lines") != 1 {
					t.Fatal(n)
				}
				records := e.logs.records("bridge_line_unprocessable")
				if len(records) != 1 || records[0]["reason"] != kind || records[0]["source"] != path || records[0]["expected_sequence"].(float64) != float64(last+1) ||
					records[0]["line_offset"].(float64) != float64(offset) || records[0]["line_size"].(float64) != float64(len(line)) {
					t.Fatal(records)
				}
				if text := e.logs.String(); strings.Contains(text, "canary-garbage") || strings.Contains(text, "LLLL") {
					t.Fatal("line content in the logs")
				}
				if len(e.fake.Calls("DeleteDevSession")) != 1 || len(e.events(alice, s.SessionId)) != last {
					t.Fatal("end")
				}
			})
		}
	}
}

func TestLargeLinesAcrossCollectors(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	e.fake.SetOutputChunkSize(4 << 20)
	guests := e.manual()
	replay, replayGuest := e.idleSession(guests)
	live, liveGuest := e.idleSession(guests)
	small, smallGuest := e.idleSession(guests)
	replayLast, liveLast, smallLast := e.sequence(replay.SessionId), e.sequence(live.SessionId), e.sequence(small.SessionId)
	e.stop()
	largeText := strings.Repeat("L", 1<<20)
	replayed := replayGuest.g.Emit(replayGuest.x, sandrunfake.LogOnly, says(largeText+"r1"), says(largeText+"r2"))

	// Hold the first replay event's insert while other collectors receive data.
	e.exec(fmt.Sprintf(`CREATE FUNCTION hold_large_replay() RETURNS trigger AS $$
BEGIN
  IF NEW.session_id = '%s' AND NEW.sequence = %d THEN
    PERFORM pg_advisory_xact_lock(8674);
  END IF;
  RETURN NEW;
END; $$ LANGUAGE plpgsql;
CREATE TRIGGER hold_large_replay BEFORE INSERT ON transcript_tail
FOR EACH ROW EXECUTE FUNCTION hold_large_replay();`, replay.SessionId, replayLast+1))
	tx, err := e.db.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err := tx.Exec(t.Context(), "SELECT pg_advisory_xact_lock(8674)"); err != nil {
		t.Fatal(err)
	}
	e.start()
	e.eventually("a blocked replay insert", func() bool {
		return scalar[bool](e, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype='advisory'
AND database=(SELECT oid FROM pg_database WHERE datname=current_database()) AND classid=0 AND objid=8674 AND NOT granted)`)
	})
	streamed := liveGuest.emit(says("before"), says(largeText+"s1"), says(largeText+"s2"), says("after"))
	smallGuest.emit(smallGuest.sized(t, 1<<20))
	e.eventually("the small batch before waiting and the other session's 1 MiB line", func() bool {
		return e.sequence(live.SessionId) >= liveLast+1 && e.sequence(small.SessionId) == smallLast+1
	})
	e.quiet("the live large line stored before the replay permit was released", func() bool {
		return e.sequence(live.SessionId) != liveLast+1
	})

	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.eventually("both streams and their persisted positions", func() bool {
		return e.sequence(replay.SessionId) == replayLast+2 && e.sequence(live.SessionId) == liveLast+4 &&
			e.offset(live.SessionId) == int64(streamed.LogEndOffset)
	})
	for _, scenario := range []struct {
		id             string
		last           int
		logEnd         uint64
		expectedSuffix []string
	}{
		{replay.SessionId, replayLast, replayed.LogEndOffset, []string{"r1", "r2"}},
		{live.SessionId, liveLast, streamed.LogEndOffset, []string{"before", "s1", "s2", "after"}},
	} {
		if got := scalar[int64](e, "SELECT log_end_offset FROM sessions WHERE session_id=$1", scenario.id); got != int64(scenario.logEnd) {
			t.Fatalf("log end offset = %d, want %d", got, scenario.logEnd)
		}
		for i, event := range e.events(alice, scenario.id)[scenario.last:] {
			text := event.GetAgentMessageChunk().GetContent().GetText()
			if !strings.HasSuffix(text, scenario.expectedSuffix[i]) {
				t.Fatalf("unexpected text at sequence %d", event.Sequence)
			}
		}
	}
}

// The bounded form of an oversize bridge event is an ordinary event.
func TestBoundedEvent(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"STREAM", "REPLAY"} {
		t.Run(path, func(t *testing.T) {
			e := newEnv(t).setup()
			s, m := e.idleSession(e.manual())
			last := e.sequence(s.SessionId)
			if path == "REPLAY" {
				e.stop()
			}
			raw := `{"sandcrew_truncated":{"original_bytes":9000000}}`
			m.emit(says(strings.Repeat("x", 1<<20-40)+"[sandcrew-bridge: 9000000 bytes omitted]"),
				&pb.BridgeEvent{Event: &pb.BridgeEvent_ToolCall{ToolCall: &pb.ToolCall{ToolCallId: "t", RawOutput: raw}}}, says("next"))
			if path == "REPLAY" {
				e.start()
			}
			e.eventually("the events", func() bool { return e.sequence(s.SessionId) == last+3 })
			events := e.events(alice, s.SessionId)[last:]
			if !strings.HasSuffix(events[0].GetAgentMessageChunk().Content.GetText(), "bytes omitted]") || events[1].GetToolCall().RawOutput != raw {
				t.Fatal("bounded form")
			}
		})
	}
}

func TestPartialLastLine(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	last, position := e.sequence(s.SessionId), e.position(s.SessionId)
	line := m.g.Next(m.x, says("late"))
	half := len(line) / 2
	m.g.Log(line[:half])
	m.g.Stdout(m.x, line[:half])
	e.quiet("an effect of a partial line on the stream", func() bool { return e.position(s.SessionId) != position })
	e.restart()
	e.quiet("an effect of a partial line in a replay", func() bool { return e.position(s.SessionId) != position })
	m.g.Log(line[half:])
	m.g.Stdout(m.x, line[half:])
	e.eventually("the completed line", func() bool { return e.sequence(s.SessionId) == last+1 })
}

func TestEventLogFailure(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	diagnostic := bridgeError(pb.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED)
	for _, outstanding := range []bool{false, true} {
		t.Run(fmt.Sprint(outstanding), func(t *testing.T) {
			e := newEnv(t, captureDefaultLogs).setup()
			s, m := e.idleSession(e.manual())
			last, position := e.sequence(s.SessionId), e.position(s.SessionId)
			if outstanding {
				m.g.Emit(m.x, sandrunfake.LogOnly, says("outstanding"))
			}
			m.g.EmitStdoutOnly(m.x, diagnostic)
			if outstanding {
				e.eventually("the outstanding event", func() bool { return e.sequence(s.SessionId) == last+1 })
			} else {
				e.eventually("the diagnostic", func() bool { return e.metric("bridge_errors") == 1 })
				e.quiet("a stored diagnostic", func() bool { return e.position(s.SessionId) != position })
			}
			// The same position on stdout is the next logged event for a reader
			// that counted the diagnostic.
			m.g.Exit(m.x, 3)
			if got := e.reason(s.SessionId); got != pb.SessionEndReason_SESSION_END_REASON_AGENT_EXITED {
				t.Fatal(got)
			}
			records := e.logs.records("bridge_event_log_failed")
			if e.metric("bridge_errors", "EVENT_LOG_WRITE_FAILED") != 1 || e.metric("bridge_errors") != 1 || len(records) != 1 || records[0]["log_end_offset"] == nil {
				t.Fatal(records)
			}
			events := e.events(alice, s.SessionId)
			if want := last + map[bool]int{true: 1}[outstanding]; len(events) != want {
				t.Fatal(len(events), want)
			}
			if strings.Contains(e.logs.String(), "canary-bridge-message") {
				t.Fatal("message in the logs")
			}
		})
	}
}

// The diagnostic can be the first line when the log of a new session fails.
func TestEventLogFailureAtStart(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.manual()
	s := e.create(alice, "hi")
	m := e.next(c)
	m.g.EmitStdoutOnly(m.x, bridgeError(pb.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED))
	m.g.Exit(m.x, 3)
	if got := e.reason(s.SessionId); got != pb.SessionEndReason_SESSION_END_REASON_START_FAILED || e.sequence(s.SessionId) != 0 {
		t.Fatal(got)
	}
}

// watcher collects what one WatchSession stream receives.
type watcher struct {
	mu     sync.Mutex
	events []uint64
	states []pb.SessionState
	caught int
	alive  int
	done   chan error
}

func (e *env) watch(user, id string, after uint64) *watcher {
	e.t.Helper()
	w := &watcher{done: make(chan error, 1)}
	stream, err := e.as(user).WatchSession(e.t.Context(), connect.NewRequest(&pb.WatchSessionRequest{OrganizationId: e.org, SessionId: id, AfterSequence: after}))
	if err != nil {
		e.t.Fatal(err)
	}
	go func() {
		for stream.Receive() {
			w.mu.Lock()
			switch v := stream.Msg().Event.(type) {
			case *pb.WatchSessionResponse_TranscriptEvent:
				w.events = append(w.events, v.TranscriptEvent.Sequence)
			case *pb.WatchSessionResponse_Session:
				w.states = append(w.states, v.Session.State)
			case *pb.WatchSessionResponse_CaughtUp:
				w.caught++
			case *pb.WatchSessionResponse_Keepalive:
				w.alive++
			}
			w.mu.Unlock()
		}
		w.done <- stream.Err()
	}()
	e.eventually("caught up", func() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.caught == 1 })
	return w
}
func (w *watcher) count() int { w.mu.Lock(); defer w.mu.Unlock(); return len(w.events) }

// One event reaches the log and stdout after the replay read and before the
// attach. The bridge then stays idle.
func TestEventBetweenReplayAndAttach(t *testing.T) {
	t.Parallel()
	for _, late := range []bool{true, false} {
		t.Run(fmt.Sprint(late), func(t *testing.T) {
			e := newEnv(t).setup()
			c := e.manual()
			s := e.create(alice, "hi")
			m := e.next(c)
			boot(m.g, m.x)
			in := m.g.TakeInput(t.Context())
			m.emit(accepted(in.InputId), activity(working))
			last := 8
			e.eventually("the start", func() bool { return e.sequence(s.SessionId) == last })
			if state := e.state(s.SessionId); state != running {
				t.Fatal(state)
			}
			e.stop()
			// This event is in the replay and in the stream.
			m.emit(says("overlap"))
			release := make(chan struct{})
			var once sync.Once
			e.fake.After("ReadDevSessionFile", func(sandrunfake.Call) error {
				once.Do(func() {
					<-release
					if late {
						m.emit(turnEnded())
					}
				})
				return nil
			})
			e.start()
			w := e.watch(alice, s.SessionId, uint64(last))
			close(release)
			want := last + 1
			if late {
				want++
				e.reach(s.SessionId, waiting)
			}
			e.eventually("every event", func() bool {
				return e.sequence(s.SessionId) == want && w.count() == want-last && e.offset(s.SessionId) == m.g.StdoutSize(m.x)
			})
			e.quiet("a repeated event", func() bool { return w.count() != want-last })
			if got := scalar[int64](e, "SELECT log_end_offset FROM sessions WHERE session_id=$1", s.SessionId); got != int64(len(m.g.File(".sandcrew/events.jsonl"))) {
				t.Fatal(got)
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			if late && !slices.Equal(w.states, []pb.SessionState{waiting}) || !late && len(w.states) != 0 {
				t.Fatal(w.states)
			}
			if len(e.events(alice, s.SessionId)) != want || e.metric("collector_recoveries", "RESTART") < 1 {
				t.Fatal("transcript")
			}
		})
	}
}

func TestTruncatedStream(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	last := e.sequence(s.SessionId)
	stored := e.offset(s.SessionId)
	e.stop()
	for i := range 300 {
		m.emit(says(fmt.Sprint("missed ", i)))
	}
	// The retained output starts inside a line.
	m.g.Truncate(m.x, stored+5000)
	e.start()
	e.eventually("the missed events", func() bool {
		return e.sequence(s.SessionId) == last+300 && e.offset(s.SessionId) == m.g.StdoutSize(m.x)
	})
	m.emit(says("live"), turnEnded())
	e.eventually("the live events", func() bool { return e.sequence(s.SessionId) == last+302 })
	if len(e.events(alice, s.SessionId)) != last+302 || e.metric("collector_recoveries", "OUTPUT_TRUNCATED") != 1 || e.state(s.SessionId) == ended {
		t.Fatal("recovery")
	}
	attaches := m.g.Attaches(m.x)
	if !slices.Contains(attaches, stored+5000) {
		t.Fatal(attaches)
	}
}

func TestSequenceGap(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	last := e.sequence(s.SessionId)
	m.g.Emit(m.x, sandrunfake.LogOnly, says("only in the log"))
	m.emit(says("both"))
	// The recovery counts itself after it stored the events.
	e.eventually("both events and the recovery", func() bool {
		return e.sequence(s.SessionId) == last+2 && e.metric("collector_recoveries", "SEQUENCE_GAP") > 0
	})
	if e.metric("collector_recoveries", "SEQUENCE_GAP") != 1 || len(e.events(alice, s.SessionId)) != last+2 {
		t.Fatal("recovery")
	}
	// Rotation needs no recovery.
	n := e.metric("collector_recoveries")
	for i := range 3 {
		e.fake.Rotate()
		m.emit(says("rotated"))
		e.eventually("the event after a rotation", func() bool { return e.sequence(s.SessionId) == last+3+i })
	}
	if e.metric("collector_recoveries") != n {
		t.Fatal("a rotation recovered")
	}
}

func TestRepeatedEventLogFailureDiagnosticsBackOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	const minBackoff = 100 * time.Millisecond
	e.options.Timing.BackoffMin, e.options.Timing.BackoffMax = minBackoff, 800*time.Millisecond
	times := e.attachTimes()
	e.stop()
	e.start()
	e.eventually("the initial attach", func() bool { return len(times()) == 1 })

	for range 50 {
		diagnostic := &pb.BridgeEvent{
			Sequence:     1 << 40,
			LogEndOffset: 1 << 40,
			Event: &pb.BridgeEvent_BridgeError{BridgeError: &pb.BridgeError{
				Kind: pb.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED,
			}},
		}
		m.g.Stdout(m.x, sandrunfake.Encode(diagnostic))
	}

	e.eventually("the repeated diagnostic recoveries", func() bool { return len(times()) >= 4 })
	got := times()
	if gap := got[2].Sub(got[1]); gap < minBackoff*4/5 {
		t.Fatalf("second diagnostic recovery was not throttled: %s", gap)
	}
	if gap := got[3].Sub(got[2]); gap < minBackoff*8/5 {
		t.Fatalf("third diagnostic recovery did not increase its backoff: %s", gap)
	}
	if len(got) > 4 {
		t.Fatalf("50 stdout diagnostics caused too many quick attaches: %d", len(got))
	}
	if e.sequence(s.SessionId) == 0 {
		t.Fatal("the session lost its stored events")
	}
}

func TestProtocolVersions(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.manual()
	s := e.create(alice, "hi")
	m := e.next(c)
	m.emit(hello(2))
	if got := e.reason(s.SessionId); got != pb.SessionEndReason_SESSION_END_REASON_BRIDGE_UNSUPPORTED {
		t.Fatal(got)
	}
	// An unknown case of a later minor version keeps the session.
	s, m = e.idleSession(c)
	last := e.sequence(s.SessionId)
	line := bytes.Replace(m.g.Next(m.x, says("x")), []byte("agentMessageChunk"), []byte("futureMessageKind"), 1)
	m.g.Stdout(m.x, line)
	m.g.Log(line)
	e.eventually("the unknown event", func() bool { return e.sequence(s.SessionId) == last+1 })
	if got := e.events(alice, s.SessionId)[last].GetUnknownUpdate(); got == nil || got.RawJson != "" {
		t.Fatal(got)
	}
	e.quiet("an end", func() bool { return e.state(s.SessionId) == ended })
	e.eventually("the lag samples", func() bool {
		return e.metric("collector_lag_events") > 0 && e.metric("collector_event_age_seconds") > 0
	})
	time.Sleep(time.Millisecond)
}

// A response without its event breaks only its own stream.
func TestResponseWithoutEvent(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.manual()
	s, m := e.idleSession(c)
	other, n := e.idleSession(c)
	last, otherLast := e.sequence(s.SessionId), e.sequence(other.SessionId)
	attaches := len(m.g.Attaches(m.x))
	// The open stream is the one of the bridge start.
	m.g.SendEmptyResponse()
	e.eventually("the next attach", func() bool { return len(m.g.Attaches(m.x)) > attaches })
	m.emit(says("after"))
	n.emit(says("other"))
	e.eventually("the events", func() bool {
		return e.sequence(s.SessionId) == last+1 && e.sequence(other.SessionId) == otherLast+1 && e.offset(s.SessionId) == m.g.StdoutSize(m.x)
	})
	if len(e.events(alice, s.SessionId)) != last+1 || len(e.events(alice, other.SessionId)) != otherLast+1 {
		t.Fatal("transcript")
	}
}

// A response without its event confirms no attach.
func TestResponseWithoutEventBeforeAttach(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	last := e.sequence(s.SessionId)
	e.stop()
	e.exec(`UPDATE sessions SET runtime=((runtime::jsonb-'bridge_started')||'{"catching_up":true}')::json WHERE session_id=$1`, s.SessionId)
	// The wait after the broken stream leaves time to read the state.
	e.options.Timing.BackoffMin, e.options.Timing.BackoffMax = time.Second, time.Second
	m.g.SendEmptyResponse()
	e.start()
	e.eventually("the broken stream", func() bool {
		return slices.ContainsFunc(e.logs.records("sandrun_call"), func(r map[string]any) bool {
			return r["rpc"] == "AttachDevSessionExec" && r["code"] == "unavailable"
		})
	})
	attach := `SELECT format('%s/%s',coalesce(runtime->>'bridge_started','false'),coalesce(runtime->>'catching_up','false')) FROM sessions WHERE session_id=$1`
	if got := scalar[string](e, attach, s.SessionId); got != "false/true" {
		t.Fatal(got)
	}
	e.eventually("the attach", func() bool { return scalar[string](e, attach, s.SessionId) == "true/false" })
	m.emit(says("after"))
	e.eventually("the event", func() bool { return e.sequence(s.SessionId) == last+1 })
}

// SandRun answers a bridge start with a response without its event. The
// collector attaches to that exec instead of starting another one.
func TestResponseWithoutEventAtStart(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.manual()
	var once sync.Once
	e.fake.Before("ExecDevSession", func(_ context.Context, k sandrunfake.Call) error {
		for _, g := range e.fake.Guests() {
			if g.ID() == k.Dev {
				once.Do(g.SendEmptyResponse)
			}
		}
		return nil
	})
	s, m := e.idleSession(c)
	m.emit(says("after"))
	e.eventually("the event", func() bool { return e.offset(s.SessionId) == m.g.StdoutSize(m.x) })
	if len(m.g.Attaches(m.x)) == 0 || len(c) != 0 {
		t.Fatal("not attached to the first exec")
	}
}

// failOnce makes the database reject the first count updates of a session that
// match the condition.
func (e *env) failOnce(condition string, count int) {
	e.t.Helper()
	e.exec("CREATE SEQUENCE faults")
	e.exec(fmt.Sprintf(`CREATE FUNCTION fault() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN IF nextval('faults') <= %d THEN RAISE lock_not_available; END IF; RETURN NEW; END $$`, count))
	e.exec("CREATE TRIGGER fault BEFORE UPDATE ON sessions FOR EACH ROW WHEN (" + condition + ") EXECUTE FUNCTION fault()")
}

// attachTimes records when SandRun receives each attach.
func (e *env) attachTimes() func() []time.Time {
	var mu sync.Mutex
	var times []time.Time
	e.fake.Before("AttachDevSessionExec", func(context.Context, sandrunfake.Call) error {
		mu.Lock()
		defer mu.Unlock()
		times = append(times, time.Now())
		return nil
	})
	return func() []time.Time { mu.Lock(); defer mu.Unlock(); return slices.Clone(times) }
}

const (
	attachState = `SELECT format('%s/%s',coalesce(runtime->>'bridge_started','false'),coalesce(runtime->>'catching_up','false')) FROM sessions WHERE session_id=$1`
	catchUpEnds = "OLD.runtime::jsonb ? 'catching_up' AND NOT NEW.runtime::jsonb ? 'catching_up'"
)

// The database rejects the write of the attach state while the session runs.
// The collector waits longer each time and replays nothing.
func TestAttachStateFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	last := e.sequence(s.SessionId)
	e.stop()
	const wait = 200 * time.Millisecond
	e.options.Timing.BackoffMin, e.options.Timing.BackoffMax = wait, 10*time.Second
	times := e.attachTimes()
	e.start()
	e.eventually("the first attach", func() bool { return len(times()) == 1 })
	m.emit(says("before"))
	e.eventually("the event", func() bool { return e.sequence(s.SessionId) == last+1 })
	recoveries := e.metric("collector_recoveries")
	// A later attach of the same collector writes the end of a catch up.
	e.exec(`UPDATE sessions SET runtime=(runtime::jsonb||'{"catching_up":true}')::json WHERE session_id=$1`, s.SessionId)
	e.failOnce(catchUpEnds, 3)
	e.fake.Rotate()
	m.emit(says("during"))
	e.eventually("the attach state", func() bool { return scalar[string](e, attachState, s.SessionId) == "true/false" })
	e.eventually("the event", func() bool { return e.sequence(s.SessionId) == last+2 })
	got := times()[1:]
	if len(got) != 4 {
		t.Fatal(len(got))
	}
	// The jitter takes at most a fifth of each step.
	for i, step := range []time.Duration{wait, 2 * wait, 4 * wait} {
		if gap := got[i+1].Sub(got[i]); gap < step*4/5 {
			t.Fatal(i, gap)
		}
	}
	if e.metric("collector_recoveries") != recoveries || len(e.events(alice, s.SessionId)) != last+2 {
		t.Fatal("recovery")
	}
}

// A commit can apply although its call failed. The first attach of a collector
// that had nothing to recover then still recovers nothing.
func TestAttachStateFailureAfterCommit(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	last := e.sequence(s.SessionId)
	e.stop()
	e.exec(`UPDATE sessions SET runtime=(runtime::jsonb-'bridge_started')::json WHERE session_id=$1`, s.SessionId)
	e.failOnce("NOT OLD.runtime::jsonb ? 'bridge_started' AND NEW.runtime::jsonb ? 'bridge_started'", 1)
	e.options.Timing.BackoffMin, e.options.Timing.BackoffMax = time.Second, time.Second
	recoveries := e.metric("collector_recoveries")
	times := e.attachTimes()
	e.start()
	e.eventually("the failed write", func() bool { return scalar[bool](e, "SELECT is_called FROM faults") })
	// Stands for the commit that applied.
	e.exec(`UPDATE sessions SET runtime=(runtime::jsonb||'{"bridge_started":true}')::json WHERE session_id=$1`, s.SessionId)
	m.emit(says("after"))
	e.eventually("the event", func() bool { return e.sequence(s.SessionId) == last+1 })
	if len(times()) != 2 || e.metric("collector_recoveries") != recoveries {
		t.Fatal(len(times()), e.metric("collector_recoveries", "RESTART"))
	}
}

// A database failure on a stored event keeps the collector, which attaches
// again after the wait.
func TestStoreFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	last, attaches, recoveries := e.sequence(s.SessionId), len(m.g.Attaches(m.x)), e.metric("collector_recoveries")
	e.failOnce("OLD.last_sequence <> NEW.last_sequence", 1)
	m.emit(says("after"))
	e.eventually("the event", func() bool { return e.sequence(s.SessionId) == last+1 })
	if len(m.g.Attaches(m.x)) != attaches+1 || len(e.events(alice, s.SessionId)) != last+1 || e.metric("collector_recoveries") != recoveries {
		t.Fatal("retry")
	}
}

// An attach that finds its session ended or deleted ends the collector.
func TestAttachStateOfEndedSession(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]string{
		"ENDED":   "UPDATE sessions SET state=10,end_reason=1,ended_at=now() WHERE session_id=$1",
		"DELETED": "DELETE FROM sessions WHERE session_id=$1",
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t).setup()
			s, _ := e.idleSession(e.manual())
			var attaches atomic.Int32
			e.fake.Before("AttachDevSessionExec", func(ctx context.Context, _ sandrunfake.Call) error {
				attaches.Add(1)
				if _, err := e.db.Pool.Exec(ctx, change, s.SessionId); err != nil {
					t.Error(err)
				}
				return nil
			})
			e.fake.Rotate()
			e.eventually("the attach", func() bool { return attaches.Load() == 1 })
			e.quiet("a retry", func() bool { return attaches.Load() != 1 })
			if records := e.logs.records("collector_stopped"); len(records) != 0 {
				t.Fatal(records)
			}
		})
	}
}
