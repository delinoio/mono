// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

type deleteWaitRead struct {
	pid      uint32
	deadline time.Time
}

// deleteWaitCompletion records how PostgreSQL finished one matching state read.
type deleteWaitCompletion struct {
	err      error
	rows     int64
	deadline time.Time
	at       time.Time
}

// check rejects a completion that does not prove the late read returned the
// sandbox row after the advertised deadline. A SELECT that matches no row also
// reports a nil trace error, so the row count must be checked explicitly.
func (c deleteWaitCompletion) check() error {
	if c.err != nil {
		return fmt.Errorf("state read failed: %w", c.err)
	}
	if c.rows != 1 {
		return fmt.Errorf("state read returned %d rows, want the sandbox row", c.rows)
	}
	if c.deadline.IsZero() || c.at.Before(c.deadline) {
		return fmt.Errorf("state read completed at %v, before the advertised deadline %v", c.at, c.deadline)
	}
	return nil
}

type deleteWaitTrace struct {
	sandboxID           string
	blockRead           int32
	finishAfterDeadline bool
	reads               atomic.Int32
	started             chan deleteWaitRead
	completed           chan deleteWaitCompletion
	unblock             chan struct{}
}

// deleteWaitLateRead is the context value that carries a late-finishing read
// back to TraceQueryEnd.
type deleteWaitLateRead struct {
	trace    *deleteWaitTrace
	deadline time.Time
}

type deleteWaitTracer struct {
	active atomic.Pointer[deleteWaitTrace]
}

type deleteWaitReadKey struct{}

func (tr *deleteWaitTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	trace := tr.active.Load()
	principal, _ := auth.PrincipalFrom(ctx)
	if trace == nil || !principal.IsUser() || !strings.HasSuffix(data.SQL, "FROM sandboxes s LEFT JOIN devices d ON d.device_id = s.device_id WHERE s.organization_id = $1 AND s.sandbox_id = $2") ||
		data.Args[1] != trace.sandboxID {
		return ctx
	}
	read := trace.reads.Add(1)
	deadline, _ := ctx.Deadline()
	trace.started <- deleteWaitRead{pid: conn.PgConn().PID(), deadline: deadline}
	if trace.finishAfterDeadline {
		return context.WithValue(ctx, deleteWaitReadKey{}, deleteWaitLateRead{trace: trace, deadline: deadline})
	}
	if read == trace.blockRead {
		// Give the test time to acquire the lock before PostgreSQL runs the query.
		select {
		case <-trace.unblock:
		case <-ctx.Done():
		}
	}
	return ctx
}

func (*deleteWaitTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	late, ok := ctx.Value(deleteWaitReadKey{}).(deleteWaitLateRead)
	if !ok {
		return
	}
	if data.Err == nil {
		// PostgreSQL finished the query. Hold the result until the advertised deadline.
		time.Sleep(time.Until(late.deadline))
	}
	late.trace.completed <- deleteWaitCompletion{
		err: data.Err, rows: data.CommandTag.RowsAffected(), deadline: late.deadline, at: time.Now(),
	}
}

func newDeleteWaitEnv(t *testing.T, tracer *deleteWaitTracer, commandWait time.Duration) *testenv.Env {
	t.Helper()
	return testenv.New(t, func(o *app.Options) {
		o.Timing.CommandWait = commandWait
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = tracer
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
}

func TestDeleteSandboxWaitDeadline(t *testing.T) {
	t.Parallel()
	const commandWait = 900 * time.Millisecond
	for _, scenario := range []struct {
		name      string
		blockRead int32
	}{
		{name: "initial_read", blockRead: 1},
		{name: "notification_refresh", blockRead: 2},
		{name: "between_reads"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx := t.Context()
			tracer := &deleteWaitTracer{}
			env := newDeleteWaitEnv(t, tracer, commandWait)
			org := env.NewOrg("alice")
			_, agent := setupAgent(t, env, org, nil)
			client := org.OwnerClient
			created, err := client.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
			if err != nil {
				t.Fatal(err)
			}
			id := created.Msg.GetSandbox().GetSandboxId()
			const running = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
			waitState(t, client, org.ID, id, running)
			agent.SetOnCommand(func(agent *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				if cmd.GetDeleteSandbox() != nil {
					return nil
				}
				return agent.DefaultAnswer(cmd)
			})

			trace := &deleteWaitTrace{
				sandboxID: id, blockRead: scenario.blockRead,
				started: make(chan deleteWaitRead, 8), unblock: make(chan struct{}),
			}
			tracer.active.Store(trace)
			type result struct {
				response *connect.Response[ownsandv1.DeleteSandboxResponse]
				err      error
			}
			finished := make(chan result, 1)
			deleteCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			go func() {
				resp, err := client.Sandbox.DeleteSandbox(deleteCtx, connect.NewRequest(&ownsandv1.DeleteSandboxRequest{
					OrganizationId: org.ID, SandboxId: id,
				}))
				finished <- result{resp, err}
			}()
			nextRead := func() deleteWaitRead {
				t.Helper()
				select {
				case read := <-trace.started:
					return read
				case <-deleteCtx.Done():
					t.Fatal("delete did not start the expected state read")
					return deleteWaitRead{}
				}
			}
			first := nextRead()
			blocked := first
			if scenario.blockRead == 2 {
				// A nonterminal update wakes the waiter before the first poll.
				agent.SendUpdate(agent.SetSandbox(id, running, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED))
				blocked = nextRead()
			}

			var lock pgx.Tx
			if scenario.blockRead != 0 {
				// Hold the lock and observe it on dedicated connections: the
				// blocked delete read occupies a pooled connection, so a pooled
				// observer cannot run with pool_max_conns=2.
				lock = holdFixtureLock(t, env.DB.Pool, "LOCK TABLE sandboxes IN ACCESS EXCLUSIVE MODE")
				close(trace.unblock)
				observeCtx, cancelObserve := context.WithTimeout(ctx, fixtureLockTimeout)
				defer cancelObserve()
				expected := fmt.Sprintf("delete state read on PID %d to wait for a PostgreSQL lock", blocked.pid)
				if err := pollFixtureLockWait(observeCtx, t, env.DB.Pool, expected, func(ctx context.Context, conn *pgx.Conn) (bool, error) {
					var waiting bool
					err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1 AND wait_event_type = 'Lock')", int32(blocked.pid)).Scan(&waiting)
					return waiting, err
				}); err != nil {
					t.Fatal(err)
				}
			}

			select {
			case got := <-finished:
				if scenario.blockRead == 0 {
					if got.err != nil || got.response.Msg.GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
						t.Fatalf("delete between reads = %v, %v", got.response, got.err)
					}
				} else if !connect.IsWireError(got.err) || connect.CodeOf(got.err) != connect.CodeDeadlineExceeded {
					t.Fatalf("blocked state read = %v, want server deadline_exceeded", got.err)
				}
			case <-time.After(2 * commandWait):
				t.Fatal("delete did not return within the command wait while the SQL lock was held")
			}
			if lock != nil {
				finishFixtureLock(t, "roll back", lock.Rollback)
			}
			if first.deadline.IsZero() || time.Until(first.deadline) > 0 || !blocked.deadline.Equal(first.deadline) {
				t.Fatalf("state read deadlines differ from the expired first-read deadline: first %v, last %v", first.deadline, blocked.deadline)
			}
			if want := max(1, scenario.blockRead); trace.reads.Load() != want {
				t.Fatalf("started %d state reads, want %d", trace.reads.Load(), want)
			}
			if count := env.App.Service.WatcherCount(); count != 0 {
				t.Fatalf("watchers after delete = %d", count)
			}
			var pending bool
			if err := env.DB.Pool.QueryRow(ctx, "SELECT delete_pending FROM sandboxes WHERE sandbox_id = $1", id).Scan(&pending); err != nil || !pending {
				t.Fatalf("delete_pending = %v, %v", pending, err)
			}
			t.Log("verified server response, shared state-read deadline, watcher cleanup, and committed delete")
		})
	}
}

// deleteWaitCallerContext advertises a deadline while the test controls
// cancellation separately.
type deleteWaitCallerContext struct {
	context.Context
	deadline time.Time
}

func (ctx deleteWaitCallerContext) Deadline() (time.Time, bool) {
	return ctx.deadline, true
}

func TestDeleteSandboxRejectsLateStateRead(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	tracer := &deleteWaitTracer{}
	env := newDeleteWaitEnv(t, tracer, 10*time.Second)
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	agent.SetOnCommand(func(agent *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetDeleteSandbox() != nil {
			return nil
		}
		return agent.DefaultAnswer(cmd)
	})

	trace := &deleteWaitTrace{
		sandboxID: id, finishAfterDeadline: true, started: make(chan deleteWaitRead, 8),
		completed: make(chan deleteWaitCompletion, 8),
	}
	tracer.active.Store(trace)
	ctx = auth.WithPrincipal(ctx, auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_USER, ID: "alice"})
	caller, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Cancel if a regression lets the waiter accept the late row.
	env.App.Service.SetAfterSandboxWaitReadForTest(func(context.Context, string) { cancel() })
	t.Cleanup(func() { env.App.Service.SetAfterSandboxWaitReadForTest(nil) })

	// Invoke the handler directly so the transport cannot deliver the timer
	// cancellation before the handler evaluates the late row.
	deadline := time.Now().Add(time.Second)
	handler := api.SandboxHandler{Service: env.App.Service}
	resp, err := handler.DeleteSandbox(deleteWaitCallerContext{caller, deadline},
		connect.NewRequest(&ownsandv1.DeleteSandboxRequest{OrganizationId: org.ID, SandboxId: id}))
	if got := trace.reads.Load(); got != 1 {
		t.Fatalf("started %d state reads, want 1", got)
	}
	if read := <-trace.started; !read.deadline.Equal(deadline) {
		t.Fatalf("state read deadline = %v, want caller deadline %v", read.deadline, deadline)
	}
	select {
	case completion := <-trace.completed:
		// The handler may return before the late read completes, so a missing
		// completion is a fixture failure, not a pass.
		if err := completion.check(); err != nil {
			t.Fatalf("late state read completion: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("late state read did not complete")
	}
	if caller.Err() != nil || resp != nil || connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("late state read = %v, %v, caller context = %v, want deadline_exceeded with an active caller", resp, err, caller.Err())
	}
	if count := env.App.Service.WatcherCount(); count != 0 {
		t.Fatalf("watchers after delete = %d", count)
	}
	var pending bool
	if err := env.DB.Pool.QueryRow(ctx, "SELECT delete_pending FROM sandboxes WHERE sandbox_id = $1", id).Scan(&pending); err != nil || !pending {
		t.Fatalf("delete_pending = %v, %v", pending, err)
	}
	t.Log("rejected a late PostgreSQL row before caller cancellation and preserved the committed delete")
}

func TestDeleteWaitCompletionCheck(t *testing.T) {
	t.Parallel()
	deadline := time.Now()
	for _, tc := range []struct {
		name       string
		completion deleteWaitCompletion
		wantErr    bool
	}{
		{name: "late row", completion: deleteWaitCompletion{rows: 1, deadline: deadline, at: deadline.Add(time.Millisecond)}},
		{name: "exactly at deadline", completion: deleteWaitCompletion{rows: 1, deadline: deadline, at: deadline}},
		{name: "zero rows", completion: deleteWaitCompletion{rows: 0, deadline: deadline, at: deadline.Add(time.Millisecond)}, wantErr: true},
		{name: "extra rows", completion: deleteWaitCompletion{rows: 2, deadline: deadline, at: deadline.Add(time.Millisecond)}, wantErr: true},
		{name: "query error", completion: deleteWaitCompletion{err: context.Canceled, rows: 1, deadline: deadline, at: deadline.Add(time.Millisecond)}, wantErr: true},
		{name: "before deadline", completion: deleteWaitCompletion{rows: 1, deadline: deadline, at: deadline.Add(-time.Millisecond)}, wantErr: true},
		{name: "no deadline", completion: deleteWaitCompletion{rows: 1, at: deadline}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := tc.completion.check(); (err != nil) != tc.wantErr {
				t.Fatalf("check() = %v, want error %v", err, tc.wantErr)
			}
		})
	}
}
