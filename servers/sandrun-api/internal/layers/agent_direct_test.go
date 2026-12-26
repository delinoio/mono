// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex/codexfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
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
// written the request and the claim.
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

// waitForDirectAdmission waits for a lock waiter. A delivery worker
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
