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

	"github.com/delinoio/mono/cmds/internal/credstore"
	ownsand "github.com/delinoio/mono/go/ownsand"
)

// countingTransport fails every request and counts them, so a test can prove
// that command setup sent nothing to the issuer or to the OwnSand API.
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

func TestRequestLoadDeadline(t *testing.T) {
	t.Parallel()
	now := time.Now()
	if got, want := requestLoadDeadline(t.Context(), now), now.Add(credstore.WaitLimit); !got.Equal(want) {
		t.Fatalf("no caller deadline: got %v, want %v", got, want)
	}
	short, cancelShort := context.WithDeadline(t.Context(), now.Add(time.Second))
	defer cancelShort()
	if got, want := requestLoadDeadline(short, now), now.Add(time.Second); !got.Equal(want) {
		t.Fatalf("short caller deadline: got %v, want %v", got, want)
	}
	long, cancelLong := context.WithDeadline(t.Context(), now.Add(time.Hour))
	defer cancelLong()
	if got, want := requestLoadDeadline(long, now), now.Add(credstore.WaitLimit); !got.Equal(want) {
		t.Fatalf("long caller deadline: got %v, want %v", got, want)
	}
}

func TestInvocationContextDefaultsToBackground(t *testing.T) {
	t.Parallel()
	a := &app{}
	if a.invocationContext() == nil {
		t.Fatal("an app that run has not started has no invocation context")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.ctx = ctx
	if a.invocationContext() != ctx {
		t.Fatal("invocationContext does not return the context that run received")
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
			f := newRotationFixture(t)
			a := f.app(time.Second, time.Millisecond, io.Discard)
			tr := &countingTransport{}
			a.env.HTTPClient = &http.Client{Transport: tr}
			a.ctx = tc.ctx
			start := time.Now()
			c, err := a.sdk()
			if !errors.Is(err, tc.want) || c != nil {
				t.Fatalf("sdk() = %v, %v, want a nil client and %v", c, err, tc.want)
			}
			if a.client != nil {
				t.Fatal("a failed setup kept a client")
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Fatalf("setup took %v, want an immediate return", elapsed)
			}
			tr.assertNoRequests(t)
			if calls := f.l.refreshCalls(); len(calls) != 0 {
				t.Fatalf("refresh requests %v, want none", calls)
			}
		})
	}
}

func TestSDKSetupWithAPIKeyDoesNotReadStoredCredentials(t *testing.T) {
	t.Parallel()
	f := newRotationFixture(t)
	f.env[ownsand.EnvAPIKey] = "sk-test"
	a := f.app(time.Second, time.Millisecond, io.Discard)
	tr := &countingTransport{}
	a.env.HTTPClient = &http.Client{Transport: tr}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	a.ctx = canceled
	c, err := a.sdk()
	if err != nil || c == nil {
		t.Fatalf("sdk() = %v, %v, want a client: an API key does not read the credential file", c, err)
	}
	tr.assertNoRequests(t)
}

// A canceled call must not start an issuer request, whether or not the access
// token still needs a refresh, and must not rotate the stored refresh token.
func TestTokenSourceStartsNoIssuerRequestAfterCancellation(t *testing.T) {
	t.Parallel()
	f := newRotationFixture(t)
	tr := &countingTransport{}
	f.client = &http.Client{Transport: tr}
	source := f.source()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := source(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context cancellation", err)
	}
	tr.assertNoRequests(t)
	if calls := f.l.refreshCalls(); len(calls) != 0 {
		t.Fatalf("refresh requests %v, want none", calls)
	}
	if got := f.stored(); got.RefreshToken != "rt-0" {
		t.Fatalf("stored refresh token = %q, want rt-0", got.RefreshToken)
	}
}

func TestRunCommandSetupHonorsCancellationBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	f := newRotationFixture(t)
	tr := &countingTransport{}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	var stderr bytes.Buffer
	lookup := f.app(time.Second, time.Millisecond, io.Discard).env.LookupEnv
	code := Run(canceled, Env{
		Args:   []string{"device", "list", "--org", "01900000-0000-7000-8000-000000000001"},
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
	if calls := f.l.refreshCalls(); len(calls) != 0 {
		t.Fatalf("refresh requests %v, want none", calls)
	}
}
