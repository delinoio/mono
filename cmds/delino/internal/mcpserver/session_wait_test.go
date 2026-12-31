// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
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

func TestWaitSessionDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		waitSeconds   *int
		callerTimeout time.Duration
	}{
		{name: "default wait"},
		{name: "positive wait", waitSeconds: new(1)},
		{name: "zero wait", waitSeconds: new(0)},
		{name: "zero wait with earlier caller deadline", waitSeconds: new(0), callerTimeout: 200 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			handler := connect.NewUnaryHandler(sandrunv1connect.DevSessionServiceGetDevSessionProcedure,
				func(ctx context.Context, _ *connect.Request[sandrunv1.GetDevSessionRequest]) (*connect.Response[sandrunv1.GetDevSessionResponse], error) {
					if calls.Add(1) != 1 {
						return nil, connect.NewError(connect.CodeInternal, errors.New("unexpected second lookup"))
					}
					<-ctx.Done()
					return nil, ctx.Err()
				})
			upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.callerTimeout > 0 {
					timeout := r.Header.Get("Connect-Timeout-Ms")
					ms, err := strconv.ParseInt(timeout, 10, 64)
					if err != nil || ms <= 0 || ms > tc.callerTimeout.Milliseconds() {
						t.Errorf("GetDevSession timeout = %q ms, want at most %v", timeout, tc.callerTimeout)
					}
				}
				// Stall until the client cancels the request.
				r.Header.Del("Connect-Timeout-Ms")
				handler.ServeHTTP(w, r)
			}))
			upstream.Config.Protocols = new(http.Protocols)
			upstream.Config.Protocols.SetUnencryptedHTTP2(true)
			upstream.Start()
			t.Cleanup(upstream.Close)
			h := newHarness(t, Config{maxWait: 500 * time.Millisecond, Client: func(context.Context) (*sandrun.Client, error) {
				return sandrun.New(sandrun.Options{BaseURL: upstream.URL, APIKey: "test-key"})
			}})
			if tc.callerTimeout > 0 {
				ctx, cancel := context.WithTimeout(t.Context(), tc.callerTimeout)
				defer cancel()
				_, _, err := h.server.waitSession(ctx, nil, waitSessionArgs{
					SessionID: "test-session", WaitSeconds: tc.waitSeconds,
				})
				if err == nil || !strings.HasPrefix(err.Error(), "deadline_exceeded:") || ctx.Err() != context.DeadlineExceeded {
					t.Errorf("wait_session = %v, caller context = %v", err, ctx.Err())
				}
			} else {
				// The outer MCP context stays live past the tool deadline.
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				args := map[string]any{"session_id": "test-session"}
				if tc.waitSeconds != nil {
					args["wait_seconds"] = *tc.waitSeconds
				}
				result, err := h.session.CallTool(ctx, &mcp.CallToolParams{Name: "wait_session", Arguments: args})
				if err != nil {
					t.Fatal(err)
				}
				var message string
				if len(result.Content) > 0 {
					if content, ok := result.Content[0].(*mcp.TextContent); ok {
						message = content.Text
					}
				}
				if !result.IsError || !strings.HasPrefix(message, "deadline_exceeded:") {
					t.Errorf("wait_session = %q (isError %v), want deadline_exceeded tool error", message, result.IsError)
				}
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("GetDevSession calls = %d, want 1", got)
			}
		})
	}
}

func TestWaitSessionDeadlineDuringClientSetup(t *testing.T) {
	t.Parallel()
	const cap = 2 * time.Second
	for _, tc := range []struct {
		name         string
		waitSeconds  *int
		callerEndsAt time.Duration
		cancelCaller bool
		code         connect.Code
	}{
		{name: "default wait", code: connect.CodeDeadlineExceeded},
		{name: "positive wait", waitSeconds: new(1), code: connect.CodeDeadlineExceeded},
		{name: "zero wait", waitSeconds: new(0), code: connect.CodeDeadlineExceeded},
		{name: "earlier caller deadline", waitSeconds: new(0), callerEndsAt: 500 * time.Millisecond, code: connect.CodeDeadlineExceeded},
		{name: "caller cancellation", waitSeconds: new(1), cancelCaller: true, code: connect.CodeCanceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				c := waitSessionTestClient(t, func(*http.Request) (*http.Response, error) {
					calls++
					return waitSessionResponse("retry", sandrunv1.RequestState_REQUEST_STATE_RUNNING)
				})
				entered, release := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				defer unblock()
				blockSetup := sync.OnceFunc(func() {
					close(entered)
					<-release // Simulate a credential read that ignores cancellation.
				})
				s := New(Config{maxWait: cap, Client: func(context.Context) (*sandrun.Client, error) {
					blockSetup()
					return c, nil
				}})
				defer s.Close()

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.callerEndsAt > 0 {
					var cancelDeadline context.CancelFunc
					ctx, cancelDeadline = context.WithTimeout(ctx, tc.callerEndsAt)
					defer cancelDeadline()
				}
				returned := make(chan error, 1)
				go func() {
					_, _, err := s.waitSession(ctx, nil, waitSessionArgs{SessionID: "expired", WaitSeconds: tc.waitSeconds})
					returned <- err
				}()
				synctest.Wait()
				select {
				case <-entered:
				default:
					t.Fatal("wait_session did not enter client setup")
				}

				switch {
				case tc.cancelCaller:
					cancel()
				case tc.callerEndsAt > 0:
					time.Sleep(tc.callerEndsAt)
				case tc.waitSeconds != nil && *tc.waitSeconds > 0:
					time.Sleep(time.Duration(*tc.waitSeconds) * time.Second)
				default:
					time.Sleep(cap)
				}
				synctest.Wait()
				select {
				case err := <-returned:
					if err == nil || !strings.HasPrefix(err.Error(), tc.code.String()+":") {
						t.Errorf("wait_session error = %v, want %s", err, tc.code)
					}
				default:
					t.Fatal("wait_session did not return while client setup was blocked")
				}

				unblock()
				synctest.Wait()
				if calls != 0 {
					t.Fatalf("expired wait sent %d lookups", calls)
				}
				_, got, err := s.waitSession(t.Context(), nil, waitSessionArgs{SessionID: "retry", WaitSeconds: new(0)})
				if err != nil || got.Session.SessionID != "retry" || calls != 1 {
					t.Errorf("retry = %+v, %v, with %d lookups, want the live session and one lookup", got, err, calls)
				}
			})
		})
	}
}

// TestClientSetupKeepsContextError covers a factory that returns a context
// error while the call's context does not report it yet, as a credential store
// lock wait does when it ends at the deadline before the context timer runs.
func TestClientSetupKeepsContextError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		code connect.Code
	}{
		{name: "deadline", err: context.DeadlineExceeded, code: connect.CodeDeadlineExceeded},
		{name: "wrapped deadline", err: fmt.Errorf("load credentials: %w", context.DeadlineExceeded), code: connect.CodeDeadlineExceeded},
		{name: "cancellation", err: context.Canceled, code: connect.CodeCanceled},
		{name: "other error", err: errors.New("no credential"), code: connect.CodeUnauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var lookups atomic.Int32
			c := waitSessionTestClient(t, func(*http.Request) (*http.Response, error) {
				lookups.Add(1)
				return waitSessionResponse("test", sandrunv1.RequestState_REQUEST_STATE_RUNNING)
			})
			// The client with the error proves that setup stops at the error.
			s := New(Config{Client: func(context.Context) (*sandrun.Client, error) { return c, tc.err }})
			defer s.Close()

			for _, waitSeconds := range []*int{nil, new(0)} {
				_, _, err := s.waitSession(t.Context(), nil, waitSessionArgs{SessionID: "test", WaitSeconds: waitSeconds})
				if err == nil || !strings.HasPrefix(err.Error(), tc.code.String()+":") {
					t.Errorf("wait_session error = %v, want %s", err, tc.code)
				}
			}
			_, _, err := s.listSessions(t.Context(), nil, listSessionsArgs{})
			if err == nil || !strings.HasPrefix(err.Error(), tc.code.String()+":") {
				t.Errorf("list_sessions error = %v, want %s", err, tc.code)
			}
			if got := lookups.Load(); got != 0 {
				t.Errorf("client setup error sent %d lookups", got)
			}
		})
	}
}

func TestWaitSessionSharesSetupAndLookupDeadline(t *testing.T) {
	t.Parallel()
	const (
		toolCap   = 5 * time.Second
		setupTime = time.Second
	)
	for _, tc := range []struct {
		name        string
		waitSeconds *int
		callerLimit time.Duration
		state       sandrunv1.RequestState
		wantState   string
		wantCalls   int
		wantElapsed time.Duration
	}{
		{name: "default wait retains queued state", state: sandrunv1.RequestState_REQUEST_STATE_QUEUED, wantState: "queued", wantCalls: 2, wantElapsed: toolCap},
		{name: "positive wait retains starting state", waitSeconds: new(4), state: sandrunv1.RequestState_REQUEST_STATE_STARTING, wantState: "starting", wantCalls: 2, wantElapsed: 4 * time.Second},
		{name: "earlier caller deadline returns error after queued state", callerLimit: 4 * time.Second, state: sandrunv1.RequestState_REQUEST_STATE_QUEUED, wantCalls: 2, wantElapsed: 4 * time.Second},
		{name: "zero wait makes one lookup", waitSeconds: new(0), state: sandrunv1.RequestState_REQUEST_STATE_QUEUED, wantState: "queued", wantCalls: 1, wantElapsed: setupTime},
		{name: "running returns immediately", state: sandrunv1.RequestState_REQUEST_STATE_RUNNING, wantState: "running", wantCalls: 1, wantElapsed: setupTime},
		{name: "terminal returns immediately", state: sandrunv1.RequestState_REQUEST_STATE_FAILED, wantState: "failed", wantCalls: 1, wantElapsed: setupTime},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				budget := toolCap
				if tc.waitSeconds != nil && *tc.waitSeconds > 0 {
					budget = time.Duration(*tc.waitSeconds) * time.Second
				}
				ctx := t.Context()
				if tc.callerLimit > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.callerLimit)
					defer cancel()
					budget = min(budget, tc.callerLimit)
				}
				deadline := start.Add(budget)
				calls := 0
				c := waitSessionTestClient(t, func(r *http.Request) (*http.Response, error) {
					if got, ok := r.Context().Deadline(); !ok || !got.Equal(deadline) {
						t.Errorf("lookup deadline = %v (set %t), want %v", got, ok, deadline)
					}
					calls++
					if calls == 1 {
						return waitSessionResponse("test", tc.state)
					}
					<-r.Context().Done()
					return nil, r.Context().Err()
				})
				s := New(Config{maxWait: toolCap, Client: func(ctx context.Context) (*sandrun.Client, error) {
					if got, ok := ctx.Deadline(); !ok || !got.Equal(deadline) {
						t.Errorf("setup deadline = %v (set %t), want %v", got, ok, deadline)
					}
					time.Sleep(setupTime)
					return c, nil
				}})
				defer s.Close()

				_, got, err := s.waitSession(ctx, nil, waitSessionArgs{SessionID: "test", WaitSeconds: tc.waitSeconds})
				if tc.callerLimit > 0 {
					if err == nil || !strings.HasPrefix(err.Error(), "deadline_exceeded:") || got.Session.SessionID != "" {
						t.Errorf("wait_session = %+v, %v, want a caller deadline error", got, err)
					}
				} else if err != nil || got.Session.State != tc.wantState {
					t.Errorf("wait_session = %+v, %v, want %q state", got, err, tc.wantState)
				}
				if elapsed := time.Since(start); elapsed != tc.wantElapsed || calls != tc.wantCalls {
					t.Errorf("wait_session used %v and %d lookups, want %v and %d lookups", elapsed, calls, tc.wantElapsed, tc.wantCalls)
				}
			})
		})
	}
}

func TestWaitSessionDiscardsLookupFinishedAfterContextEnds(t *testing.T) {
	t.Parallel()
	const toolCap = 5 * time.Second
	for _, tc := range []struct {
		name        string
		waitSeconds *int
		cancel      bool
		code        connect.Code // zero value means success is expected
	}{
		{name: "zero wait success after deadline", waitSeconds: new(0), code: connect.CodeDeadlineExceeded},
		{name: "zero wait success after cancellation", waitSeconds: new(0), cancel: true, code: connect.CodeCanceled},
		{name: "zero wait on-time success", waitSeconds: new(0)},
		{name: "positive wait on-time success", waitSeconds: new(1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				// The context ends while the decoded response body closes, after the HTTP and
				// Connect layers have run their own context checks, so only waitSession can
				// discard the late success.
				c := waitSessionTestClient(t, func(*http.Request) (*http.Response, error) {
					res, err := waitSessionResponse("late", sandrunv1.RequestState_REQUEST_STATE_RUNNING)
					if err != nil {
						return nil, err
					}
					res.Body = closeHookBody{ReadCloser: res.Body, onClose: func() {
						switch {
						case tc.cancel:
							cancel()
						case tc.code != 0:
							time.Sleep(toolCap + time.Second)
						}
					}}
					return res, nil
				})
				s := New(Config{maxWait: toolCap, Client: func(context.Context) (*sandrun.Client, error) { return c, nil }})
				defer s.Close()

				_, got, err := s.waitSession(ctx, nil, waitSessionArgs{SessionID: "late", WaitSeconds: tc.waitSeconds})
				if tc.code == 0 {
					if err != nil || got.Session.SessionID != "late" {
						t.Errorf("wait_session = %+v, %v, want the live session", got, err)
					}
					return
				}
				if err == nil || !strings.HasPrefix(err.Error(), tc.code.String()+":") || got.Session.SessionID != "" {
					t.Errorf("wait_session = %+v, %v, want a %s error and no session", got, err, tc.code)
				}
			})
		})
	}
}

// TestWaitSessionSendsNoLookupAfterSetupDeadline covers client setup that
// returns a usable client at or after the effective deadline while the context
// timer has not run yet, so ctx.Err() is still nil. The caller's
// lateClockContext deadline is the effective deadline, so no local timer
// exists for it. The expired call must send no lookup.
func TestWaitSessionSendsNoLookupAfterSetupDeadline(t *testing.T) {
	t.Parallel()
	const (
		toolCap     = 5 * time.Second
		callerLimit = time.Second
	)
	for _, tc := range []struct {
		name        string
		waitSeconds *int
		setupAfter  time.Duration // time the client factory takes to return
		cancel      bool          // the caller cancels before setup returns
		wantCode    connect.Code  // zero value means the live session is expected
	}{
		{name: "zero wait setup at the deadline", waitSeconds: new(0), setupAfter: callerLimit, wantCode: connect.CodeDeadlineExceeded},
		{name: "zero wait setup after the deadline", waitSeconds: new(0), setupAfter: callerLimit + time.Nanosecond, wantCode: connect.CodeDeadlineExceeded},
		{name: "positive wait setup at the deadline", waitSeconds: new(2), setupAfter: callerLimit, wantCode: connect.CodeDeadlineExceeded},
		{name: "positive wait setup after the deadline", waitSeconds: new(2), setupAfter: callerLimit + time.Nanosecond, wantCode: connect.CodeDeadlineExceeded},
		{name: "default wait setup at the deadline", setupAfter: callerLimit, wantCode: connect.CodeDeadlineExceeded},
		{name: "zero wait setup before the deadline", waitSeconds: new(0), setupAfter: callerLimit - time.Nanosecond},
		{name: "positive wait setup before the deadline", waitSeconds: new(2), setupAfter: callerLimit - time.Nanosecond},
		{name: "zero wait caller cancellation", waitSeconds: new(0), setupAfter: callerLimit - time.Nanosecond, cancel: true, wantCode: connect.CodeCanceled},
		{name: "positive wait caller cancellation", waitSeconds: new(2), setupAfter: callerLimit - time.Nanosecond, cancel: true, wantCode: connect.CodeCanceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cancelCtx, cancel := context.WithCancel(t.Context())
				defer cancel()
				ctx := lateClockContext{Context: cancelCtx, deadline: time.Now().Add(callerLimit)}
				lookups := 0
				c := waitSessionTestClient(t, func(*http.Request) (*http.Response, error) {
					lookups++
					return waitSessionResponse("late", sandrunv1.RequestState_REQUEST_STATE_RUNNING)
				})
				s := New(Config{maxWait: toolCap, Client: func(context.Context) (*sandrun.Client, error) {
					if tc.cancel {
						cancel()
					}
					time.Sleep(tc.setupAfter)
					return c, nil
				}})
				defer s.Close()

				_, got, err := s.waitSession(ctx, nil, waitSessionArgs{SessionID: "late", WaitSeconds: tc.waitSeconds})
				// Let a setup that outlives the call finish before counting lookups.
				time.Sleep(tc.setupAfter)
				synctest.Wait()
				if tc.wantCode == 0 {
					if err != nil || got.Session.SessionID != "late" || lookups != 1 {
						t.Errorf("wait_session = %+v, %v, with %d lookups, want the live session and one lookup", got, err, lookups)
					}
					return
				}
				if err == nil || !strings.HasPrefix(err.Error(), tc.wantCode.String()+":") || got.Session.SessionID != "" {
					t.Errorf("wait_session = %+v, %v, want a %s error and no session", got, err, tc.wantCode)
				}
				if lookups != 0 {
					t.Errorf("expired wait sent %d lookups, want none", lookups)
				}
			})
		})
	}
}

// TestWaitSessionRejectsLookupHandledAtDeadline covers a lookup that is
// handled at or after the effective deadline while the context timer has not
// run yet, so ctx.Err() is still nil. The caller's lateClockContext deadline
// is earlier than the tool wait, so no local timer exists for it.
func TestWaitSessionRejectsLookupHandledAtDeadline(t *testing.T) {
	t.Parallel()
	const (
		toolCap       = 5 * time.Second
		callerLimit   = time.Second
		peerErrorCode = connect.CodeInternal
	)
	for _, tc := range []struct {
		name        string
		waitSeconds *int
		handleAfter time.Duration // time the transport takes to answer
		fail        bool          // the transport answers with a peer error
		wantCode    connect.Code  // zero value means the live session is expected
	}{
		{name: "zero wait success before the deadline", waitSeconds: new(0), handleAfter: callerLimit - time.Nanosecond},
		{name: "zero wait success at the deadline", waitSeconds: new(0), handleAfter: callerLimit, wantCode: connect.CodeDeadlineExceeded},
		{name: "zero wait success after the deadline", waitSeconds: new(0), handleAfter: callerLimit + time.Nanosecond, wantCode: connect.CodeDeadlineExceeded},
		{name: "zero wait peer error before the deadline", waitSeconds: new(0), handleAfter: callerLimit - time.Nanosecond, fail: true, wantCode: peerErrorCode},
		{name: "zero wait peer error at the deadline", waitSeconds: new(0), handleAfter: callerLimit, fail: true, wantCode: connect.CodeDeadlineExceeded},
		{name: "positive wait first reply at the deadline", waitSeconds: new(1), handleAfter: callerLimit, wantCode: connect.CodeDeadlineExceeded},
		{name: "positive wait first reply before the deadline", waitSeconds: new(1), handleAfter: callerLimit - time.Nanosecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := lateClockContext{Context: t.Context(), deadline: time.Now().Add(callerLimit)}
				c := waitSessionTestClient(t, func(*http.Request) (*http.Response, error) {
					time.Sleep(tc.handleAfter)
					if tc.fail {
						return waitSessionErrorResponse(peerErrorCode)
					}
					// A RUNNING session ends a positive wait at once, so an accepted
					// on-time reply is the only way for the session to be returned.
					return waitSessionResponse("late", sandrunv1.RequestState_REQUEST_STATE_RUNNING)
				})
				s := New(Config{maxWait: toolCap, Client: func(context.Context) (*sandrun.Client, error) { return c, nil }})
				defer s.Close()

				_, got, err := s.waitSession(ctx, nil, waitSessionArgs{SessionID: "late", WaitSeconds: tc.waitSeconds})
				if tc.wantCode == 0 {
					if err != nil || got.Session.SessionID != "late" {
						t.Errorf("wait_session = %+v, %v, want the live session", got, err)
					}
					return
				}
				if err == nil || !strings.HasPrefix(err.Error(), tc.wantCode.String()+":") || got.Session.SessionID != "" {
					t.Errorf("wait_session = %+v, %v, want a %s error and no session", got, err, tc.wantCode)
				}
			})
		})
	}
}

// TestWaitSessionPeerDeadlineKeepsLastState covers the end of a positive
// wait_session wait against a peer that enforces the advertised timeout or
// reports its own deadline. The positive wait advertises the remaining time
// rounded up, so the tool deadline always ends before the peer's timeout.
func TestWaitSessionPeerDeadlineKeepsLastState(t *testing.T) {
	t.Parallel()
	const (
		// The default wait. Lookup 1 answers at once and lookup 2 starts after
		// the 2 s poll interval, with 500.5 ms left (advertised as 500 ms).
		toolCap      = 2*time.Second + 500*time.Millisecond + 500*time.Microsecond
		pollInterval = 2 * time.Second
	)
	for _, tc := range []struct {
		name        string
		callerLimit time.Duration // zero means no caller deadline
		cancelAfter time.Duration // zero means no caller cancellation
		noState     bool          // lookup 1 omits the dev session
		wantHeader  string        // timeout of lookup 2, checked when set
		lookup2     func(r *http.Request) (*http.Response, error)
		wantState   string // empty means an error is expected
		wantCode    connect.Code
	}{
		{
			name:       "peer enforces the advertised timeout",
			wantHeader: "501",
			lookup2:    enforceAdvertisedTimeout,
			wantState:  "queued",
		},
		{
			name: "unrelated peer deadline in the final millisecond",
			lookup2: func(*http.Request) (*http.Response, error) {
				time.Sleep(500 * time.Millisecond)
				return waitSessionErrorResponse(connect.CodeDeadlineExceeded)
			},
			wantCode: connect.CodeDeadlineExceeded,
		},
		{
			name: "ordinary local deadline",
			lookup2: func(r *http.Request) (*http.Response, error) {
				<-r.Context().Done()
				return nil, r.Context().Err()
			},
			wantState: "queued",
		},
		{
			name: "peer deadline well before the budget",
			lookup2: func(*http.Request) (*http.Response, error) {
				time.Sleep(100 * time.Millisecond)
				return waitSessionErrorResponse(connect.CodeDeadlineExceeded)
			},
			wantCode: connect.CodeDeadlineExceeded,
		},
		{
			name: "unrelated peer error within the rounding slack",
			lookup2: func(*http.Request) (*http.Response, error) {
				time.Sleep(500 * time.Millisecond)
				return waitSessionErrorResponse(connect.CodeInternal)
			},
			wantCode: connect.CodeInternal,
		},
		{
			// The caller's deadline is 0.2 ms before the tool deadline, so the
			// wait does not own it and does not round the timeout up.
			name:        "earlier caller deadline within one millisecond",
			callerLimit: toolCap - 200*time.Microsecond,
			wantHeader:  "500",
			lookup2:     enforceAdvertisedTimeout,
			wantCode:    connect.CodeDeadlineExceeded,
		},
		{
			name:        "caller cancellation",
			cancelAfter: pollInterval + 100*time.Millisecond,
			lookup2:     enforceAdvertisedTimeout,
			wantCode:    connect.CodeCanceled,
		},
		{
			name:     "expiry without an observed state",
			noState:  true,
			lookup2:  enforceAdvertisedTimeout,
			wantCode: connect.CodeDeadlineExceeded,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				if tc.callerLimit > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.callerLimit)
					defer cancel()
				}
				if tc.cancelAfter > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithCancel(ctx)
					defer cancel()
					defer time.AfterFunc(tc.cancelAfter, cancel).Stop()
				}
				start := time.Now()
				calls := 0
				c := waitSessionTestClient(t, func(r *http.Request) (*http.Response, error) {
					calls++
					if calls == 1 {
						if tc.noState {
							return waitSessionEmptyResponse()
						}
						return waitSessionResponse("test", sandrunv1.RequestState_REQUEST_STATE_QUEUED)
					}
					if got := time.Since(start); got != pollInterval {
						t.Errorf("lookup %d started at %v, want %v", calls, got, pollInterval)
					}
					if got := r.Header.Get("Connect-Timeout-Ms"); tc.wantHeader != "" && got != tc.wantHeader {
						t.Errorf("Connect-Timeout-Ms = %q, want %q", got, tc.wantHeader)
					}
					return tc.lookup2(r)
				})
				s := New(Config{maxWait: toolCap, Client: func(context.Context) (*sandrun.Client, error) { return c, nil }})
				defer s.Close()

				_, got, err := s.waitSession(ctx, nil, waitSessionArgs{SessionID: "test"})
				if tc.wantState != "" {
					if err != nil || got.Session.State != tc.wantState {
						t.Errorf("wait_session = %+v, %v, want the %q state", got, err, tc.wantState)
					}
					return
				}
				if err == nil || !strings.HasPrefix(err.Error(), tc.wantCode.String()+":") || got.Session.SessionID != "" {
					t.Errorf("wait_session = %+v, %v, want a %s error and no session", got, err, tc.wantCode)
				}
			})
		})
	}
}

// lateClockContext is a live context whose deadline has passed, as when a
// lookup finishes after the deadline but before the context's timer runs.
type lateClockContext struct {
	context.Context
	deadline time.Time
}

func (c lateClockContext) Deadline() (time.Time, bool) { return c.deadline, true }

func TestWaitDeadlineReached(t *testing.T) {
	t.Parallel()
	peerTimeout := connect.NewWireError(connect.CodeDeadlineExceeded, errors.New("deadline"))
	for _, tc := range []struct {
		name     string
		ctx      func(t *testing.T, deadline time.Time) context.Context
		deadline time.Time
		err      error
		want     bool
	}{
		{
			name:     "absolute deadline passed and local timer not yet fired",
			deadline: time.Now().Add(-time.Millisecond),
			ctx: func(t *testing.T, deadline time.Time) context.Context {
				return lateClockContext{Context: t.Context(), deadline: deadline}
			},
			err:  context.DeadlineExceeded,
			want: true,
		},
		{
			name:     "peer deadline just before the local deadline",
			deadline: time.Now().Add(peerDeadlineSlack / 2),
			ctx: func(t *testing.T, deadline time.Time) context.Context {
				return lateClockContext{Context: t.Context(), deadline: deadline}
			},
			err: peerTimeout,
		},
		{
			name:     "other deadline error before the local deadline",
			deadline: time.Now().Add(time.Minute),
			ctx: func(t *testing.T, deadline time.Time) context.Context {
				return lateClockContext{Context: t.Context(), deadline: deadline}
			},
			err: context.DeadlineExceeded,
		},
		{
			name:     "peer deadline well before the local deadline",
			deadline: time.Now().Add(time.Minute),
			ctx: func(t *testing.T, deadline time.Time) context.Context {
				return lateClockContext{Context: t.Context(), deadline: deadline}
			},
			err: peerTimeout,
		},
		{
			name:     "earlier caller deadline within the slack",
			deadline: time.Now().Add(peerDeadlineSlack / 2),
			ctx: func(t *testing.T, deadline time.Time) context.Context {
				return lateClockContext{Context: t.Context(), deadline: deadline.Add(-peerDeadlineSlack / 4)}
			},
			err: peerTimeout,
		},
		{
			name:     "unrelated error at the deadline",
			deadline: time.Now().Add(-time.Millisecond),
			ctx: func(t *testing.T, deadline time.Time) context.Context {
				return lateClockContext{Context: t.Context(), deadline: deadline}
			},
			err: connect.NewWireError(connect.CodeInternal, errors.New("internal")),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := waitDeadlineReached(tc.ctx(t, tc.deadline), tc.deadline, tc.err); got != tc.want {
				t.Errorf("waitDeadlineReached = %t, want %t", got, tc.want)
			}
		})
	}
}

func waitSessionErrorResponse(code connect.Code) (*http.Response, error) {
	status := http.StatusInternalServerError
	if code == connect.CodeDeadlineExceeded {
		status = http.StatusRequestTimeout
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"code":"` + code.String() + `","message":"peer"}`)),
	}, nil
}

// enforceAdvertisedTimeout answers like a peer that ends the call when the
// Connect-Timeout-Ms of the request passes.
func enforceAdvertisedTimeout(r *http.Request) (*http.Response, error) {
	ms, err := strconv.ParseInt(r.Header.Get("Connect-Timeout-Ms"), 10, 64)
	if err != nil {
		return nil, err
	}
	select {
	case <-time.After(time.Duration(ms) * time.Millisecond):
		return waitSessionErrorResponse(connect.CodeDeadlineExceeded)
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

// closeHookBody runs onClose when the response body closes.
type closeHookBody struct {
	io.ReadCloser
	onClose func()
}

func (b closeHookBody) Close() error {
	err := b.ReadCloser.Close()
	b.onClose()
	return err
}

func waitSessionTestClient(t *testing.T, transport toolDeadlineTransport) *sandrun.Client {
	t.Helper()
	c, err := sandrun.New(sandrun.Options{BaseURL: "http://sandrun.test", APIKey: "test-key", HTTPClient: &http.Client{Transport: transport}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func waitSessionResponse(id string, state sandrunv1.RequestState) (*http.Response, error) {
	return waitSessionMessage(&sandrunv1.GetDevSessionResponse{DevSession: &sandrunv1.DevSession{DevSessionId: id, State: state}})
}

func waitSessionEmptyResponse() (*http.Response, error) {
	return waitSessionMessage(&sandrunv1.GetDevSessionResponse{})
}

func waitSessionMessage(msg *sandrunv1.GetDevSessionResponse) (*http.Response, error) {
	body, err := proto.Marshal(msg)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/proto"}},
		Body:       io.NopCloser(bytes.NewReader(body)),
	}, nil
}
