// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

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
