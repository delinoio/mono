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

// leaseStatusCall is how the first held status handler of the lease row ended.
type leaseStatusCall struct {
	err error
	at  time.Time
}

// errLeaseFixtureReleased is the end of a held handler that fixture cleanup
// released. It is never a cancellation by the lease.
var errLeaseFixtureReleased = errors.New("fixture released the held status handler")

// checkLeaseCancellation reports why end does not show that the shutdown of
// the lease canceled the in-flight status RPC. The handler error alone cannot
// establish the cause: the RPC deadline of the client also resets the stream
// and ends the handler context. So the call must end after the shutdown
// request and before that deadline.
func checkLeaseCancellation(end leaseStatusCall, shutdown, clientDeadline time.Time) error {
	switch {
	case end.at.Before(shutdown):
		return fmt.Errorf("the status handler ended %v before the shutdown request: a completion that was buffered earlier is not a cancellation by the lease", shutdown.Sub(end.at))
	case !errors.Is(end.err, context.Canceled):
		return fmt.Errorf("the status handler ended with %v, want context.Canceled", end.err)
	case !end.at.Before(clientDeadline):
		return fmt.Errorf("the status handler ended %v after the client deadline: the deadline, not the shutdown, ended the call", end.at.Sub(clientDeadline))
	}
	return nil
}

func TestCheckLeaseCancellation(t *testing.T) {
	t.Parallel()
	shutdown := time.Unix(1000, 0)
	deadline := shutdown.Add(20 * time.Second)
	for _, tc := range []struct {
		name    string
		end     leaseStatusCall
		wantErr bool
	}{
		{name: "canceled by the shutdown", end: leaseStatusCall{err: context.Canceled, at: shutdown.Add(time.Millisecond)}},
		{name: "already completed before shutdown", end: leaseStatusCall{err: context.Canceled, at: shutdown.Add(-time.Millisecond)}, wantErr: true},
		{name: "canceled at the client deadline", end: leaseStatusCall{err: context.Canceled, at: deadline}, wantErr: true},
		{name: "canceled after the client deadline", end: leaseStatusCall{err: context.Canceled, at: deadline.Add(time.Millisecond)}, wantErr: true},
		{name: "deadline exceeded after shutdown", end: leaseStatusCall{err: context.DeadlineExceeded, at: shutdown.Add(time.Second)}, wantErr: true},
		{name: "released by fixture cleanup", end: leaseStatusCall{err: errLeaseFixtureReleased, at: shutdown.Add(time.Second)}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := checkLeaseCancellation(tc.end, shutdown, deadline); (err != nil) != tc.wantErr {
				t.Fatalf("checkLeaseCancellation() = %v, want error: %v", err, tc.wantErr)
			}
		})
	}
}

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
			// The lease row follows the first status call: the handler reports its
			// entry and its end, and the SDK adapter reports its client deadline.
			firstEntered := make(chan struct{})
			firstEnd := make(chan leaseStatusCall, 1)
			firstDeadline := make(chan time.Time, 1)
			release := make(chan struct{})
			rowTiming := timing
			if tc.cancelLease {
				// The status call must not reach its own deadline while the test
				// waits for the shutdown to cancel it. The startup budget stays at
				// StartTimeout.
				rowTiming.CreateTimeout = 30 * time.Second
			}
			handler := connect.NewUnaryHandler(ownsandv1connect.SandboxServiceGetSandboxProcedure,
				func(ctx context.Context, req *connect.Request[ownsandv1.GetSandboxRequest]) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
					call := statusCalls.Add(1)
					if tc.cancelLease {
						if call == 1 {
							close(firstEntered)
						}
						var err error
						select {
						case <-ctx.Done():
							err = ctx.Err()
						case <-release:
							err = errLeaseFixtureReleased
						}
						if call == 1 {
							firstEnd <- leaseStatusCall{err: err, at: time.Now()}
						}
						return nil, err
					}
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

			provider := statusPollFactory{Fake: fake, sdk: ownsandclient.SDKFactory{BaseURL: server.URL},
				onStatus: func(ctx context.Context) {
					deadline, _ := ctx.Deadline()
					select {
					case firstDeadline <- deadline:
					default:
					}
				}}
			w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: provider, WorkTiming: &rowTiming})
			// Registered after the world, so it runs before the shutdown of the
			// world: a held handler cannot keep a failed row waiting.
			t.Cleanup(func() { close(release) })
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

			switch {
			case tc.cancelLease:
				select {
				case <-firstEntered:
				case <-time.After(15 * time.Second):
					t.Fatal("the first status RPC did not reach the h2c endpoint")
				}
				var clientDeadline time.Time
				select {
				case clientDeadline = <-firstDeadline:
				case <-time.After(5 * time.Second):
					t.Fatal("the SDK adapter did not report the deadline of the first status call")
				}
				if clientDeadline.IsZero() {
					t.Fatal("the first status call has no client deadline")
				}
				select {
				case end := <-firstEnd:
					t.Fatalf("the first status handler ended with %v before the shutdown", end.err)
				default:
				}
				if left := time.Until(clientDeadline); left <= 5*time.Second {
					t.Fatalf("the client deadline of the first status call has %v left, want more than the 5s observation window", left)
				}
				shutdown := time.Now()
				stopped := make(chan struct{})
				go func() {
					defer close(stopped)
					w.env.StopBackground()
				}()
				select {
				case end := <-firstEnd:
					if err := checkLeaseCancellation(end, shutdown, clientDeadline); err != nil {
						t.Fatal(err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the OwnSand endpoint did not observe cancellation of the first status RPC within 5s of the shutdown request")
				}
				select {
				case <-stopped:
				case <-time.After(15 * time.Second):
					t.Fatal("the shutdown of the lease did not finish")
				}
			case tc.holdStatus:
				eventually(t, "status RPC reached the h2c endpoint", func() bool { return statusCalls.Load() > 0 })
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
			probe := installStartFailureProbe(t, pool, failure, tc.failureDelay, sandrunv1.RunnerState_RUNNER_STATE_CREATING)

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
			w.eventuallyRunner(t, "runner failed with START_FAILED", runnerID, func(r *sandrunv1.Runner) bool {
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
		return fmt.Errorf("the driver retried the rejected start-failure write %v after the previous attempt ended, want at least the %v poll interval", shortest, want)
	}
	return nil
}

// startFailureProbe reads what the trigger of installStartFailureProbe
// recorded about the attempts that it rejected.
type startFailureProbe struct {
	pool *pgxpool.Pool
}

// installStartFailureProbe rejects every start-failure write of a runner
// (from the state "from" to FAILED) after it waits delay, and records the
// cadence of the attempts in the database.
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
func installStartFailureProbe(t *testing.T, pool *pgxpool.Pool, failure string, delay time.Duration, from sandrunv1.RunnerState) startFailureProbe {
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
		from, sandrunv1.RunnerState_RUNNER_STATE_FAILED))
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
	// slowReject is how long each rejected transition takes. The driver must
	// arm its wait after the transaction fails, so this delay cannot shorten
	// or lengthen the wait that the driver requests.
	const slowReject = 750 * time.Millisecond
	// settle is how long a freshly armed timer must stay unread by the driver
	// before the test treats the driver as parked on it. The driver reads a
	// pending wake in the same instant, so the window is a bound, not a pace.
	const settle = 500 * time.Millisecond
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
			timers := newHeldTimers()
			var statusCalls atomic.Int32
			handler := connect.NewUnaryHandler(ownsandv1connect.SandboxServiceGetSandboxProcedure,
				func(ctx context.Context, req *connect.Request[ownsandv1.GetSandboxRequest]) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
					statusCalls.Add(1)
					timers.status()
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
			w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: provider, WorkTiming: &timing, WaitTimerFactory: timers.factory()})
			// Registered after the world, so it runs before the shutdown of the
			// world: a failed assertion cannot leave the driver on a held timer.
			t.Cleanup(timers.releaseAll)
			ctx := t.Context()
			pool := w.env.DB.Pool
			const failure = "injected runner transition write failure"
			_, err := pool.Exec(ctx, fmt.Sprintf(`
				CREATE FUNCTION reject_runner_transition() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					PERFORM pg_sleep(%f);
					RAISE EXCEPTION '%s';
				END;
				$$;
				CREATE TRIGGER reject_runner_transition BEFORE UPDATE OF state ON runners
				FOR EACH ROW WHEN (OLD.state = %d AND NEW.state = %d)
				EXECUTE FUNCTION reject_runner_transition();`, slowReject.Seconds(), failure, tc.from, tc.to))
			if err != nil {
				t.Fatal(err)
			}

			// park reads events until the driver waits on a timer that it armed
			// after a rejected transition and that nothing ended. The driver may
			// consume one queued wake first (the sandbox ID write queues it), which
			// ends its timer before the test delivers it; a second wake, or any
			// timer that is not exactly one poll interval, is a failure. It returns
			// the held timer and the number of status steps that it saw.
			armed, wakes := 0, 0
			park := func() (*heldTimer, int) {
				t.Helper()
				steps := 0
				for {
					ev := timers.mustNext(t, "the driver to park on a timer")
					switch ev.kind {
					case waitStatus:
						steps++
					case waitStopped:
						if !ev.timer.isDelivered() {
							t.Fatalf("a wait ended without a delivered timer and without a wake the test sent (%d queued wakes consumed)", wakes)
						}
					case waitArmed:
						armed++
						if ev.timer.duration != poll {
							t.Fatalf("the driver armed a wait of %v after a rejected transition, want exactly %v", ev.timer.duration, poll)
						}
						after, ok := timers.next(settle)
						if !ok {
							return ev.timer, steps
						}
						if after.kind != waitStopped || after.timer != ev.timer || ev.timer.isDelivered() {
							t.Fatalf("after the timer was armed the driver continued with %v", after)
						}
						wakes++
						if wakes > 1 {
							t.Fatalf("the driver continued without a delivered timer %d times, want at most the one queued wake", wakes)
						}
					}
				}
			}
			profileID := w.createProfile(t, devProfileProto("warm", 1, 0))

			first, steps := park()
			if steps == 0 {
				t.Fatal("the driver armed a wait without a status step")
			}
			var runnerID string
			if err := pool.QueryRow(ctx, "SELECT runner_id FROM runners WHERE runner_profile_id = $1", profileID).Scan(&runnerID); err != nil {
				t.Fatal(err)
			}
			checkRejected := func() {
				t.Helper()
				if got := w.runner(t, runnerID).GetState(); got != tc.from {
					t.Fatalf("state after failed transition = %s, want %s", got, tc.from)
				}
				if got := strings.Count(w.env.Logs.String(), failure); got < armed {
					t.Fatalf("%d timers were armed after %d rejected transitions, want a rejection before each wait", armed, got)
				}
			}
			checkRejected()

			if tc.cancel {
				before := statusCalls.Load()
				stopped := make(chan struct{})
				go func() {
					defer close(stopped)
					w.env.StopBackground()
				}()
				select {
				case <-stopped:
				case <-time.After(15 * time.Second):
					t.Fatal("the shutdown of the lease did not end the driver that waits on a held timer")
				}
				if got := statusCalls.Load(); got != before {
					t.Fatalf("status RPCs after cancellation = %d, want %d", got, before)
				}
				for _, ev := range timers.unread() {
					if ev.kind == waitStatus || ev.kind == waitArmed {
						t.Fatalf("cancellation of a parked driver was followed by %v", ev)
					}
				}
				if first.isDelivered() {
					t.Fatal("the test delivered the timer that cancellation had to end")
				}
				return
			}

			// Delivering the held timer must drive the retry: a status step enters
			// and the rejected transition arms a wait of one poll interval again.
			first.deliver()
			second, steps := park()
			if steps == 0 {
				t.Fatal("delivering the timer did not start a status step")
			}
			checkRejected()

			// A wake must continue the driver without the timer.
			if _, err := pool.Exec(ctx, "DROP TRIGGER reject_runner_transition ON runners"); err != nil {
				t.Fatal(err)
			}
			if pending := timers.unread(); len(pending) != 0 {
				t.Fatalf("the parked driver produced %v before the wake", pending)
			}
			w.l.Engine.RunnerChanged(runnerID)
			ev := timers.mustNext(t, "the wait to end after the wake")
			if ev.kind != waitStopped || ev.timer != second {
				t.Fatalf("the first event after the wake is %v, want the end of the held wait", ev)
			}
			if second.isDelivered() {
				t.Fatal("the test delivered the timer that the wake had to replace")
			}
			if ev := timers.mustNext(t, "a status step after the wake"); ev.kind != waitStatus {
				t.Fatalf("the first step after the wake is %v, want a status step", ev)
			}
			// The write succeeds, so the driver continues at once: another
			// status step must enter before the driver arms a new timer.
			if ev := timers.mustNext(t, "a status step after the successful write"); ev.kind != waitStatus {
				t.Fatalf("after the successful write the driver continued with %v, want a status step before any timer", ev)
			}
			w.eventuallyRunner(t, "runner to reach WARM", runnerID, func(r *sandrunv1.Runner) bool {
				return r.GetState() == warm
			})
		})
	}
}

type statusPollFactory struct {
	*ownsandfake.Fake
	sdk ownsandclient.SDKFactory
	// onStatus, when set, sees the context of every status call before the SDK
	// sends it.
	onStatus func(ctx context.Context)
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
	return statusPollClient{Client: fakeClient, sdk: sdkClient, onStatus: f.onStatus}, nil
}

type statusPollClient struct {
	ownsandclient.Client
	sdk      ownsandclient.Client
	onStatus func(ctx context.Context)
}

func (c statusPollClient) GetSandbox(ctx context.Context, id string) (*ownsandv1.Sandbox, error) {
	if c.onStatus != nil {
		c.onStatus(ctx)
	}
	return c.sdk.GetSandbox(ctx, id)
}
