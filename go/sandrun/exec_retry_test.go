// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

var (
	retryStarted = &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Started{
		Started: &sandrunv1.DevSessionExecStarted{},
	}}
	retryKeepalive = &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Keepalive{
		Keepalive: &sandrunv1.DevSessionExecKeepalive{},
	}}
	retryExited = &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Exited{
		Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{}},
	}}
)

type execRetryCall struct {
	initial        bool
	id             string
	stdout, stderr int64
}

type execRetryStep func(context.Context, int, func(*sandrunv1.DevSessionExecEvent) error) error

type execRetryFixture struct {
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	step execRetryStep
	log  bytes.Buffer
	mu   sync.Mutex
	got  []execRetryCall
}

func (f *execRetryFixture) record(call execRetryCall) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	index := len(f.got)
	f.got = append(f.got, call)
	return index
}

func (f *execRetryFixture) ExecDevSession(ctx context.Context, req *connect.Request[sandrunv1.ExecDevSessionRequest], stream *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
	index := f.record(execRetryCall{initial: true, id: req.Msg.GetExecId()})
	return f.step(ctx, index, func(ev *sandrunv1.DevSessionExecEvent) error {
		return stream.Send(&sandrunv1.ExecDevSessionResponse{Event: ev})
	})
}

func (f *execRetryFixture) AttachDevSessionExec(ctx context.Context, req *connect.Request[sandrunv1.AttachDevSessionExecRequest], stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
	index := f.record(execRetryCall{id: req.Msg.GetExecId(), stdout: req.Msg.GetStdoutOffset(), stderr: req.Msg.GetStderrOffset()})
	return f.step(ctx, index, func(ev *sandrunv1.DevSessionExecEvent) error {
		return stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: ev})
	})
}

// newExecRetryFixture returns a client whose requests the fixture serves
// over an in-memory network. A test with real-time budgets runs in a
// synctest bubble, where the in-memory network keeps connection setup and
// scheduling out of the budgets.
func newExecRetryFixture(t *testing.T, step execRetryStep) (*Client, *execRetryFixture) {
	t.Helper()
	f := &execRetryFixture{step: step}
	_, handler := sandrunv1connect.NewDevSessionServiceHandler(f)
	logger := slog.New(slog.NewJSONHandler(&f.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c, err := New(Options{
		BaseURL: "http://sandrun.test", HTTPClient: synctestHTTPClient(t, handler),
		APIKey: sandruntest.DefaultAPIKey, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.timing = timing{backoffMin: 25 * time.Millisecond, backoffMax: 100 * time.Millisecond, retryBudget: 500 * time.Millisecond}
	return c, f
}

func (f *execRetryFixture) calls() []execRetryCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]execRetryCall(nil), f.got...)
}

func (f *execRetryFixture) delays(t *testing.T) []time.Duration {
	t.Helper()
	var delays []time.Duration
	dec := json.NewDecoder(bytes.NewReader(f.log.Bytes()))
	for dec.More() {
		var entry struct {
			Msg   string
			Delay time.Duration
		}
		if err := dec.Decode(&entry); err != nil {
			t.Fatal(err)
		}
		if entry.Msg == "sandrun exec continues" {
			delays = append(delays, entry.Delay)
		}
	}
	return delays
}

func execRetryUnavailable() error {
	return connect.NewError(connect.CodeUnavailable, errors.New("temporarily unavailable"))
}

func requireExecRetryDelay(t *testing.T, got, want time.Duration) {
	t.Helper()
	if got < want*4/5 || got > want {
		t.Fatalf("retry delay = %s, want %s with up to 20%% jitter", got, want)
	}
}

func requireExecRetryError(t *testing.T, err error, id string, stdout, stderr int64, started bool) *ExecStreamError {
	t.Helper()
	var se *ExecStreamError
	if !errors.As(err, &se) || se.ExecID != id || se.StdoutOffset != stdout || se.StderrOffset != stderr ||
		se.Started != started || se.OutcomeUnknown {
		t.Fatalf("error = %#v, want ExecStreamError with ID %q, offsets (%d, %d), Started=%t and OutcomeUnknown=false",
			err, id, stdout, stderr, started)
	}
	return se
}

func TestExecCancelAndReplay(t *testing.T) {
	t.Parallel()
	const execID = "exec"
	const output = "hello\nworld\n"
	for _, tc := range []struct {
		name   string
		first  string
		replay string
	}{
		{name: "split stdout", first: "hello\n", replay: "world\n"},
		{name: "coalesced stdout", first: output},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantOffset := int64(len(tc.first))
			attachEvents := []*sandrunv1.DevSessionExecEvent{retryStarted}
			if tc.replay != "" {
				attachEvents = append(attachEvents, execRetryStdout(wantOffset, tc.replay))
			}
			streams := [][]*sandrunv1.DevSessionExecEvent{
				{retryStarted, execRetryStdout(0, tc.first)},
				append(attachEvents, retryExited),
			}
			c, f := newExecRetryFixture(t, func(_ context.Context, index int, send func(*sandrunv1.DevSessionExecEvent) error) error {
				if index >= len(streams) {
					return connect.NewError(connect.CodeInternal, errors.New("unexpected extra exec request"))
				}
				for _, ev := range streams[index] {
					if err := send(ev); err != nil {
						return err
					}
				}
				return nil
			})

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var accepted collected
			res, err := c.Exec(ctx, ExecParams{ExecID: execID, Command: []string{"true"}, OnEvent: func(ev ExecEvent) error {
				_ = accepted.on(ev)
				if ev.Kind == ExecEventStdout {
					cancel()
				}
				return nil
			}})
			se := requireExecRetryError(t, err, execID, wantOffset, 0, true)
			if res != nil || !errors.Is(se, context.Canceled) {
				t.Fatalf("result = %+v, error = %v, want nil result and wrapped context.Canceled", res, err)
			}
			if accepted.started != 1 || accepted.stdout.String() != tc.first {
				t.Fatalf("exec starts = %d, stdout = %q, want 1 start and %q", accepted.started, accepted.stdout.String(), tc.first)
			}

			var replayed collected
			res, err = c.AttachExec(t.Context(), AttachParams{
				ExecID: se.ExecID, StdoutOffset: se.StdoutOffset, StderrOffset: se.StderrOffset, OnEvent: replayed.on,
			})
			if err != nil || res == nil || res.Kind != ExecResultExited || res.ExitCode == nil || *res.ExitCode != 0 ||
				res.StdoutOffset != int64(len(output)) || res.StderrOffset != 0 || res.Incomplete {
				t.Fatalf("attach result = %+v, error = %v, want exit code 0 and complete output at offsets (%d, 0)", res, err, len(output))
			}
			if replayed.started != 0 || replayed.stdout.String() != tc.replay || accepted.stdout.String()+replayed.stdout.String() != output {
				t.Fatalf("attach starts = %d, stdout = %q, want 0 starts and %q after %q", replayed.started, replayed.stdout.String(), tc.replay, accepted.stdout.String())
			}
			wantCalls := []execRetryCall{{initial: true, id: execID}, {id: execID, stdout: wantOffset, stderr: 0}}
			if calls := f.calls(); !slices.Equal(calls, wantCalls) {
				t.Fatalf("calls = %+v, want %+v", calls, wantCalls)
			}
		})
	}
}

func TestExecRetryBudgetWithoutProgress(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		attach      bool
		unavailable bool
	}{
		{name: "exec clean"},
		{name: "exec unavailable", unavailable: true},
		{name: "attach clean", attach: true},
		{name: "attach unavailable", attach: true, unavailable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Five backoff delays must start in one recovery window. Fake time keeps
			// the RPC round trips out of that window.
			synctest.Test(t, func(t *testing.T) {
				c, f := newExecRetryFixture(t, func(_ context.Context, index int, send func(*sandrunv1.DevSessionExecEvent) error) error {
					ev := retryStarted
					if index%2 == 1 {
						ev = retryKeepalive
					}
					if err := send(ev); err != nil {
						return err
					}
					if index > 0 && tc.unavailable {
						return execRetryUnavailable()
					}
					return nil
				})
				ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
				defer cancel()
				var events collected
				var stdout, stderr int64
				wantStarts := 1
				var err error
				if tc.attach {
					stdout, stderr, wantStarts = 11, 3, 0
					_, err = c.AttachExec(ctx, AttachParams{ExecID: "exec", StdoutOffset: stdout, StderrOffset: stderr, OnEvent: events.on})
				} else {
					_, err = c.Exec(ctx, ExecParams{ExecID: "exec", Command: []string{"true"}, OnEvent: events.on})
				}
				se := requireExecRetryError(t, err, "exec", stdout, stderr, true)
				if ctx.Err() != nil || events.started != wantStarts {
					t.Fatalf("caller = %v, starts = %d, want active caller and %d starts", ctx.Err(), events.started, wantStarts)
				}
				if tc.unavailable && (!connect.IsWireError(se.Err) || connect.CodeOf(se.Err) != connect.CodeUnavailable) {
					t.Fatalf("error = %v, want final Unavailable wire status", se.Err)
				}
				for index, call := range f.calls() {
					want := execRetryCall{initial: !tc.attach && index == 0, id: "exec", stdout: stdout, stderr: stderr}
					if call != want {
						t.Fatalf("call %d = %+v, want %+v", index, call, want)
					}
				}
				delays := f.delays(t)
				t.Logf("RPCs = %d, planned delays = %v, final code = %s", len(f.calls()), delays, connect.CodeOf(se.Err))
				if len(delays) < 5 {
					t.Fatalf("delays = %v, want backoff doubling and then repeating at the cap", delays)
				}
				for i, want := range []time.Duration{25, 50, 100, 100} {
					requireExecRetryDelay(t, delays[i], want*time.Millisecond)
				}
			})
		})
	}
}

func TestExecRetryBudgetBoundsStalledAttach(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		sendFrame bool
		cancelRPC bool
	}{
		{name: "headers"},
		{name: "frames", sendFrame: true},
		{name: "caller cancellation", cancelRPC: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Fake time lets the stalled attach reach the handler before the
			// recovery window ends, however slow the runner is.
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				stopped := make(chan struct{})
				c, f := newExecRetryFixture(t, func(rpcCtx context.Context, index int, send func(*sandrunv1.DevSessionExecEvent) error) error {
					if index == 0 {
						if err := send(retryStarted); err != nil {
							return err
						}
						if err := send(execRetryStdout(0, "abc")); err != nil {
							return err
						}
						return execRetryUnavailable()
					}
					if tc.sendFrame {
						if err := send(retryKeepalive); err != nil {
							return err
						}
					}
					if tc.cancelRPC {
						cancel()
					}
					<-rpcCtx.Done()
					close(stopped)
					return rpcCtx.Err()
				})
				c.timing.retryBudget = 180 * time.Millisecond
				start := time.Now()
				_, err := c.Exec(ctx, ExecParams{ExecID: "exec", Command: []string{"true"}})
				elapsed := time.Since(start)
				se := requireExecRetryError(t, err, "exec", 3, 0, true)
				if tc.cancelRPC {
					if !errors.Is(se.Err, context.Canceled) {
						t.Fatalf("error = %v, want caller cancellation", se.Err)
					}
				} else if ctx.Err() != nil || !connect.IsWireError(se.Err) || connect.CodeOf(se.Err) != connect.CodeUnavailable {
					t.Fatalf("caller = %v, error = %v, want active caller and original Unavailable status", ctx.Err(), se.Err)
				} else if elapsed != c.timing.retryBudget {
					t.Fatalf("Exec returned after %s, want the %s retry budget", elapsed, c.timing.retryBudget)
				}
				select {
				case <-stopped:
				case <-time.After(time.Second):
					t.Fatal("server did not observe cancellation of the stalled attach")
				}
				calls := f.calls()
				if len(calls) != 2 || calls[0] != (execRetryCall{initial: true, id: "exec"}) ||
					calls[1] != (execRetryCall{id: "exec", stdout: 3}) {
					t.Fatalf("calls = %+v, want one exec and one attach at acknowledged offsets", calls)
				}
				t.Logf("stalled attach stopped in %s with error %v", elapsed, se.Err)
			})
		})
	}
}

func TestExecRetryBudgetAtDispatch(t *testing.T) {
	t.Parallel()
	const (
		budget      = time.Second
		execID      = "exec"
		stdout      = 11
		stderr      = 3
		wireMessage = "the first attach was unavailable"
	)
	rejected := errors.New("sink rejected output")
	for _, tc := range []struct {
		name         string
		event        *sandrunv1.DevSessionExecEvent
		admit        bool
		cancelCaller bool
		callbackErr  error
	}{
		{name: "late exit", event: retryExited},
		{name: "late start", event: retryStarted},
		{name: "late output", event: execRetryStdout(stdout, "abc")},
		{name: "caller canceled after recovery expired", event: retryExited, cancelCaller: true},
		{name: "admitted output accepted after deadline", event: execRetryStdout(stdout, "abc"), admit: true},
		{name: "admitted output rejected after deadline", event: execRetryStdout(stdout, "abc"), admit: true, callbackErr: rejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var attachCtx context.Context
				frames := []proto.Message{
					&sandrunv1.AttachDevSessionExecResponse{Event: retryKeepalive},
					&sandrunv1.AttachDevSessionExecResponse{Event: tc.event},
				}
				beforePayload := func() {
					<-attachCtx.Done()
					if tc.cancelCaller {
						cancel()
					}
				}
				if tc.admit {
					frames = append(frames, &sandrunv1.AttachDevSessionExecResponse{Event: retryExited})
					beforePayload = nil
				}
				body := &countedExecRetryBody{connectTestBody: newConnectTestBody(t, beforePayload, frames...)}
				_, handler := sandrunv1connect.NewDevSessionServiceHandler(&execRetryFixture{
					step: func(context.Context, int, func(*sandrunv1.DevSessionExecEvent) error) error {
						return connect.NewError(connect.CodeUnavailable, errors.New(wireMessage))
					},
				})
				requests := 0
				client, err := New(Options{
					BaseURL: "http://127.0.0.1:18400",
					APIKey:  sandruntest.DefaultAPIKey,
					HTTPClient: &http.Client{Transport: connectTestTransport(func(req *http.Request) (*http.Response, error) {
						defer req.Body.Close()
						requests++
						if req.URL.Path != sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure {
							t.Errorf("RPC path = %q, want AttachDevSessionExec", req.URL.Path)
						}
						switch requests {
						case 1:
							recorder := httptest.NewRecorder()
							handler.ServeHTTP(recorder, req)
							return recorder.Result(), nil
						case 2:
							attachCtx = req.Context()
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     http.Header{"Content-Type": {"application/connect+proto"}},
								Body:       body,
							}, nil
						default:
							t.Error("unexpected extra attach")
							return nil, errors.New("unexpected extra attach")
						}
					})},
				})
				if err != nil {
					t.Fatal(err)
				}
				client.timing.retryBudget = budget
				var events []ExecEvent
				result, err := client.AttachExec(ctx, AttachParams{
					ExecID: execID, StdoutOffset: stdout, StderrOffset: stderr,
					OnEvent: func(ev ExecEvent) error {
						events = append(events, ev)
						if tc.admit {
							time.Sleep(budget)
						}
						return tc.callbackErr
					},
				})
				if requests != 2 || body.closes != 1 {
					t.Errorf("RPCs = %d, body closes = %d, want 2 RPCs and 1 close", requests, body.closes)
				}
				if !tc.admit {
					if len(events) != 0 || body.payload.Len() != 0 {
						t.Errorf("callbacks = %d, unread payload = %d, want no callbacks and a complete read", len(events), body.payload.Len())
					}
				} else if len(events) != 1 || events[0].Kind != ExecEventStdout || events[0].Offset != stdout || string(events[0].Data) != "abc" {
					t.Errorf("events = %+v, want stdout at offset %d", events, stdout)
				}
				if tc.admit && tc.callbackErr == nil {
					if err != nil || result == nil || result.Kind != ExecResultExited || result.StdoutOffset != stdout+3 || result.StderrOffset != stderr {
						t.Fatalf("result = %+v, error = %v, want exit with acknowledged output", result, err)
					}
					return
				}
				if result != nil {
					t.Fatalf("result = %+v, want nil", result)
				}
				se := requireExecRetryError(t, err, execID, stdout, stderr, false)
				switch {
				case tc.cancelCaller:
					if se.Err != context.Canceled {
						t.Fatalf("error = %v, want caller cancellation", se.Err)
					}
				case tc.callbackErr != nil:
					if se.Err != tc.callbackErr {
						t.Fatalf("error = %v, want %v", se.Err, tc.callbackErr)
					}
				default:
					var wireErr *connect.Error
					if ctx.Err() != nil || !errors.As(se.Err, &wireErr) || !connect.IsWireError(wireErr) ||
						wireErr.Code() != connect.CodeUnavailable || wireErr.Message() != wireMessage {
						t.Fatalf("caller = %v, error = %v, want active caller and original Unavailable status", ctx.Err(), se.Err)
					}
				}
			})
		})
	}
}

// TestExecRetryLateAttachStatus covers an attach whose end-of-stream status
// completes at or after the recovery deadline. The late status must not
// replace the last timely retryable error. A timely status keeps its
// existing handling.
func TestExecRetryLateAttachStatus(t *testing.T) {
	t.Parallel()
	const (
		budget      = time.Second
		execID      = "exec"
		stdout      = 11
		stderr      = 3
		wireMessage = "the first attach was unavailable"
	)
	for _, tc := range []struct {
		name        string
		code        string
		late        bool
		wantCode    connect.Code
		wantMessage string
		wantUnknown bool
	}{
		{name: "late NotFound", code: "not_found", late: true, wantCode: connect.CodeUnavailable, wantMessage: wireMessage},
		{name: "late Unavailable", code: "unavailable", late: true, wantCode: connect.CodeUnavailable, wantMessage: wireMessage},
		{name: "timely NotFound", code: "not_found", wantCode: connect.CodeNotFound, wantMessage: "late status", wantUnknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// The end-of-stream frame carries the status. Its payload read
				// finishes after the deadline in the late cases, without the
				// recovery timer canceling the request first.
				status := []byte(`{"error":{"code":"` + tc.code + `","message":"late status"}}`)
				prefix := binary.BigEndian.AppendUint32([]byte{2}, uint32(len(status)))
				body := &countedExecRetryBody{connectTestBody: &connectTestBody{
					prefix: bytes.NewReader(prefix), payload: bytes.NewReader(status),
				}}
				var failedAt time.Time
				if tc.late {
					body.beforePayload = func() { time.Sleep(time.Until(failedAt.Add(budget))) }
				}
				_, handler := sandrunv1connect.NewDevSessionServiceHandler(&execRetryFixture{
					step: func(context.Context, int, func(*sandrunv1.DevSessionExecEvent) error) error {
						return connect.NewError(connect.CodeUnavailable, errors.New(wireMessage))
					},
				})
				requests := 0
				client, err := New(Options{
					BaseURL: "http://127.0.0.1:18400",
					APIKey:  sandruntest.DefaultAPIKey,
					HTTPClient: &http.Client{Transport: connectTestTransport(func(req *http.Request) (*http.Response, error) {
						defer req.Body.Close()
						requests++
						if requests == 1 {
							// The fake clock does not advance before the client
							// starts the recovery window, so this is its start.
							failedAt = time.Now()
							recorder := httptest.NewRecorder()
							handler.ServeHTTP(recorder, req)
							return recorder.Result(), nil
						}
						if requests > 2 {
							t.Error("unexpected extra attach")
							return nil, errors.New("unexpected extra attach")
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": {"application/connect+proto"}},
							Body:       body,
						}, nil
					})},
				})
				if err != nil {
					t.Fatal(err)
				}
				client.timing.retryBudget = budget
				result, err := client.AttachExec(t.Context(), AttachParams{ExecID: execID, StdoutOffset: stdout, StderrOffset: stderr})
				if result != nil {
					t.Fatalf("result = %+v, want nil", result)
				}
				var se *ExecStreamError
				if !errors.As(err, &se) || se.ExecID != execID || se.StdoutOffset != stdout || se.StderrOffset != stderr ||
					se.Started || se.OutcomeUnknown != tc.wantUnknown {
					t.Fatalf("error = %#v, want offsets (%d, %d), Started=false and OutcomeUnknown=%t", err, stdout, stderr, tc.wantUnknown)
				}
				var wireErr *connect.Error
				if !errors.As(se.Err, &wireErr) || wireErr.Code() != tc.wantCode || wireErr.Message() != tc.wantMessage {
					t.Fatalf("cause = %v, want %v %q", se.Err, tc.wantCode, tc.wantMessage)
				}
				if requests != 2 {
					t.Fatalf("RPCs = %d, want 2", requests)
				}
			})
		})
	}
}

type countedExecRetryBody struct {
	*connectTestBody
	closes int
}

func (body *countedExecRetryBody) Close() error {
	body.closes++
	return body.connectTestBody.Close()
}

func TestExecRetryBudgetBoundsBackoff(t *testing.T) {
	t.Parallel()
	// Fake time makes the elapsed time of Exec exactly the recovery window that
	// bounds the longer backoff.
	synctest.Test(t, func(t *testing.T) {
		c, f := newExecRetryFixture(t, func(context.Context, int, func(*sandrunv1.DevSessionExecEvent) error) error {
			return execRetryUnavailable()
		})
		c.timing.backoffMin = 5 * time.Second
		c.timing.backoffMax = c.timing.backoffMin
		c.timing.retryBudget = 80 * time.Millisecond
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		start := time.Now()
		_, err := c.Exec(ctx, ExecParams{ExecID: "exec", Command: []string{"true"}})
		elapsed := time.Since(start)
		se := requireExecRetryError(t, err, "exec", 0, 0, false)
		if ctx.Err() != nil || connect.CodeOf(se.Err) != connect.CodeUnavailable {
			t.Fatalf("caller = %v, error = %v, want active caller and Unavailable status", ctx.Err(), se.Err)
		}
		if elapsed != c.timing.retryBudget {
			t.Fatalf("Exec returned after %s, want the %s retry budget", elapsed, c.timing.retryBudget)
		}
		if calls := f.calls(); len(calls) != 1 || !calls[0].initial {
			t.Fatalf("calls = %+v, want only the initial exec", calls)
		}
		t.Logf("no attach after %s with a nominal %s minimum backoff", elapsed, c.timing.backoffMin)
	})
}

func execRetryStdout(offset int64, data string) *sandrunv1.DevSessionExecEvent {
	return &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stdout{
		Stdout: &sandrunv1.DevSessionExecOutput{Offset: offset, Data: []byte(data)},
	}}
}

func TestExecRetryProgressResetsBackoff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		firstStart  bool
		event       *sandrunv1.DevSessionExecEvent
		wantOffset  int64
		wantBackoff time.Duration
	}{
		{name: "first start", firstStart: true, event: retryStarted, wantOffset: 3, wantBackoff: 25 * time.Millisecond},
		{name: "new output", event: execRetryStdout(1, "bcde"), wantOffset: 5, wantBackoff: 25 * time.Millisecond},
		{name: "truncation", event: &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_OutputTruncated{
			OutputTruncated: &sandrunv1.DevSessionExecOutputTruncated{StdoutOffset: 8},
		}}, wantOffset: 8, wantBackoff: 25 * time.Millisecond},
		{name: "replayed output", event: execRetryStdout(1, "bc"), wantOffset: 3, wantBackoff: 100 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Three attaches and their backoff must end in one recovery window. Fake
			// time keeps the RPC round trips out of that window.
			synctest.Test(t, func(t *testing.T) {
				c, f := newExecRetryFixture(t, func(_ context.Context, index int, send func(*sandrunv1.DevSessionExecEvent) error) error {
					switch index {
					case 0:
						if !tc.firstStart {
							if err := send(retryStarted); err != nil {
								return err
							}
						}
						if err := send(execRetryStdout(0, "abc")); err != nil {
							return err
						}
					case 2:
						if err := send(tc.event); err != nil {
							return err
						}
					case 3:
						return send(retryExited)
					}
					return execRetryUnavailable()
				})
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				var events collected
				res, err := c.Exec(ctx, ExecParams{ExecID: "exec", Command: []string{"true"}, OnEvent: events.on})
				if err != nil || res.Kind != ExecResultExited || res.ExitCode == nil || *res.ExitCode != 0 ||
					res.StdoutOffset != tc.wantOffset || events.started != 1 {
					t.Fatalf("result = %+v, error = %v, starts = %d", res, err, events.started)
				}
				want := []execRetryCall{
					{initial: true, id: "exec"}, {id: "exec", stdout: 3}, {id: "exec", stdout: 3},
					{id: "exec", stdout: tc.wantOffset},
				}
				calls := f.calls()
				if len(calls) != len(want) {
					t.Fatalf("calls = %+v, want %+v", calls, want)
				}
				for i, call := range calls {
					if call != want[i] {
						t.Fatalf("call %d = %+v, want %+v", i, call, want[i])
					}
				}
				delays := f.delays(t)
				t.Logf("planned delays = %v, final stdout offset = %d", delays, res.StdoutOffset)
				if len(delays) != 3 {
					t.Fatalf("delays = %v, want three", delays)
				}
				requireExecRetryDelay(t, delays[0], 25*time.Millisecond)
				requireExecRetryDelay(t, delays[1], 50*time.Millisecond)
				requireExecRetryDelay(t, delays[2], tc.wantBackoff)
			})
		})
	}
}

func TestExecRetryHealthyIdleRotation(t *testing.T) {
	t.Parallel()
	budget := 160 * time.Millisecond
	for _, tc := range []struct {
		name          string
		lateKeepalive bool
		wantDelays    []time.Duration
	}{
		{name: "idle after keepalive", wantDelays: []time.Duration{25 * time.Millisecond}},
		{name: "late first keepalive", lateKeepalive: true, wantDelays: []time.Duration{25 * time.Millisecond, 50 * time.Millisecond}},
	} {
		// The late keepalive starts a recovery window of one budget, and the
		// next two attaches and their 75ms of backoff must end in it. Fake
		// time keeps the RPC round trips out of that window.
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f := newExecRetryFixture(t, func(ctx context.Context, index int, send func(*sandrunv1.DevSessionExecEvent) error) error {
					switch index {
					case 0:
						return send(retryStarted)
					case 1:
						if !tc.lateKeepalive {
							if err := send(retryKeepalive); err != nil {
								return err
							}
						}
						if err := sleep(ctx, budget+100*time.Millisecond); err != nil {
							return err
						}
						return send(retryKeepalive)
					case 2:
						return execRetryUnavailable()
					default:
						return send(retryExited)
					}
				})
				c.timing.retryBudget = budget
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				res, err := c.Exec(ctx, ExecParams{ExecID: "exec", Command: []string{"true"}})
				if err != nil || res.Kind != ExecResultExited {
					t.Fatalf("result = %+v, error = %v", res, err)
				}
				delays := f.delays(t)
				t.Logf("planned delays = %v", delays)
				if len(delays) != len(tc.wantDelays) {
					t.Fatalf("delays = %v, want %v before jitter", delays, tc.wantDelays)
				}
				for i, want := range tc.wantDelays {
					requireExecRetryDelay(t, delays[i], want)
				}
			})
		})
	}
}

func TestExecRetryProgressLeavesStreamOpen(t *testing.T) {
	t.Parallel()
	// The attach must deliver its start before the recovery window that the
	// first failure opened ends. Fake time keeps the RPC round trips out of
	// that window.
	synctest.Test(t, func(t *testing.T) {
		budget := 160 * time.Millisecond
		c, f := newExecRetryFixture(t, func(ctx context.Context, index int, send func(*sandrunv1.DevSessionExecEvent) error) error {
			if index == 0 {
				return execRetryUnavailable()
			}
			if index > 1 {
				return connect.NewError(connect.CodeInternal, errors.New("unexpected extra attach"))
			}
			if err := send(retryStarted); err != nil {
				return err
			}
			if err := sleep(ctx, budget+100*time.Millisecond); err != nil {
				return err
			}
			return send(retryExited)
		})
		c.timing.retryBudget = budget
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		res, err := c.Exec(ctx, ExecParams{ExecID: "exec", Command: []string{"true"}})
		if err != nil || res.Kind != ExecResultExited || len(f.calls()) != 2 {
			t.Fatalf("result = %+v, error = %v, calls = %+v", res, err, f.calls())
		}
	})
}

func TestExecInitialErrorAfterKeepalive(t *testing.T) {
	t.Parallel()
	for _, keepalive := range []bool{false, true} {
		name := "before any frame"
		if keepalive {
			name = "after keepalive"
		}
		t.Run(name, func(t *testing.T) {
			c, f := newExecRetryFixture(t, func(_ context.Context, _ int, send func(*sandrunv1.DevSessionExecEvent) error) error {
				if keepalive {
					if err := send(retryKeepalive); err != nil {
						return err
					}
				}
				return connect.NewError(connect.CodePermissionDenied, errors.New("exec denied"))
			})
			_, err := c.Exec(t.Context(), ExecParams{ExecID: "exec", Command: []string{"true"}})
			var se *ExecStreamError
			if connect.CodeOf(err) != connect.CodePermissionDenied || errors.As(err, &se) != keepalive {
				t.Fatalf("error = %v, want PermissionDenied with ExecStreamError=%t", err, keepalive)
			}
			if calls := f.calls(); len(calls) != 1 || !calls[0].initial {
				t.Fatalf("calls = %+v, want only the initial exec", calls)
			}
		})
	}
}

// execStatusBody serves one complete response and runs onClose when the client
// closes it, which happens after the client has decoded the final status.
type execStatusBody struct {
	*bytes.Reader
	onClose func()
	closed  bool
}

func (b *execStatusBody) Close() error {
	b.closed = true
	if b.onClose != nil {
		b.onClose()
	}
	return nil
}

func TestExecInitialStatusKeepsCallerCancellation(t *testing.T) {
	t.Parallel()
	const execID = "exec"
	status := []byte(`{"error":{"code":"failed_precondition","message":"dev session is stopped"}}`)
	for _, tc := range []struct {
		name   string
		cancel bool
	}{
		{name: "status after caller cancellation", cancel: true},
		{name: "timely status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// The body holds an end-of-stream frame that carries a terminal wire
			// status. The caller cancels when the client closes the stream, so the
			// context has ended by the time the exec loop examines the decoded
			// status, and no event arrived before.
			header := append([]byte{2}, binary.BigEndian.AppendUint32(nil, uint32(len(status)))...)
			body := &execStatusBody{Reader: bytes.NewReader(append(header, status...))}
			if tc.cancel {
				body.onClose = cancel
			}
			requests := 0
			c, err := New(Options{
				BaseURL: "http://127.0.0.1:18400",
				APIKey:  "test-token",
				HTTPClient: &http.Client{Transport: connectTestTransport(func(req *http.Request) (*http.Response, error) {
					requests++
					_ = req.Body.Close()
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/connect+proto"}},
						Body:       body,
					}, nil
				})},
			})
			if err != nil {
				t.Fatal(err)
			}
			res, err := c.Exec(ctx, ExecParams{ExecID: execID, Command: []string{"true"}})
			if res != nil {
				t.Fatalf("result = %+v, want nil", res)
			}
			if requests != 1 || !body.closed {
				t.Errorf("RPCs = %d, body closed = %t, want 1, true", requests, body.closed)
			}
			if !tc.cancel {
				var se *ExecStreamError
				if errors.As(err, &se) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
					t.Fatalf("error = %#v, want the bare failed_precondition status", err)
				}
				return
			}
			se := requireExecRetryError(t, err, execID, 0, 0, false)
			if !errors.Is(se, context.Canceled) {
				t.Fatalf("error = %v, want wrapped context.Canceled", err)
			}
		})
	}
}
