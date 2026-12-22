// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestStartFailureSandboxStatusOverHTTP2(t *testing.T) {
	t.Parallel()
	timing := testenv.FastWorkTiming()
	for _, tc := range []struct {
		name            string
		holdStatus      bool
		cancelLease     bool
		elapsedAtCreate time.Duration
		failureCause    string
	}{
		{name: "stalled", holdStatus: true, elapsedAtCreate: timing.StartTimeout - time.Second, failureCause: "sandbox_start_timeout"},
		{name: "expired before polling", elapsedAtCreate: timing.StartTimeout, failureCause: "sandbox_start_timeout"},
		{name: "running"},
		{name: "not found", failureCause: "sandbox_not_found"},
		{name: "lease canceled", holdStatus: true, cancelLease: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := ownsandfake.New()
			var statusCalls, creates atomic.Int32
			canceled := make(chan struct{}, 1)
			handler := connect.NewUnaryHandler(ownsandv1connect.SandboxServiceGetSandboxProcedure,
				func(ctx context.Context, req *connect.Request[ownsandv1.GetSandboxRequest]) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
					statusCalls.Add(1)
					if tc.holdStatus {
						<-ctx.Done()
						// Non-blocking: the poller can issue several status RPCs and the test
						// receives at most once, so a blocking send would strand later handlers.
						select {
						case canceled <- struct{}{}:
						default:
						}
						return nil, ctx.Err()
					}
					if tc.failureCause == "sandbox_not_found" {
						return nil, connect.NewError(connect.CodeNotFound, errors.New("sandbox not found"))
					}
					client, err := fake.New(req.Msg.GetOrganizationId(), ownsandKey('a'))
					if err != nil {
						return nil, err
					}
					sb, err := client.GetSandbox(ctx, req.Msg.GetSandboxId())
					if err != nil {
						return nil, err
					}
					return connect.NewResponse(&ownsandv1.GetSandboxResponse{Sandbox: sb}), nil
				})
			server := httptest.NewUnstartedServer(handler)
			server.Config.Protocols = new(http.Protocols)
			server.Config.Protocols.SetUnencryptedHTTP2(true)
			server.Start()
			t.Cleanup(server.Close)

			provider := statusPollFactory{Fake: fake, sdk: ownsandclient.SDKFactory{BaseURL: server.URL}}
			w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: provider, WorkTiming: &timing})
			fake.SetCreateHook(func(context.Context) error {
				// Prevent replacement sandboxes while checking the first attempt.
				if creates.Add(1) > 1 {
					return connect.NewWireError(connect.CodeUnavailable, errors.New("fixture allows one sandbox"))
				}
				w.env.Clock.Advance(tc.elapsedAtCreate)
				return nil
			})

			profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
			session := w.createSession(t, w.env.User(w.org.Member), profileID)
			requestID := session.GetDevSessionId()

			if tc.holdStatus {
				eventually(t, "status RPC reached the h2c endpoint", func() bool { return statusCalls.Load() > 0 })
				if tc.cancelLease {
					w.env.StopBackground()
				}
				select {
				case <-canceled:
				case <-time.After(5 * time.Second):
					t.Fatal("the OwnSand endpoint did not observe status RPC cancellation")
				}
			}
			if tc.cancelLease {
				starting := w.session(t, requestID)
				if starting.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING {
					t.Fatalf("request state after lease cancellation = %s, want STARTING", starting.GetState())
				}
				runner := w.runner(t, starting.GetRunnerId())
				if runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_CREATING || fake.Active(w.osOrg) != 1 {
					t.Fatalf("after lease cancellation: runner state %s and %d active sandboxes, want CREATING and one sandbox",
						runner.GetState(), fake.Active(w.osOrg))
				}
				return
			}
			if tc.failureCause == "" {
				w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
				if statusCalls.Load() == 0 {
					t.Fatal("runner started without a status RPC")
				}
				return
			}

			var runnerID string
			eventually(t, "runner failed with START_FAILED", func() bool {
				return w.env.DB.Pool.QueryRow(t.Context(), `SELECT runner_id FROM runners
					WHERE organization_id = $1 AND state = $2 AND end_reason = $3`, w.org.ID,
					int16(sandrunv1.RunnerState_RUNNER_STATE_FAILED),
					int16(sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED)).Scan(&runnerID) == nil
			})
			eventually(t, "sandbox deleted and cleanup mark cleared", func() bool {
				var pending bool
				if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT sandbox_cleanup FROM runners WHERE runner_id = $1", runnerID).Scan(&pending); err != nil {
					t.Fatal(err)
				}
				return !pending && fake.Active(w.osOrg) == 0
			})
			w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_QUEUED)
			if cause := `"cause":"` + tc.failureCause + `"`; !strings.Contains(w.env.Logs.String(), cause) {
				t.Fatalf("runner failure log is missing cause %q", tc.failureCause)
			}
			if tc.elapsedAtCreate == timing.StartTimeout && statusCalls.Load() != 0 {
				t.Fatalf("expired runner issued %d status RPCs", statusCalls.Load())
			}
		})
	}
}

// TestStartTimeoutWriteRetry checks that a rejected start-timeout transaction
// leaves the runner in CREATING and the driver waits one poll interval before
// the retry instead of spinning, without a status RPC after the deadline.
//
// The cadence is measured inside the database, from the end of one rejected
// attempt to the start of the next, so neither the time at which the test
// observes the retry nor the duration of the rejected write can change it. See
// startFailureProbe.
func TestStartTimeoutWriteRetry(t *testing.T) {
	t.Parallel()
	const poll = time.Second
	for _, tc := range []struct {
		name string
		// driverPoll is the interval that the driver waits between attempts.
		driverPoll time.Duration
		// failureDelay is how long each rejected write takes.
		failureDelay time.Duration
		// observeDelay is how long the test waits after it sees the first retry
		// before it reads the measurement. A slow observer sees later rejections.
		observeDelay time.Duration
		// wantShort marks a mutation check: the driver waits less than poll,
		// so the measurement must report a violation.
		wantShort bool
	}{
		{name: "configured interval", driverPoll: poll, failureDelay: poll / 4},
		{name: "configured interval observed after another rejection", driverPoll: poll, failureDelay: poll / 4, observeDelay: 3 * poll / 2},
		// The second rejected write alone takes longer than poll. A measurement
		// that includes it, like the gap between two failure log lines, would
		// accept this wait.
		{name: "shortened interval with a slow rejected write", driverPoll: poll / 2, failureDelay: 3 * poll / 2, wantShort: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := ownsandfake.New()
			timing := testenv.FastWorkTiming()
			timing.SandboxPoll = tc.driverPoll
			w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: fake, WorkTiming: &timing})
			var creates atomic.Int32
			fake.SetCreateHook(func(context.Context) error {
				// Prevent replacement sandboxes once the first attempt fails.
				if creates.Add(1) > 1 {
					return connect.NewWireError(connect.CodeUnavailable, errors.New("fixture allows one sandbox"))
				}
				w.env.Clock.Advance(timing.StartTimeout)
				return nil
			})
			ctx := t.Context()
			pool := w.env.DB.Pool
			const failure = "injected start failure write rejection"
			probe := installStartFailureProbe(t, pool, failure, tc.failureDelay)

			profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
			session := w.createSession(t, w.env.User(w.org.Member), profileID)
			requestID := session.GetDevSessionId()
			eventually(t, "the first rejected timeout write", func() bool {
				return strings.Contains(w.env.Logs.String(), failure)
			})
			var runnerID string
			if err := pool.QueryRow(ctx, "SELECT runner_id FROM runners WHERE organization_id = $1", w.org.ID).Scan(&runnerID); err != nil {
				t.Fatal(err)
			}
			if got := w.runner(t, runnerID).GetState(); got != sandrunv1.RunnerState_RUNNER_STATE_CREATING {
				t.Fatalf("state after rejected timeout write = %s, want CREATING", got)
			}
			eventually(t, "the retried timeout write", func() bool {
				attempts, _, _ := probe.read(t)
				return attempts >= 2
			})
			time.Sleep(tc.observeDelay)
			_, shortest, ok := probe.read(t)
			if !ok {
				t.Fatal("the probe recorded a retry without a gap")
			}
			err := checkRetryWait(shortest, poll)
			if tc.wantShort && err == nil {
				t.Fatalf("a driver that waits %v between attempts passed the %v cadence check (shortest gap %v)", tc.driverPoll, poll, shortest)
			}
			if !tc.wantShort && err != nil {
				t.Fatal(err)
			}

			if _, err := pool.Exec(ctx, "DROP TRIGGER reject_start_failure ON runners"); err != nil {
				t.Fatal(err)
			}
			w.l.Engine.RunnerChanged(runnerID)
			eventually(t, "runner failed with START_FAILED", func() bool {
				r := w.runner(t, runnerID)
				return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_FAILED &&
					r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED
			})
			eventually(t, "sandbox deleted", func() bool { return fake.Active(w.osOrg) == 0 })
			w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_QUEUED)
			if got := fake.Calls("GetSandbox"); got != 0 {
				t.Fatalf("expired runner issued %d GetSandbox calls, want 0", got)
			}
		})
	}
}

// checkRetryWait reports whether the shortest observed wait between a rejected
// start-failure write and the next attempt reaches the configured interval.
func checkRetryWait(shortest, want time.Duration) error {
	if shortest < want {
		return fmt.Errorf("the driver retried the rejected timeout write %v after the previous attempt ended, want at least the %v poll interval", shortest, want)
	}
	return nil
}

// startFailureProbe reads what the trigger of installStartFailureProbe
// recorded about the attempts that it rejected.
type startFailureProbe struct {
	pool *pgxpool.Pool
}

// installStartFailureProbe rejects every start-failure write of a runner
// (CREATING to FAILED) after it waits delay, and records the cadence of the
// attempts in the database.
//
// A rejected transaction rolls back, so a table cannot hold the attempt times,
// and the driver logs only after the transaction returns. A sequence is not
// transactional, so its value survives the rollback. The trigger keeps three:
//   - start_failure_attempts counts the attempts when they start;
//   - start_failure_last_end holds when the latest attempt ended (as
//     microseconds since the Unix epoch, taken from the database clock);
//   - start_failure_shortest_gap holds the smallest time from the end of one
//     attempt to the start of the next, which is the wait of the driver.
//
// The database computes the gap, so the test goroutine can read it at any time
// and the delay of the rejected write does not enter the measurement.
func installStartFailureProbe(t *testing.T, pool *pgxpool.Pool, failure string, delay time.Duration) startFailureProbe {
	t.Helper()
	const micros = "(extract(epoch FROM clock_timestamp()) * 1000000)::bigint"
	_, err := pool.Exec(t.Context(), fmt.Sprintf(`
		CREATE SEQUENCE start_failure_attempts;
		CREATE SEQUENCE start_failure_last_end MINVALUE 0 START 0;
		CREATE SEQUENCE start_failure_shortest_gap MINVALUE 0 START 0;
		CREATE FUNCTION reject_start_failure() RETURNS trigger LANGUAGE plpgsql AS $$
		DECLARE
			began bigint := %[1]s;
			previous_end bigint;
			has_previous boolean;
			shortest bigint;
			has_shortest boolean;
		BEGIN
			SELECT last_value, is_called INTO previous_end, has_previous FROM start_failure_last_end;
			IF has_previous THEN
				SELECT last_value, is_called INTO shortest, has_shortest FROM start_failure_shortest_gap;
				IF NOT has_shortest OR began - previous_end < shortest THEN
					PERFORM setval('start_failure_shortest_gap', began - previous_end);
				END IF;
			END IF;
			PERFORM nextval('start_failure_attempts');
			PERFORM pg_sleep(%[2]f);
			PERFORM setval('start_failure_last_end', %[1]s);
			RAISE EXCEPTION '%[3]s';
		END;
		$$;
		CREATE TRIGGER reject_start_failure BEFORE UPDATE OF state ON runners
		FOR EACH ROW WHEN (OLD.state = %[4]d AND NEW.state = %[5]d)
		EXECUTE FUNCTION reject_start_failure();`, micros, delay.Seconds(), failure,
		sandrunv1.RunnerState_RUNNER_STATE_CREATING, sandrunv1.RunnerState_RUNNER_STATE_FAILED))
	if err != nil {
		t.Fatal(err)
	}
	return startFailureProbe{pool: pool}
}

// read returns the number of attempts that started and the smallest gap from
// the end of an attempt to the start of the next. ok is false until a second
// attempt started.
func (p startFailureProbe) read(t *testing.T) (attempts int64, shortest time.Duration, ok bool) {
	t.Helper()
	var gap int64
	if err := p.pool.QueryRow(t.Context(), `
		SELECT (SELECT CASE WHEN is_called THEN last_value ELSE 0 END FROM start_failure_attempts),
			(SELECT last_value FROM start_failure_shortest_gap), (SELECT is_called FROM start_failure_shortest_gap)`).Scan(&attempts, &gap, &ok); err != nil {
		t.Fatal(err)
	}
	return attempts, time.Duration(gap) * time.Microsecond, ok
}

func TestRunnerTransitionWriteRetry(t *testing.T) {
	t.Parallel()
	const poll = 2 * time.Second
	const creating = sandrunv1.RunnerState_RUNNER_STATE_CREATING
	const preparing = sandrunv1.RunnerState_RUNNER_STATE_PREPARING
	const warm = sandrunv1.RunnerState_RUNNER_STATE_WARM
	for _, tc := range []struct {
		name   string
		from   sandrunv1.RunnerState
		to     sandrunv1.RunnerState
		cancel bool
	}{
		{name: "preparing", from: creating, to: preparing},
		{name: "warm", from: preparing, to: warm},
		{name: "lease cancellation", from: creating, to: preparing, cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := ownsandfake.New()
			calls := make(chan time.Time, 16)
			var statusCalls atomic.Int32
			handler := connect.NewUnaryHandler(ownsandv1connect.SandboxServiceGetSandboxProcedure,
				func(ctx context.Context, req *connect.Request[ownsandv1.GetSandboxRequest]) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
					statusCalls.Add(1)
					select {
					case calls <- time.Now():
					default:
					}
					client, err := fake.New(req.Msg.GetOrganizationId(), ownsandKey('a'))
					if err != nil {
						return nil, err
					}
					sb, err := client.GetSandbox(ctx, req.Msg.GetSandboxId())
					if err != nil {
						return nil, err
					}
					return connect.NewResponse(&ownsandv1.GetSandboxResponse{Sandbox: sb}), nil
				})
			server := httptest.NewUnstartedServer(handler)
			server.Config.Protocols = new(http.Protocols)
			server.Config.Protocols.SetUnencryptedHTTP2(true)
			server.Start()
			t.Cleanup(server.Close)

			timing := testenv.FastWorkTiming()
			timing.SandboxPoll = poll
			provider := statusPollFactory{Fake: fake, sdk: ownsandclient.SDKFactory{BaseURL: server.URL}}
			w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: provider, WorkTiming: &timing})
			ctx := t.Context()
			pool := w.env.DB.Pool
			const failure = "injected runner transition write failure"
			_, err := pool.Exec(ctx, fmt.Sprintf(`
				CREATE FUNCTION reject_runner_transition() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					RAISE EXCEPTION '%s';
				END;
				$$;
				CREATE TRIGGER reject_runner_transition BEFORE UPDATE OF state ON runners
				FOR EACH ROW WHEN (OLD.state = %d AND NEW.state = %d)
				EXECUTE FUNCTION reject_runner_transition();`, failure, tc.from, tc.to))
			if err != nil {
				t.Fatal(err)
			}

			nextCall := func() time.Time {
				t.Helper()
				select {
				case at := <-calls:
					return at
				case <-time.After(5 * time.Second):
					t.Fatal("timed out waiting for GetSandbox")
					return time.Time{}
				}
			}
			profileID := w.createProfile(t, devProfileProto("warm", 1, 0))
			if tc.from == preparing {
				nextCall() // The status RPC for the preceding CREATING step.
			}
			nextCall() // The initial sandbox ID write can leave a wake queued.
			previous, last := nextCall(), nextCall()
			if elapsed := last.Sub(previous); elapsed < poll {
				t.Fatalf("status RPC arrived after %v, want at least %v between retry RPCs", elapsed, poll)
			}
			eventually(t, "the third transition failure", func() bool {
				return strings.Count(w.env.Logs.String(), failure) >= 3
			})
			var runnerID string
			if err := pool.QueryRow(ctx, "SELECT runner_id FROM runners WHERE runner_profile_id = $1", profileID).Scan(&runnerID); err != nil {
				t.Fatal(err)
			}
			if got := w.runner(t, runnerID).GetState(); got != tc.from {
				t.Fatalf("state after failed transition = %s, want %s", got, tc.from)
			}

			if tc.cancel {
				before := statusCalls.Load()
				w.env.StopBackground()
				if got := statusCalls.Load(); got != before {
					t.Fatalf("status RPCs after cancellation = %d, want %d", got, before)
				}
				return
			}

			if _, err := pool.Exec(ctx, "DROP TRIGGER reject_runner_transition ON runners"); err != nil {
				t.Fatal(err)
			}
			w.l.Engine.RunnerChanged(runnerID)
			retry := nextCall()
			if elapsed := retry.Sub(last); elapsed >= poll {
				t.Fatalf("runner wake took %v after the last status RPC, want less than %v", elapsed, poll)
			}
			if elapsed := nextCall().Sub(retry); elapsed >= poll {
				t.Fatalf("driver continued after %v on success, want less than %v", elapsed, poll)
			}
			eventually(t, "runner to reach WARM", func() bool {
				return w.runner(t, runnerID).GetState() == warm
			})
		})
	}
}

type statusPollFactory struct {
	*ownsandfake.Fake
	sdk ownsandclient.SDKFactory
}

func (f statusPollFactory) New(orgID, key string) (ownsandclient.Client, error) {
	fakeClient, err := f.Fake.New(orgID, key)
	if err != nil {
		return nil, err
	}
	sdkClient, err := f.sdk.New(orgID, key)
	if err != nil {
		return nil, err
	}
	return statusPollClient{Client: fakeClient, sdk: sdkClient}, nil
}

type statusPollClient struct {
	ownsandclient.Client
	sdk ownsandclient.Client
}

func (c statusPollClient) GetSandbox(ctx context.Context, id string) (*ownsandv1.Sandbox, error) {
	return c.sdk.GetSandbox(ctx, id)
}
