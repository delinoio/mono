// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestSessionToolDeadlines(t *testing.T) {
	const budget = 500 * time.Millisecond
	const profiles = sandrunv1connect.DevSessionServiceListDevSessionProfilesProcedure
	const sessions = sandrunv1connect.DevSessionServiceListDevSessionsProcedure

	type call struct {
		path string
		body proto.Message // A nil body stalls the RPC until its context ends.
	}
	for _, tc := range []struct {
		name  string
		args  map[string]any
		calls []call
	}{
		{name: "list_profiles", calls: []call{{path: profiles}}},
		{name: "create_session", args: map[string]any{"profile": "linux"}, calls: []call{{path: profiles}}},
		{name: "list_sessions", calls: []call{{path: sessions}}},
		{name: "get_session", args: map[string]any{"session_id": "test"}, calls: []call{{path: sandrunv1connect.DevSessionServiceGetDevSessionProcedure}}},
		{name: "delete_session", args: map[string]any{"session_id": "test"}, calls: []call{{path: sandrunv1connect.DevSessionServiceDeleteDevSessionProcedure}}},
		{name: "list_profiles", calls: []call{{profiles, &sandrunv1.ListDevSessionProfilesResponse{NextPageToken: "next"}}, {path: profiles}}},
		{name: "list_sessions", calls: []call{{sessions, &sandrunv1.ListDevSessionsResponse{NextPageToken: "next"}}, {path: sessions}}},
		{name: "create_session", args: map[string]any{"profile": "linux"}, calls: []call{
			{profiles, &sandrunv1.ListDevSessionProfilesResponse{NextPageToken: "next"}},
			{profiles, &sandrunv1.ListDevSessionProfilesResponse{Profiles: []*sandrunv1.DevSessionProfile{{Name: "linux", RunnerProfileId: "test-profile"}}}},
			{path: sandrunv1connect.DevSessionServiceCreateDevSessionProcedure},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var seen atomic.Int32
			var toolDeadline time.Time
			httpClient := &http.Client{Transport: toolDeadlineTransport(func(r *http.Request) (*http.Response, error) {
				i := int(seen.Add(1)) - 1
				if i >= len(tc.calls) {
					return nil, errors.New("unexpected RPC")
				}
				want := tc.calls[i]
				if r.URL.Path != want.path {
					t.Errorf("RPC %d path = %q, want %q", i, r.URL.Path, want.path)
				}
				deadline, ok := r.Context().Deadline()
				if !ok || time.Until(deadline) > budget {
					t.Errorf("RPC %d deadline = %v, want a deadline within %v", i, deadline, budget)
				}
				if i == 0 {
					toolDeadline = deadline
				} else if !deadline.Equal(toolDeadline) {
					t.Errorf("RPC %d deadline = %v, want the first RPC's deadline %v", i, deadline, toolDeadline)
				}
				if want.body == nil {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				body, err := proto.Marshal(want.body)
				if err != nil {
					return nil, err
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/proto"}},
					Body:       io.NopCloser(bytes.NewReader(body)),
				}, nil
			})}
			client := func(context.Context) (*sandrun.Client, error) {
				return sandrun.New(sandrun.Options{BaseURL: "http://sandrun.test", APIKey: "test-key", HTTPClient: httpClient})
			}
			h := newHarness(t, Config{maxWait: budget, Client: client})
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			result, err := h.session.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
			if err != nil {
				t.Fatal(err)
			}
			if !result.IsError || len(result.Content) != 1 {
				t.Fatalf("tool result = %+v, want one error message", result)
			}
			if message, ok := result.Content[0].(*mcp.TextContent); !ok || !strings.HasPrefix(message.Text, "deadline_exceeded:") {
				t.Errorf("tool error = %v, want deadline_exceeded", result.Content[0])
			}
			if got := int(seen.Load()); got != len(tc.calls) {
				t.Errorf("RPCs = %d, want %d", got, len(tc.calls))
			}
		})
	}
}

func TestSessionToolDeadlineDuringClientSetup(t *testing.T) {
	const watchdog = 2 * time.Second
	type outcome struct {
		err        error
		contextErr error
	}
	for _, tc := range []struct {
		name       string
		newContext func(context.Context) (context.Context, context.CancelFunc)
		contextErr error
		code       connect.Code
	}{
		{
			name: "earlier caller deadline",
			newContext: func(parent context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(parent, 500*time.Millisecond)
			},
			contextErr: context.DeadlineExceeded,
			code:       connect.CodeDeadlineExceeded,
		},
		{
			name:       "caller cancellation",
			newContext: context.WithCancel,
			contextErr: context.Canceled,
			code:       connect.CodeCanceled,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			releaseClient := sync.OnceFunc(func() { close(release) })
			var setupContextErr error
			s := New(Config{maxWait: 3 * time.Second, Client: func(ctx context.Context) (*sandrun.Client, error) {
				defer close(finished)
				setupContextErr = ctx.Err()
				close(entered)
				<-release // Simulate a local file read that ignores cancellation.
				return nil, ctx.Err()
			}})
			t.Cleanup(s.Close)
			ctx, cancel := tc.newContext(t.Context())
			defer cancel()
			returned := make(chan outcome, 1)
			t.Cleanup(func() {
				releaseClient()
				timer := time.NewTimer(watchdog)
				defer timer.Stop()
				select {
				case <-returned:
				case <-timer.C:
					t.Error("get_session did not exit after client setup was released")
					return
				}
				select {
				case <-entered:
					select {
					case <-finished:
					case <-timer.C:
						t.Error("client setup did not exit after release")
					}
				default:
				}
			})
			go func() {
				defer close(returned)
				_, _, err := withToolDeadline(s.cfg.maxWait, s.getSession)(ctx, nil, sessionArgs{SessionID: "test"})
				returned <- outcome{err: err, contextErr: ctx.Err()}
			}()
			select {
			case <-entered:
				if setupContextErr != nil {
					t.Fatalf("client setup started after caller termination: %v", setupContextErr)
				}
			case <-time.After(watchdog):
				t.Fatal("get_session did not enter client setup")
			}
			if tc.contextErr == context.Canceled {
				cancel()
			}
			// Keep setup blocked until the response has been checked.
			select {
			case got := <-returned:
				if got.err == nil || !strings.HasPrefix(got.err.Error(), tc.code.String()+":") || got.contextErr != tc.contextErr {
					t.Errorf("get_session = %v, caller context = %v, want %s and %v", got.err, got.contextErr, tc.code, tc.contextErr)
				}
			case <-time.After(watchdog):
				t.Fatal("get_session did not return while client setup was blocked")
			}
			releaseClient()
		})
	}
}

func TestOperationToolDeadlineDuringClientSetup(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
	}{
		{name: "exec", args: map[string]any{"session_id": "test-session", "command": []string{"echo", "late"}}},
		{name: "exec_output", args: map[string]any{"session_id": "test-session", "exec_id": "test-exec", "stdout_offset": 0, "stderr_offset": 0}},
		{name: "sync", args: map[string]any{"session_id": "test-session"}},
		{name: "download", args: map[string]any{"session_id": "test-session", "guest_path": "/file", "local_path": filepath.Join(t.TempDir(), "file")}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			entered, release, setupFinished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var once sync.Once
			releaseSetup := sync.OnceFunc(func() { close(release) })
			var rpcCalls atomic.Int32
			var h *harness
			client := func(context.Context) (*sandrun.Client, error) {
				once.Do(func() { close(entered) })
				<-release // Simulate a credential read that ignores cancellation.
				defer close(setupFinished)
				return sandrun.New(sandrun.Options{
					BaseURL: h.srv.URL, APIKey: h.srv.APIKey,
					HTTPClient: &http.Client{Transport: toolDeadlineTransport(func(req *http.Request) (*http.Response, error) {
						rpcCalls.Add(1)
						return http.DefaultTransport.RoundTrip(req)
					})},
				})
			}
			h = newHarness(t, Config{maxWait: 150 * time.Millisecond, Client: client})
			defer releaseSetup()
			type callResult struct {
				text  string
				isErr bool
			}
			returned := make(chan callResult, 1)
			go func() {
				text, isErr := h.callContext(t.Context(), tc.name, tc.args, nil)
				returned <- callResult{text: text, isErr: isErr}
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("client setup did not start")
			}
			select {
			case got := <-returned:
				if !got.isErr || !strings.HasPrefix(got.text, "deadline_exceeded:") {
					t.Fatalf("%s during setup = %q, error %v; want deadline_exceeded", tc.name, got.text, got.isErr)
				}
			case <-time.After(time.Second):
				t.Fatalf("%s waited for blocked client setup", tc.name)
			}
			releaseSetup()
			select {
			case <-setupFinished:
			case <-time.After(time.Second):
				t.Fatal("client setup did not finish after release")
			}
			// The factory returns before its handler checks the context and
			// can dispatch, so join the handler and any transfer worker
			// before the checks. They fail only on work that the handler
			// admitted after it observed the released factory.
			if !h.server.settle(time.Second) {
				t.Fatalf("the %s handler or its transfer worker did not settle after the client setup was released", tc.name)
			}
			if late := h.server.lateWork(&rpcCalls); len(late) != 0 {
				t.Errorf("%s admitted work after the tool deadline: %s", tc.name, strings.Join(late, "; "))
			}
		})
	}
}

// settle waits up to timeout for every tool handler, including handlers that
// outlive their tool deadline, and every transfer worker to return.
func (s *Server) settle(timeout time.Duration) bool {
	settled := make(chan struct{})
	go func() {
		s.handlers.Wait()
		s.transferWorkers.Wait()
		close(settled)
	}()
	select {
	case <-settled:
		return true
	case <-time.After(timeout):
		return false
	}
}

// lateWork reports work that a settled server admitted: SDK requests that
// reached the transport and transfers in the registry.
func (s *Server) lateWork(rpcCalls *atomic.Int32) []string {
	var late []string
	if n := rpcCalls.Load(); n != 0 {
		late = append(late, fmt.Sprintf("%d RPCs", n))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := len(s.transfers); n != 0 {
		late = append(late, fmt.Sprintf("%d registered transfers", n))
	}
	return late
}

// TestLateWorkDetection is the negative control of
// TestOperationToolDeadlineDuringClientSetup: the settle and lateWork checks
// must report a late dispatch and a late transfer admission, including the
// asynchronous transfer worker that a handler leaves behind.
func TestLateWorkDetection(t *testing.T) {
	s := New(Config{})
	t.Cleanup(s.Close)
	var rpcCalls atomic.Int32
	if !s.settle(time.Second) || len(s.lateWork(&rpcCalls)) != 0 {
		t.Fatalf("an idle server reports late work: %v", s.lateWork(&rpcCalls))
	}

	// A late dispatch counts as an RPC.
	rpcCalls.Add(1)
	if late := s.lateWork(&rpcCalls); len(late) != 1 || !strings.Contains(late[0], "RPCs") {
		t.Errorf("late dispatch = %v, want one RPC finding", late)
	}
	rpcCalls.Store(0)

	// A late transfer admission is visible in the registry, and settle
	// waits for its worker instead of returning early.
	release := make(chan struct{})
	started := make(chan struct{})
	if _, err := s.startTransfer("sync", func(context.Context, *transfer) {
		close(started)
		<-release
	}); err != nil {
		t.Fatal(err)
	}
	<-started
	if s.settle(50 * time.Millisecond) {
		t.Error("settle returned while a transfer worker was running")
	}
	close(release)
	if !s.settle(time.Second) {
		t.Fatal("settle did not return after the transfer worker ended")
	}
	if late := s.lateWork(&rpcCalls); len(late) != 1 || !strings.Contains(late[0], "transfers") {
		t.Errorf("late transfer = %v, want one transfer finding", late)
	}
}

// TestToolDeadlineWaitsForHandedOffHandler checks that a handler that
// handed off the deadline returns its own outcome even when it returns
// after the deadline, while a handler blocked before the handoff does not
// delay the deadline error.
func TestToolDeadlineWaitsForHandedOffHandler(t *testing.T) {
	t.Parallel()
	const wait = time.Second
	handlerOutcome := errors.New("handler outcome")
	for _, tc := range []struct {
		name     string
		handOff  bool
		want     string
		duration time.Duration
	}{
		{name: "handed off", handOff: true, want: handlerOutcome.Error(), duration: wait + 50*time.Millisecond},
		{name: "blocked before the handoff", want: "deadline_exceeded: context deadline exceeded", duration: wait},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				release, finished := make(chan struct{}), make(chan struct{})
				handler := func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, execResult, error) {
					defer close(finished)
					if tc.handOff {
						handOffToolDeadline(ctx)
						<-ctx.Done()
						// A late timer: the handler sees the end of its wait
						// after the tool deadline.
						time.Sleep(50 * time.Millisecond)
					} else {
						<-release // A local credential read that ignores cancellation.
					}
					return nil, execResult{}, handlerOutcome
				}
				start := time.Now()
				_, _, err := withToolDeadline(wait, handler)(t.Context(), nil, noArgs{})
				elapsed := time.Since(start)
				close(release)
				<-finished
				if err == nil || err.Error() != tc.want {
					t.Errorf("tool error = %v, want %q", err, tc.want)
				}
				if elapsed != tc.duration {
					t.Errorf("tool returned after %v, want %v", elapsed, tc.duration)
				}
			})
		})
	}
}

// reportedDeadlineContext reports a deadline that never delivers its error,
// like a caller context whose timer has not fired when the handler returns.
type reportedDeadlineContext struct {
	context.Context
	deadline time.Time
}

func (c reportedDeadlineContext) Deadline() (time.Time, bool) { return c.deadline, true }

// TestToolDeadlineResultPolicy checks that withToolDeadline applies one
// result policy whichever receive of its select runs: a completed result
// survives the tool deadline, the earlier caller deadline or cancellation
// wins, and a pending call returns at expiry.
func TestToolDeadlineResultPolicy(t *testing.T) {
	t.Parallel()
	const (
		wait = 2 * time.Second
		// The select order is random, so repeat the call.
		repeats = 50
	)
	created := sessionResult{Session: Session{SessionID: "test-session", State: "QUEUED"}}
	for _, tc := range []struct {
		name string
		// callerCtx derives the caller context of the call from the test context.
		callerCtx func(context.Context) (context.Context, context.CancelFunc)
		// finishAfter is when the handler returns the created session. A
		// negative value blocks the handler until the test ends.
		finishAfter time.Duration
		// cancelAfter cancels the caller context after this duration when positive.
		cancelAfter time.Duration
		wantResult  bool
		wantErr     string
		wantElapsed time.Duration
	}{
		{
			name:        "completed before the tool deadline",
			finishAfter: wait - time.Millisecond,
			wantResult:  true,
			wantElapsed: wait - time.Millisecond,
		},
		{
			name:        "pending at the tool deadline",
			finishAfter: -1,
			wantErr:     "deadline_exceeded:",
			wantElapsed: wait,
		},
		{
			name: "completed before an earlier caller deadline",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, time.Second)
			},
			finishAfter: 500 * time.Millisecond,
			wantResult:  true,
			wantElapsed: 500 * time.Millisecond,
		},
		{
			name: "completed at an earlier caller deadline",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, time.Second)
			},
			finishAfter: time.Second,
			wantErr:     "deadline_exceeded:",
			wantElapsed: time.Second,
		},
		{
			name: "pending at an earlier caller deadline",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, time.Second)
			},
			finishAfter: -1,
			wantErr:     "deadline_exceeded:",
			wantElapsed: time.Second,
		},
		{
			name: "completed after an earlier caller deadline",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, time.Second)
			},
			finishAfter: 1500 * time.Millisecond,
			wantErr:     "deadline_exceeded:",
			wantElapsed: time.Second,
		},
		{
			name: "completed before a reported caller deadline",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return reportedDeadlineContext{Context: ctx, deadline: time.Now().Add(time.Second)}, func() {}
			},
			finishAfter: 500 * time.Millisecond,
			wantResult:  true,
			wantElapsed: 500 * time.Millisecond,
		},
		{
			name: "completed at a reported caller deadline before its error is published",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return reportedDeadlineContext{Context: ctx, deadline: time.Now().Add(time.Second)}, func() {}
			},
			finishAfter: time.Second,
			wantErr:     "deadline_exceeded:",
			wantElapsed: time.Second,
		},
		{
			name:        "caller cancellation",
			callerCtx:   func(ctx context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) },
			finishAfter: -1,
			cancelAfter: 500 * time.Millisecond,
			wantErr:     "canceled:",
			wantElapsed: 500 * time.Millisecond,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				for range repeats {
					release := make(chan struct{})
					handler := func(context.Context, *mcp.CallToolRequest, noArgs) (*mcp.CallToolResult, sessionResult, error) {
						if tc.finishAfter < 0 {
							<-release // Work that ignores the context.
						} else {
							time.Sleep(tc.finishAfter)
						}
						return nil, created, nil
					}
					ctx, cancel := t.Context(), context.CancelFunc(func() {})
					if tc.callerCtx != nil {
						ctx, cancel = tc.callerCtx(ctx)
					}
					if tc.cancelAfter > 0 {
						time.AfterFunc(tc.cancelAfter, cancel)
					}
					start := time.Now()
					_, res, err := withToolDeadline(wait, handler)(ctx, nil, noArgs{})
					elapsed := time.Since(start)
					cancel()
					close(release)
					// Let a handler that outlives the tool deadline return.
					time.Sleep(wait)
					synctest.Wait()
					switch {
					case tc.wantResult && (err != nil || res != created):
						t.Fatalf("tool = %+v, %v; want the created session %+v", res, err, created)
					case !tc.wantResult && (err == nil || !strings.HasPrefix(err.Error(), tc.wantErr) || res != sessionResult{}):
						t.Fatalf("tool = %+v, %v; want an error with prefix %q", res, err, tc.wantErr)
					}
					if elapsed != tc.wantElapsed {
						t.Fatalf("tool returned after %v, want %v", elapsed, tc.wantElapsed)
					}
				}
			})
		})
	}
}

// TestAwaitToolOutcomeBufferedResult checks that a result that completed
// before the end of the context is returned whichever receive of the select
// runs. Both receives are ready, so the select order is random: repeat.
func TestAwaitToolOutcomeBufferedResult(t *testing.T) {
	t.Parallel()
	created := sessionResult{Session: Session{SessionID: "test-session", State: "QUEUED"}}
	for _, tc := range []struct {
		name string
		// ended derives the context of the call, which has ended, and the
		// caller context from the tool deadline.
		ended      func(completed time.Time) (ctx, caller context.Context, cancel context.CancelFunc)
		completion func(now time.Time) time.Time
		wantResult bool
		wantErr    string
	}{
		{
			name: "tool deadline",
			ended: func(time.Time) (context.Context, context.Context, context.CancelFunc) {
				ctx, cancel := context.WithDeadlineCause(t.Context(), time.Now().Add(-time.Millisecond), errToolDeadline)
				return ctx, t.Context(), cancel
			},
			completion: func(now time.Time) time.Time { return now.Add(-10 * time.Millisecond) },
			wantResult: true,
		},
		{
			name: "earlier caller deadline with a timely result",
			ended: func(time.Time) (context.Context, context.Context, context.CancelFunc) {
				caller, cancelCaller := context.WithDeadline(t.Context(), time.Now().Add(-time.Millisecond))
				ctx, cancel := context.WithDeadlineCause(caller, time.Now().Add(time.Hour), errToolDeadline)
				return ctx, caller, func() { cancel(); cancelCaller() }
			},
			completion: func(now time.Time) time.Time { return now.Add(-10 * time.Millisecond) },
			wantResult: true,
		},
		{
			name: "earlier caller deadline with a late result",
			ended: func(time.Time) (context.Context, context.Context, context.CancelFunc) {
				caller, cancelCaller := context.WithDeadline(t.Context(), time.Now().Add(-time.Millisecond))
				ctx, cancel := context.WithDeadlineCause(caller, time.Now().Add(time.Hour), errToolDeadline)
				return ctx, caller, func() { cancel(); cancelCaller() }
			},
			completion: func(now time.Time) time.Time { return now.Add(time.Millisecond) },
			wantErr:    "deadline_exceeded:",
		},
		{
			name: "caller cancellation",
			ended: func(time.Time) (context.Context, context.Context, context.CancelFunc) {
				caller, cancelCaller := context.WithCancel(t.Context())
				cancelCaller()
				ctx, cancel := context.WithDeadlineCause(caller, time.Now().Add(time.Hour), errToolDeadline)
				return ctx, caller, cancel
			},
			completion: func(now time.Time) time.Time { return now.Add(-10 * time.Millisecond) },
			wantErr:    "canceled:",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for range 200 {
				ctx, caller, cancel := tc.ended(time.Now())
				done := make(chan toolOutcome[sessionResult], 1)
				done <- toolOutcome[sessionResult]{output: created, completed: tc.completion(time.Now())}
				_, res, err := awaitToolOutcome(ctx, caller, done, &toolDeadlineHandoff{ch: make(chan struct{})})
				cancel()
				switch {
				case tc.wantResult && (err != nil || res != created):
					t.Fatalf("tool = %+v, %v; want the created session %+v", res, err, created)
				case !tc.wantResult && (err == nil || !strings.HasPrefix(err.Error(), tc.wantErr) || res != sessionResult{}):
					t.Fatalf("tool = %+v, %v; want an error with prefix %q", res, err, tc.wantErr)
				}
			}
		})
	}
}
