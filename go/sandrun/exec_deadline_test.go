// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// absoluteDeadlineContext reports an absolute deadline but, like a context
// whose timer has not fired yet, keeps Err nil and Done open until its parent
// ends.
type absoluteDeadlineContext struct {
	context.Context
	deadline time.Time
}

func (c absoluteDeadlineContext) Deadline() (time.Time, bool) { return c.deadline, true }

func TestContextEnded(t *testing.T) {
	t.Parallel()

	now := time.Now()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want error
	}{
		{name: "no deadline", ctx: t.Context()},
		{name: "future deadline", ctx: absoluteDeadlineContext{Context: t.Context(), deadline: now.Add(time.Hour)}},
		{name: "passed deadline with open context", ctx: absoluteDeadlineContext{Context: t.Context(), deadline: now.Add(-time.Second)}, want: context.DeadlineExceeded},
		{name: "canceled", ctx: canceled, want: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := contextEnded(tc.ctx); err != tc.want {
				t.Errorf("contextEnded = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestExecDiscardsEventAtDeadline checks that Exec and AttachExec discard an
// event that arrives at or after the caller's absolute deadline, even when the
// context has not reported the expiry yet. A timely event keeps its semantics.
func TestExecDiscardsEventAtDeadline(t *testing.T) {
	t.Parallel()
	const execID = "exec"
	stdout := func(offset int64) *sandrunv1.DevSessionExecEvent {
		return &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stdout{
			Stdout: &sandrunv1.DevSessionExecOutput{Offset: offset, Data: []byte("a")},
		}}
	}
	stderr := func(offset int64) *sandrunv1.DevSessionExecEvent {
		return &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stderr{
			Stderr: &sandrunv1.DevSessionExecOutput{Offset: offset, Data: []byte("bc")},
		}}
	}
	for _, method := range []struct {
		name, path     string
		stdout, stderr int64
	}{
		{name: "Exec", path: sandrunv1connect.DevSessionServiceExecDevSessionProcedure},
		{name: "AttachExec", path: sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure, stdout: 5, stderr: 9},
	} {
		initial := method.name == "Exec"
		for _, tc := range []struct {
			name   string
			late   func(stdout, stderr int64) *sandrunv1.DevSessionExecEvent
			atTime time.Duration // arrival relative to the deadline
		}{
			{name: "terminal at deadline", late: func(int64, int64) *sandrunv1.DevSessionExecEvent { return retryExited }},
			{name: "terminal after deadline", late: func(int64, int64) *sandrunv1.DevSessionExecEvent { return retryExited }, atTime: time.Millisecond},
			{name: "stdout at deadline", late: func(o, _ int64) *sandrunv1.DevSessionExecEvent { return stdout(o) }},
			{name: "stderr at deadline", late: func(_, o int64) *sandrunv1.DevSessionExecEvent { return stderr(o) }},
			{name: "terminal before deadline", late: func(int64, int64) *sandrunv1.DevSessionExecEvent { return retryExited }, atTime: -time.Millisecond},
		} {
			t.Run(method.name+"/"+tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					const deadline = time.Second
					start := time.Now()
					ctx := absoluteDeadlineContext{Context: t.Context(), deadline: start.Add(deadline)}

					nextStdout, nextStderr := method.stdout+1, method.stderr+2
					events := []*sandrunv1.DevSessionExecEvent{retryStarted, stdout(method.stdout), stderr(method.stderr)}
					wantKinds := []ExecEventKind{ExecEventStdout, ExecEventStderr}
					if initial {
						wantKinds = append([]ExecEventKind{ExecEventStarted}, wantKinds...)
					}
					events = append(events, tc.late(nextStdout, nextStderr))
					var messages []proto.Message
					for _, event := range events {
						if initial {
							messages = append(messages, &sandrunv1.ExecDevSessionResponse{Event: event})
						} else {
							messages = append(messages, &sandrunv1.AttachDevSessionExecResponse{Event: event})
						}
					}
					// The last payload arrives at the requested time while ctx.Err() is nil.
					body := newConnectTestBody(t, func() { time.Sleep(time.Until(start.Add(deadline + tc.atTime))) }, messages...)
					requests := 0
					client, err := New(Options{
						BaseURL: "http://127.0.0.1:18400",
						APIKey:  "test-token",
						HTTPClient: &http.Client{Transport: connectTestTransport(func(req *http.Request) (*http.Response, error) {
							requests++
							_ = req.Body.Close()
							if req.URL.Path != method.path {
								t.Errorf("RPC path = %q, want %q", req.URL.Path, method.path)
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

					var kinds []ExecEventKind
					onEvent := func(ev ExecEvent) error {
						kinds = append(kinds, ev.Kind)
						return nil
					}
					var result *ExecResult
					if initial {
						result, err = client.Exec(ctx, ExecParams{ExecID: execID, Command: []string{"fixture"}, OnEvent: onEvent})
					} else {
						result, err = client.AttachExec(ctx, AttachParams{ExecID: execID, StdoutOffset: method.stdout, StderrOffset: method.stderr, OnEvent: onEvent})
					}
					if requests != 1 || !body.closed || body.payload.Len() != 0 {
						t.Errorf("RPCs = %d, body closed = %t, unread payload = %d, want 1, true, 0", requests, body.closed, body.payload.Len())
					}

					if tc.atTime < 0 {
						if err != nil || result == nil || result.Kind != ExecResultExited ||
							result.StdoutOffset != nextStdout || result.StderrOffset != nextStderr || !slices.Equal(kinds, wantKinds) {
							t.Fatalf("timely result = %+v, error = %v, events = %v, want an exited result at offsets (%d, %d) and events %v",
								result, err, kinds, nextStdout, nextStderr, wantKinds)
						}
						return
					}
					if result != nil {
						t.Fatalf("result = %+v, want nil", result)
					}
					if !slices.Equal(kinds, wantKinds) {
						t.Errorf("events = %v, want %v (the late event must not reach the callback)", kinds, wantKinds)
					}
					streamErr := requireExecRetryError(t, err, execID, nextStdout, nextStderr, true)
					if !errors.Is(streamErr, context.DeadlineExceeded) {
						t.Fatalf("error = %v, want it to wrap context.DeadlineExceeded", streamErr)
					}
				})
			})
		}
	}
}

// TestExecInferredGapDeadline checks that Exec and AttachExec close the stream
// before they deliver the chunk that revealed an inferred gap when the caller's
// absolute deadline passes during the gap callback, even when the context has
// not reported the expiry yet. The gap stays accepted and the chunk stays
// available for replay. A gap callback that returns in time keeps the order of
// the gap and the chunk.
func TestExecInferredGapDeadline(t *testing.T) {
	t.Parallel()
	const execID = "exec"
	output := func(kind ExecEventKind, offset int64, data string) *sandrunv1.DevSessionExecEvent {
		chunk := &sandrunv1.DevSessionExecOutput{Offset: offset, Data: []byte(data)}
		if kind == ExecEventStdout {
			return &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stdout{Stdout: chunk}}
		}
		return &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stderr{Stderr: chunk}}
	}
	for _, kind := range []ExecEventKind{ExecEventStdout, ExecEventStderr} {
		// Both streams start at (1, 2). The chunk starts at offset 8 on the stream under test.
		wantStdout, wantStderr := int64(1), int64(2)
		if kind == ExecEventStdout {
			wantStdout = 8
		} else {
			wantStderr = 8
		}
		chunk := ExecEvent{Kind: kind, ExecID: execID, Offset: 8, Data: []byte("end")}
		for _, method := range []struct {
			name string
			path string
		}{
			{name: "Exec", path: sandrunv1connect.DevSessionServiceExecDevSessionProcedure},
			{name: "AttachExec", path: sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure},
		} {
			initial := method.name == "Exec"
			for _, tc := range []struct {
				name        string
				gapDuration time.Duration
				late        bool
			}{
				{name: "deadline passes during gap callback", gapDuration: 2 * time.Second, late: true},
				{name: "gap callback returns in time", gapDuration: 500 * time.Millisecond},
			} {
				t.Run(kind.String()+"/"+method.name+"/"+tc.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						const deadline = time.Second
						ctx := absoluteDeadlineContext{Context: t.Context(), deadline: time.Now().Add(deadline)}

						events := []*sandrunv1.DevSessionExecEvent{retryStarted}
						if initial {
							events = append(events, output(ExecEventStdout, 0, "a"), output(ExecEventStderr, 0, "bc"))
						}
						events = append(events, output(kind, 8, "end"), retryExited)
						newMessages := func(events []*sandrunv1.DevSessionExecEvent) []proto.Message {
							var messages []proto.Message
							for _, event := range events {
								if initial {
									messages = append(messages, &sandrunv1.ExecDevSessionResponse{Event: event})
								} else {
									messages = append(messages, &sandrunv1.AttachDevSessionExecResponse{Event: event})
								}
							}
							return messages
						}
						// The second request is the replay: an attach that resumes at the reported offsets.
						bodies := []*connectTestBody{
							newConnectTestBody(t, nil, newMessages(events)...),
							newConnectTestBody(t, nil, []proto.Message{
								&sandrunv1.AttachDevSessionExecResponse{Event: retryStarted},
								&sandrunv1.AttachDevSessionExecResponse{Event: output(kind, 8, "end")},
								&sandrunv1.AttachDevSessionExecResponse{Event: retryExited},
							}...),
						}
						var paths []string
						client, err := New(Options{
							BaseURL: "http://127.0.0.1:18400",
							APIKey:  "test-token",
							HTTPClient: &http.Client{Transport: connectTestTransport(func(req *http.Request) (*http.Response, error) {
								_ = req.Body.Close()
								paths = append(paths, req.URL.Path)
								if len(paths) > len(bodies) {
									t.Errorf("unexpected RPC %d to %q", len(paths), req.URL.Path)
									return nil, errors.New("unexpected RPC")
								}
								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     http.Header{"Content-Type": {"application/connect+proto"}},
									Body:       bodies[len(paths)-1],
								}, nil
							})},
						})
						if err != nil {
							t.Fatal(err)
						}

						var got []ExecEvent
						onEvent := func(ev ExecEvent) error {
							got = append(got, ev)
							if ev.Kind == ExecEventOutputTruncated {
								time.Sleep(tc.gapDuration)
							}
							return nil
						}
						var result *ExecResult
						if initial {
							result, err = client.Exec(ctx, ExecParams{ExecID: execID, Command: []string{"fixture"}, OnEvent: onEvent})
						} else {
							result, err = client.AttachExec(ctx, AttachParams{ExecID: execID, StdoutOffset: 1, StderrOffset: 2, OnEvent: onEvent})
						}

						var chunkEvents []ExecEvent
						for _, ev := range got {
							if ev.Kind == kind && ev.Offset == 8 {
								chunkEvents = append(chunkEvents, ev)
							}
						}
						gapAt := slices.IndexFunc(got, func(ev ExecEvent) bool { return ev.Kind == ExecEventOutputTruncated })
						if gapAt < 0 {
							t.Fatalf("events = %+v, want an inferred gap notice", got)
						}
						if !tc.late {
							endOffset := map[ExecEventKind][2]int64{
								ExecEventStdout: {11, 2},
								ExecEventStderr: {1, 11},
							}[kind]
							if err != nil || result == nil || result.Kind != ExecResultExited || !result.Incomplete ||
								result.StdoutOffset != endOffset[0] || result.StderrOffset != endOffset[1] {
								t.Fatalf("timely result = %+v, error = %v, want an incomplete exited result at offsets %v", result, err, endOffset)
							}
							if !reflect.DeepEqual(chunkEvents, []ExecEvent{chunk}) || got[len(got)-1].Kind != kind {
								t.Fatalf("events = %+v, want the gap notice followed by %+v", got, chunk)
							}
							if len(paths) != 1 {
								t.Errorf("RPCs = %d, want 1", len(paths))
							}
							return
						}

						if result != nil {
							t.Fatalf("result = %+v, want nil", result)
						}
						if len(chunkEvents) != 0 {
							t.Fatalf("events = %+v, want no chunk callback after the deadline", got)
						}
						if got[len(got)-1].Kind != ExecEventOutputTruncated {
							t.Fatalf("events = %+v, want the gap notice as the last event (the chunk must not reach the callback)", got)
						}
						streamErr := requireExecRetryError(t, err, execID, wantStdout, wantStderr, true)
						if !errors.Is(streamErr, context.DeadlineExceeded) {
							t.Fatalf("error = %v, want it to wrap context.DeadlineExceeded", streamErr)
						}
						if len(paths) != 1 {
							t.Errorf("RPCs = %d, want 1 (the SDK does not retry)", len(paths))
						}

						// The chunk stays available for replay from the reported offsets.
						got = nil
						result, err = client.AttachExec(t.Context(), AttachParams{
							ExecID: streamErr.ExecID, StdoutOffset: streamErr.StdoutOffset, StderrOffset: streamErr.StderrOffset,
							OnEvent: func(ev ExecEvent) error { got = append(got, ev); return nil },
						})
						if err != nil || result == nil || result.Kind != ExecResultExited || result.Incomplete ||
							!reflect.DeepEqual(got, []ExecEvent{chunk}) {
							t.Fatalf("replay result = %+v, error = %v, events = %+v, want one replay of %+v", result, err, got, chunk)
						}
					})
				})
			}
		}
	}
}

// TestExecBackoffEndsAtCallerDeadline checks that Exec sends no continuation
// request when the caller's absolute deadline passes during the retry backoff,
// even when the context has not reported the expiry yet. The error carries the
// exec ID and the last acknowledged offsets. A caller whose deadline has not
// passed continues from those offsets.
func TestExecBackoffEndsAtCallerDeadline(t *testing.T) {
	t.Parallel()
	const execID = "exec"
	for _, tc := range []struct {
		name     string
		deadline time.Duration
		late     bool
	}{
		{name: "deadline passes during backoff", deadline: 5 * time.Millisecond, late: true},
		{name: "deadline after backoff", deadline: time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f := newExecRetryFixture(t, func(_ context.Context, index int, send func(*sandrunv1.DevSessionExecEvent) error) error {
					if index > 0 {
						return send(retryExited)
					}
					for _, ev := range []*sandrunv1.DevSessionExecEvent{retryStarted, execRetryStdout(0, "abc")} {
						if err := send(ev); err != nil {
							return err
						}
					}
					return execRetryUnavailable()
				})
				start := time.Now()
				ctx := absoluteDeadlineContext{Context: t.Context(), deadline: start.Add(tc.deadline)}
				res, err := c.Exec(ctx, ExecParams{ExecID: execID, Command: []string{"true"}})
				calls := f.calls()
				if !tc.late {
					want := []execRetryCall{{initial: true, id: execID}, {id: execID, stdout: 3}}
					if err != nil || res == nil || res.Kind != ExecResultExited || res.StdoutOffset != 3 || !slices.Equal(calls, want) {
						t.Fatalf("result = %+v, error = %v, calls = %+v, want an exited result after the attach %+v", res, err, calls, want)
					}
					return
				}
				if res != nil {
					t.Fatalf("result = %+v, want nil", res)
				}
				if want := []execRetryCall{{initial: true, id: execID}}; !slices.Equal(calls, want) {
					t.Fatalf("calls = %+v, want only the initial exec %+v", calls, want)
				}
				se := requireExecRetryError(t, err, execID, 3, 0, true)
				if !errors.Is(se, context.DeadlineExceeded) {
					t.Fatalf("error = %v, want it to wrap context.DeadlineExceeded", se)
				}
				if elapsed := time.Since(start); elapsed != tc.deadline {
					t.Errorf("Exec returned after %s, want the %s caller deadline", elapsed, tc.deadline)
				}
			})
		})
	}
}

// TestExecInitialStatusAtCallerDeadline checks that a terminal status that
// ends the initial response at or after the caller's absolute deadline returns
// the caller's deadline error with the exec ID and offsets, even when the
// context has not reported the expiry yet. A timely status stays unchanged.
func TestExecInitialStatusAtCallerDeadline(t *testing.T) {
	t.Parallel()
	const (
		execID      = "exec"
		statusAfter = 10 * time.Millisecond
	)
	for _, tc := range []struct {
		name     string
		deadline time.Duration
		timely   bool
	}{
		{name: "status before deadline", deadline: statusAfter + time.Millisecond, timely: true},
		{name: "status at deadline", deadline: statusAfter},
		{name: "status after deadline", deadline: statusAfter - time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f := newExecRetryFixture(t, func(context.Context, int, func(*sandrunv1.DevSessionExecEvent) error) error {
					time.Sleep(statusAfter)
					return connect.NewError(connect.CodeFailedPrecondition, errors.New("dev session is stopped"))
				})
				ctx := absoluteDeadlineContext{Context: t.Context(), deadline: time.Now().Add(tc.deadline)}
				res, err := c.Exec(ctx, ExecParams{ExecID: execID, Command: []string{"true"}})
				if res != nil {
					t.Fatalf("result = %+v, want nil", res)
				}
				if calls := f.calls(); len(calls) != 1 || !calls[0].initial {
					t.Fatalf("calls = %+v, want only the initial exec", calls)
				}
				if tc.timely {
					var se *ExecStreamError
					if errors.As(err, &se) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
						t.Fatalf("error = %#v, want the bare failed_precondition status", err)
					}
					return
				}
				se := requireExecRetryError(t, err, execID, 0, 0, false)
				if !errors.Is(se, context.DeadlineExceeded) {
					t.Fatalf("error = %v, want it to wrap context.DeadlineExceeded", se)
				}
			})
		})
	}
}
