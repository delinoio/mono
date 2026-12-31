// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/internal/redaction"
)

// leakedTokenSource is a token source that fails and, in the same call,
// returns a token that its error text also contains.
type leakedTokenSource struct {
	countingTokenSource
	cause error
}

func leakingSource(token string) (*leakedTokenSource, func(context.Context) (string, error)) {
	ts := &leakedTokenSource{countingTokenSource: countingTokenSource{script: []string{token}}}
	ts.cause = errors.New("token store rejected " + token + " while refreshing")
	return ts, func(ctx context.Context) (string, error) {
		_, _ = ts.countingTokenSource.fn(ctx)
		return token, fmt.Errorf("refresh failed for %s: %w", token, ts.cause)
	}
}

// requireRedactedLocalCredentialError checks the diagnostic of a local token
// source failure that returned the secret together with its error.
func requireRedactedLocalCredentialError(t *testing.T, err error, secret string, cause error) {
	t.Helper()
	if err == nil {
		t.Fatal("the operation succeeded although the token source failed")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(fmt.Sprintf("%v %+v %q", err, err, err), secret) {
		t.Fatalf("the error text contains the credential: %v", err)
	}
	if !strings.Contains(err.Error(), redaction.Mark) {
		t.Fatalf("the error text lacks the redaction mark: %v", err)
	}
	if !strings.Contains(err.Error(), "ownsand: token source: refresh failed") {
		t.Fatalf("the error lost its diagnostic context: %v", err)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("errors.Is does not reach the token source cause: %v", err)
	}
	if !isLocalCredentialError(err) {
		t.Fatalf("the error is no longer a local credential error: %v", err)
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		t.Fatalf("the error is a Connect error with code %v: it must not look like a server status", ce.Code())
	}
}

func TestLocalTokenSourceErrorRedactsReturnedCredentialUnary(t *testing.T) {
	t.Parallel()
	const secret = "osk_leaked-with-the-error"
	rt := &forbiddenTransport{}
	ts, fn := leakingSource(secret)
	c, err := New(Options{BaseURL: "https://127.0.0.1:1", TokenSource: fn, OrganizationID: mustID(t), HTTPClient: &http.Client{Transport: rt}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), safetyTimeout)
	defer cancel()
	sb, err := c.CreateSandbox(ctx, validParams())
	if sb != nil {
		t.Fatal("CreateSandbox returned a sandbox")
	}
	requireRedactedLocalCredentialError(t, err, secret, ts.cause)
	if n := rt.callCount(); n != 0 {
		t.Fatalf("%d transport calls, want 0", n)
	}
	if n := ts.callCount(); n != 1 {
		t.Fatalf("%d token source calls, want 1", n)
	}
}

func TestLocalTokenSourceErrorRedactsReturnedCredentialStreaming(t *testing.T) {
	t.Parallel()
	const secret = "osk_leaked-with-the-error"
	rt := &forbiddenTransport{}
	ts, fn := leakingSource(secret)
	c, err := New(Options{BaseURL: "https://127.0.0.1:1", TokenSource: fn, OrganizationID: mustID(t), HTTPClient: &http.Client{Transport: rt}})
	if err != nil {
		t.Fatal(err)
	}
	inner := &stubStreamConn{header: http.Header{}}
	next := func(context.Context, connect.Spec) connect.StreamingClientConn { return inner }
	conn := (&authInterceptor{client: c}).WrapStreamingClient(next)(context.Background(), connect.Spec{})

	requireRedactedLocalCredentialError(t, conn.Send(nil), secret, ts.cause)
	requireRedactedLocalCredentialError(t, conn.Receive(nil), secret, ts.cause)
	requireRedactedLocalCredentialError(t, conn.CloseRequest(), secret, ts.cause)
	if got := inner.header.Get("Authorization"); got != "" {
		t.Fatalf("the failed credential was set as a header: %q", got)
	}
	if n := rt.callCount(); n != 0 {
		t.Fatalf("%d transport calls, want 0", n)
	}
}

func TestLocalTokenSourceErrorRedactionKeepsOrdinaryErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		token string
		want  string
	}{
		{name: "no token", token: "", want: "ownsand: token source: local credential store unavailable"},
		{name: "blank token", token: " \t", want: "ownsand: token source: local credential store unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := tokenCredential(func(context.Context) (string, error) {
				return tc.token, errLocalCredTestSentinel
			}).bearer(context.Background())
			if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if !errors.Is(err, errLocalCredTestSentinel) || !isLocalCredentialError(err) {
				t.Fatalf("error = %v, want the sentinel as a local credential error", err)
			}
		})
	}

	// A successful call still returns the token and sends the request.
	tok, err := tokenCredential(func(context.Context) (string, error) { return testAPIKey, nil }).bearer(context.Background())
	if tok != testAPIKey || err != nil {
		t.Fatalf("bearer = %q, %v, want the token", tok, err)
	}
}

func TestLocalTokenSourceErrorRedactsTrimmedCredential(t *testing.T) {
	t.Parallel()
	padded := " \t" + testAPIKey + "  "
	cause := errors.New("store echoed " + testAPIKey)
	_, err := tokenCredential(func(context.Context) (string, error) { return padded, cause }).bearer(context.Background())
	if err == nil || strings.Contains(err.Error(), testAPIKey) || !errors.Is(err, cause) {
		t.Fatalf("error = %v, want the trimmed credential redacted and the cause kept", err)
	}
}
