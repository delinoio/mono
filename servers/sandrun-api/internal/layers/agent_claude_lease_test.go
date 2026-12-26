// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/claude/claudefake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

// claudeLeaseOrder spawns one order whose hook ran for hookDelay before it
// sent the request, and returns the request.
// hookAtOnce models a hook that sends its request at once: it reports zero
// milliseconds. A zero HookDelay instead reports the real run time of the hook,
// which on a slow host moves the queue time behind the fake clock. A test that
// compares the queue time exactly must use this value.
const hookAtOnce = time.Nanosecond

func (w *claudeWorld) claudeLeaseOrder(t *testing.T, order string, hookDelay time.Duration) *sandrunv1.Request {
	t.Helper()
	if code, stderr := w.proc(t).Spawn(claudefake.Spawn{OrderID: order, SessionID: "session_03", WorkOrder: claudeWorkOrder, HookDelay: hookDelay}); code != 0 {
		t.Fatalf("hook exit %d: %s", code, stderr)
	}
	return w.requestBySource(t, order)
}

func (w *claudeWorld) wantExpired(t *testing.T, id string) {
	t.Helper()
	r := w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	if r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT {
		t.Fatalf("end reason = %v, want MAX_QUEUE_WAIT", r.GetEndReason())
	}
	if c := w.storedWorkOrder(t, id); c != nil {
		t.Fatal("the work order is still stored after the request expired")
	}
}

func (w *claudeWorld) wantQueued(t *testing.T, id string) {
	t.Helper()
	if st := w.request(t, id).GetState(); st != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("request state = %v, want QUEUED", st)
	}
}

// TestClaudeWorkOrderLeaseCountsIntakeTime: the work order expires with the
// lease of its spawn request, which runs from the start of the hook, not
// from the insert of the request. Time that the request spent before the
// insert never extends the work order.
func TestClaudeWorkOrderLeaseCountsIntakeTime(t *testing.T) {
	t.Parallel()
	const expectedSpawn = 2 * time.Minute

	t.Run("delayed hook", func(t *testing.T) {
		t.Parallel()
		w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, expectedSpawn)
		w.full()
		base := w.env.Clock.Now()
		r := w.claudeLeaseOrder(t, "order-lease-hook", 90*time.Second)
		id := r.GetRequestId()
		if got, want := r.GetQueuedAt().AsTime(), base.Add(-90*time.Second); !got.Equal(want) {
			t.Fatalf("queued at %v, want the start of the hook %v", got, want)
		}
		// 30 seconds of the lease are left; the old deadline had 120.
		w.env.Clock.Advance(29 * time.Second)
		w.wantQueued(t, id)
		// A repeated delivery of the order creates nothing and keeps the times.
		if code, _ := w.proc(t).Spawn(claudefake.Spawn{OrderID: "order-lease-hook", SessionID: "session_03", WorkOrder: claudeWorkOrder}); code != 0 {
			t.Fatal(code)
		}
		if again := w.request(t, id); !again.GetQueuedAt().AsTime().Equal(r.GetQueuedAt().AsTime()) {
			t.Fatalf("a repeated delivery moved the queue time to %v", again.GetQueuedAt().AsTime())
		}
		w.env.Clock.Advance(2 * time.Second)
		w.wantExpired(t, id)
		if got := len(w.fake.Sandboxes(w.osOrg)); got != 0 {
			t.Fatalf("an expired order created %d sandboxes", got)
		}
	})

	t.Run("timely hook", func(t *testing.T) {
		t.Parallel()
		w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, expectedSpawn)
		w.full()
		base := w.env.Clock.Now()
		r := w.claudeLeaseOrder(t, "order-lease-timely", hookAtOnce)
		id := r.GetRequestId()
		if got := r.GetQueuedAt().AsTime(); !got.Equal(base) {
			t.Fatalf("queued at %v, want the insert time %v", got, base)
		}
		w.env.Clock.Advance(expectedSpawn - time.Second)
		w.wantQueued(t, id)
		w.env.Clock.Advance(2 * time.Second)
		w.wantExpired(t, id)
	})

	t.Run("lease ended before admission", func(t *testing.T) {
		t.Parallel()
		w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, expectedSpawn)
		// The hook ran for longer than the lease: the request expires at once
		// and no runner is prepared for it.
		r := w.claudeLeaseOrder(t, "order-lease-over", 10*time.Minute)
		if got, want := r.GetQueuedAt().AsTime(), w.env.Clock.Now().Add(-expectedSpawn); !got.Equal(want) {
			t.Fatalf("queued at %v, want %v (the lease length before the read)", got, want)
		}
		w.wantExpired(t, r.GetRequestId())
		if got := len(w.fake.Sandboxes(w.osOrg)); got != 0 {
			t.Fatalf("an expired order created %d sandboxes", got)
		}
	})

	t.Run("shorter profile wait", func(t *testing.T) {
		t.Parallel()
		w := newClaudeWorldWithProfile(t, agentProfileProto("claude-agents", "", sandrunv1.GuestOs_GUEST_OS_LINUX, 20*time.Second), expectedSpawn)
		w.full()
		// 110 seconds of the lease are left, but the profile allows 20 from the insert.
		id := w.claudeLeaseOrder(t, "order-lease-profile", 10*time.Second).GetRequestId()
		w.env.Clock.Advance(19 * time.Second)
		w.wantQueued(t, id)
		w.env.Clock.Advance(2 * time.Second)
		w.wantExpired(t, id)
	})

	t.Run("delay in admission", func(t *testing.T) {
		t.Parallel()
		w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, expectedSpawn)
		w.full()
		base := w.env.Clock.Now()
		const order = "order-lease-admission"
		ctx := t.Context()
		// Hold the admission lock of the order so that the hook request waits in
		// admission after sandrun-api read it.
		conn, closeHolder := openLockFixtureConn(t, ctx, w.env, "holder")
		t.Cleanup(closeHolder)
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(context.Background())
		var blocker int32
		if err := tx.QueryRow(ctx, `SELECT pg_backend_pid() FROM (SELECT pg_advisory_xact_lock(
			hashtextextended('sandrun.direct-demand:' || $1::uuid::text || ':' || $2::smallint::text || ':' || $3::text, 0))) l`,
			w.org.ID, int16(sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE), order).Scan(&blocker); err != nil {
			t.Fatal(err)
		}
		type spawned struct {
			code int
			err  error
		}
		done := make(chan spawned, 1)
		p := w.proc(t)
		go func() {
			code, _, err := p.SpawnErr(claudefake.Spawn{OrderID: order, SessionID: "session_03", WorkOrder: claudeWorkOrder, HookDelay: hookAtOnce})
			done <- spawned{code, err}
		}()
		waitForLockWaiter(t, w.env, lockWait{blockerPID: blocker, query: "sandrun.direct-demand"})
		w.env.Clock.Advance(90 * time.Second)
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		if s := <-done; s.err != nil || s.code != 0 {
			t.Fatalf("hook exit %d, error %v", s.code, s.err)
		}
		r := w.requestBySource(t, order)
		if got := r.GetQueuedAt().AsTime(); !got.Equal(base) {
			t.Fatalf("queued at %v, want the time sandrun-api read the request %v", got, base)
		}
		// 30 seconds of the lease are left at the insert.
		w.env.Clock.Advance(29 * time.Second)
		w.wantQueued(t, r.GetRequestId())
		w.env.Clock.Advance(2 * time.Second)
		w.wantExpired(t, r.GetRequestId())
	})
}

// TestClaudeWorkOrderLeaseEndsBeforeHandoff: a runner that is prepared for an
// order whose lease passes while the runner prepares never receives the order
// or launches the program, although the old deadline from the insert is still
// ahead. A timely order keeps its single-use handoff.
func TestClaudeWorkOrderLeaseEndsBeforeHandoff(t *testing.T) {
	t.Parallel()
	const expectedSpawn = 2 * time.Minute
	const runnerCommand = "'claude' 'self-hosted-runner'"
	for _, scenario := range []string{"delayed hook", "timely hook"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, expectedSpawn)
			writing, allowWrite := make(chan struct{}), make(chan struct{})
			beginWrite := sync.OnceFunc(func() { close(writing) })
			releaseWrite := sync.OnceFunc(func() { close(allowWrite) })
			t.Cleanup(releaseWrite)
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.OnFileWriteFinish = func(ctx context.Context, _ ownsand.FileWriteParams) error {
					beginWrite()
					select {
					case <-allowWrite:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}
			})
			var launches atomic.Int32
			exec, attach := w.fake.Exec, w.fake.Attach
			w.fake.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
				if strings.Contains(p.Command[len(p.Command)-1], runnerCommand) {
					launches.Add(1)
				}
				return exec(ctx, sandboxID, p)
			}, attach)

			hookDelay := time.Duration(0)
			if scenario == "delayed hook" {
				hookDelay = 100 * time.Second
			}
			id := w.claudeLeaseOrder(t, "order-lease-handoff", hookDelay).GetRequestId()
			select {
			case <-writing:
			case <-time.After(5 * time.Second):
				t.Fatal("the runner did not reach the credential write")
			}
			w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_STARTING)

			// The delayed order has 20 seconds of its lease left; the timely order has 120.
			w.env.Clock.Advance(21 * time.Second)
			releaseWrite()
			if scenario == "timely hook" {
				w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
				if got := launches.Load(); got != 1 {
					t.Fatalf("runner execs = %d, want 1", got)
				}
				return
			}
			w.wantExpired(t, id)
			if got := launches.Load(); got != 0 {
				t.Fatalf("runner execs = %d, want 0", got)
			}
		})
	}
}
