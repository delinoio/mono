// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/clientaddr"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
)

const cancelTestAudience = "https://ownsand.api.delino.io"

// cancelTestStartTimeout bounds the wait for the shared key fetch to start. It
// is a failure deadline, not a pacing delay: a passing run never waits for it.
const cancelTestStartTimeout = 10 * time.Second

// streamConn is the smallest streaming handler connection that the
// interceptors read: the spec, the peer and the request headers.
type streamConn struct {
	connect.StreamingHandlerConn
	header http.Header
}

func (c streamConn) Spec() connect.Spec         { return connect.Spec{Procedure: "/test/Stream"} }
func (c streamConn) Peer() connect.Peer         { return connect.Peer{} }
func (c streamConn) RequestHeader() http.Header { return c.header }

// managedRequest and managedStreamConn name a procedure that accepts managed
// SandRun requests.
type managedRequest struct{ connect.AnyRequest }

func (managedRequest) Spec() connect.Spec {
	return connect.Spec{Procedure: ownsandv1connect.DeviceServiceListDevicesProcedure}
}

type managedStreamConn struct{ streamConn }

func (managedStreamConn) Spec() connect.Spec {
	return connect.Spec{Procedure: ownsandv1connect.RelayServiceExecProcedure}
}

// codeLog collects the `code` attribute of every "rpc" log record.
type codeLog struct {
	mu    sync.Mutex
	codes []string
}

func (l *codeLog) Enabled(context.Context, slog.Level) bool { return true }
func (l *codeLog) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *codeLog) WithGroup(string) slog.Handler            { return l }
func (l *codeLog) Handle(_ context.Context, r slog.Record) error {
	if r.Message != "rpc" {
		return nil
	}
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "code" {
			l.mu.Lock()
			l.codes = append(l.codes, a.Value.String())
			l.mu.Unlock()
		}
		return true
	})
	return nil
}

func (l *codeLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.codes...)
}

// cancelFixture wires the real Logto validator to a test-owned key server
// that answers only after release is called.
type cancelFixture struct {
	managed      bool
	interceptors []connect.Interceptor
	token        string
	// otherClient and userToken are signed by the same key with the fixture's
	// scope, but are not the configured machine.
	otherClient  string
	userToken    string
	organization string
	arrived      <-chan struct{}
	release      func()
	logs         *codeLog
}

// A managed fixture signs a SandRun machine token and sends the managed
// organization header. Otherwise it signs a user token.
func newCancelFixture(t *testing.T, managed bool) cancelFixture {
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
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(func() { release(); srv.Close() })

	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES384, Key: key},
		(&jose.SignerOptions{}).WithHeader("kid", kid).WithType("at+jwt"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	subject, scope := "user-1", "openid "+auth.RequiredScope
	if managed {
		subject, scope = "app-1", productaccess.ManagedScope
	}
	sign := func(subject, client string) string {
		token, err := jwt.Signed(signer).Claims(map[string]any{
			"iss": issuer, "aud": cancelTestAudience, "sub": subject, "client_id": client,
			"exp": now.Add(time.Hour).Unix(), "iat": now.Unix(), "scope": scope,
		}).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	validator := auth.NewLogtoValidator(auth.LogtoConfig{Issuer: issuer, Audience: cancelTestAudience, JWKSURL: srv.URL, Now: func() time.Time { return now }})
	logs := &codeLog{}
	svc := &api.Service{Logger: slog.New(logs), Now: time.Now}
	if managed {
		svc.Directory, svc.SandRunClientID = &testDirectory{}, "app-1"
	}
	return cancelFixture{
		managed:      managed,
		interceptors: svc.Interceptors(&api.Authenticator{Service: svc, Logto: validator}, clientaddr.ModeDirect),
		token:        sign(subject, "app-1"),
		otherClient:  sign("app-2", "app-2"),
		userToken:    sign("user-1", "app-1"),
		organization: newUUID(t),
		arrived:      seen,
		release:      release,
		logs:         logs,
	}
}

func (f cancelFixture) header(header http.Header, bearer string) {
	header.Set("Authorization", "Bearer "+bearer)
	if f.managed {
		header.Set(productaccess.ManagedOrganizationHeader, f.organization)
	}
}

func (f cancelFixture) unary(ctx context.Context, bearer string) error {
	var req connect.AnyRequest = connect.NewRequest(&struct{}{})
	f.header(req.Header(), bearer)
	if f.managed {
		req = managedRequest{req}
	}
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
	f.header(header, bearer)
	next := func(context.Context, connect.StreamingHandlerConn) error { return nil }
	wrapped := connect.StreamingHandlerFunc(next)
	for i := len(f.interceptors) - 1; i >= 0; i-- {
		wrapped = f.interceptors[i].WrapStreamingHandler(wrapped)
	}
	var conn connect.StreamingHandlerConn = streamConn{header: header}
	if f.managed {
		conn = managedStreamConn{streamConn{header: header}}
	}
	return wrapped(ctx, conn)
}

func TestAuthenticateCallerContextEndsDuringKeyLookup(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		call    func(cancelFixture, context.Context, string) error
		managed bool
	}{
		"unary":             {call: cancelFixture.unary},
		"streaming":         {call: cancelFixture.stream},
		"managed unary":     {call: cancelFixture.unary, managed: true},
		"managed streaming": {call: cancelFixture.stream, managed: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			call := c.call
			f := newCancelFixture(t, c.managed)
			live := make(chan error, 1)
			go func() { live <- call(f, context.Background(), f.token) }()
			// Wait for the shared key fetch. A first call that returns early
			// never reaches the key server, so watch its result too. Cleanup
			// releases any request that is still in flight.
			select {
			case <-f.arrived:
			case err := <-live:
				t.Fatalf("live caller returned before the key fetch started: %v", err)
			case <-time.After(cancelTestStartTimeout):
				t.Fatal("key server never received a request")
			}

			canceled, cancel := context.WithCancel(context.Background())
			canceledResult := make(chan error, 1)
			go func() { canceledResult <- call(f, canceled, f.token) }()
			expired, cancelExpired := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancelExpired()
			expiredResult := make(chan error, 1)
			go func() { expiredResult <- call(f, expired, f.token) }()
			time.Sleep(50 * time.Millisecond)
			cancel()

			if err := <-canceledResult; connect.CodeOf(err) != connect.CodeCanceled {
				t.Fatalf("canceled caller: code = %v (%v), want canceled", connect.CodeOf(err), err)
			}
			if err := <-expiredResult; connect.CodeOf(err) != connect.CodeDeadlineExceeded {
				t.Fatalf("expired caller: code = %v (%v), want deadline_exceeded", connect.CodeOf(err), err)
			}
			// The log records the same statuses, not unauthenticated.
			got := map[string]int{}
			for _, c := range f.logs.all() {
				got[c]++
			}
			if got["canceled"] != 1 || got["deadline_exceeded"] != 1 || got["unauthenticated"] != 0 {
				t.Fatalf("logged codes = %v, want one canceled and one deadline_exceeded", got)
			}
			// Another waiter on the same shared fetch is unaffected.
			f.release()
			if err := <-live; err != nil {
				t.Fatalf("live waiter: %v", err)
			}
		})
	}
}

func TestAuthenticateInvalidCredentialsStayUnauthenticated(t *testing.T) {
	t.Parallel()
	for _, managed := range []bool{false, true} {
		f := newCancelFixture(t, managed)
		f.release()
		message, tokens := "invalid access token", []string{"a.b.c"}
		if managed {
			message, tokens = "invalid service credential", []string{"a.b.c", f.otherClient, f.userToken}
		}
		for _, token := range tokens {
			for name, call := range map[string]func(context.Context, string) error{"unary": f.unary, "streaming": f.stream} {
				err := call(context.Background(), token)
				var ce *connect.Error
				if !errors.As(err, &ce) || ce.Code() != connect.CodeUnauthenticated || ce.Message() != message {
					t.Fatalf("%s: err = %v, want unauthenticated %s", name, err, message)
				}
			}
		}
	}
}
