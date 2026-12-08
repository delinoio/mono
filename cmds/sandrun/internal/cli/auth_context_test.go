// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// countingTransport fails every request and counts them, so a test can prove
// that command setup sent nothing to the issuer or to the SandRun API.
type countingTransport struct{ requests atomic.Int32 }

func (tr *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.requests.Add(1)
	if req.Body != nil {
		req.Body.Close()
	}
	return nil, errors.New("unexpected request: " + req.Method + " " + req.URL.String())
}

func (tr *countingTransport) assertNoRequests(t *testing.T) {
	t.Helper()
	if n := tr.requests.Load(); n != 0 {
		t.Fatalf("sent %d requests, want none", n)
	}
}

func TestSDKSetupReturnsInvocationContextErrorBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	expired, cancelExpired := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancelExpired()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want error
	}{
		{"canceled", canceled, context.Canceled},
		{"deadline exceeded", expired, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newRotationFixture(t, func(*rotationFixture, string, int) string {
				t.Error("the issuer was called")
				return rejectedRefresh
			})
			a := f.app(io.Discard)
			tr := &countingTransport{}
			a.env.HTTPClient = &http.Client{Transport: tr}
			a.ctx = tc.ctx
			start := time.Now()
			c, err := a.sdk()
			if !errors.Is(err, tc.want) || c != nil {
				t.Fatalf("sdk() = %v, %v, want a nil client and %v", c, err, tc.want)
			}
			if a.client != nil || a.tokens != nil {
				t.Fatal("a failed setup kept a client or a token source")
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Fatalf("setup took %v, want an immediate return", elapsed)
			}
			tr.assertNoRequests(t)
			f.assertCalls()
		})
	}
}

func TestSDKSetupWithAPIKeyDoesNotReadStoredCredentials(t *testing.T) {
	t.Parallel()
	f := newRotationFixture(t, func(*rotationFixture, string, int) string {
		t.Error("the issuer was called")
		return rejectedRefresh
	})
	a := f.app(io.Discard)
	lookup := a.env.LookupEnv
	a.env.LookupEnv = func(k string) (string, bool) {
		if k == EnvAPIKey {
			return "sk-test", true
		}
		return lookup(k)
	}
	tr := &countingTransport{}
	a.env.HTTPClient = &http.Client{Transport: tr}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	a.ctx = canceled
	c, err := a.sdk()
	if err != nil || c == nil {
		t.Fatalf("sdk() = %v, %v, want a client: an API key does not read the credential file", c, err)
	}
	if a.tokens != nil {
		t.Fatal("an API key client has a Logto token source")
	}
	tr.assertNoRequests(t)
	f.assertCalls()
}

func TestRunCommandSetupHonorsCancellationBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	f := newRotationFixture(t, func(*rotationFixture, string, int) string {
		t.Error("the issuer was called")
		return rejectedRefresh
	})
	tr := &countingTransport{}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	var stderr bytes.Buffer
	lookup := f.app(io.Discard).env.LookupEnv
	code := Run(canceled, Env{
		Args:   []string{"runner", "list", "--org", "org"},
		Stdout: io.Discard,
		Stderr: &stderr,
		LookupEnv: func(k string) (string, bool) {
			if k == EnvNoColor {
				return "1", true
			}
			return lookup(k)
		},
		HTTPClient: &http.Client{Transport: tr},
	})
	if got := stderr.String(); code != ExitError || !strings.Contains(got, context.Canceled.Error()) {
		t.Fatalf("exit = %d, stderr = %q, want exit %d and the cancellation", code, got, ExitError)
	}
	tr.assertNoRequests(t)
	f.assertCalls()
}
