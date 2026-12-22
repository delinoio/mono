// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/claude"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/claude/claudefake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// shutdownWatchdog is the test-owned limit for a stop that never returns. It
// is longer than the shutdown budget so a late completion is reported as late,
// not as missing. The supervising parent of TestClaudeStartupExpiryDuringLeaseShutdown
// passes it to the child process, and its own regression test shortens it.
const shutdownWatchdog = 30 * time.Second

// checkShutdownCompletion compares the recorded stop completion time with
// start+budget. A completion after the budget is an error even when the
// observer resumes late or both outcomes are ready. The watchdog bounds the
// wait for a stop that never returns. When the watchdog fires, a completion that
// was already recorded is still classified by its timestamp, so a ready
// completion and a ready watchdog give the same result whichever case select
// picks.
func checkShutdownCompletion(completed <-chan time.Time, start time.Time, budget, watchdog time.Duration) (time.Duration, error) {
	classify := func(at time.Time) (time.Duration, error) {
		elapsed := at.Sub(start)
		if elapsed > budget {
			return elapsed, fmt.Errorf("the lease supervisor stopped in %v, after its shutdown budget %v", elapsed, budget)
		}
		return elapsed, nil
	}
	timer := time.NewTimer(watchdog)
	defer timer.Stop()
	select {
	case at := <-completed:
		return classify(at)
	case <-timer.C:
		select {
		case at := <-completed:
			return classify(at)
		default:
			return 0, fmt.Errorf("the lease supervisor did not stop within the %v watchdog", watchdog)
		}
	}
}

func TestShutdownDeadlineCheck(t *testing.T) {
	t.Parallel()
	const budget = 3 * time.Second
	start := time.Now()
	completion := func(at time.Time) <-chan time.Time {
		c := make(chan time.Time, 1)
		c <- at
		return c
	}
	t.Run("on time", func(t *testing.T) {
		t.Parallel()
		// The completion is already ready long after it happened.
		elapsed, err := checkShutdownCompletion(completion(start.Add(budget)), start, budget, time.Second)
		if err != nil || elapsed != budget {
			t.Fatalf("elapsed = %v, error = %v, want %v and no error", elapsed, err, budget)
		}
	})
	t.Run("late", func(t *testing.T) {
		t.Parallel()
		elapsed, err := checkShutdownCompletion(completion(start.Add(budget+time.Millisecond)), start, budget, time.Second)
		if err == nil || elapsed != budget+time.Millisecond {
			t.Fatalf("elapsed = %v, error = %v, want a late-completion error", elapsed, err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		t.Parallel()
		if _, err := checkShutdownCompletion(make(chan time.Time), start, budget, 20*time.Millisecond); err == nil {
			t.Fatal("a stop that never returns passed")
		}
	})
	// A zero watchdog is ready as soon as the check starts, so both select cases
	// are ready for a buffered completion. Repeat to cover either pick.
	const attempts = 200
	t.Run("on time with a ready watchdog", func(t *testing.T) {
		t.Parallel()
		for range attempts {
			elapsed, err := checkShutdownCompletion(completion(start.Add(budget)), start, budget, 0)
			if err != nil || elapsed != budget {
				t.Fatalf("elapsed = %v, error = %v, want %v and no error", elapsed, err, budget)
			}
		}
	})
	t.Run("late with a ready watchdog", func(t *testing.T) {
		t.Parallel()
		for range attempts {
			elapsed, err := checkShutdownCompletion(completion(start.Add(budget+time.Millisecond)), start, budget, 0)
			if err == nil || elapsed != budget+time.Millisecond || !strings.Contains(err.Error(), "after its shutdown budget") {
				t.Fatalf("elapsed = %v, error = %v, want a late-completion error", elapsed, err)
			}
		}
	})
	t.Run("missing with a fired watchdog", func(t *testing.T) {
		t.Parallel()
		// The channel is never filled and never closed; the check must not wait
		// for it after the watchdog fires.
		elapsed, err := checkShutdownCompletion(make(chan time.Time), start, budget, 0)
		if err == nil || elapsed != 0 || !strings.Contains(err.Error(), "watchdog") {
			t.Fatalf("elapsed = %v, error = %v, want 0 and the watchdog error", elapsed, err)
		}
	})
}

// The startup-expiry shutdown cases run in a supervised child test process.
// A stop that never returns also blocks the registered cleanup of the fixture,
// which joins the same background shutdown, so inside the test process the
// watchdog failure could never finish and the package timeout would end the
// whole run. The parent test owns the fixture database, starts the child with
// that database, and kills and reaps the child when it is still running a
// grace period after the watchdog expired.
const (
	// envShutdownChildCase names the case that the child process runs. The
	// child test does nothing when it is unset, like TestServerExitProcess.
	envShutdownChildCase = "SANDRUN_TEST_SHUTDOWN_CHILD_CASE"
	// envShutdownChildWatchdog is the child's watchdog as a Go duration.
	envShutdownChildWatchdog = "SANDRUN_TEST_SHUTDOWN_CHILD_WATCHDOG"
	// envShutdownChildStuck makes the child's application shutdown never
	// finish, to test the supervision itself.
	envShutdownChildStuck = "SANDRUN_TEST_SHUTDOWN_CHILD_STUCK"

	// shutdownMeasuringMarker is the line that the child prints when it
	// starts to measure the shutdown.
	shutdownMeasuringMarker = "sandrun-shutdown-measuring"
	// shutdownChildTest is the test function that runs in the child process.
	shutdownChildTest = "TestClaudeStartupExpiryDuringLeaseShutdownChild"

	// shutdownStartupDeadline bounds the child's fixture setup up to the
	// start of the measurement.
	shutdownStartupDeadline = 2 * time.Minute
	// shutdownReapGrace is how long the child may run after its watchdog
	// expired before the parent kills it.
	shutdownReapGrace = 5 * time.Second
)

// shutdownCases maps the case names of the supervised test to the child's
// choice to hold the request row lock through the shutdown.
var shutdownCases = []struct {
	name     string
	holdLock bool
}{
	{name: "hold request lock", holdLock: true},
	{name: "release request lock", holdLock: false},
}

// measuringWriter records the output of the child and reports the first
// measuring marker line.
type measuringWriter struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	measuring chan struct{}
	seen      bool
}

func newMeasuringWriter() *measuringWriter {
	return &measuringWriter{measuring: make(chan struct{})}
}

func (w *measuringWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.buf.Write(p)
	if !w.seen && bytes.Contains(w.buf.Bytes(), []byte(shutdownMeasuringMarker+"\n")) {
		w.seen = true
		close(w.measuring)
	}
	return n, err
}

// String returns the output so far.
func (w *measuringWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// supervisedShutdown configures one supervised child run.
type supervisedShutdown struct {
	caseName string
	// databaseURL is the migrated database that the caller owns.
	databaseURL string
	// watchdog is the child's watchdog; grace is how long after it the
	// child may still run; startup bounds the setup before the measurement.
	watchdog, grace, startup time.Duration
	// stuck makes the child's shutdown never finish.
	stuck bool
}

// supervisedShutdownResult is the outcome of one child run.
type supervisedShutdownResult struct {
	// failure is empty when the child passed. It names the case and holds
	// the captured child output.
	failure string
	// reaped reports that the child process exited and was waited for.
	reaped bool
	// killed reports that the parent had to kill the child.
	killed bool
	output string
}

// runSupervisedShutdown runs the child test in a new process of the test
// binary, waits for its measuring marker within s.startup and then for its
// exit within s.watchdog+s.grace of the marker. A child that is still running
// then is killed and reaped. The parent keeps the database, so the caller
// drops it afterwards in every case.
func runSupervisedShutdown(ctx context.Context, s supervisedShutdown) supervisedShutdownResult {
	out := newMeasuringWriter()
	// The grace period of the child's own timeout is only a leak guard for a
	// parent that died; the parent kills first.
	childTimeout := s.startup + s.watchdog + s.grace + time.Minute
	cmd := exec.Command(os.Args[0], "-test.run=^"+shutdownChildTest+"$", "-test.count=1", "-test.v", "-test.timeout="+childTimeout.String())
	cmd.Env = append(os.Environ(),
		envShutdownChildCase+"="+s.caseName,
		envShutdownChildWatchdog+"="+s.watchdog.String(),
		envShutdownChildStuck+"="+strconv.FormatBool(s.stuck),
		dbtest.EnvPreparedDatabaseURL+"="+s.databaseURL,
	)
	cmd.Stdout, cmd.Stderr = out, out
	// A killed child can leave a descendant that holds the output pipe.
	cmd.WaitDelay = 5 * time.Second
	result := func(failure string, killed bool) supervisedShutdownResult {
		return supervisedShutdownResult{failure: failure, reaped: cmd.ProcessState != nil, killed: killed, output: out.String()}
	}
	if err := cmd.Start(); err != nil {
		return result(fmt.Sprintf("case %q: start the child test process: %v", s.caseName, err), false)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	kill := func() {
		_ = cmd.Process.Kill()
		<-exited
	}

	startup := time.NewTimer(s.startup)
	defer startup.Stop()
	select {
	case <-out.measuring:
	case err := <-exited:
		return result(fmt.Sprintf("case %q: the child exited before it measured the shutdown: %v\n%s", s.caseName, err, out.String()), false)
	case <-startup.C:
		kill()
		return result(fmt.Sprintf("case %q: the child did not start measuring the shutdown within %v and was killed\n%s", s.caseName, s.startup, out.String()), true)
	case <-ctx.Done():
		kill()
		return result(fmt.Sprintf("case %q: the parent test ended while the child was starting: %v", s.caseName, ctx.Err()), true)
	}

	finish := time.NewTimer(s.watchdog + s.grace)
	defer finish.Stop()
	select {
	case err := <-exited:
		if err != nil {
			return result(fmt.Sprintf("case %q: the child failed: %v\n%s", s.caseName, err, out.String()), false)
		}
		return result("", false)
	case <-finish.C:
		kill()
		return result(fmt.Sprintf("case %q: the shutdown stalled: the child was still running %v after its %v watchdog expired and was killed and reaped\n%s",
			s.caseName, s.grace, s.watchdog, out.String()), true)
	case <-ctx.Done():
		kill()
		return result(fmt.Sprintf("case %q: the parent test ended while the child was running: %v", s.caseName, ctx.Err()), true)
	}
}

// signalShutdownMeasuring tells the supervising parent that the measurement
// starts. It writes to stdout directly because the parent reads the output
// stream while the test still runs.
func signalShutdownMeasuring() {
	fmt.Fprintln(os.Stdout, shutdownMeasuringMarker)
}

// TestClaudeStartupExpiryDuringLeaseShutdown runs each case in a supervised
// child test process (see shutdownChildTest), so that a stop that never
// returns fails the case after the watchdog and a grace period instead of
// blocking in the fixture cleanup until the package timeout. The parent owns
// the fixture database and drops it with the test.
func TestClaudeStartupExpiryDuringLeaseShutdown(t *testing.T) {
	t.Parallel()
	for _, c := range shutdownCases {
		t.Run(c.name, func(t *testing.T) {
			res := runSupervisedShutdown(t.Context(), supervisedShutdown{
				caseName: c.name, databaseURL: dbtest.NewURL(t),
				watchdog: shutdownWatchdog, grace: shutdownReapGrace, startup: shutdownStartupDeadline,
			})
			if res.failure != "" {
				t.Fatal(res.failure)
			}
			t.Logf("child output:\n%s", res.output)
		})
	}
}

// TestClaudeStartupExpiryDuringLeaseShutdownChild is the child process of
// TestClaudeStartupExpiryDuringLeaseShutdown. It runs one case on the
// database of the parent and does nothing in an ordinary test run.
func TestClaudeStartupExpiryDuringLeaseShutdownChild(t *testing.T) {
	t.Parallel()
	name := os.Getenv(envShutdownChildCase)
	if name == "" {
		return
	}
	watchdog := shutdownWatchdog
	if v := os.Getenv(envShutdownChildWatchdog); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			t.Fatalf("%s: %v", envShutdownChildWatchdog, err)
		}
		watchdog = d
	}
	for _, c := range shutdownCases {
		if c.name == name {
			runClaudeStartupExpiryDuringLeaseShutdown(t, c.holdLock, watchdog, os.Getenv(envShutdownChildStuck) == "true")
			return
		}
	}
	t.Fatalf("unknown shutdown case %q", name)
}

// TestShutdownSupervisorReapsStalledChild checks the supervision with a child
// whose application shutdown never finishes, a shortened watchdog and a short
// grace period: the parent reports the stalled case with the child's watchdog
// output, kills and reaps the child, and drops the database that it owns.
func TestShutdownSupervisorReapsStalledChild(t *testing.T) {
	t.Parallel()
	const caseName = "release request lock"
	var databaseURL string
	var res supervisedShutdownResult
	var elapsed time.Duration
	t.Run("supervised run", func(t *testing.T) {
		databaseURL = dbtest.NewURL(t)
		began := time.Now()
		res = runSupervisedShutdown(t.Context(), supervisedShutdown{
			caseName: caseName, databaseURL: databaseURL,
			watchdog: 2 * time.Second, grace: 3 * time.Second, startup: shutdownStartupDeadline, stuck: true,
		})
		elapsed = time.Since(began)
	})
	// dbtest.NewURL skips the subtest when no Postgres server is configured,
	// which leaves the result empty. Skip the parent too instead of failing on it.
	if databaseURL == "" {
		t.Skip("no fixture database: the supervised run was skipped")
	}
	if !res.killed || !res.reaped {
		t.Fatalf("killed = %v, reaped = %v, want the stalled child killed and reaped\n%s", res.killed, res.reaped, res.output)
	}
	for _, want := range []string{caseName, "the shutdown stalled", "did not stop within the 2s watchdog"} {
		if !strings.Contains(res.failure, want) {
			t.Errorf("failure does not contain %q:\n%s", want, res.failure)
		}
	}
	if strings.Contains(res.output, "panic: test timed out") {
		t.Errorf("the child hit its package timeout:\n%s", res.output)
	}
	t.Logf("parent report:\n%s", res.failure)
	t.Logf("the parent finished %v after it started the child (including fixture setup of the child)", elapsed)
	// The subtest cleanup dropped the parent-owned database.
	conn, err := dbfixture.Connect(t.Context(), databaseURL)
	if err == nil {
		_ = conn.Close(t.Context())
		t.Error("the parent-owned database still accepts connections after its cleanup")
	}
}

// runClaudeStartupExpiryDuringLeaseShutdown runs one case of the startup
// expiry during the lease shutdown on the fake Claude orchestrator and the
// fake OwnSand. The runner's startup expires while its request row is locked.
// With holdLock the row stays locked through the shutdown; otherwise the lock
// is released after the orchestrator stopped. The stop must return within
// the shutdown budget; watchdog bounds the wait for a stop that never
// returns. With stuck, the application has a lease component that ignores
// cancellation, so the shutdown never returns.
func runClaudeStartupExpiryDuringLeaseShutdown(t *testing.T, holdLock bool, watchdog time.Duration, stuck bool) {
	t.Helper()
	const expectedSpawn = 2 * time.Minute
	const shutdownBudget = 3 * time.Second
	var extraOpts []testenv.Option
	if stuck {
		extraOpts = append(extraOpts, testenv.WithExtension(func(r *app.Registry) error {
			// Never closed: the process that runs this case is killed by its parent.
			gate := make(chan struct{})
			r.AddLeaseComponent(lease.ComponentFunc{ComponentName: "stuck-shutdown-fixture", RunFunc: func(context.Context) error {
				<-gate
				return errors.New("stuck fixture component released")
			}})
			return nil
		}))
	}
	w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, expectedSpawn, extraOpts...)
	ctx := t.Context()
	installing, finishInstall := make(chan struct{}), make(chan struct{})
	exec, attach := w.fake.Exec, w.fake.Attach
	w.fake.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		if strings.Contains(p.Command[len(p.Command)-1], "claude.ai/install.sh") {
			close(installing)
			select {
			case <-finishInstall:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return exec(ctx, sandboxID, p)
	}, attach)

	proc := w.proc(t)
	const order = "order-shutdown-expiry"
	if code, _ := proc.Spawn(claudefake.Spawn{OrderID: order, SessionID: "session_03", WorkOrder: claudeWorkOrder}); code != 0 {
		t.Fatal(code)
	}
	select {
	case <-installing:
	case <-time.After(5 * time.Second):
		t.Fatal("the runner did not reach installation")
	}
	id := w.requestBySource(t, order).GetRequestId()
	// The holder keeps its own connection so a one-connection
	// application pool stays free for the runner statement and for
	// the committed-state read in the held-lock case.
	conn, closeHolder := openLockFixtureConn(t, ctx, w.env, "holder")
	t.Cleanup(closeHolder)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	var blocker int32
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid() FROM requests WHERE request_id = $1 FOR UPDATE`, id).Scan(&blocker); err != nil {
		t.Fatal(err)
	}
	w.env.Clock.Advance(expectedSpawn)
	close(finishInstall)
	waitForLockWaiter(t, w.env, lockWait{blockerPID: blocker, query: "FROM requests WHERE request_id = $1 FOR UPDATE"})
	// Tell the supervising parent that the shutdown measurement starts, so
	// that its deadline counts from here and not from the fixture setup.
	signalShutdownMeasuring()
	start := time.Now()
	// The goroutine records when the stop returned, so the budget check
	// does not depend on when this test goroutine observes it.
	stopped := make(chan time.Time, 1)
	go func() {
		w.env.StopBackground()
		stopped <- time.Now()
	}()
	if !holdLock {
		eventually(t, "the orchestrator to stop after lease cancellation", proc.Exited)
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
	elapsed, err := checkShutdownCompletion(stopped, start, shutdownBudget, watchdog)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("lease supervisor stopped in %v", elapsed)

	r := w.request(t, id)
	if holdLock {
		if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING {
			t.Fatalf("request with its row still locked = %v, want STARTING", r.GetState())
		}
		t.Log("the request is still STARTING and its row is still locked")
		return
	}
	if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_EXPIRED || r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT {
		t.Fatalf("request = %v, end reason = %v, want EXPIRED/MAX_QUEUE_WAIT", r.GetState(), r.GetEndReason())
	}
	if c := w.storedWorkOrder(t, id); c != nil {
		t.Fatal("the terminal work order is still stored")
	}
	var successor layers.Layers
	w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{OwnSand: w.fake, AgentTiming: fastAgentTiming(),
		Claude: claude.Options{Start: w.orch.Start, HookPath: claudeHookPath, ExpectedSpawn: expectedSpawn, StopTimeout: time.Second}}, &successor))
	eventually(t, "the next lease holder to release the claim", func() bool {
		c, err := successor.Agents.Claim(ctx, id)
		return err == nil && c.State == agent.ClaimReleased
	})
	t.Log("the request is EXPIRED/MAX_QUEUE_WAIT, the work order is cleared, and the successor released the claim")

}
