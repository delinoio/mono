// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
)

// The tests in this file cover a caller pause attempt that never reached an
// agent but left its marker in the database
// (docs/servers-ownsand-api-foundation.md#suspension-and-resume): the marker
// write committed but its acknowledgement was lost, or the queue rejected the
// command and the clean-up of the marker failed with a transient error. The
// attempt sent nothing, so no agent can answer or fence its command ID, and
// the API must release the marker itself or billing's resume stays blocked.

const callerPauseMarkerWritePrefix = "UPDATE sandboxes SET caller_pause_command_id = $3"

// fenceModes names the two agent capabilities of the tests: an agent that
// can fence a pause, and one that cannot.
var fenceModes = []struct {
	name  string
	fence bool
}{{"without pause fence support", false}, {"with pause fence support", true}}

// noFenceCommands fails when the API sent a fence command to the agent. A pause
// attempt that never dispatched must be released without evidence from the
// agent.
func noFenceCommands(t *testing.T, f *lateFixture) {
	t.Helper()
	for _, cmd := range f.agent.Commands() {
		if cmd.GetFenceResume() != nil {
			t.Fatalf("the API sent a fence for command %s", cmd.GetFenceResume().GetResumeCommandId())
		}
	}
}

// reconnectAgent replaces the fixture agent before any sandbox exists, with
// the requested pause fence capability.
func reconnectAgent(t *testing.T, f *lateFixture, fence bool) {
	t.Helper()
	f.agent.Close()
	select {
	case <-f.agent.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("the original agent channel stayed open")
	}
	f.agent.ResumeFenceSupported = true // Legacy resume support alone cannot fence a pause.
	f.agent.PauseFenceSupported = fence
	f.agent.Connect()
}

// lostCallerPauseAckFixture returns a fixture whose first caller pause marker
// write is applied by the database while its reply is withheld from the API.
// The sandbox is RUNNING and marked by billing, whose pause command is still
// pending on the agent, and the organization has recovered.
func lostCallerPauseAckFixture(t *testing.T, fence bool) (f *lateFixture, id, billingPauseID string, fault *transactionCommitFault) {
	t.Helper()
	var armed atomic.Bool
	fault = newTransactionCommitFault(t, false, false, func(query string) bool {
		return armed.Load() && strings.HasPrefix(query, callerPauseMarkerWritePrefix)
	})
	fault.autocommit = true
	f = newLateFixture(t, func(o *app.Options) { fault.install(t, o) })
	reconnectAgent(t, f, fence)
	id = f.create(t)
	f.suspendedPass(t, id)
	billingPauseID = f.waitPauses(t, 1)[0]
	f.recoverWhileRunning(t, id)
	armed.Store(true)
	return f, id, billingPauseID, fault
}

// startLostAckPause calls PauseSandbox, waits until the database applied the
// marker write, and returns the channel of the RPC result. The caller
// releases the withheld reply with fault.release().
func startLostAckPause(t *testing.T, f *lateFixture, fault *transactionCommitFault, id string) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := pauseRPC(f.org.OwnerClient, f.org.ID, id)
		done <- err
	}()
	select {
	case <-fault.intercepted:
	case err := <-done:
		t.Fatalf("PauseSandbox returned before the marker write: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("the marker write did not reach the fault proxy")
	}
	fault.wantOutcome(t, "UPDATE 1")
	return done
}

func waitPauseError(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("PauseSandbox did not return")
		return nil
	}
}

// TestCallerPauseReleasesMarkerAfterLostAcknowledgement drives the lost
// acknowledgement through the database transport. The attempt that saw the
// error dispatched nothing and keeps billing's mark, the API releases exactly
// its marker, and the late billing pause then leads to one automatic resume,
// with and without agent pause fence support.
func TestCallerPauseReleasesMarkerAfterLostAcknowledgement(t *testing.T) {
	t.Parallel()
	for _, mode := range fenceModes {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			f, id, billingPauseID, fault := lostCallerPauseAckFixture(t, mode.fence)
			pauses := pauseCommands(f.agent, id)

			done := startLostAckPause(t, f, fault, id)
			if got := pendingCallerPause(t, f.env, id); !uuidv7.Valid(got) {
				t.Fatalf("the applied marker is %q, want a command ID", got)
			}
			fault.release()
			if err := waitPauseError(t, done); connect.CodeOf(err) != connect.CodeInternal {
				t.Fatalf("PauseSandbox = %v, want the internal error of the marker write", err)
			}

			if got := pendingCallerPause(t, f.env, id); got != "" {
				t.Fatalf("the lost acknowledgement left marker %s", got)
			}
			if !pausedByBilling(t, f.env, id) {
				t.Fatal("the failed attempt cleared the billing mark")
			}
			if got := pauseCommands(f.agent, id); got != pauses {
				t.Fatalf("the attempt that lost the acknowledgement dispatched a pause (%d -> %d)", pauses, got)
			}
			if got := countLogs(f.env, `"msg":"caller_pause_record_cleanup_failed"`); got != 0 {
				t.Fatalf("the clean-up failed %d times", got)
			}

			// The pending marker no longer blocks resume: billing's late
			// pause completes and one pass resumes the sandbox once.
			sendPauseResult(f.agent, billingPauseID, id)
			f.resumeLatePause(t, f.org.OwnerClient, id, 1)
			noFenceCommands(t, f)
			if got := pendingCallerPause(t, f.env, id); got != "" {
				t.Fatalf("the resume left marker %s", got)
			}
		})
	}
}

// TestCallerPauseCleanupKeepsLaterMarkerAfterLostAcknowledgement replaces the
// marker of the failed attempt with the ID of another command before the API
// cleans up. The clean-up matches the exact command ID, so it must keep the
// other marker.
func TestCallerPauseCleanupKeepsLaterMarkerAfterLostAcknowledgement(t *testing.T) {
	t.Parallel()
	f, id, _, fault := lostCallerPauseAckFixture(t, false)
	done := startLostAckPause(t, f, fault, id)
	stale := pendingCallerPause(t, f.env, id)
	later, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	tag, err := f.env.DB.Pool.Exec(t.Context(), `UPDATE sandboxes SET caller_pause_command_id = $2
		WHERE sandbox_id = $1 AND caller_pause_command_id = $3`, id, later, stale)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("replace the marker: %v (rows %d)", err, tag.RowsAffected())
	}
	fault.release()
	if err := waitPauseError(t, done); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("PauseSandbox = %v, want the internal error of the marker write", err)
	}
	if got := pendingCallerPause(t, f.env, id); got != later {
		t.Fatalf("marker = %q, want the later command %s", got, later)
	}
	if !pausedByBilling(t, f.env, id) {
		t.Fatal("the clean-up cleared the billing mark")
	}
}

// failFirstPauseCleanups makes the first n writes that clear a caller pause
// marker fail with lock_not_available, a transient error. The sequence is
// not transactional, so a failed attempt still counts.
func failFirstPauseCleanups(t *testing.T, f *lateFixture, n int) {
	t.Helper()
	for _, sql := range []string{
		`CREATE SEQUENCE caller_pause_cleanup_attempts`,
		`CREATE FUNCTION fail_pause_cleanup() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF nextval('caller_pause_cleanup_attempts') <= ` + strconv.Itoa(n) + ` THEN
					RAISE EXCEPTION 'test: lock timeout' USING ERRCODE = '55P03';
				END IF;
				RETURN NEW;
			END $$`,
		`CREATE TRIGGER fail_pause_cleanup BEFORE UPDATE ON sandboxes
			FOR EACH ROW WHEN (OLD.caller_pause_command_id IS NOT NULL AND NEW.caller_pause_command_id IS NULL)
			EXECUTE FUNCTION fail_pause_cleanup()`,
	} {
		if _, err := f.env.DB.Pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCallerPauseReleasesMarkerAfterQueueRejectionCleanupFailure rejects the
// queued command after the marker write and fails the first clean-up writes
// with a transient error. The API retries within its bound, so the marker is
// released, the original error is returned, billing keeps its mark, and one
// automatic resume follows, with and without agent pause fence support.
func TestCallerPauseReleasesMarkerAfterQueueRejectionCleanupFailure(t *testing.T) {
	t.Parallel()
	for _, mode := range fenceModes {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			f := newTracedLateFixture(t)
			id := f.create(t)
			f.suspendedPass(t, id)
			f.waitPauses(t, 1)
			f.recoverWhileRunning(t, id)
			failFirstPauseCleanups(t, f, 2)

			svc := f.env.App.Service
			conn := svc.Hub.Live(f.dev.ID)
			if conn == nil {
				t.Fatal("need a live channel for the caller pause")
			}
			pauses := pauseCommands(f.agent, id)
			ctx := context.WithValue(t.Context(), afterPauseRecordKey{}, func() {
				conn.Close(errors.New("test: close before enqueue"))
			})
			err := f.invokeCallerPause(ctx, id)
			if connect.CodeOf(err) != connect.CodeUnavailable || !strings.Contains(err.Error(), "agent channel closed") {
				t.Fatalf("PauseSandbox = %v, want the unavailable error of the queue rejection", err)
			}

			if got := pendingCallerPause(t, f.env, id); got != "" {
				t.Fatalf("the failed clean-up left marker %s", got)
			}
			if !pausedByBilling(t, f.env, id) {
				t.Fatal("the failed attempt cleared the billing mark")
			}
			if got := pauseCommands(f.agent, id); got != pauses {
				t.Fatalf("the rejected attempt dispatched a pause (%d -> %d)", pauses, got)
			}
			var attempts int
			if err := f.env.DB.Pool.QueryRow(t.Context(), `SELECT last_value FROM caller_pause_cleanup_attempts`).Scan(&attempts); err != nil || attempts != 3 {
				t.Fatalf("clean-up attempts = %d (%v), want 2 failures and 1 success", attempts, err)
			}
			if got := countLogs(f.env, `"msg":"caller_pause_queue_rejection_cleanup_failed_retry"`); got != 2 {
				t.Fatalf("clean-up retries logged = %d, want 2", got)
			}
			if got := countLogs(f.env, `"msg":"caller_pause_queue_rejection_cleanup_failed"`); got != 0 {
				t.Fatalf("the clean-up gave up %d times", got)
			}

			replacement := f.env.NewFakeAgent(f.dev)
			replacement.ResumeFenceSupported = true
			replacement.PauseFenceSupported = mode.fence
			replacement.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 0)
			replacement.Connect()
			replacement.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateAck().GetStateReport() != nil })
			f.agent = replacement
			f.agent.SendUpdate(f.agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0))
			f.resumeLatePause(t, f.org.OwnerClient, id, 1)
			noFenceCommands(t, f)
		})
	}
}
