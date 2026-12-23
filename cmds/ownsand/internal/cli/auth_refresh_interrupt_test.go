// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	ownsand "github.com/delinoio/mono/go/ownsand"
)

// runRefreshInvocation runs `org get` with stored credentials whose access
// token is expired, so the token source refreshes before any OwnSand request.
// The invocation context is ctx; stderr is the writer of the standard error.
func runRefreshInvocation(ctx context.Context, f *rotationFixture, r *runner, wait time.Duration, stderr *signalOrBuffer, args ...string) <-chan result {
	done := make(chan result, 1)
	var out bytes.Buffer
	go func() {
		code := Run(ctx, Env{
			Args:   append([]string{"--no-color"}, args...),
			Stdout: &out,
			Stderr: stderr,
			LookupEnv: func(k string) (string, bool) {
				switch k {
				case EnvAPIURL:
					return r.env[EnvAPIURL], true
				case ownsand.EnvOrganization:
					return r.env[ownsand.EnvOrganization], true
				case EnvTransport:
					return "relay", true
				case EnvConfigDir:
					return f.st.Dir, true
				case EnvLogtoEndpoint:
					return f.url, true
				case EnvLogtoAppID:
					return "app", true
				}
				return "", false
			},
			RefreshAdoptWait: wait,
			RefreshAdoptPoll: 5 * time.Millisecond,
		})
		done <- result{code: code, stdout: out.String(), stderr: stderr.String()}
	}()
	return done
}

// signalOrBuffer is a standard error buffer that closes a channel when it
// receives a marker, so a test can act when the CLI reports a state.
type signalOrBuffer struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	marker string
	signal chan struct{}
	closed bool
}

func newSignalOrBuffer(marker string) *signalOrBuffer {
	return &signalOrBuffer{marker: marker, signal: make(chan struct{})}
}

func (s *signalOrBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.buf.Write(p)
	if s.marker != "" && !s.closed && strings.Contains(s.buf.String(), s.marker) {
		s.closed = true
		close(s.signal)
	}
	return n, err
}

func (s *signalOrBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func awaitInvocation(t *testing.T, done <-chan result) result {
	t.Helper()
	select {
	case res := <-done:
		return res
	case <-time.After(rotationWait):
		t.Fatal("the command did not end")
		return result{}
	}
}

// A local interrupt while the Logto refresh request is in flight ends the
// command with the interrupt status. The token source returns the
// cancellation wrapped in plain errors before any OwnSand request starts.
func TestInterruptDuringTokenRefresh(t *testing.T) {
	f := newRotationFixture(t)
	r := newRunner(t)
	started, release := f.hold(func(rt string) bool { return rt == "rt-0" })
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stderr := newSignalOrBuffer("")
	done := runRefreshInvocation(ctx, f, r, rotationWait, stderr, "org", "get")
	select {
	case <-started:
	case res := <-done:
		t.Fatalf("the command ended before the issuer held the refresh request: %+v", res)
	case <-time.After(rotationWait):
		t.Fatal("the issuer received no refresh request")
	}
	cancel()
	res := awaitInvocation(t, done)
	if res.code != ExitInterrupted || res.stdout != "" || res.stderr != "error: interrupted\n" {
		t.Fatalf("got %+v, want exit %d, empty stdout and %q", res, ExitInterrupted, "error: interrupted\n")
	}
	if calls := r.f.callNames(); len(calls) != 0 {
		t.Fatalf("OwnSand calls %v, want none", calls)
	}
}

// A local interrupt while the token source waits for another process to
// publish a rotated refresh token ends the command with the interrupt status.
func TestInterruptDuringRefreshRotationWait(t *testing.T) {
	f := newRotationFixture(t)
	f.l.setValid()
	r := newRunner(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stderr := newSignalOrBuffer(waitMarker)
	done := runRefreshInvocation(ctx, f, r, time.Hour, stderr, "--verbose", "org", "get")
	select {
	case <-stderr.signal:
	case res := <-done:
		t.Fatalf("the command ended without waiting for a rotation: %+v", res)
	case <-time.After(rotationWait):
		t.Fatal("the command did not wait for a rotation")
	}
	cancel()
	res := awaitInvocation(t, done)
	if res.code != ExitInterrupted || res.stdout != "" || !strings.HasSuffix(res.stderr, "error: interrupted\n") {
		t.Fatalf("got %+v, want exit %d, empty stdout and the interrupted diagnostic", res, ExitInterrupted)
	}
	if calls := r.f.callNames(); len(calls) != 0 {
		t.Fatalf("OwnSand calls %v, want none", calls)
	}
}

// A refresh failure with an active context, and an expired deadline of the
// command, are not interrupts: they keep their operational diagnostics and
// exit status 1.
func TestTokenRefreshFailureKeepsOperationalError(t *testing.T) {
	t.Run("revoked refresh token", func(t *testing.T) {
		f := newRotationFixture(t)
		f.l.setValid()
		r := newRunner(t)
		stderr := newSignalOrBuffer("")
		done := runRefreshInvocation(t.Context(), f, r, 20*time.Millisecond, stderr, "org", "get")
		res := awaitInvocation(t, done)
		if res.code != ExitError || res.stdout != "" ||
			!strings.Contains(res.stderr, "refresh the Logto token") || !strings.Contains(res.stderr, "invalid_grant") {
			t.Fatalf("got %+v, want exit %d and the refresh diagnostic", res, ExitError)
		}
		if calls := r.f.callNames(); len(calls) != 0 {
			t.Fatalf("OwnSand calls %v, want none", calls)
		}
	})
	t.Run("local deadline", func(t *testing.T) {
		f := newRotationFixture(t)
		r := newRunner(t)
		started, release := f.hold(func(rt string) bool { return rt == "rt-0" })
		defer release()
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		stderr := newSignalOrBuffer("")
		done := runRefreshInvocation(ctx, f, r, rotationWait, stderr, "org", "get")
		select {
		case <-started:
		case <-time.After(rotationWait):
			t.Fatal("the issuer received no refresh request")
		}
		res := awaitInvocation(t, done)
		if res.code != ExitError || res.stdout != "" || !strings.Contains(res.stderr, "deadline exceeded") ||
			strings.Contains(res.stderr, "interrupted") {
			t.Fatalf("got %+v, want exit %d and the deadline diagnostic", res, ExitError)
		}
		if calls := r.f.callNames(); len(calls) != 0 {
			t.Fatalf("OwnSand calls %v, want none", calls)
		}
	})
}
