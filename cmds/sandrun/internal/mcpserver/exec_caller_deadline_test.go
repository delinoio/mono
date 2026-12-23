// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// movableDeadlineContext reports a caller deadline that the test can move and
// never delivers its error, like a caller context whose timer has not fired.
type movableDeadlineContext struct {
	context.Context
	deadline *atomic.Pointer[time.Time]
}

func (c movableDeadlineContext) Deadline() (time.Time, bool) { return *c.deadline.Load(), true }

// TestExecCallerDeadlineAfterHandoff checks that exec and exec_output, which
// hand off the tool deadline, still apply an earlier caller deadline to a
// successful result. The SDK already rejects an event that it receives after
// the deadline, so the late case moves the deadline after the SDK accepted the
// result and before the operation returns.
func TestExecCallerDeadlineAfterHandoff(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"exec", "exec_output"} {
		for _, late := range []bool{false, true} {
			name := tool + " completed before the caller deadline"
			if late {
				name = tool + " completed after the caller deadline"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				var deadline atomic.Pointer[time.Time]
				// The deadline starts ahead of the result and before the
				// tool deadline, so the wait for the command does not end.
				initial := time.Now().Add(MaxWait / 2)
				deadline.Store(&initial)
				exited := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Exited{
					Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{}},
				}}
				_, handler := sandrunv1connect.NewDevSessionServiceHandler(execStreamFixture{
					start: func(_ *sandrunv1.ExecDevSessionRequest, stream *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
						return stream.Send(&sandrunv1.ExecDevSessionResponse{Event: exited})
					},
					attach: func(_ context.Context, _ *sandrunv1.AttachDevSessionExecRequest, stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
						return stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: exited})
					},
				})
				upstream := httptest.NewUnstartedServer(handler)
				upstream.Config.Protocols = new(http.Protocols)
				upstream.Config.Protocols.SetUnencryptedHTTP2(true)
				upstream.Start()
				t.Cleanup(upstream.Close)
				transport := &http.Transport{Protocols: new(http.Protocols)}
				transport.Protocols.SetUnencryptedHTTP2(true)
				t.Cleanup(transport.CloseIdleConnections)
				httpClient := &http.Client{Transport: toolDeadlineTransport(func(r *http.Request) (*http.Response, error) {
					res, err := transport.RoundTrip(r)
					if err != nil || !late {
						return res, err
					}
					res.Body = closeHookBody{ReadCloser: res.Body, onClose: func() {
						passed := time.Now()
						deadline.Store(&passed)
					}}
					return res, nil
				})}
				s := New(Config{
					OrganizationID: "test-org",
					LookupEnv:      func(string) (string, bool) { return "", false },
					Client: func(context.Context) (*sandrun.Client, error) {
						return sandrun.New(sandrun.Options{BaseURL: upstream.URL, APIKey: "test-key", HTTPClient: httpClient})
					},
				})
				t.Cleanup(s.Close)
				ctx := movableDeadlineContext{Context: t.Context(), deadline: &deadline}

				var (
					out execResult
					err error
				)
				if tool == "exec" {
					_, out, err = withToolDeadline(MaxWait, s.exec)(ctx, nil, execArgs{SessionID: "test-session", Command: []string{"true"}})
				} else {
					req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
						Arguments: json.RawMessage(`{"stdout_offset":0,"stderr_offset":0}`),
					}}
					_, out, err = withToolDeadline(MaxWait, s.execOutput)(ctx, req, execOutputArgs{SessionID: "test-session", ExecID: "test-exec"})
				}

				if late {
					if err == nil || !strings.HasPrefix(err.Error(), "deadline_exceeded:") || out.ExecID != "" {
						t.Fatalf("%s = %+v, %v; want deadline_exceeded", tool, out, err)
					}
					return
				}
				if err != nil || out.Running || out.ExitCode == nil {
					t.Fatalf("%s = %+v, %v; want the exit result", tool, out, err)
				}
			})
		}
	}
}

// stalledRunContext models a runWithWait that is scheduled again only after
// both fn returned and the caller deadline passed, so that both receives of
// its select are ready.
type stalledRunContext struct {
	context.Context
	deadline time.Time
	stall    time.Duration
	calls    *atomic.Int32
}

func (c stalledRunContext) Deadline() (time.Time, bool) { return c.deadline, true }

func (c stalledRunContext) Err() error {
	if time.Now().Before(c.deadline) {
		return nil
	}
	return context.DeadlineExceeded
}

func (c stalledRunContext) Done() <-chan struct{} {
	// The first call comes from context.WithCancel before fn starts. The
	// next one comes from the select that waits for fn.
	if c.calls.Add(1) == 1 {
		return nil
	}
	time.Sleep(c.stall)
	synctest.Wait()
	done := make(chan struct{})
	close(done)
	return done
}

// TestRunWithWaitCallerDeadlineSelectOrder checks that the time at which fn
// completed decides the outcome, whichever ready receive the select takes.
func TestRunWithWaitCallerDeadlineSelectOrder(t *testing.T) {
	t.Parallel()
	const (
		cutoff = time.Second
		// The select order is random, so repeat the call.
		repeats = 200
	)
	want := &sandrun.ExecResult{Kind: sandrun.ExecResultExited}
	for _, tc := range []struct {
		name        string
		finishAfter time.Duration
		wantErr     error
	}{
		{name: "completed before the cutoff", finishAfter: cutoff / 2},
		{name: "completed at the cutoff", finishAfter: cutoff, wantErr: context.DeadlineExceeded},
		{name: "completed after the cutoff", finishAfter: cutoff * 3 / 2, wantErr: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := New(Config{})
				defer s.Close()
				for range repeats {
					ctx := stalledRunContext{
						Context:  context.WithValue(t.Context(), toolDeadlineKey{}, time.Now().Add(MaxWait)),
						deadline: time.Now().Add(cutoff),
						stall:    2 * cutoff,
						calls:    new(atomic.Int32),
					}
					res, err := s.runWithWait(ctx, MaxWait, newCollector(0, 0), func(context.Context) (*sandrun.ExecResult, error) {
						time.Sleep(tc.finishAfter)
						return want, nil
					})
					if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil) != (res == want) {
						t.Fatalf("runWithWait = %+v, %v; want error %v", res, err, tc.wantErr)
					}
				}
			})
		})
	}
}

// TestRunWithWaitEndedAfterCallerDeadline checks that a wait that ends at or
// after the caller deadline, before the deadline timer fired, is not reported
// as running or unconfirmed.
func TestRunWithWaitEndedAfterCallerDeadline(t *testing.T) {
	t.Parallel()
	for _, confirmed := range []bool{false, true} {
		name := "unconfirmed"
		if confirmed {
			name = "confirmed"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := New(Config{})
				defer s.Close()
				var deadline atomic.Pointer[time.Time]
				passed := time.Now()
				deadline.Store(&passed)
				ctx := movableDeadlineContext{
					Context:  context.WithValue(t.Context(), toolDeadlineKey{}, time.Now().Add(MaxWait)),
					deadline: &deadline,
				}
				col := newCollector(0, 0)
				if confirmed {
					_ = col.on(sandrun.ExecEvent{Kind: sandrun.ExecEventStarted, ExecID: "test-exec"})
				}
				release := make(chan struct{})
				defer close(release)
				res, err := s.runWithWait(ctx, 0, col, func(context.Context) (*sandrun.ExecResult, error) {
					<-release
					return nil, nil
				})
				if res != nil || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("runWithWait after the caller deadline = %+v, %v; want deadline_exceeded", res, err)
				}
			})
		})
	}
}
