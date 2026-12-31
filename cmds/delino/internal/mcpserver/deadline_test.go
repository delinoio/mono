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
	"slices"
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
	t.Parallel()
	const (
		budget = 500 * time.Millisecond
		// pageDelay is the time that each completed RPC takes. It is a
		// fraction of the budget, so a tool that gave each RPC a new timeout
		// would report a later deadline for the next RPC.
		pageDelay = budget / 4
	)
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
			// The bubble gives the case fake time, so the test drives each
			// step from observed events instead of from elapsed wall time. A
			// step that never happens leaves the bubble deadlocked, which
			// fails the test with a goroutine dump instead of a flaky count.
			synctest.Test(t, func(t *testing.T) {
				var (
					mu           sync.Mutex
					paths        []string
					toolDeadline time.Time
				)
				entered := make(chan time.Time, len(tc.calls)+1)
				// The stalled RPC ends with its context. The gate also ends it
				// when the test fails, so no goroutine outlives the case.
				gate := make(chan struct{})
				releaseGate := sync.OnceFunc(func() { close(gate) })
				t.Cleanup(releaseGate)
				httpClient := &http.Client{Transport: toolDeadlineTransport(func(r *http.Request) (*http.Response, error) {
					mu.Lock()
					i := len(paths)
					paths = append(paths, r.URL.Path)
					mu.Unlock()
					if i >= len(tc.calls) {
						return nil, errors.New("unexpected RPC")
					}
					want := tc.calls[i]
					deadline, ok := r.Context().Deadline()
					if !ok {
						t.Errorf("RPC %d has no deadline, want one within %v", i, budget)
					}
					if i == 0 {
						mu.Lock()
						toolDeadline = deadline
						mu.Unlock()
						if got := time.Until(deadline); got != budget {
							t.Errorf("RPC 0 deadline is in %v, want %v", got, budget)
						}
					} else {
						mu.Lock()
						first := toolDeadline
						mu.Unlock()
						if !deadline.Equal(first) {
							t.Errorf("RPC %d deadline = %v, want the first RPC's deadline %v", i, deadline, first)
						}
					}
					entered <- time.Now()
					if want.body == nil {
						select {
						case <-r.Context().Done():
							return nil, r.Context().Err()
						case <-gate:
							return nil, errors.New("fixture gate released")
						}
					}
					// Time passes before the response, so a call that started
					// a new timeout would report a later deadline than the
					// first RPC.
					select {
					case <-time.After(pageDelay):
					case <-r.Context().Done():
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
				s := New(Config{
					maxWait:        budget,
					Client:         client,
					OrganizationID: "test-org",
					LookupEnv:      func(string) (string, bool) { return "", false },
					WorkDir:        t.TempDir(),
				})
				t.Cleanup(s.Close)
				serverTransport, clientTransport := mcp.NewInMemoryTransports()
				if _, err := s.Connect(t.Context(), serverTransport); err != nil {
					t.Fatal(err)
				}
				session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), clientTransport, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { session.Close() })

				type callOutcome struct {
					result *mcp.CallToolResult
					err    error
				}
				start := time.Now()
				returned := make(chan callOutcome, 1)
				go func() {
					result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
					returned <- callOutcome{result: result, err: err}
				}()

				// Every expected RPC enters the transport, in order, before the
				// test advances time on its own. The tool must not return first.
				for i := range tc.calls {
					select {
					case <-entered:
					case got := <-returned:
						t.Fatalf("tool returned before RPC %d of %d entered the transport: %+v, %v", i, len(tc.calls), got.result, got.err)
					}
				}
				mu.Lock()
				deadline := toolDeadline
				mu.Unlock()
				if want := start.Add(budget); !deadline.Equal(want) {
					t.Fatalf("shared tool deadline = %v, want %v", deadline, want)
				}
				// The delays between pages count against the same budget: the
				// final RPC starts after all earlier ones completed.
				if got, want := time.Since(start), time.Duration(len(tc.calls)-1)*pageDelay; got != want {
					t.Errorf("final RPC entered after %v, want %v", got, want)
				}

				// The final RPC is blocked and the tool is still pending until
				// the last instant before the deadline.
				synctest.Wait()
				time.Sleep(time.Until(deadline) - time.Nanosecond)
				synctest.Wait()
				select {
				case got := <-returned:
					t.Fatalf("tool returned %v before the tool deadline: %+v, %v", time.Since(start), got.result, got.err)
				default:
				}

				got := <-returned
				if elapsed := time.Since(start); elapsed != budget {
					t.Errorf("tool returned after %v, want %v", elapsed, budget)
				}
				if got.err != nil {
					t.Fatal(got.err)
				}
				result := got.result
				if !result.IsError || len(result.Content) != 1 {
					t.Fatalf("tool result = %+v, want one error message", result)
				}
				if message, ok := result.Content[0].(*mcp.TextContent); !ok || !strings.HasPrefix(message.Text, "deadline_exceeded:") {
					t.Errorf("tool error = %v, want deadline_exceeded", result.Content[0])
				}
				// No RPC started after the stalled one, and none was skipped.
				synctest.Wait()
				want := make([]string, len(tc.calls))
				for i, c := range tc.calls {
					want[i] = c.path
				}
				mu.Lock()
				defer mu.Unlock()
				if !slices.Equal(paths, want) {
					t.Errorf("RPC sequence = %q, want %q", paths, want)
				}
			})
		})
	}
}

func TestSessionToolDeadlineDuringClientSetup(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
		// ended returns the context of the call, which has ended, and the
		// caller context. Their deadlines are relative to now.
		ended      func(now time.Time) (ctx, caller context.Context, cancel context.CancelFunc)
		completion func(now time.Time) time.Time
		wantResult bool
		wantErr    string
	}{
		{
			name: "tool deadline",
			ended: func(now time.Time) (context.Context, context.Context, context.CancelFunc) {
				ctx, cancel := context.WithDeadlineCause(t.Context(), now.Add(-time.Millisecond), errToolDeadline)
				return ctx, t.Context(), cancel
			},
			completion: func(now time.Time) time.Time { return now.Add(-10 * time.Millisecond) },
			wantResult: true,
		},
		{
			name: "earlier caller deadline with a timely result",
			ended: func(now time.Time) (context.Context, context.Context, context.CancelFunc) {
				caller, cancelCaller := context.WithDeadline(t.Context(), now.Add(-time.Millisecond))
				ctx, cancel := context.WithDeadlineCause(caller, now.Add(time.Hour), errToolDeadline)
				return ctx, caller, func() { cancel(); cancelCaller() }
			},
			completion: func(now time.Time) time.Time { return now.Add(-10 * time.Millisecond) },
			wantResult: true,
		},
		{
			name: "earlier caller deadline with a late result",
			ended: func(now time.Time) (context.Context, context.Context, context.CancelFunc) {
				caller, cancelCaller := context.WithDeadline(t.Context(), now.Add(-time.Millisecond))
				ctx, cancel := context.WithDeadlineCause(caller, now.Add(time.Hour), errToolDeadline)
				return ctx, caller, func() { cancel(); cancelCaller() }
			},
			completion: func(now time.Time) time.Time { return now.Add(time.Millisecond) },
			wantErr:    "deadline_exceeded:",
		},
		{
			name: "caller cancellation",
			ended: func(now time.Time) (context.Context, context.Context, context.CancelFunc) {
				caller, cancelCaller := context.WithCancel(t.Context())
				cancelCaller()
				ctx, cancel := context.WithDeadlineCause(caller, now.Add(time.Hour), errToolDeadline)
				return ctx, caller, cancel
			},
			completion: func(now time.Time) time.Time { return now.Add(-10 * time.Millisecond) },
			wantErr:    "canceled:",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for range 200 {
				// The completion time and the deadlines come from one
				// reading of the clock: a pause between two readings would
				// move a timely result past the caller deadline.
				now := time.Now()
				ctx, caller, cancel := tc.ended(now)
				done := make(chan toolOutcome[sessionResult], 1)
				done <- toolOutcome[sessionResult]{output: created, completed: tc.completion(now)}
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

// TestAwaitToolOutcomeToolCutoff checks the result policy of an ordinary
// handler against the tool deadline when the caller is still active. A result
// that completed strictly after the cutoff is a call that was pending at the
// deadline, whichever receive of the select gets it. A result that completed at
// or before the cutoff stays available even when it is received later.
func TestAwaitToolOutcomeToolCutoff(t *testing.T) {
	t.Parallel()
	created := sessionResult{Session: Session{SessionID: "test-session", State: "QUEUED"}}
	const margin = 5 * time.Millisecond
	for _, tc := range []struct {
		name string
		// ctxEnded selects a context that ended at the tool deadline, where
		// both receives of the select are ready. Otherwise only the result
		// is ready, so the first receive gets it.
		ctxEnded bool
		// offset is the completion time relative to the tool deadline.
		offset     time.Duration
		wantResult bool
	}{
		{name: "late result after the context ended", ctxEnded: true, offset: margin},
		{name: "late result before the context ended", offset: margin},
		{name: "result at the cutoff after the context ended", ctxEnded: true, wantResult: true},
		{name: "result at the cutoff before the context ended", wantResult: true},
		{name: "early result after the context ended", ctxEnded: true, offset: -margin, wantResult: true},
		{name: "early result before the context ended", offset: -margin, wantResult: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Both receives are ready when the context ended, so the select
			// order is random: repeat.
			for range 200 {
				cutoff := time.Now().Add(time.Hour)
				if tc.ctxEnded {
					cutoff = time.Now().Add(-time.Hour)
				}
				ctx, cancel := context.WithDeadlineCause(t.Context(), cutoff, errToolDeadline)
				ctx = context.WithValue(ctx, toolDeadlineKey{}, cutoff)
				done := make(chan toolOutcome[sessionResult], 1)
				done <- toolOutcome[sessionResult]{output: created, completed: cutoff.Add(tc.offset)}
				_, res, err := awaitToolOutcome(ctx, t.Context(), done, &toolDeadlineHandoff{ch: make(chan struct{})})
				cancel()
				switch {
				case tc.wantResult && (err != nil || res != created):
					t.Fatalf("tool = %+v, %v; want the created session %+v", res, err, created)
				case !tc.wantResult && (err == nil || !strings.HasPrefix(err.Error(), "deadline_exceeded:") || res != sessionResult{}):
					t.Fatalf("tool = %+v, %v; want a deadline_exceeded error", res, err)
				}
			}
		})
	}
}
