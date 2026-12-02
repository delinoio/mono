// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/link"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
)

// newClosedPool returns a closed pool that never connects to PostgreSQL. It
// isolates the pool from the PostgreSQL service settings of the environment: a
// PGSERVICE name or service file could make the parse fail, and a pool_min_conns
// setting would start background connections. Because it calls t.Setenv, a test
// that uses it must not run in parallel.
func newClosedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", filepath.Join(t.TempDir(), "absent-pg-service.conf"))
	pool, err := pgxpool.New(t.Context(),
		"postgres://postgres@127.0.0.1/postgres?sslmode=disable&pool_min_conns=0")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	return pool
}

func TestSaveStartResultCancelsRetry(t *testing.T) {
	// A closed pool fails the write without connecting to PostgreSQL.
	pool := newClosedPool(t)

	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		e := New(&api.Service{DB: &db.DB{Pool: pool}, Logger: slog.New(slog.NewTextHandler(&logs, nil))},
			nil, nil, nil, Timing{SandboxPoll: time.Hour})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			e.saveStartResult(ctx, &Runner{ID: "runner"}, StartResult{ProgramExecID: "exec"})
		}()

		synctest.Wait()
		if !strings.Contains(logs.String(), "runner_update_failed") {
			t.Fatal("the start outcome transaction did not fail")
		}
		select {
		case <-done:
			t.Fatal("the driver exited before retrying")
		default:
		}
		start := time.Now()
		cancel()
		<-done
		if spent := time.Since(start); spent != 0 || strings.Count(logs.String(), "runner_update_failed") != 1 {
			t.Fatalf("cancellation took %v and logged %d failures, want immediate exit after one write attempt",
				spent, strings.Count(logs.String(), "runner_update_failed"))
		}
	})
}

func TestProgramFollowerCancelsLinkRetry(t *testing.T) {
	// A closed pool fails the active-link lookup without connecting to PostgreSQL.
	pool := newClosedPool(t)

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
			e.followProgram(ctx, &Runner{OrganizationID: "org", ID: "runner", SandboxID: "sandbox", ProgramExecID: "exec"})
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

// deleteSandboxClient answers DeleteSandbox with del and fails every other call.
type deleteSandboxClient struct {
	ownsandclient.Client
	del func(ctx context.Context) (*ownsandv1.Sandbox, error)
}

func (c deleteSandboxClient) DeleteSandbox(ctx context.Context, _ string) (*ownsandv1.Sandbox, error) {
	return c.del(ctx)
}

// TestRemoveSandboxUnauthenticatedProvenance verifies that only a wire
// unauthenticated error ends the cleanup through the sandbox's idle_ttl. The
// Connect client also reports an intermediary's plain HTTP 401 as
// unauthenticated; that answer says nothing about the OwnSand key, so the
// deletion stays pending for a retry.
func TestRemoveSandboxUnauthenticatedProvenance(t *testing.T) { //nolint:paralleltest // Not parallel: newClosedPool sets process environment variables with t.Setenv.
	// New needs a pool; removeSandbox with a stored sandbox ID never uses it.
	pool := newClosedPool(t)
	deleted := &ownsandv1.Sandbox{SandboxId: "sandbox", State: ownsandv1.SandboxState_SANDBOX_STATE_DELETED}
	for _, tc := range []struct {
		name        string
		err         error
		wantDone    bool
		wantSkipLog bool
	}{
		{name: "success", wantDone: true},
		{name: "wire not found", err: connect.NewWireError(connect.CodeNotFound, errors.New("sandbox not found")), wantDone: true},
		{name: "intermediary not found", err: connect.NewError(connect.CodeNotFound, errors.New("404 from a gateway"))},
		{name: "wire unauthenticated", err: connect.NewWireError(connect.CodeUnauthenticated, errors.New("invalid API key")), wantDone: true, wantSkipLog: true},
		{name: "intermediary unauthenticated", err: connect.NewError(connect.CodeUnauthenticated, errors.New("proxy authentication required"))},
		{name: "wire unavailable", err: connect.NewWireError(connect.CodeUnavailable, errors.New("device busy"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			e := New(&api.Service{DB: &db.DB{Pool: pool}, Logger: slog.New(slog.NewTextHandler(&logs, nil))}, nil, nil, nil, Timing{})
			client := deleteSandboxClient{del: func(context.Context) (*ownsandv1.Sandbox, error) {
				if tc.err != nil {
					return nil, tc.err
				}
				return deleted, nil
			}}
			done := e.removeSandbox(t.Context(), client, &Runner{ID: "runner", SandboxID: "sandbox"})
			if done != tc.wantDone {
				t.Fatalf("removeSandbox = %t, want %t\n%s", done, tc.wantDone, logs.String())
			}
			if got := strings.Contains(logs.String(), "runner_sandbox_delete_skipped"); got != tc.wantSkipLog {
				t.Fatalf("idle_ttl fallback logged = %t, want %t\n%s", got, tc.wantSkipLog, logs.String())
			}
		})
	}
}
