// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// expiringContext is a caller context that a test ends with a deadline
// expiry at an exact point, without a timer: Err returns
// context.DeadlineExceeded once expire has been called.
type expiringContext struct {
	context.Context
	once sync.Once
	done chan struct{}
}

func newExpiringContext() *expiringContext {
	return &expiringContext{Context: context.Background(), done: make(chan struct{})}
}

func (c *expiringContext) Done() <-chan struct{} { return c.done }

func (c *expiringContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c *expiringContext) expire() { c.once.Do(func() { close(c.done) }) }

// failingCreateClient replaces the Connect sandbox client. Every CreateSandbox
// attempt fails with an unavailable error that does not wrap a context error,
// after the test hook ran. The hook receives the number of the attempt (from
// 1), so a test can end the caller context during a chosen attempt.
//
// The test needs this seam because the real Connect client reports the
// context error itself in nearly every ordering, so an end-to-end fake cannot
// reach the case on purpose: the failure that the RPC reports (a server status
// or a transport error) is the one that CreateSandbox sees, while the caller
// context has already ended. CreateSandbox must return the context error then.
type failingCreateClient struct {
	ownsandv1connect.SandboxServiceClient
	hook func(attempt int)

	mu   sync.Mutex
	keys []string
}

func (f *failingCreateClient) CreateSandbox(_ context.Context, req *connect.Request[ownsandv1.CreateSandboxRequest]) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
	f.mu.Lock()
	f.keys = append(f.keys, req.Msg.GetIdempotencyKey())
	n := len(f.keys)
	f.mu.Unlock()
	if f.hook != nil {
		f.hook(n)
	}
	return nil, connect.NewError(connect.CodeUnavailable, errors.New("test control plane unavailable"))
}

func (f *failingCreateClient) idempotencyKeys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.keys...)
}

func newCreateContextClient(t *testing.T) *Client {
	t.Helper()
	c, err := New(Options{
		BaseURL:        "http://127.0.0.1:1",
		APIKey:         testAPIKey,
		OrganizationID: mustID(t),
		Transport:      TransportRelay,
		LookupEnv:      func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	c.timing = testTiming()
	return c
}

func newFailingCreateClient(t *testing.T, hook func(attempt int)) (*Client, *failingCreateClient) {
	t.Helper()
	c := newCreateContextClient(t)
	f := &failingCreateClient{hook: hook}
	c.sandboxes = f
	return c, f
}

// TestCreateSandboxReturnsCallerContextErrorAfterFailedAttempt checks that a
// failed RPC returns the caller's context error when the caller context
// ended during that RPC, whichever error the RPC itself reported, and that no
// further attempt follows.
func TestCreateSandboxReturnsCallerContextErrorAfterFailedAttempt(t *testing.T) {
	t.Parallel()
	t.Run("initial attempt canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c, f := newFailingCreateClient(t, func(int) { cancel() })
		sb, err := c.CreateSandbox(ctx, validParams())
		if sb != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("CreateSandbox returned %v and an error that is not the caller's context.Canceled (unavailable: %v)", sb, connect.CodeOf(err) == connect.CodeUnavailable)
		}
		if keys := f.idempotencyKeys(); len(keys) != 1 {
			t.Fatalf("%d attempts, want 1", len(keys))
		}
	})

	t.Run("retry attempt past the caller deadline", func(t *testing.T) {
		// The fake clock keeps a scheduler pause from spending the retry
		// window before the second attempt.
		synctest.Test(t, func(t *testing.T) {
			ctx := newExpiringContext()
			// Attempt 1 fails while the context is live, so the SDK retries
			// with the same key. The deadline passes during attempt 2.
			c, f := newFailingCreateClient(t, func(attempt int) {
				if attempt == 2 {
					ctx.expire()
				}
			})
			sb, err := c.CreateSandbox(ctx, validParams())
			if sb != nil || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("CreateSandbox returned %v and an error that is not the caller's context.DeadlineExceeded (unavailable: %v)", sb, connect.CodeOf(err) == connect.CodeUnavailable)
			}
			keys := f.idempotencyKeys()
			if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
				t.Fatalf("keys %q, want 2 attempts with one idempotency key", keys)
			}
		})
	})
}

// TestCreateSandboxRetryWindowEndsWithLastFailureForLiveCaller checks that a
// retry window that ends while the caller context is live still returns the
// last failure of the window and not a context error, and that every attempt
// uses the same idempotency key. The window of one nanosecond has ended once
// the first failure is recorded, so the test waits for nothing.
func TestCreateSandboxRetryWindowEndsWithLastFailureForLiveCaller(t *testing.T) {
	t.Parallel()
	c, f := newFailingCreateClient(t, nil)
	c.timing.createRetryWindow = 1
	sb, err := c.CreateSandbox(context.Background(), validParams())
	if sb != nil || err == nil {
		t.Fatalf("CreateSandbox returned %v, %v; want the last failure", sb, err)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errCreateDeadline) {
		t.Fatal("CreateSandbox returned a cancellation instead of the last failure of the window")
	}
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("code %v, want the last failure (unavailable)", connect.CodeOf(err))
	}
	keys := f.idempotencyKeys()
	if len(keys) == 0 || keys[0] == "" {
		t.Fatalf("keys %q, want at least one attempt with an idempotency key", keys)
	}
	for _, k := range keys {
		if k != keys[0] {
			t.Fatalf("keys %q, want one idempotency key", keys)
		}
	}
}

// TestCreateSandboxRetriesWithOneKeyWithinWindow checks that retryable
// failures inside the window reuse one idempotency key until the call
// succeeds, and that a live caller context never turns them into a context
// error.
func TestCreateSandboxRetriesWithOneKeyWithinWindow(t *testing.T) {
	t.Parallel()
	// The fake clock keeps a scheduler pause from spending the retry window
	// before the second or third attempt.
	synctest.Test(t, func(t *testing.T) {
		c, _ := newFailingCreateClient(t, nil)
		f := &succeedingAfterCreateClient{failures: 2}
		c.sandboxes = f
		sb, err := c.CreateSandbox(context.Background(), validParams())
		if err != nil || sb == nil {
			t.Fatalf("CreateSandbox returned %v, %v; want a sandbox", sb, err)
		}
		f.mu.Lock()
		keys := append([]string(nil), f.keys...)
		f.mu.Unlock()
		if len(keys) != 3 || keys[0] == "" || keys[0] != keys[1] || keys[1] != keys[2] {
			t.Fatalf("keys %q, want 3 attempts with one idempotency key", keys)
		}
	})
}

// succeedingAfterCreateClient fails CreateSandbox with a retryable error
// `failures` times and then answers it.
type succeedingAfterCreateClient struct {
	ownsandv1connect.SandboxServiceClient
	failures int

	mu     sync.Mutex
	keys   []string
	labels []map[string]string
}

func (f *succeedingAfterCreateClient) CreateSandbox(_ context.Context, req *connect.Request[ownsandv1.CreateSandboxRequest]) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, req.Msg.GetIdempotencyKey())
	f.labels = append(f.labels, maps.Clone(req.Msg.GetLabels()))
	if len(f.keys) <= f.failures {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("test control plane unavailable"))
	}
	return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: &ownsandv1.Sandbox{SandboxId: req.Msg.GetIdempotencyKey()}}), nil
}

// scriptedCreateClient can release a response after cancellation. Connect can
// otherwise end the RPC itself before the SDK gets a chance to check the result.
type scriptedCreateClient struct {
	ownsandv1connect.SandboxServiceClient
	requests []*ownsandv1.CreateSandboxRequest
	reply    func(ctx context.Context, attempt int) (*connect.Response[ownsandv1.CreateSandboxResponse], error)
}

func (f *scriptedCreateClient) CreateSandbox(ctx context.Context, req *connect.Request[ownsandv1.CreateSandboxRequest]) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
	f.requests = append(f.requests, proto.CloneOf(req.Msg))
	return f.reply(ctx, len(f.requests))
}

func (f *scriptedCreateClient) checkRequests(t *testing.T, count int) {
	t.Helper()
	if len(f.requests) != count {
		t.Fatalf("sent %d requests, want %d", len(f.requests), count)
	}
	if f.requests[0].GetIdempotencyKey() == "" {
		t.Fatal("request has no idempotency key")
	}
	for _, req := range f.requests[1:] {
		if !proto.Equal(f.requests[0], req) {
			t.Fatal("retry changed the request")
		}
	}
}

func TestCreateSandboxRejectsSuccessAfterCallerEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		attempts  int
		callerErr error
	}{
		{"initial canceled", 1, context.Canceled},
		{"retry canceled", 2, context.Canceled},
		{"initial caller deadline", 1, context.DeadlineExceeded},
		{"retry caller deadline", 2, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCreateContextClient(t)
				var ctx context.Context
				var cancel context.CancelFunc
				if tc.callerErr == context.DeadlineExceeded {
					ctx, cancel = context.WithTimeout(context.Background(), 2*c.timing.backoffMin)
				} else {
					ctx, cancel = context.WithCancel(context.Background())
				}
				defer cancel()
				created := &ownsandv1.Sandbox{SandboxId: mustID(t), State: ownsandv1.SandboxState_SANDBOX_STATE_CREATING}
				rpc := &scriptedCreateClient{
					reply: func(_ context.Context, attempt int) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
						if attempt < tc.attempts {
							return nil, connect.NewError(connect.CodeUnavailable, errors.New("first failure"))
						}
						if tc.callerErr == context.Canceled {
							cancel()
						}
						<-ctx.Done()
						return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: created}), nil
					},
				}
				c.sandboxes = rpc
				sb, err := c.CreateSandbox(ctx, validParams())
				if sb != nil || err != tc.callerErr {
					t.Fatalf("received sandbox=%t, error=%v, want no sandbox and %v", sb != nil, err, tc.callerErr)
				}
				rpc.checkRequests(t, tc.attempts)
			})
		})
	}
}

func TestCreateSandboxChecksRetryWindowAtSettlement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		attempts int
		wait     func(context.Context, time.Duration)
		want     error
		missing  bool
	}{
		{"late retry", 2, func(ctx context.Context, _ time.Duration) { <-ctx.Done() }, errCreateDeadline, false},
		{"timely retry", 2, func(_ context.Context, left time.Duration) { time.Sleep(left - time.Nanosecond) }, nil, false},
		{"slow initial success", 1, func(_ context.Context, window time.Duration) { time.Sleep(window + time.Nanosecond) }, nil, false},
		{"timely retry missing sandbox", 2, func(context.Context, time.Duration) {}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCreateContextClient(t)
				firstFailure := connect.NewError(connect.CodeUnavailable, errors.New("first failure"))
				created := &ownsandv1.Sandbox{SandboxId: mustID(t), State: ownsandv1.SandboxState_SANDBOX_STATE_CREATING}
				rpc := &scriptedCreateClient{
					reply: func(ctx context.Context, attempt int) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
						if attempt < tc.attempts {
							return nil, firstFailure
						}
						left := c.timing.createRetryWindow
						if attempt > 1 {
							left -= c.timing.backoffMin
						}
						tc.wait(ctx, left)
						if cause := context.Cause(ctx); cause != tc.want {
							t.Fatalf("attempt context cause %v, want %v", cause, tc.want)
						}
						res := &ownsandv1.CreateSandboxResponse{}
						if !tc.missing {
							res.Sandbox = created
						}
						return connect.NewResponse(res), nil
					},
				}
				c.sandboxes = rpc
				sb, err := c.CreateSandbox(context.Background(), validParams())
				switch {
				case tc.want != nil:
					if sb != nil || err != firstFailure {
						t.Fatalf("received sandbox=%t, error=%v, want no sandbox and the first failure", sb != nil, err)
					}
				case tc.missing:
					if sb != nil || err == nil || err.Error() != "ownsand: CreateSandbox response carried no sandbox" {
						t.Fatalf("received sandbox=%t, error=%v, want the missing-sandbox error", sb != nil, err)
					}
				default:
					if err != nil || sb == nil || sb.ID() != created.GetSandboxId() {
						t.Fatalf("received sandbox=%t, error=%v, want the created sandbox", sb != nil, err)
					}
				}
				rpc.checkRequests(t, tc.attempts)
			})
		})
	}
}

// createSettlementContext lets the test move the clock while the SDK is
// processing a settled RPC, after the attempt timer has been stopped.
type createSettlementContext struct {
	context.Context
	onErr func()
}

func (c *createSettlementContext) Err() error {
	if c.onErr != nil {
		hook := c.onErr
		c.onErr = nil
		hook()
	}
	return c.Context.Err()
}

func TestCreateSandboxChecksElapsedTimeWithoutTimerCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := newCreateContextClient(t)
		caller := &createSettlementContext{Context: context.Background()}
		firstFailure := connect.NewError(connect.CodeUnavailable, errors.New("first failure"))
		created := &ownsandv1.Sandbox{SandboxId: mustID(t), State: ownsandv1.SandboxState_SANDBOX_STATE_CREATING}
		rpc := &scriptedCreateClient{
			reply: func(ctx context.Context, attempt int) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
				if attempt == 1 {
					return nil, firstFailure
				}
				caller.onErr = func() {
					time.Sleep(c.timing.createRetryWindow - c.timing.backoffMin)
					if errors.Is(context.Cause(ctx), errCreateDeadline) {
						t.Fatal("retry timer delivered cancellation")
					}
				}
				return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: created}), nil
			},
		}
		c.sandboxes = rpc
		sb, err := c.CreateSandbox(caller, validParams())
		if sb != nil || err != firstFailure {
			t.Fatalf("received sandbox=%t, error=%v, want no sandbox and the first failure", sb != nil, err)
		}
		rpc.checkRequests(t, 2)
	})
}

// TestCreateSandboxRejectsInvalidUTF8LabelWithoutRPC checks that a label that
// is not valid UTF-8 ends CreateSandbox with a local validation error before
// any RPC or retry backoff. Protobuf marshaling would otherwise fail inside
// the Connect client with a non-wire error that the retry loop treats as an
// interrupted call.
func TestCreateSandboxRejectsInvalidUTF8LabelWithoutRPC(t *testing.T) {
	t.Parallel()
	for name, labels := range map[string]map[string]string{
		"key":   {"k\xffsecret": "v"},
		"value": {"k": "v\xc3secret"},
	} {
		t.Run(name, func(t *testing.T) {
			// The bubble's fake clock advances only when every goroutine is
			// blocked, so elapsed fake time is non-zero only when the SDK
			// waits on a timer such as a retry backoff. A scheduler pause of
			// the test process cannot change it.
			synctest.Test(t, func(t *testing.T) {
				c, f := newFailingCreateClient(t, nil)
				p := validParams()
				p.Labels = labels
				start := time.Now()
				_, err := c.CreateSandbox(context.Background(), p)
				elapsed := time.Since(start)
				if !validate.IsValidationError(err) {
					t.Fatalf("err = %v, want a validation error", err)
				}
				if strings.Contains(err.Error(), "secret") {
					t.Errorf("error contains the label: %v", err)
				}
				if keys := f.idempotencyKeys(); len(keys) != 0 {
					t.Errorf("%d RPCs sent, want none", len(keys))
				}
				if elapsed != 0 {
					t.Errorf("took %v of fake time, want no retry backoff", elapsed)
				}
			})
		})
	}
}

// TestCreateSandboxKeepsValidUnicodeLabelsAndRecovery checks that valid
// Unicode labels, including a literal U+FFFD, reach the control plane
// unchanged on both attempts and that a lost response is still retried with
// one key.
func TestCreateSandboxKeepsValidUnicodeLabelsAndRecovery(t *testing.T) {
	t.Parallel()
	// The fake clock keeps a scheduler pause from spending the retry window
	// before the retry.
	synctest.Test(t, func(t *testing.T) {
		c, _ := newFailingCreateClient(t, nil)
		f := &succeedingAfterCreateClient{failures: 1}
		c.sandboxes = f
		p := validParams()
		want := map[string]string{"ké�": "v\U0001F600�"}
		// A separate copy goes to the SDK, so that a change to the caller's map
		// cannot also change the expected labels.
		p.Labels = maps.Clone(want)
		if sb, err := c.CreateSandbox(context.Background(), p); err != nil || sb == nil {
			t.Fatalf("CreateSandbox returned %v, %v; want a sandbox", sb, err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.keys) != 2 || f.keys[0] != f.keys[1] {
			t.Fatalf("keys %q, want 2 attempts with one idempotency key", f.keys)
		}
		for i, got := range f.labels {
			if !maps.Equal(got, want) {
				t.Errorf("attempt %d labels %q, want %q", i+1, got, want)
			}
		}
	})
}
