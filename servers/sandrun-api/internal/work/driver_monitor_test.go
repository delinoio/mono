// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/link"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
)

// acquireRecorder counts the acquire attempts of a closed pool that failed. It
// is the observation checkpoint that shows a follower reached the database
// lookup before it waited.
type acquireRecorder struct {
	failed atomic.Int64
}

func (*acquireRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (*acquireRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (*acquireRecorder) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	return ctx
}

func (r *acquireRecorder) TraceAcquireEnd(_ context.Context, _ *pgxpool.Pool, data pgxpool.TraceAcquireEndData) {
	if data.Err != nil {
		r.failed.Add(1)
	}
}

// requireFailedLookup fails the checkpoint when the follower never attempted
// the active-link lookup.
func requireFailedLookup(failed int64) error {
	if failed < 1 {
		return errors.New("the follower recorded no failed active-link lookup before it waited")
	}
	return nil
}

// runFollower runs follow against an engine whose pool is closed, checks that
// cancellation ends it immediately, and returns the number of failed acquires
// that the pool recorded.
func runFollower(t *testing.T, follow func(ctx context.Context, e *Engine)) int64 {
	t.Helper()
	// A closed pool fails the active-link lookup without connecting to PostgreSQL.
	recorder := &acquireRecorder{}
	pool := newClosedPoolTraced(t, recorder)

	var e *Engine
	_, err := app.New(app.Options{
		DB: &db.DB{Pool: pool}, Logger: slog.New(slog.DiscardHandler), Secrets: &secrets.Keyring{},
		Extensions: []app.Extension{func(r *app.Registry) error {
			links := link.Register(r, nil, nil, link.RemovalOptions{})
			e = New(r.Service, links, nil, nil, Timing{SandboxPoll: time.Hour})
			return nil
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			follow(ctx, e)
		}()

		synctest.Wait()
		select {
		case <-done:
			t.Fatal("the follower exited after the lookup failure")
		default:
		}
		start := time.Now()
		cancel()
		<-done
		if spent := time.Since(start); spent != 0 {
			t.Fatalf("cancellation took %v, want immediate exit", spent)
		}
	})
	return recorder.failed.Load()
}

func TestProgramFollowerCancelsLinkRetry(t *testing.T) {
	failed := runFollower(t, func(ctx context.Context, e *Engine) {
		e.followProgram(ctx, &Runner{OrganizationID: "org", ID: "runner", SandboxID: "sandbox", ProgramExecID: "exec"})
	})
	if err := requireFailedLookup(failed); err != nil {
		t.Fatal(err)
	}
}

// TestFollowerWithoutLookupFailsCheckpoint is the control for the checkpoint: a
// follower that only waits for cancellation also passes the cancellation check,
// so only the lookup count tells it apart from a real follower.
func TestFollowerWithoutLookupFailsCheckpoint(t *testing.T) {
	failed := runFollower(t, func(ctx context.Context, _ *Engine) { <-ctx.Done() })
	if failed != 0 {
		t.Fatalf("the idle follower recorded %d failed lookups, want 0", failed)
	}
	if requireFailedLookup(failed) == nil {
		t.Fatal("the checkpoint accepted a follower without a lookup")
	}
}

// getSandboxClient answers GetSandbox with get and fails every other call.
type getSandboxClient struct {
	ownsandclient.Client
	get func(ctx context.Context) (*ownsandv1.Sandbox, error)
}

func (c getSandboxClient) GetSandbox(ctx context.Context, _ string) (*ownsandv1.Sandbox, error) {
	return c.get(ctx)
}

func TestCheckSandboxBoundsStatusRead(t *testing.T) {
	// A closed pool makes the transaction of sandboxEnded fail without
	// PostgreSQL, so runner_sandbox_end_failed shows that the driver tried
	// to end the runner.
	pool := newClosedPool(t)

	const timeout = 7 * time.Second
	running := &ownsandv1.Sandbox{SandboxId: "sandbox", State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}
	blockUntilDone := func(ctx context.Context) (*ownsandv1.Sandbox, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	for _, tc := range []struct {
		name string
		get  func(ctx context.Context) (*ownsandv1.Sandbox, error)
		// cancelParent cancels the driver context before the read.
		cancelParent  bool
		wantSandbox   bool
		wantElapsed   time.Duration
		wantTransient bool
		wantEnded     bool
	}{
		{name: "prompt success", get: func(context.Context) (*ownsandv1.Sandbox, error) { return running, nil }, wantSandbox: true},
		{name: "stalled read", get: blockUntilDone, wantElapsed: timeout, wantTransient: true},
		{name: "deadline error", get: func(context.Context) (*ownsandv1.Sandbox, error) {
			return nil, connect.NewError(connect.CodeDeadlineExceeded, errors.New("deadline"))
		}, wantTransient: true},
		{name: "unavailable", get: func(context.Context) (*ownsandv1.Sandbox, error) {
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("unavailable"))
		}, wantTransient: true},
		{name: "not found", get: func(context.Context) (*ownsandv1.Sandbox, error) {
			return nil, connect.NewWireError(connect.CodeNotFound, errors.New("sandbox not found"))
		}, wantEnded: true},
		{name: "intermediary not found", get: func(context.Context) (*ownsandv1.Sandbox, error) {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("404 from a gateway"))
		}, wantTransient: true},
		{name: "terminal state", get: func(context.Context) (*ownsandv1.Sandbox, error) {
			return &ownsandv1.Sandbox{SandboxId: "sandbox", State: ownsandv1.SandboxState_SANDBOX_STATE_FAILED}, nil
		}, wantEnded: true},
		{name: "driver stopped", get: blockUntilDone, cancelParent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var logs bytes.Buffer
				e := New(&api.Service{DB: &db.DB{Pool: pool}, Logger: slog.New(slog.NewTextHandler(&logs, nil))},
					nil, nil, nil, Timing{CreateTimeout: timeout, SandboxPoll: time.Hour})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.cancelParent {
					cancel()
				}
				start := time.Now()
				sb := e.checkSandbox(ctx, getSandboxClient{get: tc.get}, &Runner{ID: "runner", SandboxID: "sandbox"})
				if elapsed := time.Since(start); elapsed != tc.wantElapsed {
					t.Fatalf("status read took %v, want %v", elapsed, tc.wantElapsed)
				}
				if (sb != nil) != tc.wantSandbox {
					t.Fatalf("sandbox = %v, want present: %t", sb, tc.wantSandbox)
				}
				if got := strings.Contains(logs.String(), "runner_sandbox_status_failed"); got != tc.wantTransient {
					t.Fatalf("transient failure logged = %t, want %t\n%s", got, tc.wantTransient, logs.String())
				}
				if got := strings.Contains(logs.String(), "runner_sandbox_end_failed"); got != tc.wantEnded {
					t.Fatalf("sandbox end attempted = %t, want %t\n%s", got, tc.wantEnded, logs.String())
				}
			})
		})
	}
}
