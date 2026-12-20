// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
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
		for _, pc := range []struct {
			name     string
			maxConns int32
		}{
			{name: "default pool"},
			// The traced query owns the only connection until resume, so an
			// application-pool read before the release would stall.
			{name: "one connection", maxConns: 1},
		} {
			t.Run(tc.name+"/"+pc.name, func(t *testing.T) {
				const key = "guest-input"
				var w *cursorWorld
				var armed atomic.Bool
				var requestReads atomic.Int32
				blocked, resume := make(chan struct{}), make(chan struct{})
				// The traced query holds an application-pool connection until the
				// gate opens. Open it when the fixture fails too, so the query does
				// not wait for the test shutdown. The normal release stays after the
				// update and the vendor claim check.
				openResume := sync.OnceFunc(func() { close(resume) })
				defer openResume()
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
					if pc.maxConns > 0 {
						cfg.MaxConns = pc.maxConns
					}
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
					eventuallyCtx(t, "an unbound warm runner", func(ctx context.Context) (bool, error) {
						var ready bool
						err := w.env.DB.Pool.QueryRow(ctx, `
						SELECT EXISTS (SELECT FROM runners
							WHERE runner_profile_id = $1 AND state = $2 AND request_id IS NULL)`,
							w.profileID, warm).Scan(&ready)
						return ready, err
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
				// The traced query owns an application-pool connection until
				// resume, so observe through the environment pool only. Every
				// phase below is bounded by observeBudget.
				var requestID, runnerID string
				var runnerState sandrunv1.RunnerState
				var sandboxID string
				eventuallyCtx(t, "the request and its runner", func(ctx context.Context) (bool, error) {
					err := w.env.DB.Pool.QueryRow(ctx, `
					SELECT r.request_id::text, n.runner_id::text, n.state, COALESCE(n.ownsand_sandbox_id::text, '')
					FROM requests r JOIN runners n ON n.runner_id = r.runner_id
					WHERE r.source_key = $1`, key).Scan(&requestID, &runnerID, &runnerState, &sandboxID)
					if errors.Is(err, pgx.ErrNoRows) {
						return false, nil
					}
					return err == nil, err
				})
				if runnerState != tc.state || sandboxID == "" {
					t.Fatalf("unexpected runner before the fault: state %v, sandbox %q", runnerState, sandboxID)
				}
				if err := withinPhase(observeBudget, "setting the start attempts before the resume", func(ctx context.Context) error {
					_, err := w.env.DB.Pool.Exec(ctx, "UPDATE requests SET start_attempts = 3 WHERE request_id = $1", requestID)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				worker, held := fake.Claim(key)
				if !held {
					t.Fatal("Cursor did not hold the original claim")
				}
				openResume()
				// observe reads the request and its runner through the environment
				// pool until want holds; it stays bounded when the app pool has one
				// connection.
				type observed struct {
					requestState  sandrunv1.RequestState
					endReason     sandrunv1.RequestEndReason
					attempts      int32
					requestRunner string
					runnerState   sandrunv1.RunnerState
					sandboxID     string
				}
				observe := func(what string, want func(observed) bool) observed {
					var o observed
					eventuallyCtx(t, what, func(ctx context.Context) (bool, error) {
						err := w.env.DB.Pool.QueryRow(ctx, `
						SELECT r.state, r.end_reason, r.start_attempts, COALESCE(r.runner_id::text, ''),
							n.state, COALESCE(n.ownsand_sandbox_id::text, '')
						FROM requests r JOIN runners n ON n.runner_id = $2
						WHERE r.request_id = $1`, requestID, runnerID).Scan(
							&o.requestState, &o.endReason, &o.attempts, &o.requestRunner, &o.runnerState, &o.sandboxID)
						if errors.Is(err, pgx.ErrNoRows) {
							return false, nil
						}
						return err == nil && want(o), err
					})
					return o
				}
				if tc.missing {
					failed := observe("the failed request and runner", func(o observed) bool {
						return o.requestState == sandrunv1.RequestState_REQUEST_STATE_FAILED &&
							o.runnerState == sandrunv1.RunnerState_RUNNER_STATE_FAILED
					})
					if failed.endReason != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED {
						t.Fatalf("unexpected request failure: %+v", failed)
					}
					if strings.Contains(w.env.Logs.String(), "runner_guest_load_failed") {
						t.Fatal("a missing row used the retry path")
					}
					t.Log("A missing row failed the final attempt.")
					return
				}

				recovered := observe("the recovered runner", func(o observed) bool {
					return o.runnerState == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
				})
				if recovered.sandboxID != sandboxID || recovered.requestRunner != runnerID ||
					recovered.attempts != 3 || recovered.requestState != sandrunv1.RequestState_REQUEST_STATE_STARTING {
					t.Fatalf("the retry changed the runner, sandbox, or request: %+v", recovered)
				}
				var claim *agent.Claim
				if err := withinPhase(observeBudget, "reading the claim after the recovery", func(ctx context.Context) (err error) {
					claim, err = w.l.Agents.Claim(ctx, requestID)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if claim.State != agent.ClaimHeld || claim.WorkerID != worker || fake.ReleaseAttempts(key) != 0 {
					t.Fatalf("the retry changed the claim: %+v", claim)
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
}

// withinPhase runs one phase of a fixture under its own context, which ends
// after budget, and names the phase in the error. A stalled checkout or SQL
// statement then fails the phase at its deadline instead of at the test end.
func withinPhase(budget time.Duration, phase string, fn func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	if err := fn(ctx); err != nil {
		return fmt.Errorf("%s: %w", phase, err)
	}
	return nil
}

type guestReadTracer func(context.Context, pgx.TraceQueryStartData)

func (f guestReadTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	f(ctx, data)
	return ctx
}

func (guestReadTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
