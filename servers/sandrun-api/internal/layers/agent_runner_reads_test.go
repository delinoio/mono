// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor/cursorfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

func TestCursorRunnerGuestReadRecovery(t *testing.T) {
	t.Parallel()
	const preparing = sandrunv1.RunnerState_RUNNER_STATE_PREPARING
	const warm = sandrunv1.RunnerState_RUNNER_STATE_WARM
	for _, tc := range []struct {
		name    string
		state   sandrunv1.RunnerState
		profile bool
		missing bool
	}{
		{name: "prepare profile error", state: preparing, profile: true},
		{name: "cold start request error", state: preparing},
		{name: "warm start request error", state: warm},
		{name: "missing prepare profile", state: preparing, profile: true, missing: true},
		{name: "missing start request", state: warm, missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const key = "guest-input"
			var w *cursorWorld
			var armed atomic.Bool
			var requestReads atomic.Int32
			blocked, resume := make(chan struct{}), make(chan struct{})
			query := " FROM requests WHERE organization_id = $1 AND request_id = $2"
			if tc.profile {
				query = " FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2"
			}
			tracer := guestReadTracer(func(ctx context.Context, data pgx.TraceQueryStartData) {
				if !armed.Load() || !strings.HasSuffix(data.SQL, query) {
					return
				}
				switch {
				case tc.profile:
					// The cold driver checks the sandbox before it prepares the guest.
					if w.fake.Calls("GetSandbox") == 0 {
						return
					}
				case tc.state == warm:
					// The first bound request read checks for an orphan.
					if requestReads.Add(1) == 1 {
						return
					}
				default:
					// The cold driver finishes Prepare before the start request read.
					if w.guest.all() == "" {
						return
					}
				}
				if !armed.CompareAndSwap(true, false) {
					return
				}
				close(blocked)
				select {
				case <-resume:
					// Change only this query's ID argument. PostgreSQL returns
					// zero rows for NULL or rejects the invalid UUID.
					data.Args[1] = "invalid-uuid"
					if tc.missing {
						data.Args[1] = nil
					}
				case <-ctx.Done():
				}
			})
			fake := cursorfake.New(t, cursorKey, "sandrun-pool")
			timing := fastAgentTiming()
			timing.PollInterval = time.Hour // Keep background claim reads out of the fault.
			w = startCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing, fake, func(opts *app.Options) {
				cfg := opts.DB.Pool.Config()
				cfg.ConnConfig.Tracer = tracer
				cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
				pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(pool.Close)
				opts.DB = &db.DB{Pool: pool}
			})
			if tc.state == warm {
				enableWarmProfiles(t, w.workWorld, w.profileID)
				eventually(t, "an unbound warm runner", func() bool {
					var ready bool
					err := w.env.DB.Pool.QueryRow(t.Context(), `
						SELECT EXISTS (SELECT FROM runners
							WHERE runner_profile_id = $1 AND state = $2 AND request_id IS NULL)`,
						w.profileID, warm).Scan(&ready)
					return err == nil && ready
				})
			}
			// The fake sends the `created` event only to open streams, and the
			// watcher lists again after an hour. Announce the request only
			// after the watcher listed and opened its stream.
			eventually(t, "the Cursor stream", func() bool { return fake.Streams() == 1 })
			armed.Store(true)
			fake.AddRequest(key, true)
			select {
			case <-blocked:
			case <-time.After(10 * time.Second):
				t.Fatal("the driver did not reach the guest input read")
			}
			req := w.requestBySource(t, key)
			runner := w.runner(t, req.GetRunnerId())
			if runner.GetState() != tc.state || runner.GetOwnsandSandboxId() == "" {
				t.Fatalf("unexpected runner before the fault: %v", runner)
			}
			if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE requests SET start_attempts = 3 WHERE request_id = $1", req.GetRequestId()); err != nil {
				t.Fatal(err)
			}
			worker, held := fake.Claim(key)
			if !held {
				t.Fatal("Cursor did not hold the original claim")
			}
			close(resume)
			if tc.missing {
				failed := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_FAILED)
				if failed.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED {
					t.Fatalf("unexpected request failure: %v", failed)
				}
				w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_FAILED)
				if strings.Contains(w.env.Logs.String(), "runner_guest_load_failed") {
					t.Fatal("a missing row used the retry path")
				}
				t.Log("A missing row failed the final attempt.")
				return
			}

			recovered := w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
			req = w.request(t, req.GetRequestId())
			if recovered.GetOwnsandSandboxId() != runner.GetOwnsandSandboxId() || req.GetRunnerId() != runner.GetRunnerId() ||
				req.GetStartAttempts() != 3 || req.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING {
				t.Fatalf("the retry changed the runner, sandbox, or request: %v, %v", recovered, req)
			}
			claim, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
			if err != nil || claim.State != agent.ClaimHeld || claim.WorkerID != worker || fake.ReleaseAttempts(key) != 0 {
				t.Fatalf("the retry changed the claim: %+v, %v", claim, err)
			}
			if fake.ClaimCount(key) != 1 || w.fake.Calls("DeleteSandbox") != 0 {
				t.Fatal("the retry reclaimed the request or deleted a sandbox")
			}
			if logs := w.env.Logs.String(); strings.Count(logs, "runner_guest_load_failed") != 1 ||
				!strings.Contains(logs, "invalid input syntax for type uuid") {
				t.Fatal("the driver did not log the injected PostgreSQL error exactly once")
			}
			t.Log("The worker reached WAITING_FOR_WORK on attempt three with the original runner, sandbox, request and claim.")
		})
	}
}

type guestReadTracer func(context.Context, pgx.TraceQueryStartData)

func (f guestReadTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	f(ctx, data)
	return ctx
}

func (guestReadTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
