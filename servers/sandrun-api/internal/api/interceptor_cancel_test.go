// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/config"
)

const cancelTestAudience = "https://sandrun.api.delino.io"

// streamConn is the smallest streaming handler connection that the
// interceptor reads: the spec, the peer and the request headers.
type streamConn struct {
	connect.StreamingHandlerConn
	header http.Header
}

func (c streamConn) Spec() connect.Spec         { return connect.Spec{Procedure: "/test/Stream"} }
func (c streamConn) Peer() connect.Peer         { return connect.Peer{} }
func (c streamConn) RequestHeader() http.Header { return c.header }

// cancelFixture wires the real Logto validator to a test-owned key server
// that answers only after release is called.
type cancelFixture struct {
	interceptors []connect.Interceptor
	token        string
	arrived      <-chan struct{}
	release      func()
}

func newCancelFixture(t *testing.T) cancelFixture {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const kid, issuer = "k1", "https://tenant.logto.app/oidc"
	set, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: kid, Algorithm: string(jose.ES384), Use: "sig"}}})
	if err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	seen := make(chan struct{}, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- struct{}{}
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write(set)
	}))
	released := false
	release := func() {
		if !released {
			released = true
			close(gate)
		}
	}
	t.Cleanup(func() { release(); srv.Close() })

	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES384, Key: key},
		(&jose.SignerOptions{}).WithHeader("kid", kid).WithType("at+jwt"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	token, err := jwt.Signed(signer).Claims(map[string]any{
		"iss": issuer, "aud": cancelTestAudience, "sub": "user-1", "client_id": "app-1",
		"exp": now.Add(time.Hour).Unix(), "iat": now.Unix(), "scope": "openid " + auth.RequiredScope,
	}).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	validator := auth.NewLogtoValidator(auth.LogtoConfig{Issuer: issuer, Audience: cancelTestAudience, JWKSURL: srv.URL, Now: func() time.Time { return now }})
	svc := &api.Service{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now}
	return cancelFixture{
		interceptors: svc.Interceptors(&api.Authenticator{Service: svc, Logto: validator}, config.ClientAddressDirect),
		token:        token,
		arrived:      seen,
		release:      release,
	}
}

func (f cancelFixture) unary(ctx context.Context, bearer string) error {
	req := connect.NewRequest(&struct{}{})
	req.Header().Set("Authorization", "Bearer "+bearer)
	next := func(context.Context, connect.AnyRequest) (connect.AnyResponse, error) { return nil, nil }
	wrapped := connect.UnaryFunc(next)
	for i := len(f.interceptors) - 1; i >= 0; i-- {
		wrapped = f.interceptors[i].WrapUnary(wrapped)
	}
	_, err := wrapped(ctx, req)
	return err
}

func (f cancelFixture) stream(ctx context.Context, bearer string) error {
	header := http.Header{}
	header.Set("Authorization", "Bearer "+bearer)
	next := func(context.Context, connect.StreamingHandlerConn) error { return nil }
	wrapped := connect.StreamingHandlerFunc(next)
	for i := len(f.interceptors) - 1; i >= 0; i-- {
		wrapped = f.interceptors[i].WrapStreamingHandler(wrapped)
	}
	return wrapped(ctx, streamConn{header: header})
}

// cancelTestWait bounds every wait in the key lookup cancellation test so a
// regression fails with a named phase instead of hanging until the package
// timeout.
const cancelTestWait = 5 * time.Second

// receiveWithin returns the next value of ch, or releases the held key fetch
// and fails the test naming phase when nothing arrives within cancelTestWait.
func receiveWithin[T any](t *testing.T, f cancelFixture, ch <-chan T, phase string) T {
	t.Helper()
	timer := time.NewTimer(cancelTestWait)
	defer timer.Stop()
	select {
	case v := <-ch:
		return v
	case <-timer.C:
		f.release()
		t.Fatalf("timed out after %v waiting for %s", cancelTestWait, phase)
		panic("unreachable")
	}
}

// awaitWaiting blocks until the caller selects on its context's Done channel,
// which is the point where it has joined the shared key fetch. It releases the
// held fetch and fails the test naming caller when the caller returns first or
// does not arrive within cancelTestWait.
func awaitWaiting(t *testing.T, f cancelFixture, waiting <-chan struct{}, result <-chan error, caller string) {
	t.Helper()
	timer := time.NewTimer(cancelTestWait)
	defer timer.Stop()
	select {
	case <-waiting:
	case err := <-result:
		f.release()
		t.Fatalf("%s returned before it joined the key lookup wait: %v", caller, err)
	case <-timer.C:
		f.release()
		t.Fatalf("timed out after %v waiting for %s to join the key lookup wait", cancelTestWait, caller)
	}
}

// observedContext reports on waiting once the key lookup selects on the
// context's Done channel. The lookup does that only after the caller
// registered with the shared key fetch, and nothing earlier in the
// interceptor chain reads Done. A context that has not ended reports no error.
type observedContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *observedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

// expiringContext behaves like a context whose deadline elapses when the test
// calls expire. The test controls the moment, so the deadline cannot pass
// before the caller reaches the shared key fetch, which a wall-clock timeout
// cannot guarantee.
type expiringContext struct {
	observedContext
	done chan struct{}
}

func newExpiringContext() *expiringContext {
	return &expiringContext{
		observedContext: observedContext{Context: context.Background(), waiting: make(chan struct{})},
		done:            make(chan struct{}),
	}
}

func (c *expiringContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.done
}

func (c *expiringContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c *expiringContext) expire() { close(c.done) }

func TestAuthenticateCallerContextEndsDuringKeyLookup(t *testing.T) {
	t.Parallel()
	for name, call := range map[string]func(cancelFixture, context.Context, string) error{
		"unary":     cancelFixture.unary,
		"streaming": cancelFixture.stream,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCancelFixture(t)
			live := make(chan error, 1)
			go func() { live <- call(f, context.Background(), f.token) }()
			// Wait for the shared key fetch to be in flight, and fail when the
			// live call returns before it ever reaches the key server.
			timer := time.NewTimer(cancelTestWait)
			defer timer.Stop()
			select {
			case <-f.arrived:
			case err := <-live:
				f.release()
				t.Fatalf("live call returned before key lookup readiness: %v", err)
			case <-timer.C:
				f.release()
				t.Fatalf("timed out after %v waiting for the key lookup to start", cancelTestWait)
			}

			// Each later caller must reach the shared key wait with a live
			// context before the test ends that context. Otherwise the caller
			// could take the early context-error return and report the same
			// result code without ever waiting on the held fetch.
			cancelCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			canceled := &observedContext{Context: cancelCtx, waiting: make(chan struct{})}
			canceledResult := make(chan error, 1)
			go func() { canceledResult <- call(f, canceled, f.token) }()
			expired := newExpiringContext()
			expiredResult := make(chan error, 1)
			go func() { expiredResult <- call(f, expired, f.token) }()
			awaitWaiting(t, f, canceled.waiting, canceledResult, "the canceled caller")
			awaitWaiting(t, f, expired.waiting, expiredResult, "the expired caller")
			cancel()
			expired.expire()

			if err := receiveWithin(t, f, canceledResult, "the canceled caller result"); connect.CodeOf(err) != connect.CodeCanceled {
				t.Fatalf("canceled caller: code = %v (%v), want canceled", connect.CodeOf(err), err)
			}
			err := receiveWithin(t, f, expiredResult, "the expired caller result")
			if connect.CodeOf(err) != connect.CodeDeadlineExceeded {
				t.Fatalf("expired caller: code = %v (%v), want deadline_exceeded", connect.CodeOf(err), err)
			}
			// Another waiter on the same shared fetch is unaffected: it is
			// still waiting while the fetch is held, and succeeds after it.
			select {
			case err := <-live:
				t.Fatalf("live waiter returned before the key fetch was released: %v", err)
			default:
			}
			f.release()
			if err := receiveWithin(t, f, live, "the live waiter result after release"); err != nil {
				t.Fatalf("live waiter: %v", err)
			}
		})
	}
}

func TestAuthenticateInvalidCredentialsStayUnauthenticated(t *testing.T) {
	t.Parallel()
	f := newCancelFixture(t)
	f.release()
	for name, call := range map[string]func(context.Context, string) error{"unary": f.unary, "streaming": f.stream} {
		err := call(context.Background(), "a.b.c")
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != connect.CodeUnauthenticated || ce.Message() != "invalid access token" {
			t.Fatalf("%s: err = %v, want unauthenticated invalid access token", name, err)
		}
	}
}
