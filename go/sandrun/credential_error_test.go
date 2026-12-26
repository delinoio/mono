// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

type revokedTokenError struct{}

func (*revokedTokenError) Error() string { return "revoked refresh token" }

func TestTerminalTokenSourceFailure(t *testing.T) {
	t.Parallel()
	c, srv, org := newTestClient(t, "")
	session := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	wait := WaitDevSessionParams{OrganizationID: org, DevSessionID: session.GetDevSessionId()}
	revoked := &revokedTokenError{}
	// A token file that does not exist is a local filesystem error. It has a
	// Timeout method that reports false and must stay terminal.
	_, missingTokenFileErr := os.ReadFile(filepath.Join(t.TempDir(), "missing-token"))
	var pathErr *fs.PathError
	if !errors.As(missingTokenFileErr, &pathErr) || !errors.Is(missingTokenFileErr, fs.ErrNotExist) {
		t.Fatalf("read of a missing file = %v, want *fs.PathError wrapping fs.ErrNotExist", missingTokenFileErr)
	}

	operations := []struct {
		name      string
		procedure string
		call      func(context.Context, func(QueueEvent) error) error
	}{
		{"unary", sandrunv1connect.OrganizationServiceListOrganizationsProcedure, func(ctx context.Context, _ func(QueueEvent) error) error {
			_, err := c.Organizations().ListOrganizations(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
			return err
		}},
		{"wait", sandrunv1connect.DevSessionServiceGetDevSessionProcedure, func(ctx context.Context, _ func(QueueEvent) error) error {
			_, err := c.WaitDevSession(ctx, wait)
			return err
		}},
		{"watch", sandrunv1connect.WorkServiceWatchQueueProcedure, func(ctx context.Context, handle func(QueueEvent) error) error {
			return c.WatchQueue(ctx, org, handle)
		}},
		{"exec", sandrunv1connect.DevSessionServiceExecDevSessionProcedure, func(ctx context.Context, _ func(QueueEvent) error) error {
			_, err := c.Exec(ctx, ExecParams{OrganizationID: org, DevSessionID: wait.DevSessionID, Command: []string{"unused"}})
			return err
		}},
		{"read", sandrunv1connect.DevSessionServiceReadDevSessionFileProcedure, func(ctx context.Context, _ func(QueueEvent) error) error {
			_, err := c.readGuestFile(ctx, session, "unused", 100, io.Discard, nil)
			return err
		}},
		{"write", sandrunv1connect.DevSessionServiceWriteDevSessionFileProcedure, func(ctx context.Context, _ func(QueueEvent) error) error {
			_, err := c.writeGuestFile(ctx, session, "unused", 0o644, strings.NewReader("test"), nil)
			return err
		}},
	}
	for _, source := range []struct {
		name  string
		err   error
		cause error
	}{
		{"revoked", fmt.Errorf("refresh: %w", revoked), revoked},
		{"empty", nil, nil},
		{"provider EOF", fmt.Errorf("read credential: %w", io.EOF), io.EOF},
		{"missing token file", missingTokenFileErr, fs.ErrNotExist},
		{"wrapped missing token file", fmt.Errorf("read credential: %w", missingTokenFileErr), fs.ErrNotExist},
	} {
		for _, op := range operations {
			t.Run(source.name+"/"+op.name, func(t *testing.T) {
				calls := 0
				c.credential = tokenCredential(func(context.Context) (string, error) {
					calls++
					return "", source.err
				})
				ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
				defer cancel()
				err := op.call(ctx, func(ev QueueEvent) error {
					t.Errorf("unexpected queue event %v", ev.Kind)
					return nil
				})
				var credentialErr *CredentialError
				if connect.CodeOf(err) != connect.CodeUnauthenticated || !errors.As(err, &credentialErr) || connect.IsWireError(err) {
					t.Fatalf("error = %v, want local unauthenticated CredentialError", err)
				}
				if credentialErr.Unwrap() != source.err || (source.cause != nil && !errors.Is(err, source.cause)) {
					t.Fatalf("error = %v, want cause %v", err, source.err)
				}
				if source.cause == revoked {
					var cause *revokedTokenError
					if !errors.As(err, &cause) || cause != revoked {
						t.Fatalf("error = %v, want original revokedTokenError", err)
					}
				}
				var streamErr *ExecStreamError
				if errors.As(err, &streamErr) {
					t.Errorf("unexpected ExecStreamError: %v", err)
				}
				if calls != 1 {
					t.Errorf("token source called %d times, want 1", calls)
				}
				if n := srv.Calls(op.procedure); n != 0 {
					t.Errorf("%s received %d requests, want 0", op.name, n)
				}
				if n := srv.Calls(sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure); n != 0 {
					t.Errorf("attach received %d requests, want 0", n)
				}
			})
		}
	}
}

// A token source can fail because the caller context ended during the lookup.
// No request was sent then, so Exec must not return an *ExecStreamError.
func TestExecKeepsTokenSourceErrorWhenCanceledDuringLookup(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sourceErr := fmt.Errorf("refresh: %w", context.Canceled)
	var requests atomic.Int32
	c, err := New(Options{
		BaseURL: "http://127.0.0.1:18400",
		APIKey:  "test-token",
		HTTPClient: &http.Client{Transport: connectTestTransport(func(req *http.Request) (*http.Response, error) {
			requests.Add(1)
			return nil, errors.New("unexpected request")
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	lookups := 0
	c.credential = tokenCredential(func(context.Context) (string, error) {
		lookups++
		cancel()
		return "", sourceErr
	})
	res, err := c.Exec(ctx, ExecParams{Command: []string{"unused"}})
	if res != nil {
		t.Errorf("result = %+v, want nil", res)
	}
	var streamErr *ExecStreamError
	if !errors.Is(err, sourceErr) || errors.As(err, &streamErr) {
		t.Errorf("error = %v, want the token source error without ExecStreamError", err)
	}
	if n := requests.Load(); lookups != 1 || n != 0 {
		t.Errorf("token lookups = %d, requests = %d, want 1, 0", lookups, n)
	}
}

func TestExecRejectsMalformedCredentialsBeforeSend(t *testing.T) {
	t.Parallel()
	const firstFragment, secondFragment = "fixture-credential-start", "fixture-credential-end"
	bad := firstFragment + "\n" + secondFragment
	for _, source := range []string{"API key", "token source"} {
		t.Run(source, func(t *testing.T) {
			var requests atomic.Int32
			var logs bytes.Buffer
			tokenCalls := 0
			opts := Options{
				HTTPClient: &http.Client{Transport: connectTestTransport(func(*http.Request) (*http.Response, error) {
					requests.Add(1)
					return nil, errors.New("unexpected HTTP request")
				})},
				Logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
			}
			if source == "API key" {
				opts.APIKey = bad
			} else {
				opts.TokenSource = func(context.Context) (string, error) {
					tokenCalls++
					if tokenCalls == 1 {
						return bad, nil
					}
					return "valid-fixture-token", nil
				}
			}
			c, err := New(opts)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			result, err := c.Exec(ctx, ExecParams{
				OrganizationID: "org",
				DevSessionID:   "session",
				Command:        []string{"unused"},
				OnEvent: func(ev ExecEvent) error {
					t.Errorf("unexpected exec event %v", ev.Kind)
					return nil
				},
			})
			message := fmt.Sprint(err)
			for _, fragment := range []string{firstFragment, secondFragment} {
				if strings.Contains(message, fragment) || strings.Contains(logs.String(), fragment) {
					t.Fatal("the credential appeared in the error or logs")
				}
			}
			var credentialErr *CredentialError
			var streamErr *ExecStreamError
			if result != nil || connect.CodeOf(err) != connect.CodeUnauthenticated || connect.IsWireError(err) ||
				!errors.As(err, &credentialErr) || errors.As(err, &streamErr) {
				t.Fatalf("Exec = (%v, %v), want local unauthenticated CredentialError", result, err)
			}
			if !strings.Contains(message, source) || !strings.Contains(message, "invalid in an HTTP Authorization header value") {
				t.Errorf("error = %v, want a header formatting error for %s", err, source)
			}
			if n := requests.Load(); n != 0 {
				t.Errorf("transport called %d times, want 0", n)
			}
			if source == "token source" && tokenCalls != 1 {
				t.Errorf("token source called %d times, want 1", tokenCalls)
			}
		})
	}
}

func TestExecReturnsTokenSourceInterruptionBeforeSend(t *testing.T) {
	t.Parallel()
	c, srv, org := newTestClient(t, "")
	session := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	cause := &net.OpError{Op: "read", Net: "tcp", Err: errors.New("network interrupted")}
	providerErr := fmt.Errorf("refresh: %w", cause)
	tokenCalls := 0
	c.credential = tokenCredential(func(context.Context) (string, error) {
		tokenCalls++
		if tokenCalls == 1 {
			return "", providerErr
		}
		return srv.AccessToken, nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	result, err := c.Exec(ctx, ExecParams{OrganizationID: org, DevSessionID: session.GetDevSessionId(), Command: []string{"unused"}})
	var streamErr *ExecStreamError
	if result != nil || !errors.Is(err, providerErr) || errors.As(err, &streamErr) {
		t.Errorf("Exec = (%v, %v), want no result and the provider error", result, err)
	}
	if tokenCalls != 1 {
		t.Errorf("token source called %d times, want 1", tokenCalls)
	}
	if n := srv.Calls(sandrunv1connect.DevSessionServiceExecDevSessionProcedure); n != 0 {
		t.Errorf("start received %d requests, want 0", n)
	}
	if n := srv.Calls(sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure); n != 0 {
		t.Errorf("attach received %d requests, want 0", n)
	}
}

func TestWaitAndWatchRecoverAfterTokenSourceInterruption(t *testing.T) {
	t.Parallel()
	for _, cause := range []error{
		&net.OpError{Op: "read", Net: "tcp", Err: errors.New("network interrupted")},
		nestedConnectionError("dial", syscall.ECONNREFUSED),
		nestedConnectionError("read", syscall.ECONNRESET),
		context.Canceled,
		context.DeadlineExceeded,
	} {
		t.Run(cause.Error(), func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			session := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			interruption := fmt.Errorf("refresh: %w", cause)
			calls := 0
			c.credential = tokenCredential(func(context.Context) (string, error) {
				calls++
				if calls == 1 {
					return "", interruption
				}
				return srv.AccessToken, nil
			})
			waitCtx, cancelWait := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancelWait()
			got, err := c.WaitDevSession(waitCtx, WaitDevSessionParams{OrganizationID: org, DevSessionID: session.GetDevSessionId()})
			if err != nil || got.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || calls != 2 {
				t.Fatalf("wait: state = %v, error = %v, token calls = %d, wait context error = %v", got.GetState(), err, calls, waitCtx.Err())
			}

			calls = 0
			stop := errors.New("snapshot received")
			gaps := 0
			watchCtx, cancelWatch := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancelWatch()
			err = c.WatchQueue(watchCtx, org, func(ev QueueEvent) error {
				switch ev.Kind {
				case QueueEventGap:
					gaps++
					if !errors.Is(ev.Err, cause) {
						t.Errorf("gap error = %v, want %v", ev.Err, cause)
					}
				case QueueEventSnapshotComplete:
					return stop
				}
				return nil
			})
			if err != stop || calls != 2 || gaps != 1 {
				t.Fatalf("watch: error = %v, token calls = %d, gaps = %d, watch context error = %v", err, calls, gaps, watchCtx.Err())
			}
		})
	}
}

// nestedConnectionError builds the error shape of an HTTP client that fails on
// a refused or reset connection: *url.Error -> *net.OpError -> *os.SyscallError.
func nestedConnectionError(op string, errno syscall.Errno) error {
	return &url.Error{
		Op:  "Post",
		URL: "https://auth.example.test/token",
		Err: &net.OpError{Op: op, Net: "tcp", Err: os.NewSyscallError(op, errno)},
	}
}

type timeoutStubError struct{ timeout bool }

func (e timeoutStubError) Error() string { return "stub timeout" }
func (e timeoutStubError) Timeout() bool { return e.timeout }

func TestTokenSourceFailureClassification(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		err       error
		transient bool
	}{
		{"canceled", fmt.Errorf("x: %w", context.Canceled), true},
		{"deadline", fmt.Errorf("x: %w", context.DeadlineExceeded), true},
		{"net.OpError", &net.OpError{Op: "read", Net: "tcp", Err: errors.New("reset")}, true},
		{"nested connection refused", nestedConnectionError("dial", syscall.ECONNREFUSED), true},
		{"nested connection reset", nestedConnectionError("read", syscall.ECONNRESET), true},
		{"custom timeout", timeoutStubError{timeout: true}, true},
		{"path error with timeout", &fs.PathError{Op: "read", Path: "token", Err: timeoutStubError{timeout: true}}, true},
		{"custom non-timeout", timeoutStubError{}, false},
		{"path error not exist", &fs.PathError{Op: "open", Path: "token", Err: fs.ErrNotExist}, false},
		{"syscall error without net.OpError", os.NewSyscallError("read", syscall.ECONNRESET), false},
		{"plain", errors.New("revoked"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := isTransientTokenError(test.err); got != test.transient {
				t.Fatalf("isTransientTokenError = %v, want %v", got, test.transient)
			}
		})
	}
}
