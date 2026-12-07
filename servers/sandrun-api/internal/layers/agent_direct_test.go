// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/claude/claudefake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex/codexfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
)

const concurrentDemandID = "sess_concurrent"

// The holder and observer use dedicated sessions so every application
// connection can run an admission, even while the fixture holds the lock.
func directAdmissionSession(t *testing.T, database *db.DB) *pgx.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	conn, err := database.ConnectSession(ctx)
	if err != nil {
		t.Fatalf("connect direct-admission fixture: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), lockWaitTimeout)
		defer cancel()
		if err := conn.Close(ctx); err != nil {
			t.Errorf("close direct-admission fixture connection: %v", err)
		}
	})
	return conn
}

// holdDirectAdmission pauses the first transaction at commit, after it has
// written the request, claim and any work order. A Claude hook can also ask
// the fixture to fail the commit so another hook must create the request.
func holdDirectAdmission(t *testing.T, database *db.DB) heldTx {
	t.Helper()
	conn := directAdmissionSession(t, database)
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	_, err := conn.Exec(ctx, `
		CREATE FUNCTION pause_direct_admission() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.vendor_request_id = TG_ARGV[0] THEN
				PERFORM pg_advisory_xact_lock(42);
				IF NEW.demand_marker = 'rollback' THEN
					RAISE EXCEPTION 'fixture failed direct admission at commit';
				END IF;
			END IF;
			RETURN NULL;
		END;
		$$;
		CREATE CONSTRAINT TRIGGER pause_direct_admission
			AFTER INSERT ON agent_claims DEFERRABLE INITIALLY DEFERRED
			FOR EACH ROW EXECUTE FUNCTION pause_direct_admission('sess_concurrent');
	`)
	if err != nil {
		t.Fatal(err)
	}
	return holdTxOn(t, conn.Begin, "SELECT pg_advisory_xact_lock(42)")
}

// directAdmissionWorkerError names a worker error with what the test goroutine
// was waiting for. Both receive paths use it so they report the same text.
func directAdmissionWorkerError(description string, err error) error {
	return fmt.Errorf("direct-admission worker failed while waiting for %s: %w", description, err)
}

// observeDirectAdmission waits for a lock waiter and returns its backend PID.
// An error on setupErrs (nil for no workers) ends the wait at once and is
// returned with its cause. It never calls testing.TB.Fatal.
func observeDirectAdmission(ctx context.Context, observer *pgx.Conn, blockerPID int32, query string, setupErrs <-chan error) (int32, error) {
	ctx, cancel := context.WithTimeout(ctx, lockWaitTimeout)
	defer cancel()
	type observed struct {
		pid int32
		err error
	}
	found := make(chan observed, 1)
	go func() {
		pid, err := observeLockWaiter(ctx, observer, lockWait{blockerPID: blockerPID, query: query})
		found <- observed{pid: pid, err: err}
	}()
	select {
	case o := <-found:
		return o.pid, o.err
	case err := <-setupErrs:
		cancel()
		<-found
		return 0, directAdmissionWorkerError("a lock waiter", err)
	}
}

// waitForDirectAdmission waits for a lock waiter. A hook or delivery worker
// sends its error to setupErrs (nil for no workers); the wait then ends at
// once and the test reports that error instead of timing out.
func waitForDirectAdmission(t *testing.T, observer *pgx.Conn, blockerPID int32, query string, setupErrs <-chan error) int32 {
	t.Helper()
	pid, err := observeDirectAdmission(t.Context(), observer, blockerPID, query, setupErrs)
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func requireDirectAdmissionRows(t *testing.T, observer *pgx.Conn, w *agentWorld, requests, workOrders int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	var nr, nc, nw int
	if err := observer.QueryRow(ctx, `SELECT count(*), count(c.request_id), count(r.work_order_ciphertext)
		FROM requests r LEFT JOIN agent_claims c USING (request_id) WHERE r.organization_id = $1`,
		w.org.ID).Scan(&nr, &nc, &nw); err != nil {
		t.Fatal(err)
	}
	if nr != requests || nc != requests || nw != workOrders {
		t.Fatalf("requests = %d, claims = %d, stored orders = %d, want %d, %d, %d", nr, nc, nw, requests, requests, workOrders)
	}
}

// receiveDirectAdmission waits for a worker result. A worker error on
// setupErrs (nil for no workers) ends the wait at once. It never calls
// testing.TB.Fatal.
func receiveDirectAdmission[T any](done <-chan T, description string, setupErrs <-chan error) (T, error) {
	timer := time.NewTimer(lockWaitTimeout)
	defer timer.Stop()
	var zero T
	select {
	case err := <-setupErrs:
		return zero, directAdmissionWorkerError(description, err)
	case result, ok := <-done:
		if !ok {
			return zero, fmt.Errorf("%s exited without a result", description)
		}
		return result, nil
	case <-timer.C:
		return zero, fmt.Errorf("timed out waiting for %s", description)
	}
}

// directAdmissionResult waits for a worker result. A worker error on
// setupErrs (nil for no workers) fails the test at once.
func directAdmissionResult[T any](t *testing.T, done <-chan T, description string, setupErrs <-chan error) T {
	t.Helper()
	result, err := receiveDirectAdmission(done, description, setupErrs)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// claudeHookResult is the outcome of one Claude spawn-runner hook worker.
// err is a fixture setup error; the hook did not run when it is set.
type claudeHookResult struct {
	code    int
	message string
	err     error
}

// startClaudeHook runs run in a goroutine that hooks joins. The worker never
// fails the test. It always sends one result, with the setup error in err,
// so a test goroutine that took the early notification on setupErrs, or
// that only receives the result, still finds the error. It then sends the
// error to setupErrs, without blocking, so a test goroutine that waits for a
// lock the hook never reached can select on it.
func startClaudeHook(hooks *sync.WaitGroup, setupErrs chan<- error, run func() (int, string, error)) <-chan claudeHookResult {
	done := make(chan claudeHookResult, 1)
	hooks.Go(func() {
		defer close(done)
		code, message, err := run()
		done <- claudeHookResult{code: code, message: message, err: err}
		if err != nil {
			select {
			case setupErrs <- err:
			default:
			}
		}
	})
	return done
}

// receiveClaudeHook waits for a hook result and returns the setup error of
// the worker whether the test goroutine finds it on setupErrs or in the result.
func receiveClaudeHook(done <-chan claudeHookResult, description string, setupErrs <-chan error) (claudeHookResult, error) {
	r, err := receiveDirectAdmission(done, description, setupErrs)
	if err != nil {
		return claudeHookResult{}, err
	}
	if r.err != nil {
		return claudeHookResult{}, directAdmissionWorkerError(description, r.err)
	}
	return r, nil
}

// claudeHookOutcome waits for a hook result and fails the test with the
// worker setup error, from either channel, instead of a result without a code.
func claudeHookOutcome(t *testing.T, done <-chan claudeHookResult, description string, setupErrs <-chan error) claudeHookResult {
	t.Helper()
	r, err := receiveClaudeHook(done, description, setupErrs)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDirectAdmissionObserverDeadline(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	t.Run("no waiter", func(t *testing.T) {
		holder := holdDirectAdmission(t, database)
		observer := directAdmissionSession(t, database)
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		_, err := observeLockWaiter(ctx, observer, lockWait{blockerPID: holder.pid, query: "commit"})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("observe without a waiter: %v, want deadline exceeded", err)
		}
	})
	observer := directAdmissionSession(t, database)
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	var acquired bool
	if err := observer.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(42)").Scan(&acquired); err != nil || !acquired {
		t.Fatalf("acquire fixture lock after cleanup: acquired=%t, error=%v", acquired, err)
	}
}

func TestClaudeDirectAdmission(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"commit", "rollback"} {
		t.Run(name, func(t *testing.T) {
			// Two matching hooks wait while the unrelated hook needs its own transaction.
			w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, 0, testenv.WithPoolCapacityAtLeast(t, 3))
			w.full()
			proc := w.proc(t)
			var hooks sync.WaitGroup
			t.Cleanup(hooks.Wait)
			holder := holdDirectAdmission(t, w.env.DB)
			observer := directAdmissionSession(t, w.env.DB)
			// Workers never fail the test; they send fixture setup errors here.
			setupErrs := make(chan error, 3)
			spawn := func(orderID, reason string) <-chan claudeHookResult {
				return startClaudeHook(&hooks, setupErrs, func() (int, string, error) {
					return proc.SpawnErr(claudefake.Spawn{
						OrderID: orderID, SessionID: "session_concurrent", Reason: reason, WorkOrder: claudeWorkOrder,
					})
				})
			}
			first := spawn(concurrentDemandID, name)
			firstPID := waitForDirectAdmission(t, observer, holder.pid, "commit", setupErrs)
			second := spawn(concurrentDemandID, "redelivery")
			waitForDirectAdmission(t, observer, firstPID, "SELECT pg_advisory_xact_lock(", setupErrs)

			// A different order in the same organization and profile can
			// finish while both calls for the shared order are waiting.
			other := claudeHookOutcome(t, spawn("other_order", "session_created"), "the unrelated hook", setupErrs)
			if other.code != 0 || !strings.Contains(other.message, "queued") {
				t.Fatalf("unrelated hook = %+v, want a queued request", other)
			}
			select {
			case <-first:
				t.Fatal("the first hook finished before the unrelated hook")
			case <-second:
				t.Fatal("the second hook finished before the unrelated hook")
			default:
			}
			requireDirectAdmissionRows(t, observer, w.agentWorld, 1, 1)

			holder.commit()
			a := claudeHookOutcome(t, first, "the first hook", setupErrs)
			b := claudeHookOutcome(t, second, "the second hook", setupErrs)
			if name == "rollback" {
				if a.code != 1 || b.code != 0 || !strings.Contains(b.message, "queued") {
					t.Fatalf("hook results = %+v and %+v, want retry and queued", a, b)
				}
			} else if a.code != 0 || !strings.Contains(a.message, "queued") || b.code != 0 || !strings.Contains(b.message, "already") {
				t.Fatalf("hook results = %+v and %+v, want queued and duplicate", a, b)
			}
			requireDirectAdmissionRows(t, observer, w.agentWorld, 2, 2)
			req := w.requestBySource(t, concurrentDemandID)
			// The stored and duplicate results must both name the same request.
			want := 2
			if name == "rollback" {
				want = 1
			}
			got := 0
			for line := range strings.SplitSeq(w.env.Logs.String(), "\n") {
				if strings.Contains(line, `"msg":"claude_spawn_request"`) &&
					strings.Contains(line, `"request_id":"`+req.GetRequestId()+`"`) {
					got++
				}
			}
			if got != want {
				t.Fatalf("hook results naming request %s = %d, want %d", req.GetRequestId(), got, want)
			}
		})
	}
}

func TestCodexDirectAdmission(t *testing.T) {
	t.Parallel()
	w := newCodexWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, testenv.WithPoolCapacityAtLeast(t, 2))
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	const envID = "ccarenv_concurrent"
	w.openai.AddSession(concurrentDemandID, envID)
	body := codexfake.ActionRequired(concurrentDemandID)
	// Join delivery workers after closing the fixture connections and before stopping the app.
	var deliveries sync.WaitGroup
	t.Cleanup(deliveries.Wait)
	holder := holdDirectAdmission(t, w.env.DB)
	observer := directAdmissionSession(t, w.env.DB)
	sender := *w.sender
	client := *sender.Client
	client.Timeout = 3 * lockWaitTimeout
	sender.Client = &client
	deliver := func(id string) *asyncDelivery {
		return startDelivery(t, &deliveries, &sender, codexfake.Delivery{ID: id, Body: body})
	}
	first := deliver("wh_concurrent_1")
	firstPID := waitForDirectAdmission(t, observer, holder.pid, "commit", first.errs)
	second := deliver("wh_concurrent_2")
	waitForDirectAdmission(t, observer, firstPID, "SELECT pg_advisory_xact_lock(", second.errs)
	requireDirectAdmissionRows(t, observer, w.agentWorld, 0, 0)
	holder.commit()
	a := first.status(t, "the first delivery")
	b := second.status(t, "the second delivery")
	if a != http.StatusOK || b != http.StatusOK {
		t.Fatalf("delivery status = %d and %d, want 200 for both", a, b)
	}
	for _, id := range []string{"wh_concurrent_1", "wh_concurrent_2"} {
		seen, err := webhook.Seen(t.Context(), w.env.DB.Pool, webhook.SenderOpenAI, id)
		if err != nil || !seen {
			t.Fatalf("delivery %s recorded = %t, error = %v", id, seen, err)
		}
	}
	requireDirectAdmissionRows(t, observer, w.agentWorld, 1, 0)

	const baseKey = concurrentDemandID + ":" + envID
	req := w.requestBySource(t, baseKey)
	w.cancel(t, req.GetRequestId())
	w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_CANCELED)
	if code := deliver("wh_concurrent_3").status(t, "the follow-up delivery"); code != http.StatusOK {
		t.Fatalf("follow-up status = %d, want 200", code)
	}
	w.requestBySource(t, baseKey+"#2")
	requireDirectAdmissionRows(t, observer, w.agentWorld, 2, 0)
}

type failingTransport struct{ err error }

func (f failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

// TestDeliveryWorkerReportsTransportError: a delivery worker returns the
// original transport error instead of calling Fatal, and the test goroutine
// observes it without a database lock or the lock wait timeout.
func TestDeliveryWorkerReportsTransportError(t *testing.T) {
	t.Parallel()
	errTransport := errors.New("distinctive transport failure")
	sender := &codexfake.Sender{
		URL: "http://sandrun.invalid/webhooks/openai/x", Secret: "whsec_dGVzdC1zZWNyZXQ=",
		Client: &http.Client{Transport: failingTransport{err: errTransport}},
	}
	var deliveries sync.WaitGroup
	t.Cleanup(deliveries.Wait)
	delivery := startDelivery(t, &deliveries, sender, codexfake.Delivery{ID: "wh_stub", Body: []byte("{}")})
	timer := time.NewTimer(lockWaitTimeout)
	defer timer.Stop()
	select {
	case err := <-delivery.errs:
		if !errors.Is(err, errTransport) {
			t.Fatalf("early worker error = %v, want the transport error", err)
		}
	case <-timer.C:
		t.Fatal("the test goroutine did not observe the worker error")
	}
	r := directAdmissionResult(t, delivery.result, "the failed delivery", nil)
	if !errors.Is(r.err, errTransport) || r.status != 0 {
		t.Fatalf("worker result = %+v, want status 0 and the transport error", r)
	}
}

// TestClaudeHookWorkerKeepsSetupError: a hook worker that fails during fixture
// setup keeps the sanitized error in its result, so every receive path reports
// it. It does not matter whether the early notification on setupErrs was
// consumed first or the closed result channel wins the select.
func TestClaudeHookWorkerKeepsSetupError(t *testing.T) {
	t.Parallel()
	errSetup := fmt.Errorf("create temporary work-order file: %s", syscall.EACCES.Error())
	run := func() (int, string, error) { return 0, "", errSetup }
	const description = "the failed hook"
	start := func() (<-chan claudeHookResult, chan error) {
		var hooks sync.WaitGroup
		setupErrs := make(chan error, 1)
		done := startClaudeHook(&hooks, setupErrs, run)
		hooks.Wait()
		return done, setupErrs
	}
	requireSetupError := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, errSetup) || !strings.Contains(err.Error(), syscall.EACCES.Error()) ||
			strings.Contains(err.Error(), "exited without a result") {
			t.Fatalf("receive error = %v, want the setup error", err)
		}
	}
	t.Run("notification consumed", func(t *testing.T) {
		t.Parallel()
		done, setupErrs := start()
		// A lock-wait observer took the notification before the test goroutine received.
		if err := <-setupErrs; !errors.Is(err, errSetup) {
			t.Fatalf("notification = %v, want the setup error", err)
		}
		_, err := receiveClaudeHook(done, description, setupErrs)
		requireSetupError(t, err)
	})
	t.Run("either ready case", func(t *testing.T) {
		t.Parallel()
		// The notification and the result are both ready, and a select picks
		// one of them at random.
		for range 100 {
			done, setupErrs := start()
			_, err := receiveClaudeHook(done, description, setupErrs)
			requireSetupError(t, err)
		}
	})
	t.Run("result channel closed", func(t *testing.T) {
		t.Parallel()
		done, setupErrs := start()
		<-setupErrs
		// A consumer that already took the result sees a closed channel; the
		// first receive must have returned the error.
		r, ok := <-done
		if !ok || !errors.Is(r.err, errSetup) || r.code != 0 {
			t.Fatalf("worker result = %+v (open %t), want code 0 and the setup error", r, ok)
		}
		if _, ok := <-done; ok {
			t.Fatal("result channel stayed open after the worker returned")
		}
	})
	t.Run("hook result", func(t *testing.T) {
		t.Parallel()
		var hooks sync.WaitGroup
		setupErrs := make(chan error, 1)
		done := startClaudeHook(&hooks, setupErrs, func() (int, string, error) { return 1, "retry", nil })
		hooks.Wait()
		r, err := receiveClaudeHook(done, description, setupErrs)
		if err != nil || r.code != 1 || r.message != "retry" || r.err != nil {
			t.Fatalf("hook result = %+v, error = %v, want code 1 and retry", r, err)
		}
		select {
		case err := <-setupErrs:
			t.Fatalf("a successful hook sent %v on setupErrs", err)
		default:
		}
	})
}

// TestDirectAdmissionWaitReportsWorkerError: a worker setup error still ends
// the lock wait at once, with its cause, while no waiter exists.
func TestDirectAdmissionWaitReportsWorkerError(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	holder := holdDirectAdmission(t, database)
	observer := directAdmissionSession(t, database)
	errSetup := fmt.Errorf("write temporary work-order file: %s", syscall.ENOSPC.Error())
	setupErrs := make(chan error, 1)
	var hooks sync.WaitGroup
	// The hook worker fails before it reaches a lock.
	startClaudeHook(&hooks, setupErrs, func() (int, string, error) { return 0, "", errSetup })
	hooks.Wait()
	start := time.Now()
	_, err := observeDirectAdmission(t.Context(), observer, holder.pid, "commit", setupErrs)
	if !errors.Is(err, errSetup) {
		t.Fatalf("lock wait error = %v, want the setup error", err)
	}
	if elapsed := time.Since(start); elapsed >= lockWaitTimeout {
		t.Fatalf("lock wait ended after %s, want an immediate end", elapsed)
	}
}
