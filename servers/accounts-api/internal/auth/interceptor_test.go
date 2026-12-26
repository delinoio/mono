// SPDX-License-Identifier: FSL-1.1-ALv2

package auth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/accounts-api/internal/auth"
	"github.com/delinoio/mono/servers/accounts-api/internal/auth/authtest"
)

const testProcedure = "/" + accountsv1connect.UsageServiceName + "/Probe"

// lockedBuffer is a log sink that the interceptor and the test share.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// heldKeySet serves the key set of an issuer only after release is closed,
// so that callers with an uncached key wait for the shared fetch.
type heldKeySet struct {
	url     string
	started chan struct{}
	release chan struct{}
}

func newHeldKeySet(t *testing.T, iss *authtest.Issuer) *heldKeySet {
	t.Helper()
	held := &heldKeySet{started: make(chan struct{}, 16), release: make(chan struct{})}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		held.started <- struct{}{}
		select {
		case <-held.release:
		case <-r.Context().Done():
			return
		}
		resp, err := http.Get(iss.JWKSURL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(server.Close)
	held.url = server.URL
	return held
}

// outcomes records the error that the authentication interceptor returned
// for each request, keyed by the X-Case header.
//
// The Go HTTP server does not always notice a closed client connection while
// a handler waits, so a test ends the request context of a case itself through
// the context hook of the case; the interceptor under test sees that context
// as the context of the caller.
type outcomes struct {
	mu      sync.Mutex
	results map[string]error
	done    map[string]chan struct{}
	hooks   map[string]func(context.Context) context.Context
}

func newOutcomes(cases ...string) *outcomes {
	o := &outcomes{results: map[string]error{}, done: map[string]chan struct{}{}, hooks: map[string]func(context.Context) context.Context{}}
	for _, c := range cases {
		o.done[c] = make(chan struct{})
	}
	return o
}

func (o *outcomes) Interceptor() connect.Interceptor {
	return connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			name := req.Header().Get("X-Case")
			if hook := o.hooks[name]; hook != nil {
				ctx = hook(ctx)
			}
			resp, err := next(ctx, req)
			o.mu.Lock()
			o.results[name] = err
			o.mu.Unlock()
			close(o.done[name])
			return resp, err
		}
	})
}

func (o *outcomes) wait(t *testing.T, name string) error {
	t.Helper()
	select {
	case <-o.done[name]:
	case <-time.After(10 * time.Second):
		t.Fatalf("interceptor did not return for %q", name)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.results[name]
}

func newProbeClient(t *testing.T, validator auth.Validator, logger *slog.Logger, o *outcomes) *connect.Client[emptypb.Empty, emptypb.Empty] {
	t.Helper()
	interceptor := auth.NewInterceptor(validator, auth.DefaultPolicy, authtest.Audience, logger)
	handler := connect.NewUnaryHandler(testProcedure,
		func(context.Context, *connect.Request[emptypb.Empty]) (*connect.Response[emptypb.Empty], error) {
			return connect.NewResponse(&emptypb.Empty{}), nil
		},
		// The recorder is outermost so that it sees the interceptor's error.
		connect.WithInterceptors(o.Interceptor(), interceptor))
	mux := http.NewServeMux()
	mux.Handle(testProcedure, handler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return connect.NewClient[emptypb.Empty, emptypb.Empty](server.Client(), server.URL+testProcedure)
}

func probeRequest(name, token string) *connect.Request[emptypb.Empty] {
	req := connect.NewRequest(&emptypb.Empty{})
	req.Header().Set("X-Case", name)
	req.Header().Set("Authorization", "Bearer "+token)
	return req
}

// mergeCancel returns a context that ends when ctx or other ends.
func mergeCancel(ctx, other context.Context) context.Context {
	merged, cancel := context.WithCancelCause(ctx)
	context.AfterFunc(other, func() { cancel(other.Err()) })
	return merged
}

func codeOf(t *testing.T, err error) connect.Code {
	t.Helper()
	if err == nil {
		t.Fatal("error = nil, want a Connect error")
	}
	return connect.CodeOf(err)
}

func TestInterceptorKeepsCallerStatusWhileWaitingForKeyRefresh(t *testing.T) {
	t.Parallel()
	iss := authtest.NewIssuer(t)
	held := newHeldKeySet(t, iss)
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	validator := auth.NewLogtoValidator(auth.LogtoConfig{
		Issuer: iss.URL, Audience: authtest.Audience, JWKSURL: held.url,
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	o := newOutcomes("canceled", "deadline", "survivor")
	canceledCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Each waiter has its own signal: the deadline call can end before the
	// canceled call reaches its hook.
	canceledReady := make(chan struct{}, 1)
	deadlineReady := make(chan struct{}, 1)
	o.hooks["canceled"] = func(ctx context.Context) context.Context {
		canceledReady <- struct{}{}
		return mergeCancel(ctx, canceledCtx)
	}
	o.hooks["deadline"] = func(ctx context.Context) context.Context {
		deadlineReady <- struct{}{}
		ctx, cancelDeadline := context.WithTimeout(ctx, 300*time.Millisecond)
		t.Cleanup(cancelDeadline)
		return ctx
	}
	client := newProbeClient(t, validator, logger, o)
	token := iss.MachineToken(t, "app-1", auth.ScopeReportUsage)
	// This cleanup runs before the probe server closes, so that a failed test
	// does not wait for the requests that still wait for the key set.
	releaseKeys := sync.OnceFunc(func() { close(held.release) })
	t.Cleanup(releaseKeys)

	// The survivor starts the shared fetch and keeps waiting for it.
	survivorErr := make(chan error, 1)
	go func() {
		_, err := client.CallUnary(context.Background(), probeRequest("survivor", token))
		survivorErr <- err
	}()
	select {
	case <-held.started:
	case err := <-survivorErr:
		t.Fatalf("survivor call returned before the key set fetch started: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the key set fetch did not start")
	}

	// Both waiters reach the wait; then one caller cancels and the other one's
	// deadline expires. The survivor keeps waiting.
	canceledErr := make(chan error, 1)
	go func() {
		_, err := client.CallUnary(context.Background(), probeRequest("canceled", token))
		canceledErr <- err
	}()
	deadlineErr := make(chan error, 1)
	go func() {
		_, err := client.CallUnary(context.Background(), probeRequest("deadline", token))
		deadlineErr <- err
	}()
	if err := awaitHook(canceledReady, canceledErr, 10*time.Second); err != nil {
		t.Fatalf("canceled %v", err)
	}
	if err := awaitHook(deadlineReady, deadlineErr, 10*time.Second); err != nil {
		t.Fatalf("deadline %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	if got := codeOf(t, o.wait(t, "canceled")); got != connect.CodeCanceled {
		t.Errorf("canceled waiter code = %v, want %v", got, connect.CodeCanceled)
	}
	if got := codeOf(t, o.wait(t, "deadline")); got != connect.CodeDeadlineExceeded {
		t.Errorf("deadline waiter code = %v, want %v", got, connect.CodeDeadlineExceeded)
	}
	<-canceledErr
	<-deadlineErr
	if strings.Contains(logs.String(), "auth_rejected") {
		t.Errorf("logs contain auth_rejected for a waiter that left:\n%s", logs.String())
	}

	// The shared refresh continues: the remaining waiter completes.
	releaseKeys()
	if err := o.wait(t, "survivor"); err != nil {
		t.Fatalf("survivor interceptor error = %v", err)
	}
	if err := <-survivorErr; err != nil {
		t.Fatalf("survivor call error = %v", err)
	}
	if strings.Contains(logs.String(), "auth_rejected") {
		t.Errorf("logs contain auth_rejected:\n%s", logs.String())
	}
}

// endingContext runs end inside the first Done call. The key lookup makes that
// call when it starts to wait for the shared key set fetch.
type endingContext struct {
	context.Context
	once sync.Once
	end  func()
}

func (c *endingContext) Done() <-chan struct{} {
	c.once.Do(c.end)
	return c.Context.Done()
}

func TestInterceptorKeepsCallerStatusWhenSharedFetchFailureIsReady(t *testing.T) {
	t.Parallel()
	// The key lookup picks at random when the context of the caller and the
	// shared fetch result are both ready, so each case repeats to cover both
	// picks.
	const repetitions = 10
	for _, tc := range []struct {
		name string
		want connect.Code
	}{
		{"canceled", connect.CodeCanceled},
		{"deadline", connect.CodeDeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for range repetitions {
				iss := authtest.NewIssuer(t)
				fetchBegan := make(chan struct{})
				var markBegan sync.Once
				release := make(chan struct{})
				fetched := make(chan struct{}, 16)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					markBegan.Do(func() { close(fetchBegan) })
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
					w.WriteHeader(http.StatusServiceUnavailable)
					fetched <- struct{}{}
				}))
				releaseFetch := sync.OnceFunc(func() { close(release) })
				t.Cleanup(server.Close)
				t.Cleanup(releaseFetch)

				logs := &lockedBuffer{}
				logger := slog.New(slog.NewJSONHandler(logs, nil))
				validator := auth.NewLogtoValidator(auth.LogtoConfig{
					Issuer: iss.URL, Audience: authtest.Audience, JWKSURL: server.URL,
					Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
				})
				o := newOutcomes("live", "waiter")
				o.hooks["waiter"] = func(ctx context.Context) context.Context {
					var end func()
					if tc.want == connect.CodeDeadlineExceeded {
						var cancelDeadline context.CancelFunc
						ctx, cancelDeadline = context.WithTimeout(ctx, 50*time.Millisecond)
						t.Cleanup(cancelDeadline)
						end = func() { <-ctx.Done() }
					} else {
						var cancel context.CancelFunc
						ctx, cancel = context.WithCancel(ctx)
						t.Cleanup(cancel)
						end = cancel
					}
					return &endingContext{Context: ctx, end: func() {
						// The live caller started the fetch. End the waiter,
						// finish the fetch with a failure and let the result
						// reach the waiters before the waiter resumes.
						<-fetchBegan
						end()
						releaseFetch()
						<-fetched
						time.Sleep(50 * time.Millisecond)
					}}
				}
				client := newProbeClient(t, validator, logger, o)
				token := iss.MachineToken(t, "app-1", auth.ScopeReportUsage)

				liveErr := make(chan error, 1)
				go func() {
					_, err := client.CallUnary(context.Background(), probeRequest("live", token))
					liveErr <- err
				}()
				select {
				case <-fetchBegan:
				case err := <-liveErr:
					t.Fatalf("live call returned before the key set fetch started: %v", err)
				case <-time.After(10 * time.Second):
					t.Fatal("the key set fetch did not start")
				}
				waiterErr := make(chan error, 1)
				go func() {
					_, err := client.CallUnary(context.Background(), probeRequest("waiter", token))
					waiterErr <- err
				}()
				if got := codeOf(t, o.wait(t, "waiter")); got != tc.want {
					t.Fatalf("waiter code = %v, want %v", got, tc.want)
				}
				<-waiterErr
				// The live caller keeps the ordinary authentication failure
				// of the shared fetch.
				if got := codeOf(t, o.wait(t, "live")); got != connect.CodeUnauthenticated {
					t.Fatalf("live code = %v, want %v", got, connect.CodeUnauthenticated)
				}
				<-liveErr
				// Only the live caller has a rejection record.
				if got := strings.Count(logs.String(), "auth_rejected"); got != 1 {
					t.Fatalf("auth_rejected records = %d, want 1:\n%s", got, logs.String())
				}
			}
		})
	}
}

func TestInterceptorRejectsInvalidTokensWithUnauthenticated(t *testing.T) {
	t.Parallel()
	iss := authtest.NewIssuer(t)
	other := authtest.NewIssuer(t)
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	o := newOutcomes("garbage", "other-key")
	client := newProbeClient(t, newValidator(iss), logger, o)

	_, err := client.CallUnary(context.Background(), probeRequest("garbage", "not-a-jwt"))
	if got := connect.CodeOf(err); got != connect.CodeUnauthenticated {
		t.Fatalf("garbage code = %v, want %v", got, connect.CodeUnauthenticated)
	}
	_, err = client.CallUnary(context.Background(), probeRequest("other-key", other.MachineToken(t, "app-1", auth.ScopeReportUsage)))
	if got := connect.CodeOf(err); got != connect.CodeUnauthenticated {
		t.Fatalf("other key code = %v, want %v", got, connect.CodeUnauthenticated)
	}
	if got := strings.Count(logs.String(), "auth_rejected"); got != 2 {
		t.Errorf("auth_rejected records = %d, want 2:\n%s", got, logs.String())
	}
}

func TestInterceptorKeepsUnauthenticatedWhenFetchTimesOut(t *testing.T) {
	t.Parallel()
	iss := authtest.NewIssuer(t)
	held := newHeldKeySet(t, iss)
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	// The HTTP client gives up before the caller does, so the validator error
	// wraps a deadline that is not the caller's.
	validator := auth.NewLogtoValidator(auth.LogtoConfig{
		Issuer: iss.URL, Audience: authtest.Audience, JWKSURL: held.url,
		Client: &http.Client{Timeout: 50 * time.Millisecond},
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	o := newOutcomes("fetch-timeout")
	client := newProbeClient(t, validator, logger, o)

	_, err := client.CallUnary(context.Background(), probeRequest("fetch-timeout", iss.MachineToken(t, "app-1", auth.ScopeReportUsage)))
	if got := connect.CodeOf(err); got != connect.CodeUnauthenticated {
		t.Fatalf("code = %v, want %v", got, connect.CodeUnauthenticated)
	}
	if !strings.Contains(logs.String(), "auth_rejected") {
		t.Errorf("logs lack auth_rejected:\n%s", logs.String())
	}
}

// An auth_rejected record names a user only: the subject of a
// machine-to-machine token is a Logto application ID.
func TestInterceptorRejectionUserID(t *testing.T) {
	t.Parallel()
	iss := authtest.NewIssuer(t)
	machine := iss.MachineToken(t, "app-1", auth.ScopeBilling)
	user := iss.UserToken(t, "user-1")
	// The same two tokens take each path; the policy decides which check
	// rejects them.
	noPolicy := auth.Policy{}
	wrongKindForMachine := auth.Policy{accountsv1connect.UsageServiceName: {Scope: auth.ScopeBilling, Kind: auth.TokenKindUser}}
	wrongKindForUser := auth.Policy{accountsv1connect.UsageServiceName: {Scope: auth.ScopeBilling, Kind: auth.TokenKindMachineToMachine}}
	for _, tc := range []struct {
		name   string
		policy auth.Policy
		token  string
		code   connect.Code
		reason auth.RejectReason
		userID string
	}{
		{"machine no_policy", noPolicy, machine, connect.CodePermissionDenied, auth.RejectNoPolicy, ""},
		{"machine token_kind", wrongKindForMachine, machine, connect.CodePermissionDenied, auth.RejectTokenKind, ""},
		{"machine missing_scope", auth.DefaultPolicy, machine, connect.CodePermissionDenied, auth.RejectMissingScope, ""},
		{"user no_policy", noPolicy, user, connect.CodePermissionDenied, auth.RejectNoPolicy, "user-1"},
		{"user token_kind", wrongKindForUser, user, connect.CodePermissionDenied, auth.RejectTokenKind, "user-1"},
		{"user missing_scope", auth.Policy{accountsv1connect.UsageServiceName: {Scope: auth.ScopeReportUsage, Kind: auth.TokenKindUser}}, user, connect.CodePermissionDenied, auth.RejectMissingScope, "user-1"},
		{"missing token", auth.DefaultPolicy, "", connect.CodeUnauthenticated, auth.RejectMissingToken, ""},
		{"invalid signature", auth.DefaultPolicy, authtest.NewIssuer(t).UserToken(t, "user-1"), connect.CodeUnauthenticated, auth.RejectSignature, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := &lockedBuffer{}
			interceptor := auth.NewInterceptor(newValidator(iss), tc.policy, authtest.Audience, slog.New(slog.NewJSONHandler(logs, nil)))
			mux := http.NewServeMux()
			mux.Handle(testProcedure, connect.NewUnaryHandler(testProcedure,
				func(context.Context, *connect.Request[emptypb.Empty]) (*connect.Response[emptypb.Empty], error) {
					return connect.NewResponse(&emptypb.Empty{}), nil
				}, connect.WithInterceptors(interceptor)))
			server := httptest.NewServer(mux)
			defer server.Close()
			client := connect.NewClient[emptypb.Empty, emptypb.Empty](server.Client(), server.URL+testProcedure)

			_, err := client.CallUnary(context.Background(), probeRequest(tc.name, tc.token))
			if got := codeOf(t, err); got != tc.code {
				t.Fatalf("code = %v, want %v", got, tc.code)
			}
			var record struct {
				Msg    string  `json:"msg"`
				Reason string  `json:"reason"`
				UserID *string `json:"user_id"`
			}
			// Unmarshal fails when there is more than one record.
			if err := json.Unmarshal([]byte(logs.String()), &record); err != nil {
				t.Fatalf("logs are not one record: %v\n%s", err, logs.String())
			}
			if record.Msg != "auth_rejected" || record.Reason != string(tc.reason) || record.UserID == nil || *record.UserID != tc.userID {
				t.Errorf("record = %s, want auth_rejected with reason %q and user_id %q", logs.String(), tc.reason, tc.userID)
			}
		})
	}
}
