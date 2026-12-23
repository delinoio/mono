// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// recorder collects exec events.
type recorder struct {
	mu     sync.Mutex
	stdout bytes.Buffer
	stderr bytes.Buffer
	kinds  []ExecEventKind
	events []ExecEvent
}

func (r *recorder) on(ev ExecEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kinds = append(r.kinds, ev.Kind)
	r.events = append(r.events, ev)
	switch ev.Kind {
	case ExecEventStdout:
		if ev.Offset != int64(r.stdout.Len()) {
			return fmt.Errorf("stdout chunk at %d, have %d bytes", ev.Offset, r.stdout.Len())
		}
		r.stdout.Write(ev.Data)
	case ExecEventStderr:
		if ev.Offset != int64(r.stderr.Len()) {
			return fmt.Errorf("stderr chunk at %d, have %d bytes", ev.Offset, r.stderr.Len())
		}
		r.stderr.Write(ev.Data)
	case ExecEventOutputTruncated:
		// Lost bytes: pad, so offsets keep matching.
		r.stdout.Write(make([]byte, ev.MissingStdout.To-ev.MissingStdout.From))
		r.stderr.Write(make([]byte, ev.MissingStderr.To-ev.MissingStderr.From))
	}
	return nil
}

func (r *recorder) count(k ExecEventKind) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, x := range r.kinds {
		if x == k {
			n++
		}
	}
	return n
}

// slowRun writes n numbered lines, waiting for a gate before each line
// after the first, so that a test can interrupt the stream between lines.
func lineRun(n int, gap time.Duration) func([]string, *fakeExec) {
	return func(_ []string, e *fakeExec) {
		for i := range n {
			e.write(0, []byte(fmt.Sprintf("line %d\n", i)))
			time.Sleep(gap)
		}
		e.write(1, []byte("done\n"))
		e.finish(exitedEvent(3))
	}
}

// callerExitBase offsets the per-caller exit code so that no caller's code
// equals another's or the common exit code 3 that lineRun reports.
const callerExitBase = 10

// callerRun is lineRun for concurrent callers that must not see each other's
// results. The command is {"run", id}; the stdout lines, the stderr line and
// the exit code all derive from id, so a result that is delivered to the wrong
// caller differs from the one that the caller expects.
func callerRun(n int, gap time.Duration) func([]string, *fakeExec) {
	return func(cmd []string, e *fakeExec) {
		id := callerID(cmd)
		for i := range n {
			e.write(0, []byte(fmt.Sprintf("caller %d line %d\n", id, i)))
			time.Sleep(gap)
		}
		e.write(1, []byte(fmt.Sprintf("caller %d done\n", id)))
		e.finish(exitedEvent(int64(callerExitBase + id)))
	}
}

func callerCommand(id int) []string {
	return []string{"run", strconv.Itoa(id)}
}

// callerID returns the caller id of a command that callerCommand built, or -1.
func callerID(cmd []string) int {
	if len(cmd) != 2 {
		return -1
	}
	id, err := strconv.Atoi(cmd[1])
	if err != nil {
		return -1
	}
	return id
}

// execAsCaller runs the command of caller id and reports a result that does
// not belong to that caller.
func execAsCaller(s *Sandbox, id, lines int) error {
	r := &recorder{}
	res, err := s.Exec(context.Background(), ExecParams{Command: callerCommand(id), OnEvent: r.on})
	if err != nil {
		return fmt.Errorf("caller %d: %w", id, err)
	}
	var wantStdout strings.Builder
	for i := range lines {
		fmt.Fprintf(&wantStdout, "caller %d line %d\n", id, i)
	}
	wantStderr := fmt.Sprintf("caller %d done\n", id)
	wantExit := int64(callerExitBase + id)
	if res.ExitCode == nil || *res.ExitCode != wantExit || r.stdout.String() != wantStdout.String() || r.stderr.String() != wantStderr {
		return fmt.Errorf("caller %d: result %+v stdout %q stderr %q, want exit %d stdout %q stderr %q", id, res, r.stdout.String(), r.stderr.String(), wantExit, wantStdout.String(), wantStderr)
	}
	return nil
}

// checkOneAgentRunPerCaller fails unless the agent received exactly one exec
// request for each of the caller ids 0 through callers-1.
func checkOneAgentRunPerCaller(t *testing.T, cp *fakeCP, callers int) {
	t.Helper()
	seen := make(map[int]int, callers)
	for _, req := range cp.agent.execRequests() {
		id := callerID(req.GetCommand())
		if id < 0 || id >= callers {
			t.Errorf("agent received unexpected command %q", req.GetCommand())
			continue
		}
		seen[id]++
	}
	for id := range callers {
		if seen[id] != 1 {
			t.Errorf("agent ran the command of caller %d %d times, want 1", id, seen[id])
		}
	}
}

func expectedLines(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func runExec(t *testing.T, s *Sandbox) (*ExecResult, *recorder) {
	t.Helper()
	r := &recorder{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := s.Exec(ctx, ExecParams{Command: []string{"run"}, OnEvent: r.on})
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	return res, r
}

type rpcLogGate struct {
	slog.Handler
	method  string
	entered chan struct{}
	release chan struct{}
	callCtx chan context.Context
	once    *sync.Once
}

func (h *rpcLogGate) Handle(ctx context.Context, record slog.Record) error {
	if record.Message == "ownsand rpc" {
		var procedure string
		record.Attrs(func(attr slog.Attr) bool {
			if attr.Key == "rpc" {
				procedure = attr.Value.String()
			}
			return true
		})
		if strings.HasSuffix(procedure, "/"+h.method) {
			h.once.Do(func() {
				close(h.entered)
				if h.callCtx != nil {
					h.callCtx <- ctx
				}
			})
			<-h.release
		}
	}
	return h.Handler.Handle(ctx, record)
}

func (h *rpcLogGate) WithAttrs(attrs []slog.Attr) slog.Handler {
	gate := *h
	gate.Handler = h.Handler.WithAttrs(attrs)
	return &gate
}

func (h *rpcLogGate) WithGroup(name string) slog.Handler {
	gate := *h
	gate.Handler = h.Handler.WithGroup(name)
	return &gate
}

func TestLateAuthorizeRelaySuccessIsDiscarded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		cancelCaller bool
	}{
		{name: "authorization deadline"},
		{name: "caller cancellation", cancelCaller: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			gate := &rpcLogGate{
				Handler: slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}),
				method:  "AuthorizeRelay",
				entered: make(chan struct{}),
				release: make(chan struct{}),
				once:    new(sync.Once),
			}
			c, err := New(Options{
				BaseURL: cp.srv.URL, APIKey: testAPIKey, OrganizationID: cp.orgID,
				Transport: TransportRelay, LookupEnv: func(string) (string, bool) { return "", false },
				Logger: slog.New(gate),
			})
			if err != nil {
				t.Fatal(err)
			}
			c.timing = testTiming()
			c.timing.recoveryWindow = time.Second
			c.p2p.settingEngine = loopbackSettingEngine
			s := cp.handle(t, c)
			// Release the gate on every exit path so a t.Fatal before the in-line
			// release cannot leave the Exec goroutine parked in the log handler.
			release := sync.OnceFunc(func() { close(gate.release) })
			defer release()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, execErr := s.Exec(ctx, ExecParams{Command: []string{"run"}})
				done <- execErr
			}()
			select {
			case <-gate.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("AuthorizeRelay success was not logged")
			}
			if tc.cancelCaller {
				cancel()
			} else {
				time.Sleep(c.timing.recoveryWindow + 20*time.Millisecond)
			}
			release()
			select {
			case execErr := <-done:
				if tc.cancelCaller {
					if !errors.Is(execErr, context.Canceled) {
						t.Fatalf("error = %v, want caller cancellation", execErr)
					}
				} else {
					var dataPathErr *DataPathError
					if !errors.As(execErr, &dataPathErr) || !errors.Is(execErr, errAuthorizeDeadline) || dataPathErr.OutcomeUnknown {
						t.Fatalf("error = %v, want known non-start authorization deadline", execErr)
					}
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Exec did not return after releasing the successful response")
			}
			if auths := cp.authRequests(); len(auths) != 1 {
				t.Fatalf("AuthorizeRelay calls = %d, want 1", len(auths))
			}
			if n := cp.relayCount("Exec"); n != 0 {
				t.Fatalf("relay Exec calls = %d, want 0", n)
			}
		})
	}
}

func TestLateAuthorizeRelaySuccessPreservesPreviousGrant(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	c := cp.client(t, TransportRelay)
	c.timing.recoveryWindow = time.Second
	gate := &rpcLogGate{
		Handler: slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}),
		method:  "AuthorizeRelay",
		entered: make(chan struct{}),
		release: make(chan struct{}),
		callCtx: make(chan context.Context, 1),
		once:    new(sync.Once),
	}
	c.logger = slog.New(gate)
	s := cp.handle(t, c)
	grant := newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, mustID(t), nil)
	grant.grantID = "previous-grant"
	grant.expiresAt = time.Now().Add(time.Hour)
	grant.idleSince = time.Now().Add(-time.Minute)
	grant.stale = true
	previousExpiry, previousIdle := grant.expiresAt, grant.idleSince
	priorErr := errors.New("previous retryable failure")
	rec := newRecovery(c.timing.recoveryWindow)
	rec.fail(priorErr)
	// Release the gate on every exit path so a t.Fatal before the in-line
	// release cannot leave the authorize goroutine parked in the log handler.
	release := sync.OnceFunc(func() { close(gate.release) })
	defer release()
	done := make(chan error, 1)
	go func() { done <- grant.authorize(context.Background(), rec) }()
	select {
	case <-gate.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("AuthorizeRelay success was not logged")
	}
	callCtx := <-gate.callCtx
	rec.mu.Lock()
	rec.paused = true
	rec.used = rec.window
	rec.mu.Unlock()
	select {
	case <-callCtx.Done():
		t.Fatal("attempt timer canceled before the recovery window reached zero")
	default:
	}
	release()
	if err := <-done; !errors.Is(err, errRecoveryDeadline) || !errors.Is(err, priorErr) {
		t.Fatalf("authorize error = %v, want the recovery deadline that wraps the prior failure %v", err, priorErr)
	}
	if grant.grantID != "previous-grant" || grant.expiresAt != previousExpiry || grant.idleSince != previousIdle || !grant.stale {
		t.Fatalf("late success changed previous grant: ID=%q expiry=%v idle=%v stale=%v", grant.grantID, grant.expiresAt, grant.idleSince, grant.stale)
	}
	if auths := cp.authRequests(); len(auths) != 1 || auths[0].GetReplacesGrantId() != "previous-grant" {
		t.Fatalf("renewal requests = %v, want one replacing the previous grant", auths)
	}
}

func TestTimelyAuthorizeRelaySuccessStillStartsExec(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(1, 0)
	gate := &rpcLogGate{
		Handler: slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}),
		method:  "AuthorizeRelay",
		entered: make(chan struct{}),
		release: make(chan struct{}),
		once:    new(sync.Once),
	}
	c := cp.client(t, TransportRelay)
	c.timing.recoveryWindow = 5 * time.Second
	c.logger = slog.New(gate)
	s := cp.handle(t, c)
	// Release the gate on every exit path so a t.Fatal before the in-line
	// release cannot leave the Exec goroutine parked in the log handler.
	release := sync.OnceFunc(func() { close(gate.release) })
	defer release()
	done := make(chan error, 1)
	go func() {
		_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
		done <- err
	}()
	select {
	case <-gate.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("AuthorizeRelay success was not logged")
	}
	release()
	if err := <-done; err != nil {
		t.Fatalf("timely Exec failed: %v", err)
	}
	if auths := cp.authRequests(); len(auths) != 1 {
		t.Fatalf("AuthorizeRelay calls = %d, want 1", len(auths))
	}
	if n := cp.relayCount("Exec"); n != 1 {
		t.Fatalf("relay Exec calls = %d, want 1", n)
	}
}

func checkLines(t *testing.T, res *ExecResult, r *recorder, n int) {
	t.Helper()
	if err := verifyLines(res, r, n); err != nil {
		t.Fatal(err)
	}
}

// verifyLines returns the first violated expectation of a completed
// numbered-lines exec: the exit result, that the result is not marked
// incomplete (all output was delivered), the stdout and stderr bytes, a single
// started event, and that started precedes every stdout, stderr and
// output_truncated event (the documented event order). It returns an error
// instead of failing a test so that TestVerifyLinesStartedOrder can exercise
// the rejection path.
func verifyLines(res *ExecResult, r *recorder, n int) error {
	if res.Kind != ExecResultExited || res.ExitCode == nil || *res.ExitCode != 3 {
		return fmt.Errorf("result %+v", res)
	}
	if res.Incomplete {
		return fmt.Errorf("result marked incomplete: %+v", res)
	}
	if got := r.stdout.String(); got != expectedLines(n) {
		return fmt.Errorf("stdout %q", got)
	}
	if r.stderr.String() != "done\n" {
		return fmt.Errorf("stderr %q", r.stderr.String())
	}
	if r.count(ExecEventStarted) != 1 {
		return fmt.Errorf("%d started events", r.count(ExecEventStarted))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	started := false
	for i, k := range r.kinds {
		switch k {
		case ExecEventStarted:
			started = true
		case ExecEventStdout, ExecEventStderr, ExecEventOutputTruncated:
			if !started {
				return fmt.Errorf("event %d (kind %v) arrived before started; kinds %v", i, k, r.kinds)
			}
		}
	}
	return nil
}

func TestVerifyLinesStartedOrder(t *testing.T) {
	t.Parallel()
	code := int64(3)
	res := &ExecResult{Kind: ExecResultExited, ExitCode: &code}
	build := func(kinds ...ExecEventKind) *recorder {
		r := &recorder{}
		r.stdout.WriteString(expectedLines(1))
		r.stderr.WriteString("done\n")
		r.kinds = kinds
		return r
	}
	accepted := build(ExecEventStarted, ExecEventStdout, ExecEventStderr)
	// The count check needs exactly one started event; keep it satisfied in
	// both recordings so that only the ordering differs.
	if err := verifyLines(res, accepted, 1); err != nil {
		t.Fatalf("started before output rejected: %v", err)
	}
	for _, kinds := range [][]ExecEventKind{
		{ExecEventStdout, ExecEventStarted, ExecEventStderr},
		{ExecEventStderr, ExecEventStarted},
		{ExecEventOutputTruncated, ExecEventStarted},
	} {
		if err := verifyLines(res, build(kinds...), 1); err == nil {
			t.Fatalf("output before started accepted: %v", kinds)
		}
	}
}

func TestVerifyLinesRejectsIncompleteResult(t *testing.T) {
	t.Parallel()
	code := int64(3)
	r := &recorder{}
	r.stdout.WriteString(expectedLines(1))
	r.stderr.WriteString("done\n")
	r.kinds = []ExecEventKind{ExecEventStarted, ExecEventStdout, ExecEventStderr}
	complete := &ExecResult{Kind: ExecResultExited, ExitCode: &code}
	if err := verifyLines(complete, r, 1); err != nil {
		t.Fatalf("complete result rejected: %v", err)
	}
	incomplete := &ExecResult{Kind: ExecResultExited, ExitCode: &code, Incomplete: true}
	err := verifyLines(incomplete, r, 1)
	if err == nil {
		t.Fatal("incomplete result accepted")
	}
	if !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("error %q does not name the incomplete result", err)
	}
}

func TestExecGuestTimestamps(t *testing.T) {
	t.Parallel()
	start := time.Date(2024, time.January, 1, 0, 0, 0, 123456789, time.UTC)
	end := time.Date(2024, time.January, 1, 0, 0, 2, 987654321, time.UTC)
	epoch := time.Unix(0, 0).UTC()
	invalid := &timestamppb.Timestamp{Nanos: 1_000_000_000}
	for _, path := range []struct {
		name string
		mode Transport
		want ownsandv1.DataPathTransport
	}{
		{"peer-to-peer", TransportAuto, ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER},
		{"relay", TransportRelay, ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY},
	} {
		for _, tc := range []struct {
			name               string
			start, end         *timestamppb.Timestamp
			wantStart, wantEnd *time.Time
		}{
			{"nanoseconds", timestamppb.New(start), timestamppb.New(end), &start, &end},
			{"epoch", &timestamppb.Timestamp{}, &timestamppb.Timestamp{}, &epoch, &epoch},
			{"missing-start-invalid-end", nil, invalid, nil, nil},
			{"invalid-start-missing-end", invalid, nil, nil, nil},
		} {
			t.Run(path.name+"/"+tc.name, func(t *testing.T) {
				cp := newFakeCP(t)
				cp.agent.startTime = tc.start
				cp.agent.run = func(_ []string, e *fakeExec) {
					final := exitedEvent(3)
					final.GetExited().EndTime = tc.end
					final.GetExited().TimedOut = true
					e.finish(final)
				}
				checkTime := func(label string, got, want *time.Time) {
					t.Helper()
					if (got == nil) != (want == nil) || (got != nil && !got.Equal(*want)) {
						t.Errorf("%s time = %v, want %v", label, got, want)
					}
				}
				check := func(label string, res *ExecResult, r *recorder) {
					t.Helper()
					if len(r.events) != 1 || r.events[0].Kind != ExecEventStarted || r.events[0].ExecID != res.ExecID {
						t.Fatalf("%s events: %+v", label, r.events)
					}
					if res.Kind != ExecResultExited || res.ExitCode == nil || *res.ExitCode != 3 || !res.TimedOut || res.Transport != path.want {
						t.Fatalf("%s result: %+v", label, res)
					}
					checkTime(label+" start", r.events[0].StartTime, tc.wantStart)
					checkTime(label+" end", res.EndTime, tc.wantEnd)
				}

				res, r := runExec(t, cp.handle(t, cp.client(t, path.mode)))
				check("exec", res, r)

				reattach := cp.handle(t, cp.client(t, path.mode))
				replay := &recorder{}
				result, err := reattach.AttachExec(t.Context(), res.ExecID, AttachParams{OnEvent: replay.on})
				if err != nil {
					t.Fatal(err)
				}
				check("attach", result, replay)
				if cp.agent.totalRuns() != 1 {
					t.Fatalf("command ran %d times", cp.agent.totalRuns())
				}
			})
		}
	}
}

func TestExecPeerToPeer(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(5, 0)
	s := cp.handle(t, cp.client(t, TransportAuto))
	res, r := runExec(t, s)
	checkLines(t, res, r, 5)
	if res.Transport != ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER || s.Transport() != ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER {
		t.Fatalf("transport %v", res.Transport)
	}
	if len(cp.authRequests()) != 0 {
		t.Fatal("AuthorizeRelay called on the peer-to-peer path")
	}
	if r.kinds[0] != ExecEventStarted {
		t.Fatalf("first event %v", r.kinds[0])
	}
}

func TestExecRelayOnlyWithoutOpenSession(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(5, 0)
	s := cp.handle(t, cp.client(t, TransportRelay))
	res, r := runExec(t, s)
	checkLines(t, res, r, 5)
	if cp.openSessionCount() != 0 {
		t.Fatal("OpenSession called with the relay forced")
	}
	auths := cp.authRequests()
	if len(auths) != 1 || auths[0].GetOperationKind() != ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC || len(auths[0].GetRequestDigest()) != 32 {
		t.Fatalf("authorizations %v", auths)
	}
	if res.Transport != ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY {
		t.Fatalf("transport %v", res.Transport)
	}
}

func TestExecFallsBackToRelayWhenICEFails(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.iceFail = true
	cp.agent.run = lineRun(3, 0)
	c := cp.client(t, TransportAuto)
	c.timing.p2pOpenTimeout = 500 * time.Millisecond
	s := cp.handle(t, c)
	res, r := runExec(t, s)
	checkLines(t, res, r, 3)
	if res.Transport != ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY {
		t.Fatalf("transport %v", res.Transport)
	}
	// The handle stays on the relay: a second exec opens no new session.
	before := cp.openSessionCount()
	runExec(t, s)
	if cp.openSessionCount() != before {
		t.Fatal("a second session opened after the fallback")
	}
}

func TestExecContinuesOnNewSessionAfterSessionEnd(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(6, 20*time.Millisecond)
	cp.p2pScript = func(n int) p2pAction {
		if n == 1 {
			return p2pAction{endAfter: 2, reason: ownsandv1.SessionEndReason_SESSION_END_REASON_IDLE}
		}
		return p2pAction{}
	}
	s := cp.handle(t, cp.client(t, TransportAuto))
	res, r := runExec(t, s)
	checkLines(t, res, r, 6)
	if cp.openSessionCount() != 2 {
		t.Fatalf("%d sessions, want 2", cp.openSessionCount())
	}
	if res.Transport != ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER {
		t.Fatalf("transport %v", res.Transport)
	}
	if cp.agent.totalRuns() != 1 {
		t.Fatalf("command ran %d times", cp.agent.totalRuns())
	}
}

// quietRotations is more session ends than the failure cap of 5 allows.
const quietRotations = 8

// TestExecQuietSessionExpiriesDoNotHitFailureCap simulates a silent exec that
// outlives more session expiries than the failure cap: every session ends
// after the agent served the continuation and before any output arrives.
func TestExecQuietSessionExpiriesDoNotHitFailureCap(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	gate := make(chan struct{})
	releaseGate := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(releaseGate)
	cp.agent.run = func(_ []string, e *fakeExec) {
		<-gate
		e.write(0, []byte("line 0\n"))
		e.write(1, []byte("done\n"))
		e.finish(exitedEvent(3))
	}
	cp.p2pScript = func(n int) p2pAction {
		if n <= quietRotations {
			return p2pAction{endAfterStarted: true, reason: ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED}
		}
		if n == quietRotations+1 {
			releaseGate()
		}
		return p2pAction{}
	}
	s := cp.handle(t, cp.client(t, TransportAuto))
	res, r := runExec(t, s)
	checkLines(t, res, r, 1)
	if cp.openSessionCount() != quietRotations+1 {
		t.Fatalf("%d sessions, want %d", cp.openSessionCount(), quietRotations+1)
	}
	if res.Transport != ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER {
		t.Fatalf("transport %v", res.Transport)
	}
	if cp.agent.totalRuns() != 1 {
		t.Fatalf("command ran %d times", cp.agent.totalRuns())
	}
}

func TestExecRepeatedSessionFailuresHitFailureCap(t *testing.T) {
	t.Parallel()
	sessionEnd := p2pAction{endNow: true, reason: ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED}
	for _, tc := range []struct {
		name   string
		tr     Transport
		act    p2pAction
		cancel bool
	}{
		{"UnacceptedSessionEnd", TransportAuto, sessionEnd, false},
		{"UnacceptedSessionEndWithCancellation", TransportAuto, sessionEnd, true},
		{"ChannelFailure", TransportPeerToPeer, p2pAction{failNow: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(1, 0)
			cp.p2pScript = func(int) p2pAction { return tc.act }
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			c := cp.client(t, tc.tr)
			if tc.cancel {
				cancelOnSixthSessionError(c, "ownsand data path session ended", cancel)
			}
			s := cp.handle(t, c)
			res, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
			var dp *DataPathError
			if tc.cancel {
				if res != nil || !errors.Is(err, context.Canceled) || errors.As(err, &dp) {
					t.Fatalf("want the caller's cancellation and no result, got %+v, %v", res, err)
				}
			} else if !errors.As(err, &dp) {
				t.Fatalf("want a DataPathError, got %v", err)
			}
			if got := cp.openSessionCount(); got != 6 {
				t.Fatalf("%d sessions, want 6 (the sixth failure ends the exec)", got)
			}
		})
	}
}

func TestExecMovesToRelayAfterChannelFailure(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(6, 20*time.Millisecond)
	cp.p2pScript = func(int) p2pAction { return p2pAction{failAfter: 2} }
	s := cp.handle(t, cp.client(t, TransportAuto))
	res, r := runExec(t, s)
	checkLines(t, res, r, 6)
	if res.Transport != ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY {
		t.Fatalf("transport %v", res.Transport)
	}
	if cp.relayCount("Exec") != 0 || cp.relayCount("AttachExec") < 1 {
		t.Fatalf("relay calls Exec=%d AttachExec=%d; the exec must continue with AttachExec", cp.relayCount("Exec"), cp.relayCount("AttachExec"))
	}
	auths := cp.authRequests()
	if len(auths) == 0 || auths[0].GetOperationKind() != ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC || len(auths[0].GetRequestDigest()) != 32 {
		t.Fatalf("AuthorizeRelay for the continuation must keep the request digest: %v", auths)
	}
	if cp.agent.totalRuns() != 1 {
		t.Fatalf("command ran %d times", cp.agent.totalRuns())
	}
}

func TestConcurrentExecsShareOneSession(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = callerRun(4, 5*time.Millisecond)
	s := cp.handle(t, cp.client(t, TransportPeerToPeer))
	const callers = 8
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for id := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := execAsCaller(s, id, 4); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if cp.openSessionCount() != 1 {
		t.Fatalf("%d sessions, want 1", cp.openSessionCount())
	}
	checkOneAgentRunPerCaller(t, cp, callers)
}

func runRotatingRelayExec(t *testing.T, cp *fakeCP, lines int) int {
	t.Helper()
	const chunkSize = len("line 0\n")
	const stderr = "done\n"
	stdout := expectedLines(lines)
	// Buffer all stdout in one write so the fake's chunk size fixes the
	// event boundaries even when the producer and relay run at different speeds.
	cp.agent.execChunk = chunkSize
	cp.agent.run = func(_ []string, e *fakeExec) {
		e.write(0, []byte(stdout))
		e.write(1, []byte(stderr))
		e.finish(exitedEvent(3))
	}
	cp.relayScript = func(string, int) relayAction { return relayAction{endAfter: 1} }
	s := cp.handle(t, cp.client(t, TransportRelay))
	res, r := runExec(t, s)
	checkLines(t, res, r, lines)

	stdoutChunks := (len(stdout) + chunkSize - 1) / chunkSize
	wantRotations := stdoutChunks + 1 // Each stdout chunk and the single stderr chunk rotate.
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if len(cp.relayExecs) != 1 || len(cp.relayAttaches) != wantRotations {
		t.Fatalf("recorded %d Exec and %d AttachExec requests, want 1 and %d", len(cp.relayExecs), len(cp.relayAttaches), wantRotations)
	}
	execID := cp.relayExecs[0].GetExecId()
	for i, req := range cp.relayAttaches {
		outOff := int64(min((i+1)*chunkSize, len(stdout)))
		var errOff int64
		if i == stdoutChunks {
			errOff = int64(len(stderr))
		}
		if req.GetExecId() != execID || req.GetStdoutOffset() != outOff || req.GetStderrOffset() != errOff {
			t.Fatalf("AttachExec %d: exec ID %q and offsets (%d, %d), want %q and (%d, %d)", i+1, req.GetExecId(), req.GetStdoutOffset(), req.GetStderrOffset(), execID, outOff, errOff)
		}
	}
	return wantRotations
}

func TestRelayUnlimitedRotationsReuseGrant(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	runRotatingRelayExec(t, cp, 12)
	if n := len(cp.authRequests()); n != 1 {
		t.Fatalf("%d authorizations, want 1 (grant reuse)", n)
	}
}

func TestRelayRenewsGrantAtRotation(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	// The grant expires before a new stream could end (relay stream limit
	// plus 30 seconds, scaled), so every rotation renews it.
	cp.expiresIn = 900 * time.Millisecond
	wantAuths := 1 + runRotatingRelayExec(t, cp, 4)
	auths := cp.authRequests()
	if len(auths) != wantAuths {
		t.Fatalf("%d authorizations, want %d (one per stream)", len(auths), wantAuths)
	}
	if auths[0].ReplacesGrantId != nil {
		t.Fatal("initial authorization replaced a grant")
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	for i := 1; i < len(auths); i++ {
		prev := cp.byAuthID[auths[i-1].GetAuthorizationId()]
		if auths[i].ReplacesGrantId == nil || *auths[i].ReplacesGrantId != prev {
			t.Fatalf("renewal %d replaces %v, want %s", i, auths[i].ReplacesGrantId, prev)
		}
		if auths[i].GetAuthorizationId() == auths[i-1].GetAuthorizationId() {
			t.Fatal("a renewal reused the authorization_id of another request")
		}
	}
}

func TestExecRejectsMissingRelayGrantID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		authCalls int
		execCalls int
	}{
		{name: "initial authorization", authCalls: 1},
		{name: "renewal in recovery", authCalls: 2, execCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.authScript = func(n int, _ *ownsandv1.AuthorizeRelayRequest) authAction {
				return authAction{missingGrantID: n == tc.authCalls}
			}
			cp.relayScript = func(string, int) relayAction {
				return relayAction{err: connect.NewError(connect.CodeUnavailable, errors.New("agent unreachable"))}
			}
			s := cp.handle(t, cp.client(t, TransportRelay))
			_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
			var dp *DataPathError
			if !errors.As(err, &dp) || !errors.Is(err, errMissingRelayGrantID) {
				t.Fatalf("want DataPathError for the missing grant ID, got %v", err)
			}
			if auths := cp.authRequests(); len(auths) != tc.authCalls {
				t.Fatalf("AuthorizeRelay called %d times, want %d", len(auths), tc.authCalls)
			}
			if exec, attach := cp.relayCount("Exec"), cp.relayCount("AttachExec"); exec != tc.execCalls || attach != 0 {
				t.Fatalf("relay calls: Exec = %d, AttachExec = %d, want %d and 0", exec, attach, tc.execCalls)
			}
		})
	}
}

func TestMalformedRelayRenewalKeepsPreviousGrantID(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.authScript = func(n int, _ *ownsandv1.AuthorizeRelayRequest) authAction {
		return authAction{missingGrantID: n == 2}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	grant := newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, mustID(t), nil)
	ctx := context.Background()
	if err := grant.authorize(ctx, nil); err != nil {
		t.Fatal(err)
	}
	previousID := grant.grantID
	if err := grant.authorize(ctx, nil); !errors.Is(err, errMissingRelayGrantID) {
		t.Fatalf("want a missing grant ID error, got %v", err)
	}
	if err := grant.authorize(ctx, nil); err != nil {
		t.Fatal(err)
	}
	auths := cp.authRequests()
	if len(auths) != 3 || auths[1].GetReplacesGrantId() != previousID || auths[2].GetReplacesGrantId() != previousID {
		t.Fatalf("both renewal requests must replace %q: %v", previousID, auths)
	}
}

func TestRelayRecoveryAfterAbruptDisconnect(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(6, 10*time.Millisecond)
	cp.relayScript = func(method string, n int) relayAction {
		if method == "Exec" || n == 1 {
			return relayAction{abortAfter: 2}
		}
		return relayAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	res, r := runExec(t, s)
	checkLines(t, res, r, 6)
	if cp.agent.totalRuns() != 1 {
		t.Fatal("the command ran again")
	}
	auths := cp.authRequests()
	if len(auths) < 2 || auths[1].ReplacesGrantId == nil {
		t.Fatalf("recovery must renew the grant with replaces_grant_id: %v", auths)
	}
}

func TestRelayRecoveryRetriesUnavailable(t *testing.T) {
	t.Parallel()
	for _, reason := range []ownsandv1.SessionEndReason{
		ownsandv1.SessionEndReason_SESSION_END_REASON_AGENT_CHANNEL_LOST,
		ownsandv1.SessionEndReason_SESSION_END_REASON_GRANT_INVALID,
		ownsandv1.SessionEndReason_SESSION_END_REASON_UNSPECIFIED, // no relay connection from the agent
	} {
		t.Run(reason.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			cp.relayScript = func(method string, n int) relayAction {
				if n <= 2 {
					return relayAction{err: detailErr(connect.CodeUnavailable, "unavailable", &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, SessionEndReason: reason})}
				}
				return relayAction{}
			}
			s := cp.handle(t, cp.client(t, TransportRelay))
			res, r := runExec(t, s)
			checkLines(t, res, r, 3)
		})
	}
}

func TestRelayRecoveryWhileUnreachable(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE)
	cp.authScript = func(n int, _ *ownsandv1.AuthorizeRelayRequest) authAction {
		if n == 1 {
			// The handler already captured UNREACHABLE for this request.
			cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		}
		return authAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	res, r := runExec(t, s)
	checkLines(t, res, r, 3)
	if len(cp.authRequests()) < 2 {
		t.Fatal("AuthorizeRelay was not retried")
	}
	auths := cp.authRequests()
	for _, a := range auths[1:] {
		if a.GetAuthorizationId() != auths[0].GetAuthorizationId() {
			t.Fatal("retries of one AuthorizeRelay must reuse its authorization_id")
		}
	}
}

func TestRelayRecoveryWindowEnds(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.relayScript = func(string, int) relayAction {
		return relayAction{err: grantInvalid()}
	}
	c := cp.client(t, TransportRelay)
	s := cp.handle(t, c)
	start := time.Now()
	_, err := s.Exec(context.Background(), ExecParams{Command: []string{"echo"}})
	var dp *DataPathError
	// The window usually ends in a back-off or a stream attempt, and the
	// operation ends with the last stream error (unavailable). On a slow
	// runner it can end while the renewal before the next attempt is in
	// flight; the SDK then cancels that AuthorizeRelay call and ends with
	// errAuthorizeDeadline (see TestStalledAuthorizeRelayEndsWithTheWindow).
	if !errors.As(err, &dp) || !(connect.CodeOf(errors.Unwrap(err)) == connect.CodeUnavailable || errors.Is(err, errAuthorizeDeadline)) {
		t.Fatalf("want a DataPathError with unavailable or errAuthorizeDeadline, got %v", err)
	}
	if d := time.Since(start); d > c.timing.recoveryWindow+time.Second {
		t.Fatalf("recovery took %v, longer than the window", d)
	}
}

func TestRelayRevokedCredentialEndsAtOnce(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(20, 50*time.Millisecond)
	cp.relayScript = func(method string, n int) relayAction {
		if method == "Exec" {
			return relayAction{abortAfter: 1}
		}
		return relayAction{}
	}
	cp.authScript = func(n int, _ *ownsandv1.AuthorizeRelayRequest) authAction {
		if n > 1 {
			cp.mu.Lock()
			cp.revoked = true
			cp.mu.Unlock()
		}
		return authAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	start := time.Now()
	_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
	if connect.CodeOf(errors.Unwrap(err)) != connect.CodeUnauthenticated {
		t.Fatalf("want unauthenticated, got %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("a revoked credential must end the operation at once")
	}
}

func TestAuthorizeRelayLostResponseReturnsSameGrant(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(2, 0)
	cp.authScript = func(n int, _ *ownsandv1.AuthorizeRelayRequest) authAction {
		return authAction{abortAfterGrant: n == 1}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	res, r := runExec(t, s)
	checkLines(t, res, r, 2)
	auths := cp.authRequests()
	if len(auths) != 2 || auths[0].GetAuthorizationId() != auths[1].GetAuthorizationId() {
		t.Fatalf("authorizations %v", auths)
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if len(cp.grants) != 1 {
		t.Fatalf("%d grants, want 1", len(cp.grants))
	}
}

func TestAuthorizeRelayResourceExhaustedWaitsRetryDelay(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(1, 0)
	// authScript runs on the fake server's handler goroutine, so a local
	// mutex guards every append and the final snapshot copy.
	var (
		timesMu sync.Mutex
		times   []time.Time
	)
	cp.authScript = func(n int, _ *ownsandv1.AuthorizeRelayRequest) authAction {
		timesMu.Lock()
		times = append(times, time.Now())
		timesMu.Unlock()
		if n == 1 {
			return authAction{err: detailErr(connect.CodeResourceExhausted, "grant limit", &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, RetryAfter: durationpb.New(300 * time.Millisecond)})}
		}
		return authAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	res, r := runExec(t, s)
	checkLines(t, res, r, 1)
	timesMu.Lock()
	attempts := slices.Clone(times)
	timesMu.Unlock()
	if len(attempts) != 2 {
		t.Fatalf("recorded %d authorization timestamps, want 2", len(attempts))
	}
	if elapsed := attempts[1].Sub(attempts[0]); elapsed < 300*time.Millisecond {
		t.Fatalf("retry after %v, want at least 300ms", elapsed)
	}
}

func TestRelayStreamRejectedAtCapacityIsRetried(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(2, 0)
	cp.relayScript = func(method string, n int) relayAction {
		if n <= 2 {
			return relayAction{err: connect.NewError(connect.CodeResourceExhausted, errors.New("agent at stream capacity"))}
		}
		return relayAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	res, r := runExec(t, s)
	checkLines(t, res, r, 2)
	if n := len(cp.authRequests()); n != 1 {
		t.Fatalf("%d authorizations; a capacity rejection keeps the grant", n)
	}
}

func TestStreamWithoutAcceptedIsRetriedWithinRecoveryWindow(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.relayScript = func(string, int) relayAction { return relayAction{noAccept: true} }
	c := cp.client(t, TransportRelay)
	s := cp.handle(t, c)
	start := time.Now()
	_, err := s.Exec(context.Background(), ExecParams{Command: []string{"echo"}})
	var dp *DataPathError
	// The window usually ends in a back-off or a stream attempt, and the
	// operation ends with the last stream error. On a slow runner it can end
	// while the renewal before the next attempt is in flight; the SDK then
	// cancels that AuthorizeRelay call and ends with errAuthorizeDeadline
	// (see TestStalledAuthorizeRelayEndsWithTheWindow).
	if !errors.As(err, &dp) || !(errors.Is(err, errNotAccepted) || errors.Is(err, errAuthorizeDeadline)) {
		t.Fatalf("want a DataPathError with errNotAccepted or errAuthorizeDeadline, got %v", err)
	}
	if time.Since(start) > c.timing.recoveryWindow+time.Second {
		t.Fatal("unaccepted streams must end within the recovery window")
	}
	// The early close is a recoverable failure: the SDK retried inside the
	// window and did not give up after the first stream.
	if n := cp.relayCount("Exec") + cp.relayCount("AttachExec"); n < 3 {
		t.Fatalf("%d relay streams, want repeated attempts", n)
	}
	if n := len(cp.authRequests()); n < 3 {
		t.Fatalf("%d authorizations, want a renewal for each retry", n)
	}
}

func TestExecFirstStreamClosedWithoutAcceptedAttachesThenResends(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(2, 0)
	cp.relayScript = func(method string, n int) relayAction {
		if method == "Exec" && n == 1 {
			return relayAction{noAccept: true}
		}
		return relayAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	res, r := runExec(t, s)
	checkLines(t, res, r, 2)
	cp.mu.Lock()
	log := strings.Join(cp.relayLog, ",")
	cp.mu.Unlock()
	// AttachExec first (not_found: the agent never got the request), then
	// the identical ExecRequest with the same exec_id.
	if log != "Exec,AttachExec,Exec" {
		t.Fatalf("relay calls %s, want Exec,AttachExec,Exec", log)
	}
	if cp.agent.totalRuns() != 1 {
		t.Fatalf("ran %d times", cp.agent.totalRuns())
	}
	auths := cp.authRequests()
	if len(auths) != 2 || auths[1].ReplacesGrantId == nil || auths[0].GetOperationId() != auths[1].GetOperationId() {
		t.Fatalf("authorizations %v, want one renewal for the same exec_id", auths)
	}
}

func TestExecAttachClosedWithoutAcceptedIsRetried(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 10*time.Millisecond)
	cp.relayScript = func(method string, n int) relayAction {
		switch {
		case method == "Exec":
			return relayAction{abortAfter: 1}
		case method == "AttachExec" && n == 1:
			return relayAction{noAccept: true}
		}
		return relayAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	res, r := runExec(t, s)
	checkLines(t, res, r, 3)
	if n := cp.relayCount("AttachExec"); n != 2 {
		t.Fatalf("%d AttachExec calls, want 2", n)
	}
	if cp.agent.totalRuns() != 1 {
		t.Fatalf("ran %d times", cp.agent.totalRuns())
	}
}

func TestStalledStreamIsInterrupted(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(4, 10*time.Millisecond)
	cp.relayScript = func(method string, n int) relayAction {
		if method == "Exec" {
			return relayAction{stallAfter: 1}
		}
		return relayAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	res, r := runExec(t, s)
	checkLines(t, res, r, 4)
	if cp.relayCount("AttachExec") < 1 {
		t.Fatal("the stalled stream was not continued")
	}
}

func TestAcceptedSilentContinuationsKeepClockPaused(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	// A silent command: the first stream is interrupted, then accepted
	// continuations rotate cleanly without data for longer than the window.
	gate := make(chan struct{})
	openGate := sync.OnceFunc(func() { close(gate) })
	defer openGate()
	cp.agent.run = func(_ []string, e *fakeExec) {
		<-gate
		e.write(0, []byte("late\n"))
		e.finish(exitedEvent(0))
	}
	// The silent interval starts when the first AttachExec is accepted and
	// the gate opens only after two more accepted AttachExec streams (clean
	// rotations) and the full recovery window. A wall-clock timer started
	// before Exec could open the gate before the first attach, and the first
	// attach would then read buffered output instead of staying silent.
	const wantAttaches = 3
	firstAccepted := make(chan struct{})
	rotated := make(chan struct{})
	cp.relayScript = func(method string, n int) relayAction {
		if method == "Exec" {
			return relayAction{abortAfterAccept: true}
		}
		return relayAction{
			endAfterTime: 300 * time.Millisecond,
			afterAccepted: func() {
				if n == 1 {
					close(firstAccepted)
				}
				if n == wantAttaches {
					close(rotated)
				}
			},
		}
	}
	c := cp.client(t, TransportRelay)
	s := cp.handle(t, c)

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	r := &recorder{}
	result := make(chan execResult, 1)
	go func() {
		res, err := s.Exec(ctx, ExecParams{Command: []string{"x"}, OnEvent: r.on})
		result <- execResult{res: res, err: err}
	}()
	waitFor := func(stage string, done <-chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", stage, ctx.Err())
		case got := <-result:
			t.Fatalf("exec ended while waiting for %s: result %+v, error %v", stage, got.res, got.err)
		}
	}
	waitFor("first accepted AttachExec", firstAccepted)
	silentSince := time.Now()
	waitFor("two more accepted AttachExec rotations", rotated)
	// Keep the gate closed past the recovery window, counted from the first
	// accepted attach, with a margin for scheduling delay.
	select {
	case <-time.After(time.Until(silentSince.Add(c.timing.recoveryWindow + 300*time.Millisecond))):
	case got := <-result:
		t.Fatalf("exec ended during the silent interval: result %+v, error %v", got.res, got.err)
	case <-ctx.Done():
		t.Fatalf("holding the output gate closed: %v", ctx.Err())
	}
	openGate()

	var got execResult
	select {
	case got = <-result:
	case <-ctx.Done():
		t.Fatalf("waiting for exec result: %v", ctx.Err())
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	if got.res.ExitCode == nil || *got.res.ExitCode != 0 || r.stdout.String() != "late\n" {
		t.Fatalf("result %+v %q", got.res, r.stdout.String())
	}
	if n := cp.relayCount("AttachExec"); n < wantAttaches {
		t.Fatalf("%d AttachExec calls, want at least %d", n, wantAttaches)
	}
}

// runPausedRelayExec interrupts an already running exec and waits for the SDK
// to poll the paused sandbox before changing its state.
func runPausedRelayExec(t *testing.T, firstOutput string, resume bool) (*ExecResult, string) {
	t.Helper()
	cp := newFakeCP(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	stdoutReceived := make(chan struct{})
	pausedSent := make(chan struct{})
	pausedPolled := make(chan struct{})
	resumed := make(chan struct{})
	cp.agent.run = func(_ []string, e *fakeExec) {
		e.write(0, []byte(firstOutput))
		select {
		case <-ctx.Done():
			return
		case <-resumed:
		}
		e.write(0, []byte("after\n"))
		e.finish(exitedEvent(0))
	}
	cp.relayScript = func(method string, n int) relayAction {
		switch {
		case method == "Exec":
			return relayAction{abortAfter: 1, execAbortGate: stdoutReceived}
		case method == "AttachExec" && n == 1:
			select {
			case <-stdoutReceived:
				return relayAction{afterPaused: func() { close(pausedSent) }}
			default:
				return relayAction{err: connect.NewError(connect.CodeInternal, errors.New("AttachExec arrived before the first stdout callback"))}
			}
		default:
			return relayAction{}
		}
	}
	markPausedPoll := sync.OnceFunc(func() { close(pausedPolled) })
	cp.onGetSandbox = func(sb *ownsandv1.Sandbox) {
		select {
		case <-pausedSent:
			if isPaused(sb) {
				markPausedPoll()
			}
		default:
		}
	}

	c := cp.client(t, TransportRelay)
	s := cp.handle(t, c)
	r := &recorder{}
	pauseAfterStdout := sync.OnceFunc(func() {
		cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		close(stdoutReceived)
	})
	result := make(chan execResult, 1)
	go func() {
		res, err := s.Exec(ctx, ExecParams{
			Command: []string{"x"},
			OnEvent: func(ev ExecEvent) error {
				if err := r.on(ev); err != nil {
					return err
				}
				if ev.Kind == ExecEventStdout {
					pauseAfterStdout()
				}
				return nil
			},
		})
		result <- execResult{res: res, err: err}
	}()
	waitFor := func(stage string, done <-chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", stage, ctx.Err())
		case got := <-result:
			t.Fatalf("exec ended while waiting for %s: result %+v, error %v", stage, got.res, got.err)
		}
	}
	waitFor("first stdout callback", stdoutReceived)
	waitFor("Paused send on first AttachExec", pausedSent)
	waitFor("GetSandbox poll while paused", pausedPolled)

	wantCalls := []string{"Exec", "AttachExec"}
	if resume {
		if err := sleep(ctx, c.timing.recoveryWindow+300*time.Millisecond); err != nil {
			t.Fatalf("holding the sandbox paused past the recovery window: %v", err)
		}
		cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		close(resumed)
		wantCalls = append(wantCalls, "AttachExec")
	} else {
		cp.mu.Lock()
		cp.endReason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
		cp.mu.Unlock()
		cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	}

	var got execResult
	select {
	case got = <-result:
	case <-ctx.Done():
		t.Fatalf("waiting for exec result: %v", ctx.Err())
	}
	if got.err != nil {
		t.Fatalf("exec: %v", got.err)
	}
	if n := cp.agent.totalRuns(); n != 1 {
		t.Fatalf("command ran %d times, want 1", n)
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if !slices.Equal(cp.relayLog, wantCalls) {
		t.Fatalf("relay calls %v, want %v", cp.relayLog, wantCalls)
	}
	if len(cp.relayExecs) != 1 || len(cp.relayAttaches) != len(wantCalls)-1 {
		t.Fatalf("recorded %d Exec and %d AttachExec requests, want 1 and %d", len(cp.relayExecs), len(cp.relayAttaches), len(wantCalls)-1)
	}
	execID := cp.relayExecs[0].GetExecId()
	for i, req := range cp.relayAttaches {
		if req.GetExecId() != execID || req.GetStdoutOffset() != int64(len(firstOutput)) || req.GetStderrOffset() != 0 {
			t.Fatalf("AttachExec %d: exec ID %q and offsets (%d, %d), want %q and (%d, 0)", i+1, req.GetExecId(), req.GetStdoutOffset(), req.GetStderrOffset(), execID, len(firstOutput))
		}
	}
	return got.res, r.stdout.String()
}

func TestExecPausedWaitsForResume(t *testing.T) {
	t.Parallel()
	res, stdout := runPausedRelayExec(t, "before\n", true)
	if res == nil || res.Kind != ExecResultExited || res.ExitCode == nil || *res.ExitCode != 0 || stdout != "before\nafter\n" {
		t.Fatalf("result %+v, stdout %q", res, stdout)
	}
}

func TestExecPausedSandboxEnds(t *testing.T) {
	t.Parallel()
	res, stdout := runPausedRelayExec(t, "x\n", false)
	if res == nil || res.Kind != ExecResultSandboxEnded || res.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED || stdout != "x\n" {
		t.Fatalf("result %+v, stdout %q", res, stdout)
	}
}

func TestExecBeforeStartedResendsIdenticalRequestAfterNotFound(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(2, 0)
	cp.relayScript = func(method string, n int) relayAction {
		if method == "Exec" && n == 1 {
			return relayAction{abortNow: true} // lost before the agent got it
		}
		return relayAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	r := &recorder{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := s.Exec(ctx, ExecParams{
		Command:          []string{"run", "--verbose"},
		Env:              map[string]string{"MODE": "test"},
		WorkingDirectory: "/workspace",
		Timeout:          5 * time.Second,
		OnEvent:          r.on,
	})
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	checkLines(t, res, r, 2)
	cp.mu.Lock()
	log := strings.Join(cp.relayLog, ",")
	reqs := cp.relayExecs
	cp.mu.Unlock()
	if log != "Exec,AttachExec,Exec" {
		t.Fatalf("relay calls %s, want Exec,AttachExec,Exec", log)
	}
	if cp.agent.totalRuns() != 1 {
		t.Fatalf("ran %d times", cp.agent.totalRuns())
	}
	if len(reqs) != 2 {
		t.Fatalf("relay received %d Exec requests, want 2", len(reqs))
	}
	if !proto.Equal(reqs[0], reqs[1]) {
		t.Fatal("resent ExecRequest differs from the initial ExecRequest")
	}
}

func TestExecPausedBeforeStartedResumesAndSends(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(1, 0)
	cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	// The sandbox stays PAUSED until the SDK has made its first Exec attempt
	// and then polled the paused sandbox. A wall-clock timer could resume the
	// sandbox before the first admission on a slow runner and skip the paused
	// branch under test.
	execAttempted := make(chan struct{})
	pausedPolled := make(chan struct{})
	markExecAttempted := sync.OnceFunc(func() { close(execAttempted) })
	markPausedPoll := sync.OnceFunc(func() { close(pausedPolled) })
	cp.relayScript = func(method string, _ int) relayAction {
		if method == "Exec" {
			markExecAttempted()
		}
		return relayAction{}
	}
	cp.onGetSandbox = func(sb *ownsandv1.Sandbox) {
		select {
		case <-execAttempted:
			if isPaused(sb) {
				markPausedPoll()
			}
		default:
		}
	}
	c := cp.client(t, TransportRelay)
	s := cp.handle(t, c)

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	r := &recorder{}
	result := make(chan execResult, 1)
	go func() {
		res, err := s.Exec(ctx, ExecParams{Command: []string{"run"}, OnEvent: r.on})
		result <- execResult{res: res, err: err}
	}()
	select {
	case <-pausedPolled:
	case got := <-result:
		t.Fatalf("exec ended before the paused sandbox was polled: result %+v, error %v", got.res, got.err)
	case <-ctx.Done():
		t.Fatalf("waiting for a GetSandbox poll while paused: %v", ctx.Err())
	}
	cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	var got execResult
	select {
	case got = <-result:
	case <-ctx.Done():
		t.Fatalf("waiting for exec result: %v", ctx.Err())
	}
	if got.err != nil {
		t.Fatalf("exec: %v", got.err)
	}
	checkLines(t, got.res, r, 1)
	if n := cp.agent.totalRuns(); n != 1 {
		t.Fatalf("command ran %d times, want 1", n)
	}
	reqs := cp.execRequests()
	if len(reqs) != 2 {
		t.Fatalf("relay received %d Exec requests, want 2", len(reqs))
	}
	if !proto.Equal(reqs[0], reqs[1]) {
		t.Fatal("resent ExecRequest differs from the initial ExecRequest")
	}
}

func TestRelayExecNotFoundOutcome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		suppliedID  bool
		attachOnly  bool
		priorAbort  bool
		accepted    bool
		wantCalls   string
		wantRuns    int
		wantUnknown bool
	}{
		{name: "fresh ID", wantCalls: "Exec"},
		{name: "supplied ID", suppliedID: true, wantCalls: "Exec", wantUnknown: true},
		{name: "attach only", attachOnly: true, wantCalls: "AttachExec", wantUnknown: true},
		{name: "prior ambiguous send", priorAbort: true, wantCalls: "Exec,AttachExec,Exec", wantUnknown: true},
		{name: "accepted before status", accepted: true, wantCalls: "Exec", wantRuns: 1, wantUnknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			message := "operation expired, or the caller's clock may be behind"
			if tc.accepted || tc.suppliedID {
				message = "the exec result is no longer kept; its outcome is unknown"
			}
			if tc.attachOnly {
				message = "exec not found"
			}
			rejected := connect.NewError(connect.CodeNotFound, errors.New(message))
			cp.relayScript = func(method string, n int) relayAction {
				if method == "AttachExec" && !tc.attachOnly {
					return relayAction{} // Let the agent look up the missing exec.
				}
				if tc.priorAbort && n == 1 {
					return relayAction{abortNow: true}
				}
				if tc.accepted {
					return relayAction{errAfterAccept: rejected}
				}
				return relayAction{err: rejected}
			}
			s := cp.handle(t, cp.client(t, TransportRelay))
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			var (
				res *ExecResult
				err error
			)
			if tc.attachOnly {
				res, err = s.AttachExec(ctx, mustID(t), AttachParams{})
			} else {
				params := ExecParams{Command: []string{"x"}}
				if tc.suppliedID {
					params.ExecID = mustID(t)
				}
				res, err = s.Exec(ctx, params)
			}
			var dp *DataPathError
			var status *connect.Error
			if res != nil || !errors.As(err, &dp) || !errors.As(err, &status) ||
				status.Code() != connect.CodeNotFound || status.Message() != message ||
				dp.OutcomeUnknown != tc.wantUnknown {
				t.Fatalf("result %+v, error %#v, want %v with OutcomeUnknown=%t", res, err, rejected, tc.wantUnknown)
			}
			cp.mu.Lock()
			calls := strings.Join(cp.relayLog, ",")
			cp.mu.Unlock()
			if calls != tc.wantCalls {
				t.Fatalf("relay calls %q, want %q", calls, tc.wantCalls)
			}
			if runs := cp.agent.totalRuns(); runs != tc.wantRuns {
				t.Fatalf("guest execution count %d, want %d", runs, tc.wantRuns)
			}
		})
	}
}

func TestAttachNotFoundAfterStartedIsUnknownOutcome(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	wrote := make(chan struct{})
	// cleared is closed after the fake agent forgot the exec. The relay holds
	// the first AttachExec call until then, so the attach lookup always sees
	// the missing exec and never races with the clearing goroutine.
	cleared := make(chan struct{})
	cp.agent.run = func(_ []string, e *fakeExec) {
		e.write(0, []byte("x"))
		close(wrote)
	}
	cp.relayScript = func(method string, n int) relayAction {
		switch method {
		case "Exec":
			return relayAction{abortAfter: 1}
		case "AttachExec":
			if n == 1 {
				select {
				case <-cleared:
				case <-time.After(10 * time.Second):
					// The fixture failed; let the test fail on its own
					// deadline instead of holding the relay handler.
				}
			}
		}
		return relayAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	go func() {
		defer close(cleared)
		select {
		case <-wrote:
		case <-time.After(10 * time.Second):
			return
		}
		cp.agent.mu.Lock()
		cp.agent.execs = map[string]*fakeExec{}
		cp.agent.mu.Unlock()
	}()
	// A failing fixture must end within a test-local deadline.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := s.Exec(ctx, ExecParams{Command: []string{"x"}})
	var dp *DataPathError
	if !errors.As(err, &dp) || !dp.OutcomeUnknown {
		t.Fatalf("want an unknown outcome, got %v", err)
	}
	if execs, attaches := cp.relayCount("Exec"), cp.relayCount("AttachExec"); execs != 1 || attaches != 1 {
		t.Fatalf("relay calls: %d Exec, %d AttachExec, want one each", execs, attaches)
	}
	cp.agent.mu.Lock()
	runs := len(cp.agent.execReqs)
	cp.agent.mu.Unlock()
	if runs != 1 {
		t.Fatalf("guest execution count %d, want 1", runs)
	}
}

func testTruncation(t *testing.T, tr Transport) {
	cp := newFakeCP(t)
	// A failing fixture must end within a test-local deadline, and every
	// fixture wait below is bounded by this context.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// received closes when the SDK has delivered the first stdout chunk
	// (aaaa) to the caller; dropped closes once the agent has dropped its
	// first retained bytes. The agent drops only after the SDK received
	// aaaa, and the SDK callback holds the stream until the drop happened,
	// so the interruption and the resumed stream always sample the output
	// after the drop, regardless of scheduling.
	received := make(chan struct{})
	dropped := make(chan struct{})
	var receivedOnce sync.Once
	cp.agent.run = func(_ []string, e *fakeExec) {
		e.write(0, []byte("aaaa"))
		select {
		case <-received:
		case <-ctx.Done():
			return
		}
		e.write(0, []byte("bbbb"))
		e.drop(0, 6) // the agent keeps only the last bytes
		close(dropped)
		e.write(0, []byte("cccc"))
		e.finish(exitedEvent(0))
	}
	if tr == TransportRelay {
		cp.relayScript = func(method string, n int) relayAction {
			if method == "Exec" {
				return relayAction{abortAfter: 1}
			}
			return relayAction{}
		}
	} else {
		cp.p2pScript = func(n int) p2pAction {
			if n == 1 {
				return p2pAction{endAfter: 1, reason: ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED}
			}
			return p2pAction{}
		}
	}
	c := cp.client(t, tr)
	s := cp.handle(t, c)
	r := &recorder{}
	onEvent := func(ev ExecEvent) error {
		if err := r.on(ev); err != nil {
			return err
		}
		if ev.Kind == ExecEventStdout && ev.Offset == 0 {
			receivedOnce.Do(func() { close(received) })
			select {
			case <-dropped:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	res, err := s.Exec(ctx, ExecParams{Command: []string{"x"}, OnEvent: onEvent})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Incomplete {
		t.Fatal("result not marked incomplete")
	}
	want := []ExecEventKind{ExecEventStarted, ExecEventStdout, ExecEventOutputTruncated, ExecEventStdout}
	if len(r.kinds) < len(want) || !slices.Equal(r.kinds[:len(want)], want) {
		t.Fatalf("events %v, want prefix %v", r.kinds, want)
	}
	if ev := r.events[2]; ev.MissingStdout != (ByteRange{From: 4, To: 6}) {
		t.Fatalf("missing %+v", ev.MissingStdout)
	}
	if got := r.stdout.String(); got != "aaaa\x00\x00bbcccc" {
		t.Fatalf("stdout %q", got)
	}
}

func TestOutputTruncatedRelay(t *testing.T) {
	t.Parallel()
	testTruncation(t, TransportRelay)
}

func TestOutputTruncatedPeerToPeer(t *testing.T) {
	t.Parallel()
	testTruncation(t, TransportPeerToPeer)
}

func TestExecOutputGap(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("stop from gap callback")
	tests := []struct {
		name         string
		cancelCaller bool
		closeHandle  bool
		callbackErr  error
		wantErr      error
	}{
		{name: "live"},
		{name: "cancel", cancelCaller: true, wantErr: context.Canceled},
		{name: "callback-error", cancelCaller: true, callbackErr: sentinel, wantErr: sentinel},
		{name: "close", closeHandle: true, wantErr: errHandleClosed},
		{name: "cancel-and-close", cancelCaller: true, closeHandle: true, wantErr: context.Canceled},
		{name: "callback-error-and-close", closeHandle: true, callbackErr: sentinel, wantErr: sentinel},
	}
	for _, tr := range []Transport{TransportRelay, TransportPeerToPeer} {
		for _, method := range []string{"Exec", "AttachExec"} {
			for _, kind := range []ExecEventKind{ExecEventStdout, ExecEventStderr} {
				for _, tc := range tests {
					if tc.closeHandle && tr != TransportPeerToPeer {
						continue
					}
					t.Run(fmt.Sprintf("%s/%s/%s/%s", tr, method, kind, tc.name), func(t *testing.T) {
						testExecOutputGap(t, tr, method, kind, tc.wantErr, func(s *Sandbox, cancel context.CancelFunc) error {
							if tc.cancelCaller {
								cancel()
							}
							if tc.closeHandle {
								_ = s.Close()
							}
							return tc.callbackErr
						})
					})
				}
			}
		}
	}
}

func testExecOutputGap(t *testing.T, tr Transport, method string, kind ExecEventKind, wantErr error, onGap func(*Sandbox, context.CancelFunc) error) {
	t.Helper()
	streamIndex := 0
	var missingStdout, missingStderr ByteRange
	if kind == ExecEventStdout {
		missingStdout = ByteRange{To: 2}
	} else {
		streamIndex = 1
		missingStderr = ByteRange{To: 2}
	}
	cp := newFakeCP(t)
	cp.agent.execOutputOffsetBias = 2
	cp.agent.run = func(_ []string, e *fakeExec) {
		e.write(streamIndex, []byte("x"))
		e.finish(exitedEvent(0))
	}
	s := cp.handle(t, cp.client(t, tr))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var kinds []ExecEventKind
	onEvent := func(ev ExecEvent) error {
		kinds = append(kinds, ev.Kind)
		switch ev.Kind {
		case ExecEventOutputTruncated:
			if ev.MissingStdout != missingStdout || ev.MissingStderr != missingStderr {
				t.Errorf("gap stdout = %+v, stderr = %+v, want %+v and %+v",
					ev.MissingStdout, ev.MissingStderr, missingStdout, missingStderr)
			}
			return onGap(s, cancel)
		case ExecEventStdout, ExecEventStderr:
			if ev.Offset != 2 || string(ev.Data) != "x" {
				t.Errorf("output at %d = %q, want x at offset 2", ev.Offset, ev.Data)
			}
		}
		return nil
	}
	var res *ExecResult
	var err error
	if method == "Exec" {
		res, err = s.Exec(ctx, ExecParams{Command: []string{"x"}, OnEvent: onEvent})
	} else {
		id := "019c7aa6-e577-7c23-a0fa-6b1f02f04894"
		cp.agent.startExec(cp, &ownsandv1.ExecRequest{ExecId: id, Command: []string{"x"}})
		res, err = s.AttachExec(ctx, id, AttachParams{OnEvent: onEvent})
	}
	wantKinds := []ExecEventKind{ExecEventStarted, ExecEventOutputTruncated}
	if wantErr == nil {
		wantKinds = append(wantKinds, kind)
		if err != nil || res == nil || res.Kind != ExecResultExited || !res.Incomplete {
			t.Errorf("result = %+v, error = %v, want an incomplete exit", res, err)
		}
	} else if res != nil || err != wantErr {
		t.Errorf("result = %+v, error = %v, want nil result and %v", res, err, wantErr)
	}
	if !slices.Equal(kinds, wantKinds) {
		t.Errorf("events = %v, want %v", kinds, wantKinds)
	}

	cp.mu.Lock()
	relayCalls := slices.Clone(cp.relayLog)
	peerCalls := cp.p2pRequests
	cp.mu.Unlock()
	if tr == TransportRelay {
		if !slices.Equal(relayCalls, []string{method}) || peerCalls != 0 {
			t.Errorf("relay calls = %v, peer calls = %d, want one relay %s", relayCalls, peerCalls, method)
		}
	} else if len(relayCalls) != 0 || peerCalls != 1 {
		t.Errorf("relay calls = %v, peer calls = %d, want one peer call", relayCalls, peerCalls)
	}
}

func TestExecFailedAndSignal(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = func(cmd []string, e *fakeExec) {
		switch cmd[0] {
		case "missing":
			e.finish(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Failed{Failed: &ownsandv1.ExecFailed{Reason: ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND, Message: "no such program"}}})
		case "killed":
			e.finish(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_Signal{Signal: 9}, TimedOut: true}}})
		default:
			e.finish(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_SandboxEnded{SandboxEnded: &ownsandv1.ExecSandboxEnded{Reason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED}}})
		}
	}
	for _, tr := range []Transport{TransportRelay, TransportPeerToPeer} {
		s := cp.handle(t, cp.client(t, tr))
		res, err := s.Exec(context.Background(), ExecParams{Command: []string{"missing"}})
		if err != nil || res.Kind != ExecResultFailed || res.FailureReason != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND {
			t.Fatalf("%v failed: %+v %v", tr, res, err)
		}
		res, err = s.Exec(context.Background(), ExecParams{Command: []string{"killed"}, Timeout: time.Second})
		if err != nil || res.Kind != ExecResultExited || res.Signal == nil || *res.Signal != 9 || !res.TimedOut || res.ExitCode != nil {
			t.Fatalf("%v signal: %+v %v", tr, res, err)
		}
		res, err = s.Exec(context.Background(), ExecParams{Command: []string{"ended"}})
		if err != nil || res.Kind != ExecResultSandboxEnded || res.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
			t.Fatalf("%v ended: %+v %v", tr, res, err)
		}
	}
}

func TestAttachExecWithAttachGrant(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	c := cp.client(t, TransportRelay)
	s := cp.handle(t, c)
	res, _ := runExec(t, s)
	// Another program attaches with only the exec_id.
	other := cp.handle(t, cp.client(t, TransportRelay))
	r := &recorder{}
	got, err := other.AttachExec(context.Background(), res.ExecID, AttachParams{OnEvent: r.on})
	if err != nil {
		t.Fatal(err)
	}
	checkLines(t, got, r, 3)
	auths := cp.authRequests()
	last := auths[len(auths)-1]
	if last.GetOperationKind() != ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC || len(last.GetRequestDigest()) != 0 {
		t.Fatalf("attach authorization %v", last)
	}
}

func TestNewSaltForEachOperation(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportRelay))
	runExec(t, s)
	runExec(t, s)
	auths := cp.authRequests()
	if len(auths) != 2 || bytes.Equal(auths[0].GetRequestDigest(), auths[1].GetRequestDigest()) {
		t.Fatal("two identical commands must have different digests")
	}
	// The digest also covers the per-call exec_id, so it cannot prove that the
	// salts differ. Check the salt that reached the agent directly.
	reqs := cp.agent.execRequests()
	if len(reqs) != 2 {
		t.Fatalf("agent saw %d exec requests, want 2", len(reqs))
	}
	salts := [2][]byte{reqs[0].GetBindingSalt(), reqs[1].GetBindingSalt()}
	for i, salt := range salts {
		if len(salt) != relaybinding.SaltSize {
			t.Fatalf("exec request %d binding salt has %d bytes, want %d", i, len(salt), relaybinding.SaltSize)
		}
	}
	if bytes.Equal(salts[0], salts[1]) {
		t.Fatal("two operations must use different binding salts")
	}
}

func TestElevenOperationsRecoverAtOnce(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = callerRun(4, 10*time.Millisecond)
	const operations = 11
	// Overlap barrier: the first `operations` AttachExec calls block until all of
	// them are in flight at once, so a client that serializes recovery cannot
	// release the barrier. relayScript runs outside the fake control plane lock,
	// so blocking here is safe. A bounded timeout records a failure instead of
	// hanging the test.
	var (
		attachArrivals atomic.Int32
		barrierTimeout atomic.Bool
		barrierOnce    sync.Once
		barrierOpen    = make(chan struct{})
	)
	cp.relayScript = func(method string, n int) relayAction {
		switch method {
		case "Exec":
			return relayAction{abortAfter: 1}
		case "AttachExec":
			if attachArrivals.Add(1) > operations {
				return relayAction{}
			}
			if attachArrivals.Load() >= operations {
				barrierOnce.Do(func() { close(barrierOpen) })
			}
			if barrierTimeout.Load() {
				return relayAction{}
			}
			select {
			case <-barrierOpen:
			case <-time.After(7 * time.Second):
				barrierTimeout.Store(true)
			}
		}
		return relayAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	var wg sync.WaitGroup
	errs := make(chan error, operations)
	for id := range operations {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- execAsCaller(s, id, 4)
		}()
	}
	wg.Wait()
	close(errs)
	if barrierTimeout.Load() {
		t.Errorf("recovery attempts did not overlap: only %d of %d AttachExec calls were in flight together", attachArrivals.Load(), operations)
	}
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if cp.agent.totalRuns() != operations {
		t.Fatalf("%d runs, want %d", cp.agent.totalRuns(), operations)
	}
	checkOneAgentRunPerCaller(t, cp, operations)
}

func TestExecValidationBeforeSend(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportRelay))
	if _, err := s.Exec(context.Background(), ExecParams{}); err == nil {
		t.Fatal("empty command accepted")
	}
	big := strings.Repeat("x", 300<<10)
	if _, err := s.Exec(context.Background(), ExecParams{Command: []string{"echo", big}}); err == nil {
		t.Fatal("oversized request accepted")
	}
	if len(cp.authRequests()) != 0 {
		t.Fatal("an invalid request reached the control plane")
	}
}

func TestLostRenewalResponseReturnsInstalledGrant(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.expiresIn = 900 * time.Millisecond
	cp.agent.run = lineRun(3, 5*time.Millisecond)
	cp.relayScript = func(string, int) relayAction { return relayAction{endAfter: 1} }
	cp.authScript = func(n int, _ *ownsandv1.AuthorizeRelayRequest) authAction {
		return authAction{abortAfterGrant: n == 2}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	res, r := runExec(t, s)
	checkLines(t, res, r, 3)
	auths := cp.authRequests()
	if len(auths) < 3 {
		t.Fatalf("recorded %d authorization requests, want at least 3 for the renewal and its retry", len(auths))
	}
	if auths[1].ReplacesGrantId == nil {
		t.Fatal("authorization request 2 (renewal) is missing replaces_grant_id")
	}
	if auths[2].ReplacesGrantId == nil {
		t.Fatal("authorization request 3 (renewal retry) is missing replaces_grant_id")
	}
	if auths[1].GetAuthorizationId() != auths[2].GetAuthorizationId() || *auths[1].ReplacesGrantId != *auths[2].ReplacesGrantId {
		t.Fatal("the retry of a lost renewal must keep its authorization_id and replaces_grant_id")
	}
}

func TestGrantLifetimeUsesExpiresInNotCallerClock(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	// Every stdout line is exactly one frame, so the number of frames (and so
	// of continuations) does not depend on how writes are scheduled.
	cp.agent.execChunk = len("line 0\n")
	cp.agent.run = lineRun(4, 0)
	cp.relayScript = func(string, int) relayAction { return relayAction{endAfter: 1} }
	// expire_time looks expired on the caller's clock, but expires_in
	// leaves enough time: the grant is reused.
	cp.clockOffset = -time.Hour
	c := cp.client(t, TransportRelay)
	s := cp.handle(t, c)
	g := newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, mustID(t), nil)
	if err := g.authorize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if time.Until(g.expiresAt) < 29*time.Second {
		t.Fatalf("grant lifetime %v not taken from expires_in", time.Until(g.expiresAt))
	}
	res, r := runExec(t, s)
	checkLines(t, res, r, 4)
	// The fake accepts renewals, so the output alone cannot show reuse. The
	// script ends the stream after each output event, so the exec must
	// continue through AttachExec calls. Those calls reuse the exec's one
	// grant: the only authorizations are the standalone grant above and the
	// exec's first grant, and neither replaces another grant.
	if n := cp.relayCount("AttachExec"); n < 3 {
		t.Fatalf("AttachExec called %d times, want at least 3 routine continuations", n)
	}
	auths := cp.authRequests()
	if len(auths) != 2 {
		t.Fatalf("%d AuthorizeRelay requests, want 2 (standalone grant and one exec grant)", len(auths))
	}
	for i, a := range auths {
		if a.ReplacesGrantId != nil {
			t.Fatalf("AuthorizeRelay request %d replaces grant %q, want a reused grant", i, *a.ReplacesGrantId)
		}
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if len(cp.grants) != 2 {
		t.Fatalf("fake issued %d grants, want 2", len(cp.grants))
	}
}

// TestInvalidFrameFailsItsStream checks that a frame that does not follow
// the framing rules (an unknown kind of a newer schema, or a kind that does
// not match its payload) ends the operation at once on the peer-to-peer
// path instead of leaving it waiting for another frame.
func TestInvalidFrameFailsItsStream(t *testing.T) {
	t.Parallel()
	frames := map[string]func(uint64, string) *ownsandv1.DataFrame{
		"unknown kind": func(id uint64, sb string) *ownsandv1.DataFrame {
			return &ownsandv1.DataFrame{StreamId: id, SandboxId: sb, Kind: ownsandv1.DataFrameKind(99)}
		},
		"kind and payload differ": func(id uint64, sb string) *ownsandv1.DataFrame {
			f := datapath.MustNewFrame(id, sb, &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND})
			f.Kind = ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_EVENT
			return f
		},
	}
	for name, raw := range frames {
		t.Run(name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(1, 0)
			cp.agent.setFile("/f", []byte("data"))
			cp.p2pScript = func(int) p2pAction { return p2pAction{raw: raw} }
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var invalid *errInvalidFrame
			_, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
			var dp *DataPathError
			if !errors.As(err, &dp) || !errors.As(err, &invalid) {
				t.Fatalf("exec: want a DataPathError with an invalid frame, got %v", err)
			}
			_, err = s.ReadFileBytes(ctx, "/f")
			if !errors.As(err, &dp) || !errors.As(err, &invalid) {
				t.Fatalf("read: want a DataPathError with an invalid frame, got %v", err)
			}
		})
	}
}

func TestExecPeerSessionEndWithQueuedReplies(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		invalid bool
		cancel  bool
	}{
		{name: "invalid frame", invalid: true},
		{name: "ordinary end"},
		{name: "canceled caller", invalid: true, cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const lines = 3
			cp := newFakeCP(t)
			cp.agent.execChunk = len("line 0\n")
			cp.agent.run = lineRun(lines, 0)
			cp.p2pScript = func(n int) p2pAction {
				if n != 1 {
					return p2pAction{}
				}
				act := p2pAction{
					endAfter: lines, reason: ownsandv1.SessionEndReason_SESSION_END_REASON_IDLE,
					omitKeepalives: true,
				}
				if tc.invalid {
					act.frameBeforeEnd = func(id uint64, sb string) *ownsandv1.DataFrame {
						return &ownsandv1.DataFrame{StreamId: id, SandboxId: sb, Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_EVENT}
					}
				}
				return act
			}
			s := cp.handle(t, cp.client(t, TransportAuto))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			r := &recorder{}
			var streamErr error
			res, err := s.Exec(ctx, ExecParams{Command: []string{"run"}, OnEvent: func(ev ExecEvent) error {
				if err := r.on(ev); err != nil {
					return err
				}
				if ev.Kind != ExecEventStdout || ev.Offset != 0 {
					return nil
				}
				// Hold delivery of later replies until the loopback peer ends the session.
				sess := s.installedSession()
				if sess == nil {
					t.Fatal("no installed peer session while handling stdout")
				}
				select {
				case <-sess.done:
				case <-ctx.Done():
					return fmt.Errorf("waiting for peer session end: %w", ctx.Err())
				}
				var ended *errSessionEnded
				if !errors.As(sess.endErr, &ended) {
					t.Fatalf("session error = %v, want ordinary session end", sess.endErr)
				}
				sess.mu.Lock()
				st := sess.streams[1]
				sess.mu.Unlock()
				if st == nil {
					t.Fatal("peer stream is missing while handling stdout")
				}
				if got := len(st.ch); got != lines-1 {
					t.Fatalf("queued frames = %d, want %d", got, lines-1)
				}
				if tc.invalid {
					select {
					case <-st.failed:
						streamErr = st.failErr
					default:
						t.Fatal("stream validation error was not latched before session end")
					}
				}
				if tc.cancel {
					cancel()
				}
				return nil
			}})
			wantSessions := 1
			switch {
			case tc.cancel:
				if res != nil || !errors.Is(err, context.Canceled) || r.stdout.String() != expectedLines(1) {
					t.Fatalf("Exec = (%+v, %v), stdout = %q, want only the first line and context.Canceled", res, err, r.stdout.String())
				}
			case tc.invalid:
				var dp *DataPathError
				if res != nil || !errors.As(err, &dp) || !errors.Is(err, streamErr) || !errors.Is(err, datapath.ErrMalformedFrame) {
					t.Fatalf("Exec = (%+v, %v), want DataPathError wrapping the latched stream error %v", res, err, streamErr)
				}
				if got := r.stdout.String(); got != expectedLines(lines) {
					t.Fatalf("stdout = %q, want %q in FIFO order", got, expectedLines(lines))
				}
			default:
				if err != nil {
					t.Fatalf("Exec after ordinary session end: %v", err)
				}
				checkLines(t, res, r, lines)
				wantSessions = 2
			}
			cp.mu.Lock()
			peerCalls := cp.p2pRequests
			cp.mu.Unlock()
			if opens, grants := cp.openSessionCount(), len(cp.authRequests()); opens != wantSessions || peerCalls != wantSessions || grants != 0 {
				t.Fatalf("OpenSession calls = %d, peer requests = %d, AuthorizeRelay calls = %d, want (%d, %d, 0)", opens, peerCalls, grants, wantSessions, wantSessions)
			}
		})
	}
}

// TestBlockedStreamDoesNotBlockOtherStreams checks that an exec whose
// OnEvent callback waits for another operation on the same handle does not
// deadlock the shared data channel receiver when the exec's stream queue
// fills: the receiver fails the overrun stream, the other operation
// completes, and the exec continues from its delivered offsets.
func TestBlockedStreamDoesNotBlockOtherStreams(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	// Small output chunks, so the exec sends far more frames than its
	// stream queue holds.
	cp.agent.execChunk = 4
	const lines = 100
	// The stream queue holds 64 frames and the blocked callback holds one
	// more, so a 66th frame cannot be queued.
	const overrunFrames = 66
	cp.agent.run = lineRun(lines, 0)
	want := []byte("file contents")
	cp.agent.setFile("/f", want)
	s := cp.handle(t, cp.client(t, TransportPeerToPeer))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r := &recorder{}
	var once sync.Once
	var readErr error
	res, err := s.Exec(ctx, ExecParams{Command: []string{"run"}, OnEvent: func(ev ExecEvent) error {
		if ev.Kind == ExecEventStdout {
			once.Do(func() {
				// Wait until the agent has sent more frames than the
				// stream queue holds, so the receiver must fail this
				// stream while the read waits.
				deadline := time.Now().Add(10 * time.Second)
				for cp.agent.stdoutFrames.Load() < overrunFrames && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
				if got := cp.agent.stdoutFrames.Load(); got < overrunFrames {
					readErr = fmt.Errorf("agent sent %d stdout frames, want at least %d to overrun the stream queue", got, overrunFrames)
					return
				}
				rctx, rcancel := context.WithTimeout(ctx, 5*time.Second)
				defer rcancel()
				got, err := s.ReadFileBytes(rctx, "/f")
				if err == nil && !bytes.Equal(got, want) {
					err = fmt.Errorf("read %q", got)
				}
				readErr = err
			})
		}
		return r.on(ev)
	}})
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if readErr != nil {
		t.Fatalf("read inside OnEvent: %v", readErr)
	}
	checkLines(t, res, r, lines)
	if cp.agent.totalRuns() != 1 {
		t.Fatalf("command ran %d times", cp.agent.totalRuns())
	}
	if cp.openSessionCount() != 1 {
		t.Fatalf("%d sessions, want 1", cp.openSessionCount())
	}
	// The overrun failed the stream, so the exec must have continued on a
	// new stream from offsets it had already delivered.
	execs := cp.agent.execRequests()
	cp.mu.Lock()
	attaches := append([]*ownsandv1.AttachExecRequest(nil), cp.p2pAttaches...)
	cp.mu.Unlock()
	if len(execs) != 1 || len(attaches) == 0 {
		t.Fatalf("recorded %d Exec and %d AttachExec requests, want 1 and at least 1 (the stream was not overrun)", len(execs), len(attaches))
	}
	total := int64(len(expectedLines(lines)))
	for i, req := range attaches {
		off := req.GetStdoutOffset()
		if req.GetExecId() != execs[0].GetExecId() || req.GetStderrOffset() != 0 {
			t.Fatalf("AttachExec %d: exec ID %q and stderr offset %d, want %q and 0", i+1, req.GetExecId(), req.GetStderrOffset(), execs[0].GetExecId())
		}
		// Offsets are the ends of delivered chunks; the first one is past the
		// event that blocked the callback. A chunk is shorter than execChunk
		// when the stream caught up with the command output, so the chunk
		// size does not give the boundaries: use the events the agent sent.
		if !cp.agent.isStdoutEnd(off) || off <= 0 || off >= total || (i == 0 && off < int64(cp.agent.execChunk)) {
			t.Fatalf("AttachExec %d: stdout offset %d, want a delivered chunk boundary in (0, %d)", i+1, off, total)
		}
		if i > 0 && off < attaches[i-1].GetStdoutOffset() {
			t.Fatalf("AttachExec %d: stdout offset %d went back from %d", i+1, off, attaches[i-1].GetStdoutOffset())
		}
	}
}

// TestStalledAuthorizeRelayEndsWithTheWindow checks that an AuthorizeRelay
// call whose response never arrives on an open connection ends when its
// retry window ends, both for the first authorization of an operation and
// inside relay recovery, also for a caller without its own deadline.
func TestStalledAuthorizeRelayEndsWithTheWindow(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		stallFrom int
		relay     func(method string, n int) relayAction
	}{
		"first authorization": {stallFrom: 1},
		"inside recovery": {stallFrom: 2, relay: func(method string, n int) relayAction {
			if method == "Exec" && n == 1 {
				return relayAction{abortAfter: 1}
			}
			return relayAction{}
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(20, 50*time.Millisecond)
			cp.relayScript = tc.relay
			cp.authScript = func(n int, _ *ownsandv1.AuthorizeRelayRequest) authAction {
				return authAction{stall: n >= tc.stallFrom}
			}
			c := cp.client(t, TransportRelay)
			s := cp.handle(t, c)
			done := make(chan error, 1)
			start := time.Now()
			go func() {
				_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
				done <- err
			}()
			select {
			case err := <-done:
				var dp *DataPathError
				if !errors.As(err, &dp) || !errors.Is(err, errAuthorizeDeadline) {
					t.Fatalf("want a DataPathError after the stalled AuthorizeRelay, got %v", err)
				}
				if d := time.Since(start); d > c.timing.recoveryWindow+time.Second {
					t.Fatalf("exec ended after %v, longer than the window", d)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("exec did not end after the recovery window")
			}
		})
	}
}

func TestRelayTerminalWireErrorWithCredentialEndsOnce(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.relayScript = func(string, int) relayAction {
		return relayAction{err: connect.NewError(connect.CodeUnauthenticated, errors.New("rejected "+testAPIKey))}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
	if err == nil || strings.Contains(err.Error(), testAPIKey) {
		t.Fatalf("exec error: %v", err)
	}
	if connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("code %v", connect.CodeOf(err))
	}
	if n := len(cp.authRequests()); n != 1 {
		t.Fatalf("AuthorizeRelay calls = %d, want 1", n)
	}
	cp.mu.Lock()
	n := cp.relayCalls["Exec"]
	cp.mu.Unlock()
	if n != 1 {
		t.Fatalf("Exec streams = %d, want 1", n)
	}
}

func TestRelayUnavailableWithCredentialStillRecovers(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	cp.relayScript = func(method string, n int) relayAction {
		if n <= 1 {
			return relayAction{err: connect.NewError(connect.CodeUnavailable, errors.New("down "+testAPIKey))}
		}
		return relayAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	res, r := runExec(t, s)
	checkLines(t, res, r, 3)
}

// recoveryDeadlineClient returns a relay client whose recovery window is
// much shorter than the byte-idle limit, so only the recovery deadline can
// end a continuation that the agent does not accept.
func recoveryDeadlineClient(t *testing.T, cp *fakeCP, window time.Duration) *Client {
	t.Helper()
	c := cp.client(t, TransportRelay)
	c.timing.recoveryWindow = window
	c.timing.streamStall = 30 * time.Second
	return c
}

// waitHeldEnded waits until every held relay stream that began has ended. It
// returns an error when a stream is still open at deadline.
func (cp *fakeCP) waitHeldEnded(deadline time.Time) error {
	for {
		cp.mu.Lock()
		open := cp.held.outstanding()
		cp.mu.Unlock()
		if open == 0 {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%d held streams still open", open)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// heldDurations returns how long each held relay stream that began stayed
// open, in start order. It waits briefly for the fake to see the cancellation
// of every held stream, because the server handler ends after the client call
// returns. A stream that still has not ended is measured up to now.
func (cp *fakeCP) heldDurations() []time.Duration {
	// The error is not needed here: an open stream shows in its duration.
	_ = cp.waitHeldEnded(time.Now().Add(time.Second))
	cp.mu.Lock()
	defer cp.mu.Unlock()
	return cp.held.durations(time.Now())
}

func TestHeldRecorderCompletedStream(t *testing.T) {
	t.Parallel()
	base := time.Unix(1000, 0)
	var h heldRecorder
	id := h.begin(base)
	h.finish(id, base.Add(3*time.Second))
	if got := h.outstanding(); got != 0 {
		t.Fatalf("outstanding = %d, want 0", got)
	}
	got := h.durations(base.Add(time.Hour))
	if len(got) != 1 || got[0] != 3*time.Second {
		t.Fatalf("durations = %v, want [3s]", got)
	}
}

func TestHeldRecorderOutstandingStreamIsReported(t *testing.T) {
	t.Parallel()
	base := time.Unix(1000, 0)
	var h heldRecorder
	first := h.begin(base)
	h.finish(first, base.Add(2*time.Second))
	h.begin(base.Add(5 * time.Second))
	if got := h.outstanding(); got != 1 {
		t.Fatalf("outstanding = %d, want 1", got)
	}
	got := h.durations(base.Add(9 * time.Second))
	want := []time.Duration{2 * time.Second, 4 * time.Second}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("durations = %v, want %v", got, want)
	}
}

func TestHeldRecorderWaitFailsOnUnfinishedStream(t *testing.T) {
	t.Parallel()
	cp := &fakeCP{}
	id := cp.held.begin(time.Now())
	if err := cp.waitHeldEnded(time.Now().Add(30 * time.Millisecond)); err == nil {
		t.Fatal("waiting on a stream that never ends succeeded")
	}
	cp.held.finish(id, time.Now())
	if err := cp.waitHeldEnded(time.Now()); err != nil {
		t.Fatalf("waiting on an ended stream: %v", err)
	}
}

func TestHeldRecorderOutOfOrderCompletion(t *testing.T) {
	t.Parallel()
	base := time.Unix(1000, 0)
	var h heldRecorder
	first := h.begin(base)
	second := h.begin(base.Add(1 * time.Second))
	// The second stream ends before the first.
	h.finish(second, base.Add(2*time.Second))
	if got := h.outstanding(); got != 1 {
		t.Fatalf("outstanding = %d, want 1", got)
	}
	h.finish(first, base.Add(10*time.Second))
	got := h.durations(base.Add(time.Hour))
	want := []time.Duration{10 * time.Second, 1 * time.Second}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("durations = %v, want %v (each from its own start and end)", got, want)
	}
}

func TestExecContinuationNotAcceptedEndsAtRecoveryDeadline(t *testing.T) {
	t.Parallel()
	for name, act := range map[string]relayAction{
		"blocked receive": {holdOpen: true},
		"keepalives only": {keepalivesOnly: true},
	} {
		t.Run(name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(5, 20*time.Millisecond)
			cp.relayScript = func(method string, n int) relayAction {
				if method == "Exec" {
					return relayAction{abortAfter: 1}
				}
				return act
			}
			c := recoveryDeadlineClient(t, cp, 300*time.Millisecond)
			s := cp.handle(t, c)
			start := time.Now()
			_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
			elapsed := time.Since(start)
			var dp *DataPathError
			if !errors.As(err, &dp) || !errors.Is(err, errRecoveryDeadline) {
				t.Fatalf("want a DataPathError with errRecoveryDeadline, got %v", err)
			}
			// The error carries the failure that started the recovery: the
			// lost first stream, which has no valid terminal status.
			if !strings.Contains(err.Error(), "last failure") {
				t.Fatalf("error %v does not carry the last recovery failure", err)
			}
			if elapsed > c.timing.recoveryWindow+time.Second {
				t.Fatalf("operation took %v, want about the recovery window %v", elapsed, c.timing.recoveryWindow)
			}
			held := cp.heldDurations()
			if len(held) != 1 || held[0] > c.timing.recoveryWindow+500*time.Millisecond {
				t.Fatalf("held streams %v, want one that the SDK cancelled within the recovery window", held)
			}
			if n := cp.relayCount("AttachExec"); n != 1 {
				t.Fatalf("%d AttachExec calls, want 1: no continuation starts after expiry", n)
			}
		})
	}
}

func TestExecContinuationAcceptedBeforeDeadlineStaysOpenPastIt(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	cp.relayScript = func(method string, n int) relayAction {
		if method == "Exec" {
			return relayAction{abortAfter: 1}
		}
		// Accepted at once, then keepalives for longer than the window.
		return relayAction{acceptedKeepalives: 700 * time.Millisecond}
	}
	c := recoveryDeadlineClient(t, cp, 300*time.Millisecond)
	s := cp.handle(t, c)
	start := time.Now()
	res, r := runExec(t, s)
	checkLines(t, res, r, 3)
	if time.Since(start) < 2*c.timing.recoveryWindow {
		t.Fatalf("operation took %v; the accepted continuation did not outlive the window", time.Since(start))
	}
	if n := cp.relayCount("AttachExec"); n != 1 {
		t.Fatalf("%d AttachExec calls, want 1", n)
	}
}

func TestExecInterruptedAfterAcceptanceResumesSavedBudget(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	cp.relayScript = func(method string, n int) relayAction {
		switch {
		case method == "Exec":
			return relayAction{abortAfter: 1}
		case n == 1:
			// The delay before acceptance uses half of the budget; the accepted
			// stream then stays open for longer than the whole window and
			// is lost without data.
			return relayAction{delay: time.Second, acceptedKeepalives: 2200 * time.Millisecond, abortAfterKeepalives: true}
		}
		return relayAction{holdOpen: true}
	}
	c := recoveryDeadlineClient(t, cp, 2*time.Second)
	s := cp.handle(t, c)
	_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
	if !errors.Is(err, errRecoveryDeadline) {
		t.Fatalf("want errRecoveryDeadline, got %v", err)
	}
	held := cp.heldDurations()
	// A fresh window would hold the second continuation for about 2 seconds;
	// the saved budget is what the first continuation left over, about 1
	// second. A shortened budget would end it well before that.
	if len(held) != 1 || held[0] > 1600*time.Millisecond || held[0] < 700*time.Millisecond {
		t.Fatalf("held streams %v, want one held for the saved budget of about 1s", held)
	}
}

// TestExecCallerCancellationEndsHeldContinuationEarlier cancels the caller
// only after the relay has entered the held AttachExec continuation, so the
// caller's cancellation (not a timer started before the exec, and not the
// recovery deadline) is what ends the held call.
func TestExecCallerCancellationEndsHeldContinuationEarlier(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(5, 20*time.Millisecond)
	cp.relayScript = func(method string, n int) relayAction {
		if method == "Exec" {
			return relayAction{abortAfter: 1}
		}
		return relayAction{holdOpen: true}
	}
	// The recovery window is far longer than the test waits, so the recovery
	// deadline cannot be what ends the held call.
	c := recoveryDeadlineClient(t, cp, 5*time.Second)
	s := cp.handle(t, c)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() {
		_, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
		errc <- err
	}()
	select {
	case <-cp.heldEntered:
	case err := <-errc:
		t.Fatalf("Exec returned %v before the relay entered the held AttachExec", err)
	case <-time.After(3 * time.Second):
		t.Fatal("the relay never entered the held AttachExec")
	}
	canceledAt := time.Now()
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) || errors.Is(err, errRecoveryDeadline) {
			t.Fatalf("want the caller's cancellation, got %v", err)
		}
		if d := time.Since(canceledAt); d > time.Second {
			t.Fatalf("cancellation took %v", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Exec did not return after the caller's context ended")
	}
	// The handler ends after the client call returns. The bound stays below
	// the recovery window, so the recovery deadline cannot end the handler.
	if err := cp.waitHeldEnded(canceledAt.Add(3 * time.Second)); err != nil {
		t.Fatalf("after the cancellation: %v", err)
	}
	if held := cp.heldDurations(); len(held) != 1 {
		t.Fatalf("held streams %v, want exactly one", held)
	}
}

// deadlineStatus is a deadline_exceeded status that the control plane (relay)
// or the agent (p2p error frame) answers for a read or an exec.
func deadlineStatus() error {
	return detailErr(connect.CodeDeadlineExceeded, "server deadline", &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_DEADLINE_EXCEEDED, Message: "server deadline"})
}

// deadlineOperations lists the operations that must end at once on a
// deadline_exceeded status. WriteFile is not among them: it retries.
func deadlineOperations(t *testing.T) map[string]struct {
	method string
	run    func(ctx context.Context, s *Sandbox) error
} {
	type op = struct {
		method string
		run    func(ctx context.Context, s *Sandbox) error
	}
	return map[string]op{
		"Exec": {"Exec", func(ctx context.Context, s *Sandbox) error {
			_, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
			return err
		}},
		"AttachExec": {"AttachExec", func(ctx context.Context, s *Sandbox) error {
			_, err := s.AttachExec(ctx, mustID(t), AttachParams{})
			return err
		}},
		"ReadFile": {"ReadFile", func(ctx context.Context, s *Sandbox) error {
			_, err := s.ReadFile(ctx, "/f", io.Discard)
			return err
		}},
		"ReadFileBytes": {"ReadFile", func(ctx context.Context, s *Sandbox) error {
			_, err := s.ReadFileBytes(ctx, "/f")
			return err
		}},
	}
}

// TestDeadlineStatusEndsExecAndReadAtOnce checks that a deadline_exceeded
// status ends an exec or a read at once with a DataPathError, on the relay,
// without a new AuthorizeRelay, and that the exec never runs.
func TestDeadlineStatusEndsExecAndReadAtOnce(t *testing.T) {
	t.Parallel()
	for name, tt := range deadlineOperations(t) {
		t.Run(name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			cp.agent.setFile("/f", []byte("data"))
			cp.relayScript = func(method string, _ int) relayAction {
				if method == tt.method {
					return relayAction{err: deadlineStatus()}
				}
				return relayAction{}
			}
			s := cp.handle(t, cp.client(t, TransportRelay))
			// A caller deadline far beyond the skew: the status is the
			// control plane's own.
			ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
			defer cancel()
			start := time.Now()
			err := tt.run(ctx, s)
			var dp *DataPathError
			if !errors.As(err, &dp) || connect.CodeOf(err) != connect.CodeDeadlineExceeded {
				t.Fatalf("want a DataPathError with deadline_exceeded, got %v", err)
			}
			if dp.OutcomeUnknown {
				t.Fatal("a pre-start failure must not report an unknown outcome")
			}
			if errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("a server status must not look like the caller's deadline")
			}
			if n := cp.relayCount(tt.method); n != 1 {
				t.Fatalf("%d %s calls, want 1: no retry", n, tt.method)
			}
			if n := len(cp.authRequests()); n != 1 {
				t.Fatalf("%d AuthorizeRelay calls, want 1: no recovery window", n)
			}
			if n := cp.agent.totalRuns(); n != 0 {
				t.Fatalf("%d runs, want 0", n)
			}
			if d := time.Since(start); d > testTiming().recoveryWindow {
				t.Fatalf("ended after %v, want at once (recovery window %v)", d, testTiming().recoveryWindow)
			}
		})
	}
}

// TestDeadlineStatusEndsExecAndReadAtOnceOnP2P covers the error frames of the
// peer-to-peer path.
func TestDeadlineStatusEndsExecAndReadAtOnceOnP2P(t *testing.T) {
	t.Parallel()
	for name, tt := range deadlineOperations(t) {
		if name == "AttachExec" || name == "ReadFileBytes" {
			// The same loops serve these on the relay test above; one
			// exec and one read cover the shared p2p frame handling.
			continue
		}
		t.Run(name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			cp.agent.setFile("/f", []byte("data"))
			cp.p2pScript = func(int) p2pAction {
				return p2pAction{raw: func(id uint64, sb string) *ownsandv1.DataFrame {
					return datapath.MustNewFrame(id, sb, &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_DEADLINE_EXCEEDED, Message: "server deadline"})
				}}
			}
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))
			ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
			defer cancel()
			start := time.Now()
			err := tt.run(ctx, s)
			var dp *DataPathError
			if !errors.As(err, &dp) || connect.CodeOf(err) != connect.CodeDeadlineExceeded || dp.OutcomeUnknown {
				t.Fatalf("want a DataPathError with deadline_exceeded, got %v", err)
			}
			if d := time.Since(start); d > testTiming().recoveryWindow {
				t.Fatalf("ended after %v, want at once", d)
			}
			if n := cp.agent.totalRuns(); n != 0 {
				t.Fatalf("%d runs, want 0", n)
			}
		})
	}
}

// TestDeadlineStatusNearCallerDeadlineIsTheCallerDeadline checks the race
// rule: a deadline_exceeded status that arrives within the skew of the
// caller's own deadline, while the caller's context still reports no error,
// is the caller's deadline, so the caller's context error is authoritative.
// The test keeps the caller's context live until the SDK waits for it in the
// classifier, so a status that arrived after the caller's context ended (the
// SDK then returns the context error before it looks at the status) fails the
// test as well: the wait is never reached. It then ends the context and
// checks the error. The skew is far larger than the caller's deadline
// distance, so the order does not depend on the speed of the machine.
func TestDeadlineStatusNearCallerDeadlineIsTheCallerDeadline(t *testing.T) {
	t.Parallel()
	for name, tt := range deadlineOperations(t) {
		t.Run(name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			cp.agent.setFile("/f", []byte("data"))
			var statusSent atomic.Bool
			cp.relayScript = func(method string, _ int) relayAction {
				if method == tt.method {
					statusSent.Store(true)
					return relayAction{err: deadlineStatus()}
				}
				return relayAction{}
			}
			c := cp.client(t, TransportRelay)
			c.timing.callerDeadlineSkew = 30 * time.Second
			s := cp.handle(t, c)

			// The deadline is within the skew, and nothing ends the context
			// until the test expires it.
			ctx := &setupDeadlineContext{
				manualDeadlineCtx: newManualDeadlineCtx(t.Context()),
				deadline:          time.Now().Add(20 * time.Second),
				waiting:           make(chan struct{}),
			}
			defer ctx.cancel()
			ctx.armed.Store(true)
			result := make(chan error, 1)
			go func() { result <- tt.run(ctx, s) }()

			watchdog := time.NewTimer(10 * time.Second)
			defer watchdog.Stop()
			select {
			case <-ctx.waiting:
			case err := <-result:
				t.Fatalf("the operation returned before it waited for the caller's deadline: %v", err)
			case <-watchdog.C:
				t.Fatal("the SDK did not wait for the caller's deadline: the status did not arrive while the caller's context was live")
			}
			if err := ctx.Err(); err != nil {
				t.Fatalf("the caller's context ended before the wait was observed: %v", err)
			}
			if !statusSent.Load() {
				t.Fatal("the SDK waited for the caller's deadline before the server status")
			}
			ctx.expire()

			var err error
			select {
			case err = <-result:
			case <-time.After(20 * time.Second):
				t.Fatal("the operation did not return after the caller's context ended")
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("want the caller's deadline error, got %v", err)
			}
			var dp *DataPathError
			if errors.As(err, &dp) {
				t.Fatalf("the caller's deadline must not be wrapped: %v", err)
			}
			if n := cp.relayCount(tt.method); n != 1 {
				t.Fatalf("%d %s calls, want 1", n, tt.method)
			}
		})
	}
}

// retireInstalledSession retires the session that the handle uses, as an
// interrupted send of another request would.
func retireInstalledSession(s *Sandbox) func() {
	return func() {
		// Let the started event reach the exec before the retirement, as the
		// frames of a real interrupted send arrive later than the events that
		// the agent already sent.
		time.Sleep(20 * time.Millisecond)
		if sess := s.installedSession(); sess != nil {
			sess.end(&errSessionRetired{})
		}
	}
}

// retireServedExecSession retires the session that the handle uses after the
// client handled the started event of the attempt, which marks the attempt
// as served. A fixed sleep cannot prove that: a completed send does not show
// that the client received the event. started comes from tapStartedEvent.
func retireServedExecSession(t *testing.T, s *Sandbox, started <-chan struct{}) func() {
	sess := s.installedSession()
	return func() {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Error("the client did not receive the started event before the timeout")
		}
		if sess != nil {
			sess.end(&errSessionRetired{})
		}
	}
}

// TestExecQuietSessionRetirementsDoNotHitFailureCap checks that a silent exec
// outlives more session retirements than the failure cap of 5 allows when the
// agent served the continuation of every retired session: a retirement is not
// a failure, like a session end.
func TestExecQuietSessionRetirementsDoNotHitFailureCap(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	gate := make(chan struct{})
	releaseGate := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(releaseGate)
	cp.agent.run = func(_ []string, e *fakeExec) {
		<-gate
		e.write(0, []byte("line 0\n"))
		e.write(1, []byte("done\n"))
		e.finish(exitedEvent(3))
	}
	s := cp.handle(t, cp.client(t, TransportAuto))
	cp.p2pScript = func(n int) p2pAction {
		if n <= quietRotations {
			// Delay the client's handling of the started event, so that a
			// retirement that only sleeps would end the session before the
			// client received the event and count an unserved retirement as
			// a failure.
			retire := retireServedExecSession(t, s, tapStartedEvent(t, s, 60*time.Millisecond))
			return p2pAction{afterStarted: retire}
		}
		if n == quietRotations+1 {
			releaseGate()
		}
		return p2pAction{}
	}
	res, r := runExec(t, s)
	checkLines(t, res, r, 1)
	if cp.openSessionCount() != quietRotations+1 {
		t.Fatalf("%d sessions, want %d", cp.openSessionCount(), quietRotations+1)
	}
	if res.Transport != p2pTransport {
		t.Fatalf("transport %v", res.Transport)
	}
	if cp.agent.totalRuns() != 1 {
		t.Fatalf("command ran %d times", cp.agent.totalRuns())
	}
	if len(cp.authRequests()) != 0 {
		t.Fatal("a retirement moved the exec to the relay")
	}
}

// TestExecRepeatedUnservedSessionRetirementsHitFailureCap checks that a
// retirement before the agent served the continuation still counts as a
// failure: six of them in a row end the exec with a data path error.
func TestExecRepeatedUnservedSessionRetirementsHitFailureCap(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(1, 0)
	s := cp.handle(t, cp.client(t, TransportAuto))
	retire := retireInstalledSession(s)
	cp.p2pScript = func(int) p2pAction { return p2pAction{onRequest: retire} }
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
	var dp *DataPathError
	if !errors.As(err, &dp) {
		t.Fatalf("want a DataPathError, got %v", err)
	}
	var retired *errSessionRetired
	if !errors.As(err, &retired) {
		t.Fatalf("want the retirement as the cause, got %v", err)
	}
	if got := cp.openSessionCount(); got != 6 {
		t.Fatalf("%d sessions, want 6 (the sixth failure ends the exec)", got)
	}
	if got := s.Transport(); got != p2pTransport {
		t.Fatalf("transport %v, want peer-to-peer", got)
	}
}

func TestFakeGrantReplayKeepsExpiry(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	base := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	var mu sync.Mutex
	now := base
	cp.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(d)
	}
	dp := &fakeDataPath{cp: cp}
	// request builds the request of one authorization. A replay of an
	// authorization sends the identical request, including its operation ID.
	request := func(authID, opID string) *ownsandv1.AuthorizeRelayRequest {
		return &ownsandv1.AuthorizeRelayRequest{
			AuthorizationId: authID,
			OperationKind:   ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
			OperationId:     opID,
		}
	}
	// sent records every request at the call boundary.
	var sent []*ownsandv1.AuthorizeRelayRequest
	authorize := func(req *ownsandv1.AuthorizeRelayRequest) *ownsandv1.AuthorizeRelayResponse {
		t.Helper()
		sent = append(sent, proto.Clone(req).(*ownsandv1.AuthorizeRelayRequest))
		resp, err := dp.AuthorizeRelay(context.Background(), connect.NewRequest(req))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg
	}
	opA := mustID(t)
	firstReq := request("auth-a", opA)
	replayReq := request("auth-a", opA)
	first := authorize(firstReq)
	if got := first.GetExpiresIn().AsDuration(); got != cp.expiresIn {
		t.Fatalf("new grant ExpiresIn = %v, want %v", got, cp.expiresIn)
	}
	if got, want := first.GetExpireTime().AsTime(), base.Add(cp.expiresIn); !got.Equal(want) {
		t.Fatalf("new grant ExpireTime = %v, want %v", got, want)
	}
	advance(10 * time.Second)
	replay := authorize(replayReq)
	if len(sent) != 2 || !proto.Equal(sent[0], sent[1]) {
		t.Fatalf("replay request = %v, want identical to the first request %v", sent[len(sent)-1], sent[0])
	}
	if replay.GetGrantId() != first.GetGrantId() {
		t.Fatalf("replay GrantId = %q, want %q", replay.GetGrantId(), first.GetGrantId())
	}
	if !replay.GetExpireTime().AsTime().Equal(first.GetExpireTime().AsTime()) {
		t.Fatalf("replay ExpireTime = %v, want the first %v", replay.GetExpireTime().AsTime(), first.GetExpireTime().AsTime())
	}
	if got, want := replay.GetExpiresIn().AsDuration(), cp.expiresIn-10*time.Second; got != want {
		t.Fatalf("replay ExpiresIn = %v, want %v", got, want)
	}
	other := authorize(request("auth-b", mustID(t)))
	if other.GetGrantId() == first.GetGrantId() {
		t.Fatal("a new authorization must get a new grant")
	}
	if got := other.GetExpiresIn().AsDuration(); got != cp.expiresIn {
		t.Fatalf("new grant after the advance ExpiresIn = %v, want the full %v", got, cp.expiresIn)
	}
	advance(time.Hour)
	if got := authorize(replayReq).GetExpiresIn().AsDuration(); got != 0 {
		t.Fatalf("expired replay ExpiresIn = %v, want 0", got)
	}
}
