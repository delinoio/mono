// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// errLocalCredTestSentinel is the error that the test token sources return.
var errLocalCredTestSentinel = errors.New("local credential store unavailable")

// localCredFixtureDeadline bounds every wait in the fixtures that expect an SDK
// phase deadline (the setup window or the authorization window) to end the
// wait. It must stay longer than each SDK phase timeout that a test sets, so
// that the SDK deadline fires first. When the SDK deadline is missing, the
// fixture fails at this deadline with errLocalCredFixtureDeadline and does not
// wait until the go test timeout.
const localCredFixtureDeadline = 10 * time.Second

// errLocalCredFixtureDeadline is the cancel cause of a fixture deadline. It is
// distinct from every error that the SDK produces, so a failure caused by a
// missing SDK phase deadline is not mistaken for an SDK result.
var errLocalCredFixtureDeadline = errors.New("fixture deadline: the SDK phase deadline did not end the operation")

// localCredFixtureContext returns a caller context that the fixture deadline
// ends with errLocalCredFixtureDeadline as its cause.
func localCredFixtureContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeoutCause(t.Context(), localCredFixtureDeadline, errLocalCredFixtureDeadline)
}

// localCredWaitPhaseDeadline blocks until ctx ends, which an SDK phase deadline
// or a caller cancellation does. It returns errLocalCredFixtureDeadline when
// ctx is still live after the fixture deadline.
func localCredWaitPhaseDeadline(ctx context.Context, deadline time.Duration) error {
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil
	case <-timer.C:
		return errLocalCredFixtureDeadline
	}
}

// requireFixtureDeadlineNotHit fails the test when the caller context ended at
// the fixture deadline.
func requireFixtureDeadlineNotHit(t *testing.T, ctx context.Context) {
	t.Helper()
	if errors.Is(context.Cause(ctx), errLocalCredFixtureDeadline) {
		t.Fatalf("%v", errLocalCredFixtureDeadline)
	}
}

func TestLocalCredWaitPhaseDeadlineReportsMissingSDKDeadline(t *testing.T) {
	t.Parallel()
	// A context without any SDK phase deadline never ends: the wait fails at
	// its own fixture deadline with the distinct diagnostic.
	if err := localCredWaitPhaseDeadline(context.Background(), 20*time.Millisecond); !errors.Is(err, errLocalCredFixtureDeadline) {
		t.Fatalf("wait without an SDK deadline = %v, want the fixture deadline", err)
	}
	// With an SDK phase deadline that is shorter than the fixture deadline,
	// the wait ends without an error and the context keeps the SDK cause.
	ctx, cancel := context.WithTimeoutCause(context.Background(), 5*time.Millisecond, errSetupTimeout)
	defer cancel()
	if err := localCredWaitPhaseDeadline(ctx, localCredFixtureDeadline); err != nil {
		t.Fatalf("wait with an SDK deadline = %v, want nil", err)
	}
	if cause := context.Cause(ctx); cause != errSetupTimeout {
		t.Fatalf("context cause = %v, want the setup timeout", cause)
	}
}

// localCredTokenSource is a token source whose behavior a test controls. The
// call numbers start at 1 and count every call, including those of requests
// that the SDK sends after the one under test.
type localCredTokenSource struct {
	mu    sync.Mutex
	calls int
	// failFrom and failTo select the calls (inclusive) that fail; zero means
	// no call fails.
	failFrom, failTo int
	// empty makes a failing call return an empty token instead of an error.
	empty bool
	// onFail, when set, replaces the error of a failing call.
	onFail func(context.Context) error
}

func (ts *localCredTokenSource) fn(ctx context.Context) (string, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.calls++
	if ts.failFrom != 0 && ts.calls >= ts.failFrom && ts.calls <= ts.failTo {
		if ts.empty {
			return "", nil
		}
		if ts.onFail != nil {
			return "", ts.onFail(ctx)
		}
		return "", errLocalCredTestSentinel
	}
	return testAPIKey, nil
}

func (ts *localCredTokenSource) callCount() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.calls
}

// localCredClient builds an automatic-transport client that authenticates
// with ts.
func localCredClient(t *testing.T, cp *fakeCP, tr Transport, ts *localCredTokenSource) *Client {
	t.Helper()
	c, err := New(Options{BaseURL: cp.srv.URL, TokenSource: ts.fn, OrganizationID: cp.orgID, Transport: tr})
	if err != nil {
		t.Fatal(err)
	}
	c.timing = testTiming()
	c.p2p.settingEngine = loopbackSettingEngine
	return c
}

func localCredExecOnce(s *Sandbox, ctx context.Context) (*ExecResult, error) {
	return s.Exec(ctx, ExecParams{Command: []string{"run"}})
}

func TestLocalCredentialFailureEndsOperationAndKeepsPeerRouting(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// failCall is the token source call that fails: 1 is GetIceServers,
		// 2 is OpenSession.
		failCall     int
		empty        bool
		setupExpires bool
	}{
		{name: "callback error on GetIceServers", failCall: 1},
		{name: "empty token on GetIceServers", failCall: 1, empty: true},
		{name: "callback error on OpenSession", failCall: 2},
		{name: "empty token on OpenSession", failCall: 2, empty: true},
		{name: "setup expires in GetIceServers callback", failCall: 1, setupExpires: true},
		{name: "setup expires in OpenSession callback", failCall: 2, setupExpires: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = func(_ []string, e *fakeExec) { e.finish(exitedEvent(3)) }
			ts := &localCredTokenSource{failFrom: tc.failCall, failTo: tc.failCall, empty: tc.empty}
			c := localCredClient(t, cp, TransportAuto, ts)
			if tc.setupExpires {
				c.timing.p2pOpenTimeout = 500 * time.Millisecond
				ts.onFail = func(ctx context.Context) error {
					if err := localCredWaitPhaseDeadline(ctx, localCredFixtureDeadline); err != nil {
						t.Errorf("token source context: %v", err)
						return err
					}
					if cause := context.Cause(ctx); cause != errSetupTimeout {
						t.Errorf("token source context cause = %v, want setup timeout", cause)
					}
					return errLocalCredTestSentinel
				}
			}
			s := cp.handle(t, c)
			before := s.Transport()

			if c.timing.p2pOpenTimeout >= localCredFixtureDeadline {
				t.Fatalf("setup window %v is not shorter than the fixture deadline %v", c.timing.p2pOpenTimeout, localCredFixtureDeadline)
			}
			ctx, cancel := localCredFixtureContext(t)
			defer cancel()
			_, err := localCredExecOnce(s, ctx)
			requireFixtureDeadlineNotHit(t, ctx)
			if err == nil {
				t.Fatal("exec succeeded although the token source failed")
			}
			if !tc.empty && !errors.Is(err, errLocalCredTestSentinel) {
				t.Fatalf("the error of the token source is not reachable: %v", err)
			}
			var lc *errLocalCredential
			if !errors.As(err, &lc) {
				t.Fatalf("exec error is not a local credential error: %v", err)
			}
			if n := len(cp.authRequests()); n != 0 {
				t.Fatalf("%d AuthorizeRelay calls after a local credential failure", n)
			}
			if got := s.Transport(); got != before {
				t.Fatalf("transport changed from %v to %v", before, got)
			}
			s.dp.mu.Lock()
			relay := s.dp.relay
			s.dp.mu.Unlock()
			if relay {
				t.Fatal("the handle moved to the relay")
			}

			// The token source recovers: the next operation on the same
			// handle sets the session up again.
			iceBefore := cp.iceCallCount()
			if iceBefore != tc.failCall-1 || cp.openSessionCount() != 0 {
				t.Fatalf("failed setup sent %d GetIceServers and %d OpenSession requests", iceBefore, cp.openSessionCount())
			}
			c.timing.p2pOpenTimeout = testTiming().p2pOpenTimeout
			if c.timing.p2pOpenTimeout >= localCredFixtureDeadline {
				t.Fatalf("setup window %v is not shorter than the fixture deadline %v", c.timing.p2pOpenTimeout, localCredFixtureDeadline)
			}
			recoveryCtx, recoveryCancel := localCredFixtureContext(t)
			defer recoveryCancel()
			res, err := localCredExecOnce(s, recoveryCtx)
			requireFixtureDeadlineNotHit(t, recoveryCtx)
			if err != nil {
				t.Fatalf("exec after recovery: %v", err)
			}
			if res.Transport != p2pTransport || s.Transport() != p2pTransport {
				t.Fatalf("transport after recovery: result %v, handle %v", res.Transport, s.Transport())
			}
			if cp.iceCallCount() != iceBefore+1 || cp.openSessionCount() == 0 {
				t.Fatalf("no new peer setup after recovery: ice calls %d to %d, OpenSession calls %d", iceBefore, cp.iceCallCount(), cp.openSessionCount())
			}
			if n := len(cp.authRequests()); n != 0 {
				t.Fatalf("%d AuthorizeRelay calls after recovery", n)
			}
		})
	}
}

func TestLocalCredentialFailureEndsFileOperationWithoutRelay(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	ts := &localCredTokenSource{failFrom: 1, failTo: 1}
	s := cp.handle(t, localCredClient(t, cp, TransportAuto, ts))

	_, err := s.ReadFileBytes(context.Background(), "/etc/hostname")
	if !errors.Is(err, errLocalCredTestSentinel) {
		t.Fatalf("read after a local credential failure: %v", err)
	}
	if n := len(cp.authRequests()); n != 0 {
		t.Fatalf("%d AuthorizeRelay calls after a local credential failure", n)
	}
	s.dp.mu.Lock()
	relay := s.dp.relay
	s.dp.mu.Unlock()
	if relay {
		t.Fatal("the handle moved to the relay")
	}
}

func TestLocalCredentialFailureWithForcedPeerToPeerReturnsTheError(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	ts := &localCredTokenSource{failFrom: 1, failTo: 1}
	s := cp.handle(t, localCredClient(t, cp, TransportPeerToPeer, ts))
	_, err := localCredExecOnce(s, context.Background())
	if !errors.Is(err, errLocalCredTestSentinel) {
		t.Fatalf("exec error: %v", err)
	}
	if n := len(cp.authRequests()); n != 0 {
		t.Fatalf("%d AuthorizeRelay calls", n)
	}
}

func TestControlPlaneSetupFailureStillFallsBackWithTokenSource(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = func(_ []string, e *fakeExec) { e.finish(exitedEvent(3)) }
	cp.mu.Lock()
	cp.openErr = connect.NewError(connect.CodeUnavailable, errors.New("control plane busy"))
	cp.mu.Unlock()
	ts := &localCredTokenSource{}
	s := cp.handle(t, localCredClient(t, cp, TransportAuto, ts))

	res, err := localCredExecOnce(s, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Transport != relayTransport || s.Transport() != relayTransport {
		t.Fatalf("transport %v, handle %v", res.Transport, s.Transport())
	}
	if len(cp.authRequests()) == 0 {
		t.Fatal("the relay was not used")
	}
}

func TestLocalCredentialFailureAfterCallerCancellationReturnsContextError(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The token source observes the caller's cancellation and reports it.
	ts := &localCredTokenSource{failFrom: 1, failTo: 1, onFail: func(context.Context) error {
		cancel()
		return ctx.Err()
	}}
	s := cp.handle(t, localCredClient(t, cp, TransportAuto, ts))

	_, err := localCredExecOnce(s, ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("exec error: %v", err)
	}
	var lc *errLocalCredential
	if errors.As(err, &lc) {
		t.Fatalf("a caller cancellation surfaced as a local credential failure: %v", err)
	}
	if n := len(cp.authRequests()); n != 0 {
		t.Fatalf("%d AuthorizeRelay calls", n)
	}
}

func TestRelayStreamCredentialEOF(t *testing.T) {
	t.Parallel()
	wrappedEOF := fmt.Errorf("read token: %w", io.EOF)
	for _, tc := range []struct {
		name         string
		callbackErr  error
		cancelCaller bool
	}{
		{name: "plain", callbackErr: io.EOF},
		{name: "wrapped", callbackErr: wrappedEOF},
		{name: "canceled caller", callbackErr: wrappedEOF, cancelCaller: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, method := range []string{"Exec", "AttachExec", "ReadFile"} {
				t.Run(method, func(t *testing.T) {
					cp := newFakeCP(t)
					cp.agent.setFile("/f", []byte("contents"))
					execID := mustID(t)
					if method == "AttachExec" {
						cp.agent.startExec(cp, &ownsandv1.ExecRequest{ExecId: execID, Command: []string{"run"}})
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					ts := &localCredTokenSource{failFrom: 2, failTo: 2, onFail: func(context.Context) error {
						if tc.cancelCaller {
							cancel()
						}
						return tc.callbackErr
					}}
					s := cp.handle(t, localCredClient(t, cp, TransportRelay, ts))
					run := func(ctx context.Context) error {
						t.Helper()
						if method == "ReadFile" {
							var dst bytes.Buffer
							n, err := s.ReadFile(ctx, "/f", &dst)
							if err == nil && (n != 8 || dst.String() != "contents") {
								t.Fatalf("ReadFile = %d, %q, want 8, contents", n, dst.String())
							}
							return err
						}

						var result *ExecResult
						var err error
						if method == "Exec" {
							result, err = localCredExecOnce(s, ctx)
						} else {
							result, err = s.AttachExec(ctx, execID, AttachParams{})
						}
						if err == nil && (result == nil || result.Kind != ExecResultExited || result.ExitCode == nil || *result.ExitCode != 0) {
							t.Fatalf("%s = %+v, want exit code 0", method, result)
						}
						return err
					}

					err := run(ctx)
					if tc.cancelCaller {
						if err != context.Canceled {
							t.Fatalf("error = %v, want caller cancellation", err)
						}
					} else {
						if ctx.Err() != nil || !errors.Is(err, tc.callbackErr) || !errors.Is(err, io.EOF) {
							t.Fatalf("error = %v, caller context = %v, want credential EOF with a live caller", err, ctx.Err())
						}
						var dp *DataPathError
						if !errors.As(err, &dp) || dp.OutcomeUnknown {
							t.Fatalf("error = %v, want DataPathError with a known outcome", err)
						}
					}
					if calls, auths := ts.callCount(), len(cp.authRequests()); calls != 2 || auths != 1 {
						t.Fatalf("token calls = %d, wire authorizations = %d, want 2, 1", calls, auths)
					}
					for _, name := range []string{"Exec", "AttachExec", "ReadFile"} {
						if n := cp.relayCount(name); n != 0 {
							t.Fatalf("%s sent %d relay requests after credential failure", name, n)
						}
					}
					if err := run(t.Context()); err != nil {
						t.Fatalf("%s after token source recovery: %v", method, err)
					}
					if n := cp.relayCount(method); n != 1 {
						t.Fatalf("%s sent %d relay requests after token source recovery, want 1", method, n)
					}
				})
			}
		})
	}
}

func TestLocalTokenDeadlineEndsRelayAuthorization(t *testing.T) {
	t.Parallel()
	callbackErr := fmt.Errorf("credential store: %w", context.DeadlineExceeded)
	for _, tc := range []struct {
		name      string
		failCall  int
		wireCalls int
	}{
		{name: "initial grant", failCall: 1, wireCalls: 0},
		{name: "replacement grant after transport interruption", failCall: 3, wireCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.setFile("/f", []byte("contents"))
			cp.relayScript = func(_ string, n int) relayAction {
				if tc.wireCalls > 0 && n == 1 {
					return relayAction{abortAfter: 1}
				}
				return relayAction{}
			}
			ts := &localCredTokenSource{failFrom: tc.failCall, failTo: tc.failCall, onFail: func(context.Context) error { return callbackErr }}
			c := localCredClient(t, cp, TransportRelay, ts)
			s := cp.handle(t, c)

			// Exercise the caller-deadline skew while the caller is still live.
			c.timing.callerDeadlineSkew = safetyTimeout
			ctx, cancel := context.WithTimeout(context.Background(), safetyTimeout)
			defer cancel()
			_, err := s.ReadFileBytes(ctx, "/f")
			if !errors.Is(err, callbackErr) || !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				t.Fatalf("read error = %v, caller context = %v, want local token deadline with a live caller", err, ctx.Err())
			}
			if calls, auths, reads := ts.callCount(), len(cp.authRequests()), cp.relayCount("ReadFile"); calls != tc.failCall || auths != tc.wireCalls || reads != tc.wireCalls {
				t.Fatalf("token calls = %d, wire authorizations = %d, wire reads = %d, want %d, %d, %d", calls, auths, reads, tc.failCall, tc.wireCalls, tc.wireCalls)
			}

			got, err := s.ReadFileBytes(ctx, "/f")
			if err != nil || string(got) != "contents" {
				t.Fatalf("read after token source recovery = %q, %v", got, err)
			}
			if n := len(cp.authRequests()); n != tc.wireCalls+1 {
				t.Fatalf("%d wire authorizations after token source recovery, want %d", n, tc.wireCalls+1)
			}
		})
	}
}

func TestLocalTokenDeadlineDuringRelayAuthorizationCancellation(t *testing.T) {
	t.Parallel()
	callbackErr := fmt.Errorf("credential store: %w", context.DeadlineExceeded)
	for _, tc := range []struct {
		name         string
		cancelCaller bool
		wantErr      error
	}{
		{name: "caller canceled", cancelCaller: true, wantErr: context.Canceled},
		{name: "authorization window expired", wantErr: callbackErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			ctx, cancel := localCredFixtureContext(t)
			defer cancel()
			calls := 0
			source := func(attempt context.Context) (string, error) {
				calls++
				if tc.cancelCaller {
					cancel()
				}
				// The caller cancellation or the authorization window ends the
				// attempt context; the fixture deadline only bounds a missing
				// SDK deadline.
				if err := localCredWaitPhaseDeadline(attempt, localCredFixtureDeadline); err != nil {
					t.Errorf("authorization attempt context: %v", err)
					return "", err
				}
				return "", callbackErr
			}
			c, err := New(Options{BaseURL: cp.srv.URL, TokenSource: source, OrganizationID: cp.orgID, Transport: TransportRelay})
			if err != nil {
				t.Fatal(err)
			}
			c.timing = testTiming()
			c.timing.recoveryWindow = 20 * time.Millisecond
			if c.timing.recoveryWindow >= localCredFixtureDeadline {
				t.Fatalf("authorization window %v is not shorter than the fixture deadline %v", c.timing.recoveryWindow, localCredFixtureDeadline)
			}
			_, err = cp.handle(t, c).ReadFileBytes(ctx, "/f")
			requireFixtureDeadlineNotHit(t, ctx)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("read error = %v, want %v", err, tc.wantErr)
			}
			if auths := len(cp.authRequests()); calls != 1 || auths != 0 {
				t.Fatalf("token calls = %d, wire authorizations = %d, want 1, 0", calls, auths)
			}
		})
	}
}
