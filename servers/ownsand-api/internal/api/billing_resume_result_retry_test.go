// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// The tests in this file cover a transient database error while the API
// settles the result of an automatic billing resume
// (docs/servers-ownsand-api-foundation.md#suspension-and-resume). The agent
// sends the result once and, unless a case says otherwise, supports no resume
// fence, so only a retry of that one result can clear the marker. A trigger
// or a SQL proxy injects the failure, so the server code under test has no
// test seam.

// failMarkerClears makes the first count writes that clear a billing resume
// marker fail with the SQLSTATE code. A sequence counts the writes, because a
// rollback does not undo it.
func failMarkerClears(t *testing.T, env *testenv.Env, count int, code string) {
	t.Helper()
	for _, sql := range []string{
		"CREATE SEQUENCE marker_clear_attempts",
		fmt.Sprintf(`CREATE FUNCTION fail_marker_clear() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF nextval('marker_clear_attempts') <= %d THEN
					RAISE EXCEPTION 'injected fault' USING ERRCODE = '%s';
				END IF;
				RETURN NEW;
			END $$`, count, code),
		`CREATE TRIGGER fail_marker_clear BEFORE UPDATE ON sandboxes
			FOR EACH ROW WHEN (OLD.billing_resume_command_id IS NOT NULL AND NEW.billing_resume_command_id IS NULL)
			EXECUTE FUNCTION fail_marker_clear()`,
	} {
		if _, err := env.DB.Pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
}

// resumeResultFixture runs a pass whose resume of the returned sandbox the
// agent has not answered. The other sandbox of the pass is settled already,
// so a fault that a case installs next can only reach the returned one.
func resumeResultFixture(t *testing.T, extra ...testenv.Option) (f *markerFixture, sandboxID string, hold *resumeHold, passDone chan error) {
	t.Helper()
	f = newMarkerFixtureWith(t, extra...)
	adopted, control, hold, passDone := startResumeInFlight(t, f)
	waitState(t, f.org.OwnerClient, f.org.ID, control, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	waitResumeMarkerCleared(t, f, control)
	return f, adopted, hold, passDone
}

func rejectResume(hold *resumeHold) {
	hold.sendResult(hold.command().GetCommandId(), &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{
		Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, Message: "test: the resume is rejected",
	}})
}

func wantSettledOnRetry(t *testing.T, f *markerFixture) {
	t.Helper()
	waitLog(t, f.env, `"msg":"sandbox_command_settle_recovered"`)
	if got := countLogs(f.env, `"msg":"sandbox_command_settle_retry"`); got != 1 {
		t.Fatalf("settlement retries = %d, want 1", got)
	}
}

func TestBillingResumeResultSettlesAfterTransientDatabaseError(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		reject bool
	}{
		{name: "success"},
		{name: "definite rejection", reject: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			f, id, hold, passDone := resumeResultFixture(t, retryTiming(10*time.Second, 20*time.Millisecond))
			failMarkerClears(t, f.env, 1, "55P03")
			if test.reject {
				rejectResume(hold)
			} else {
				hold.Release()
			}
			waitPass(t, passDone)
			waitResumeMarkerCleared(t, f, id)
			wantSettledOnRetry(t, f)
			if !pausedByBilling(t, f.env, id) {
				t.Fatal("the settlement cleared the billing mark")
			}
			state := getSandbox(t, f.org.OwnerClient, f.org.ID, id).GetState()
			if test.reject {
				if state != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					t.Fatalf("state after a rejection = %v", state)
				}
				// The waiting pass gets the agent's status, not INTERNAL.
				failures := countLogs(f.env, `"msg":"billing_sandbox_resume_failed"`)
				if failures != 1 || !strings.Contains(f.env.Logs.String(), `"code":"failed_precondition"`) {
					t.Fatalf("resume failures = %d without the agent's status", failures)
				}
				return
			}
			if state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
				t.Fatalf("state = %v", state)
			}
			if got := countLogs(f.env, `"msg":"billing_sandbox_resume_failed"`); got != 0 {
				t.Fatalf("the recovered result was reported as a failure %d times", got)
			}
		})
	}
}

// TestBillingResumeResultWithLostCommitReply loses the reply of a committed
// settlement. The retry finds no marker and must still report success and run
// the side effects of the commit.
func TestBillingResumeResultWithLostCommitReply(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name          string
		deletePending bool
	}{
		{name: "success"},
		{name: "pending delete", deletePending: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var armed atomic.Bool
			fault := newTransactionCommitFault(t, false, false, func(query string) bool {
				return armed.Load() && strings.HasPrefix(query, "UPDATE sandboxes SET billing_resume_command_id = NULL WHERE sandbox_id = $1")
			})
			f, id, hold, passDone := resumeResultFixture(t, retryTiming(10*time.Second, 20*time.Millisecond),
				func(o *app.Options) { fault.install(t, o) })
			if test.deletePending {
				if _, err := f.env.DB.Pool.Exec(t.Context(), "UPDATE sandboxes SET delete_pending = true, delete_end_reason = $2 WHERE sandbox_id = $1",
					id, int16(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER)); err != nil {
					t.Fatal(err)
				}
			}
			armed.Store(true)
			hold.Release()
			select {
			case <-fault.intercepted:
			case <-time.After(15 * time.Second):
				t.Fatal("the settlement did not reach the commit fault proxy")
			}
			fault.wantOutcome(t, "COMMIT")
			fault.release()
			waitPass(t, passDone)
			wantSettledOnRetry(t, f)
			if got := resumeMarkerID(t, f, id); got != "" {
				t.Fatalf("marker = %s", got)
			}
			if test.deletePending {
				testenv.Eventually(t, "the due delete command", func() bool {
					for _, cmd := range f.agent.Commands() {
						if cmd.GetDeleteSandbox().GetSandboxId() == id {
							return true
						}
					}
					return false
				})
				return
			}
			waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
			if got := countLogs(f.env, `"msg":"billing_sandbox_resume_failed"`); got != 0 {
				t.Fatalf("the committed result was reported as a failure %d times", got)
			}
		})
	}
}

// restartDuringResume restarts the control plane while the resume is
// unanswered, so its result and its fence have no command record.
func restartDuringResume(t *testing.T, fence bool) (f *markerFixture, sandboxID string, hold *resumeHold) {
	t.Helper()
	f, sandboxID, hold, passDone := resumeResultFixture(t, retryTiming(10*time.Second, 20*time.Millisecond),
		func(o *app.Options) { o.Timing.CommandWait = 300 * time.Millisecond })
	waitPass(t, passDone)
	f.env.Restart()
	select {
	case <-f.agent.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("the original channel is still open")
	}
	f.agent.ResumeFenceSupported = fence
	f.agent.Connect()
	waitLog(t, f.env, `"msg":"agent_state_report"`)
	waitStreamDrained(t, f.agent, 601, "heartbeat after the reconnect")
	return f, sandboxID, hold
}

func TestBillingResumeLateResultSettlesAfterTransientDatabaseError(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		reject bool
		fence  bool
	}{
		{name: "late success"},
		{name: "late rejection", reject: true},
		{name: "fence answer", fence: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			f, id, hold := restartDuringResume(t, test.fence)
			failMarkerClears(t, f.env, 1, "40001")
			want := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
			switch {
			case test.reject:
				want = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
				rejectResume(hold)
			case test.fence:
				f.agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
					if cmd.GetFenceResume().GetSandboxId() != id {
						return a.DefaultAnswer(cmd)
					}
					// The device finished the resume and lost its result.
					// The fence answer is the only RUNNING entry.
					return &ownsandv1.AgentCommandResult{Result: &ownsandv1.AgentCommandResult_FenceResume{FenceResume: &ownsandv1.FenceResumeResult{
						ResumeCommandId: cmd.GetFenceResume().GetResumeCommandId(),
						Sandbox:         a.DefaultAnswer(hold.command()).GetSandbox().GetSandbox(),
					}}}
				})
				enforceBilling(t, f.env)
			default:
				hold.Release()
			}
			waitResumeMarkerCleared(t, f, id)
			wantSettledOnRetry(t, f)
			waitState(t, f.env.User(f.org.Owner), f.org.ID, id, want)
			if !pausedByBilling(t, f.env, id) {
				t.Fatal("the settlement cleared the billing mark")
			}
		})
	}
}

// TestBillingResumeLateResultKeepsNewerMarker replaces the marker while the
// settlement of the older result is retrying. No later attempt may apply the
// older state or clear the newer marker.
func TestBillingResumeLateResultKeepsNewerMarker(t *testing.T) {
	t.Parallel()
	f, id, hold := restartDuringResume(t, false)
	failMarkerClears(t, f.env, 1_000_000, "55P03")
	hold.Release()
	waitLog(t, f.env, `"msg":"sandbox_command_settle_retry"`)
	later, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.env.DB.Pool.Exec(t.Context(), "UPDATE sandboxes SET billing_resume_command_id = $2 WHERE sandbox_id = $1", id, later); err != nil {
		t.Fatal(err)
	}
	waitLog(t, f.env, `"msg":"sandbox_command_settle_recovered"`)
	if got := resumeMarkerID(t, f, id); got != later {
		t.Fatalf("marker = %q, want the newer %s", got, later)
	}
	if got := getSandbox(t, f.env.User(f.org.Owner), f.org.ID, id).GetState(); got != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("the older result changed the state to %v", got)
	}
}

// TestBillingResumeResultAbandonedClosesChannel keeps the database failing
// beyond the retry window. The marker stays pending and the channel closes.
func TestBillingResumeResultAbandonedClosesChannel(t *testing.T) {
	t.Parallel()
	f, id, hold, passDone := resumeResultFixture(t, retryTiming(500*time.Millisecond, 20*time.Millisecond))
	pending := resumeMarkerID(t, f, id)
	failMarkerClears(t, f.env, 1_000_000, "55P03")
	hold.Release()
	select {
	case <-f.agent.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("the channel stayed open after the retry window")
	}
	waitPass(t, passDone)
	waitLog(t, f.env, `"msg":"sandbox_command_settle_abandoned"`)
	if got := resumeMarkerID(t, f, id); got != pending {
		t.Fatalf("marker = %q, want %s", got, pending)
	}
}
