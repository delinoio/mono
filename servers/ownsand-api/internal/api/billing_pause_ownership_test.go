// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// The tests in this file cover the durable billing pause ownership
// (docs/servers-ownsand-api-foundation.md#suspension-and-resume): the pause
// mark of a sandbox stays for the rest of its life until a caller pauses it
// or it ends, because a pause command that billing sent can finish on the
// agent after the API stopped waiting for it. They run against a fake agent
// and a fake delino-accounts, with a short command wait, not against a real
// device.

// lateFixture is a marker fixture whose command wait is short and whose
// agent withholds the result of every pause command, as an agent whose pause
// is still waiting for its sandbox lock or runtime operation.
type lateFixture struct {
	*markerFixture
	mu     sync.Mutex
	pauses []string
}

func newLateFixture(t *testing.T, extra ...testenv.Option) *lateFixture {
	t.Helper()
	opts := append([]testenv.Option{func(o *app.Options) { o.Timing = commandExpiryTiming() }}, extra...)
	f := &lateFixture{markerFixture: newMarkerFixtureWith(t, opts...)}
	f.agent.SetOnCommand(f.hook)
	return f
}

// hook retains the ID of each pause command and sends no result for it, and
// answers every other command at once. It never blocks the receive loop of
// the fake agent.
func (f *lateFixture) hook(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
	if cmd.GetPauseSandbox() == nil {
		return a.DefaultAnswer(cmd)
	}
	f.mu.Lock()
	f.pauses = append(f.pauses, cmd.GetCommandId())
	f.mu.Unlock()
	return nil
}

// waitPauses waits until n pause commands were captured and returns their
// IDs in dispatch order.
func (f *lateFixture) waitPauses(t *testing.T, n int) []string {
	t.Helper()
	testenv.Eventually(t, "the pause commands reach the agent", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.pauses) >= n
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.pauses...)
}

// suspendedPass suspends the organization and runs a pass whose pause
// outlives the command wait: when it returns, the database still shows the
// sandbox RUNNING, billing has marked it, and the pause command is captured
// and unanswered.
func (f *lateFixture) suspendedPass(t *testing.T, sandboxID string) {
	t.Helper()
	setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)
	enforceBilling(t, f.env)
	f.expectRunningMarked(t, sandboxID)
}

func (f *lateFixture) expectRunningMarked(t *testing.T, sandboxID string) {
	t.Helper()
	// A client of the current instance: the test can restart the control plane.
	if s := getSandbox(t, f.env.User(f.org.Owner), f.org.ID, sandboxID); s.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("the sandbox is %v, want RUNNING (the pause has not completed)", s.GetState())
	}
	if !pausedByBilling(t, f.env, sandboxID) {
		t.Fatal("billing did not keep its mark of the RUNNING sandbox")
	}
}

// recoverWhileRunning confirms the recovery and runs a pass while the sandbox is still
// RUNNING: it must leave the sandbox and its mark alone.
func (f *lateFixture) recoverWhileRunning(t *testing.T, sandboxID string) {
	t.Helper()
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	resumes, pauses := resumeCommands(f.agent, sandboxID), pauseCommands(f.agent, sandboxID)
	enforceBilling(t, f.env)
	f.expectRunningMarked(t, sandboxID)
	if got := resumeCommands(f.agent, sandboxID); got != resumes {
		t.Fatalf("a recovery pass sent a resume to a RUNNING sandbox (%d -> %d)", resumes, got)
	}
	if got := pauseCommands(f.agent, sandboxID); got != pauses {
		t.Fatalf("a recovery pass sent a pause (%d -> %d)", pauses, got)
	}
}

// resumeLatePause runs the recovery that follows a late pause: the sandbox
// is PAUSED and marked, so one pass resumes it, and billing keeps its
// mark. Stable passes afterwards send nothing.
func (f *lateFixture) resumeLatePause(t *testing.T, c *testenv.Clients, sandboxID string, wantResumes int) {
	t.Helper()
	waitState(t, c, f.org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if !pausedByBilling(t, f.env, sandboxID) {
		t.Fatal("the late pause left the sandbox without its billing mark")
	}
	enforceBilling(t, f.env)
	waitState(t, c, f.org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if got := resumeCommands(f.agent, sandboxID); got != wantResumes {
		t.Fatalf("resume commands = %d, want %d", got, wantResumes)
	}
	for range 2 {
		enforceBilling(t, f.env)
	}
	if got := resumeCommands(f.agent, sandboxID); got != wantResumes {
		t.Fatalf("resume commands after stable passes = %d, want %d", got, wantResumes)
	}
	if !pausedByBilling(t, f.env, sandboxID) {
		t.Fatal("the automatic resume cleared the billing mark")
	}
}

// TestLateBillingPauseKeepsOwnershipAfterRecovery is the late completion:
// the billing pause outlives the command wait, the recovery pass sees the
// sandbox RUNNING, and the agent's pause then completes with a newer
// revision. The sandbox must stay owned by billing, so the next pass resumes
// it. The resume must not retire the ownership either.
func TestLateBillingPauseKeepsOwnershipAfterRecovery(t *testing.T) {
	t.Parallel()
	f := newLateFixture(t)
	c := f.org.OwnerClient
	id := f.create(t)
	f.suspendedPass(t, id)
	pauseID := f.waitPauses(t, 1)[0]
	if got := countLogs(f.env, `"msg":"billing_sandbox_paused"`); got != 0 {
		t.Errorf("billing_sandbox_paused logged %d times after a timeout, want 0", got)
	}
	f.recoverWhileRunning(t, id)

	// The agent's pause completes now, with a newer valid revision.
	sendPauseResult(f.agent, pauseID, id)
	f.resumeLatePause(t, c, id, 1)

	// Stable marked RUNNING passes write no success log: one resume, and no
	// cleanup of a live sandbox.
	if got := countLogs(f.env, `"msg":"billing_sandbox_resumed"`); got != 1 {
		t.Fatalf("billing_sandbox_resumed logged %d times, want 1", got)
	}
	if got := countLogs(f.env, `"msg":"billing_sandbox_unmarked"`); got != 0 {
		t.Fatalf("billing_sandbox_unmarked logged %d times for a live sandbox", got)
	}
}

func TestBillingPauseChannelLostBeforeConfirmation(t *testing.T) {
	t.Parallel()
	f := newLateFixture(t, func(o *app.Options) { o.Timing.CommandWait = 30 * time.Second })
	id := f.create(t)
	setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.env.App.Enforcer.Pass(ctx) }()
	f.waitPauses(t, 1)

	// A device can be recorded offline before the command wait reloads its sandbox.
	if _, err := f.env.DB.Pool.Exec(ctx, "UPDATE devices SET state = $2 WHERE device_id = $1",
		f.dev.ID, int16(ownsandv1.DeviceState_DEVICE_STATE_OFFLINE)); err != nil {
		t.Fatal(err)
	}
	f.agent.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if state := getSandbox(t, f.org.OwnerClient, f.org.ID, id).GetState(); state != ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE {
		t.Fatalf("sandbox state = %v, want UNREACHABLE", state)
	}
	if !pausedByBilling(t, f.env, id) {
		t.Fatal("billing did not keep its mark after channel loss")
	}
	for _, message := range []string{`"msg":"billing_sandbox_paused"`, `"msg":"billing_sandbox_pause_failed"`} {
		if got := countLogs(f.env, message); got != 0 {
			t.Errorf("%s logged %d times after channel loss, want 0", message, got)
		}
	}
}

func TestBillingPauseExplicitRejection(t *testing.T) {
	t.Parallel()
	f := newMarkerFixture(t)
	// The fixture links a billing account in setup. That change queues a
	// kick, which must stay pending while the test drives enforcement.
	if !f.env.App.Enforcer.HasPendingKickForTest() {
		t.Fatal("the setup link did not leave a billing enforcement kick pending")
	}
	id := f.create(t)
	f.agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetPauseSandbox() == nil {
			return a.DefaultAnswer(cmd)
		}
		return &ownsandv1.AgentCommandResult{
			CommandId: cmd.GetCommandId(),
			Error:     &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, Message: "pause rejected"},
		}
	})
	setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)
	enforceBilling(t, f.env)
	if !f.env.App.Enforcer.HasPendingKickForTest() {
		t.Error("the setup kick was consumed during manual enforcement")
	}
	if got := pauseCommands(f.agent, id); got != 1 {
		t.Errorf("pause commands after explicit rejection = %d, want 1", got)
	}
	if state := getSandbox(t, f.org.OwnerClient, f.org.ID, id).GetState(); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("sandbox state = %v, want RUNNING", state)
	}
	if got := countLogs(f.env, `"msg":"billing_sandbox_pause_failed"`); got != 1 {
		t.Errorf("billing_sandbox_pause_failed logged %d times after explicit rejection, want 1", got)
	}
	if got := countLogs(f.env, `"msg":"billing_sandbox_paused"`); got != 0 {
		t.Errorf("billing_sandbox_paused logged %d times after explicit rejection, want 0", got)
	}
}

func TestBillingBackgroundEnforcementOnStatusChange(t *testing.T) {
	t.Parallel()
	f := newMarkerFixtureWith(t, func(o *app.Options) {
		o.ManualBillingEnforcement = false
		// Wait for the status-change kick without a competing periodic pass.
		o.BillingEnforceInterval = time.Hour
	})
	id := f.create(t)

	f.fake.SetAccountStatus(billingAccountA, accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED, f.env.Clock.Now())
	pollBilling(t, f.env)
	waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if got := pauseCommands(f.agent, id); got != 1 || !pausedByBilling(t, f.env, id) {
		t.Fatalf("background enforcement sent %d pause commands, want one command and a billing mark", got)
	}
}

// TestLateBillingPauseUpdateAfterChannelReplacement completes the late pause
// through a sandbox update, not a command result, after the channel of the
// command was replaced and the record of the command expired.
func TestLateBillingPauseUpdateAfterChannelReplacement(t *testing.T) {
	t.Parallel()
	f := newLateFixture(t)
	c := f.org.OwnerClient
	id := f.create(t)
	f.suspendedPass(t, id)
	f.waitPauses(t, 1)

	// The channel closes; the record of the unanswered command is kept for
	// the grace period and then gone.
	f.agent.Close()
	select {
	case <-f.agent.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("the channel stayed open")
	}
	testenv.Eventually(t, "the close marked the pause command", func() bool { return countLogs(f.env, `"commands_marked_for_expiry":1`) == 1 })
	svc := f.env.App.Service
	f.env.Clock.Advance(api.DefaultCommandGrace + time.Second)
	testenv.Eventually(t, "the unanswered pause command expired", func() bool { return svc.PendingCommands() == 0 })

	// The replacement channel reports RUNNING: the old operation has not
	// completed yet.
	replacement := f.env.NewFakeAgent(f.dev)
	replacement.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED)
	replacement.Connect()
	replacement.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateAck().GetStateReport() != nil })
	f.agent = replacement
	waitState(t, c, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	f.recoverWhileRunning(t, id)

	// The old operation completes and the agent reports the newer PAUSED.
	replacement.SendUpdate(replacement.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED))
	f.resumeLatePause(t, c, id, 1)
}

type callerPauseTrace struct{}
type afterPauseRecordKey struct{}

func (callerPauseTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, query pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(query.SQL, "UPDATE sandboxes SET caller_pause_command_id = $3") {
		return ctx
	}
	if ctx.Value(afterPauseRecordKey{}) != nil {
		return context.WithValue(ctx, afterPauseRecordKey{}, false)
	}
	return ctx
}

func (callerPauseTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, query pgx.TraceQueryEndData) {
	if afterRecord, ok := ctx.Value(afterPauseRecordKey{}).(func()); ok && query.Err == nil && query.CommandTag.RowsAffected() == 1 {
		afterRecord()
	}
}

func newTracedLateFixture(t *testing.T) *lateFixture {
	t.Helper()
	return newLateFixture(t, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = callerPauseTrace{}
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
}

// invokeCallerPause supplies the authenticated request context directly so the
// test can cancel it at the database boundary and observe the handler error.
func (f *lateFixture) invokeCallerPause(ctx context.Context, sandboxID string) error {
	ctx = auth.WithPrincipal(ctx, auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_USER, ID: f.org.Owner})
	h := api.SandboxHandler{Service: f.env.App.Service}
	_, err := h.PauseSandbox(ctx, connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: f.org.ID, SandboxId: sandboxID}))
	return err
}

func TestCallerPauseEnqueueFailureKeepsBillingOwnership(t *testing.T) {
	t.Parallel()
	for _, closeChannel := range []bool{true, false} {
		name := "request canceled"
		if closeChannel {
			name = "channel closed"
		}
		t.Run(name, func(t *testing.T) {
			f := newTracedLateFixture(t)
			c := f.org.OwnerClient
			id := f.create(t)
			f.suspendedPass(t, id)
			f.waitPauses(t, 1)
			f.recoverWhileRunning(t, id)

			svc := f.env.App.Service
			conn := svc.Hub.Live(f.dev.ID)
			if conn == nil {
				t.Fatal("need a live channel for the caller pause")
			}
			beforePending := svc.PendingCommands()
			beforeSent := countLogs(f.env, `"msg":"agent_command_sent"`)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			faultReached := false
			ctx = context.WithValue(ctx, afterPauseRecordKey{}, func() {
				faultReached = true
				if closeChannel {
					conn.Close(errors.New("test: close before enqueue"))
				} else {
					cancel()
				}
			})
			// The handler is called directly here, so a canceled caller gets
			// its own cancellation error (the Connect transport maps it to
			// Canceled); a closed channel is unavailable.
			err := f.invokeCallerPause(ctx, id)
			gotWanted := errors.Is(err, context.Canceled)
			if closeChannel {
				gotWanted = connect.CodeOf(err) == connect.CodeUnavailable
			}
			if !gotWanted || !faultReached {
				t.Fatalf("PauseSandbox = %v, reached enqueue fault = %v", err, faultReached)
			}
			if !pausedByBilling(t, f.env, id) || pendingCallerPause(t, f.env, id) != "" {
				t.Fatal("failed enqueue changed billing ownership or left the caller attempt pending")
			}
			if got := countLogs(f.env, `"msg":"agent_command_sent"`); got != beforeSent {
				t.Fatalf("command enqueues = %d, want %d", got, beforeSent)
			}
			if got := svc.PendingCommands(); got != beforePending {
				t.Fatalf("pending commands = %d, want %d", got, beforePending)
			}

			if closeChannel {
				replacement := f.env.NewFakeAgent(f.dev)
				replacement.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 0)
				replacement.Connect()
				replacement.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateAck().GetStateReport() != nil })
				f.agent = replacement
			}
			f.agent.SendUpdate(f.agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0))
			f.resumeLatePause(t, c, id, 1)
		})
	}
}

func pendingCallerPause(t *testing.T, env *testenv.Env, sandboxID string) string {
	t.Helper()
	var id string
	if err := env.DB.Pool.QueryRow(t.Context(), `SELECT COALESCE(caller_pause_command_id::text, '')
		FROM sandboxes WHERE sandbox_id = $1`, sandboxID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCallerPauseSurvivesRequestCancellation(t *testing.T) {
	t.Parallel()
	f := newLateFixture(t, func(o *app.Options) { o.Timing.CommandWait = 30 * time.Second })
	id := f.create(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.invokeCallerPause(ctx, id) }()
	pauseID := f.waitPauses(t, 1)[0]
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("PauseSandbox = %v, want canceled while waiting for the agent", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the canceled caller did not return")
	}
	if got := pendingCallerPause(t, f.env, id); got != pauseID {
		t.Fatalf("pending attempt = %q, want %q", got, pauseID)
	}
	sendPauseResult(f.agent, pauseID, id)
	waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	enforceBilling(t, f.env)
	if got := resumeCommands(f.agent, id); got != 0 {
		t.Fatalf("billing resumed a caller-owned pause %d times", got)
	}
}

func TestCallerPauseRecordCommitFailurePreventsDispatch(t *testing.T) {
	t.Parallel()
	f := newLateFixture(t)
	id := f.create(t)
	f.suspendedPass(t, id)
	billingPauseID := f.waitPauses(t, 1)[0]
	f.recoverWhileRunning(t, id)

	// The UPDATE succeeds. PostgreSQL runs the trigger only at commit.
	for _, sql := range []string{
		`CREATE FUNCTION reject_pause_commit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				RAISE EXCEPTION 'test: the pause attempt commit failed';
			END $$`,
		`CREATE CONSTRAINT TRIGGER reject_pause_commit AFTER UPDATE ON sandboxes
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
			WHEN (OLD.caller_pause_command_id IS NULL AND NEW.caller_pause_command_id IS NOT NULL)
			EXECUTE FUNCTION reject_pause_commit()`,
	} {
		if _, err := f.env.DB.Pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	svc := f.env.App.Service
	beforePending := svc.PendingCommands()
	beforeSent := countLogs(f.env, `"msg":"agent_command_sent"`)
	if _, err := pauseRPC(f.org.OwnerClient, f.org.ID, id); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("PauseSandbox = %v, want internal", err)
	}
	if got := svc.PendingCommands(); got != beforePending {
		t.Fatalf("pending commands = %d, want %d", got, beforePending)
	}
	if got := countLogs(f.env, `"msg":"agent_command_sent"`); got != beforeSent {
		t.Fatalf("command enqueues = %d, want %d", got, beforeSent)
	}
	if !pausedByBilling(t, f.env, id) || pendingCallerPause(t, f.env, id) != "" {
		t.Fatal("failed commit changed billing ownership or left the caller attempt pending")
	}

	sendPauseResult(f.agent, billingPauseID, id)
	f.resumeLatePause(t, f.org.OwnerClient, id, 1)
}

func TestCallerPauseOutlivesWait(t *testing.T) {
	t.Parallel()
	f := newLateFixture(t)
	id := f.create(t)
	if _, err := pauseRPC(f.org.OwnerClient, f.org.ID, id); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("PauseSandbox = %v, want unavailable while the command is pending", err)
	}
	pauseID := f.waitPauses(t, 1)[0]
	setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)
	enforceBilling(t, f.env)
	if pausedByBilling(t, f.env, id) || pauseCommands(f.agent, id) != 1 {
		t.Fatal("billing claimed or dispatched a pause while the caller attempt was pending")
	}
	if got := pendingCallerPause(t, f.env, id); got != pauseID {
		t.Fatalf("pending attempt = %q, want %q", got, pauseID)
	}
	sendPauseResult(f.agent, pauseID, id)
	waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	enforceBilling(t, f.env)
	if got := resumeCommands(f.agent, id); got != 0 {
		t.Fatalf("automatic resume commands = %d, want 0", got)
	}
	if got := pendingCallerPause(t, f.env, id); got != "" {
		t.Fatalf("the settled caller attempt is still recorded: %s", got)
	}
}

func TestCallerPauseDefinitiveFailureReleasesBilling(t *testing.T) {
	t.Parallel()
	f := newLateFixture(t)
	id := f.create(t)
	if _, err := pauseRPC(f.org.OwnerClient, f.org.ID, id); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("PauseSandbox = %v, want unavailable", err)
	}
	pauseID := f.waitPauses(t, 1)[0]
	setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)
	enforceBilling(t, f.env)
	f.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
		CommandId: pauseID,
		Error:     &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
	}}})
	testenv.Eventually(t, "the rejection releases the caller attempt", func() bool { return pendingCallerPause(t, f.env, id) == "" })

	f.suspendedPass(t, id)
	billingPauseID := f.waitPauses(t, 2)[1]
	f.recoverWhileRunning(t, id)
	sendPauseResult(f.agent, billingPauseID, id)
	f.resumeLatePause(t, f.org.OwnerClient, id, 1)
}

// TestCallerPauseRejectionSettlementFailure covers the answer to a waiting
// caller when the agent rejects the pause. A recorded rejection reaches the
// caller unchanged and keeps the billing mark. A rejection whose settlement
// fails with a database error rolls back, so the attempt stays pending and
// the caller gets internal, as for any other result that the control plane
// could not record.
func TestCallerPauseRejectionSettlementFailure(t *testing.T) {
	t.Parallel()
	for _, injectFault := range []bool{false, true} {
		name := "settlement succeeds"
		if injectFault {
			name = "settlement fails"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newLateFixture(t, func(o *app.Options) { o.Timing.CommandWait = 30 * time.Second })
			id := f.create(t)
			// Billing owns the pause mark of the sandbox before the caller pauses it.
			if _, err := f.env.DB.Pool.Exec(t.Context(), `UPDATE sandboxes SET paused_by_billing = true WHERE sandbox_id = $1`, id); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := pauseRPC(f.org.OwnerClient, f.org.ID, id)
				done <- err
			}()
			pauseID := f.waitPauses(t, 1)[0]
			if injectFault {
				// The UPDATE that releases the attempt succeeds. PostgreSQL
				// runs the trigger at commit, so the transaction rolls back.
				for _, sql := range []string{
					`CREATE FUNCTION reject_pause_release() RETURNS trigger LANGUAGE plpgsql AS $$
						BEGIN
							RAISE EXCEPTION 'test: the pause settlement commit failed';
						END $$`,
					`CREATE CONSTRAINT TRIGGER reject_pause_release AFTER UPDATE ON sandboxes
						DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
						WHEN (OLD.caller_pause_command_id IS NOT NULL AND NEW.caller_pause_command_id IS NULL)
						EXECUTE FUNCTION reject_pause_release()`,
				} {
					if _, err := f.env.DB.Pool.Exec(t.Context(), sql); err != nil {
						t.Fatal(err)
					}
				}
			}
			f.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
				CommandId: pauseID,
				Error:     &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
			}}})
			var err error
			select {
			case err = <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("the waiting caller did not get an answer")
			}
			wantCode, wantPending := connect.CodeFailedPrecondition, ""
			if injectFault {
				wantCode, wantPending = connect.CodeInternal, pauseID
			}
			if got := connect.CodeOf(err); got != wantCode {
				t.Fatalf("PauseSandbox = %v, want code %v", err, wantCode)
			}
			if got := pendingCallerPause(t, f.env, id); got != wantPending {
				t.Fatalf("pending attempt = %q, want %q", got, wantPending)
			}
			if !pausedByBilling(t, f.env, id) {
				t.Fatal("the rejected pause changed the billing mark")
			}
		})
	}
}

func TestCallerPauseReconcilesAfterControlPlaneReplacement(t *testing.T) {
	t.Parallel()
	for _, useFence := range []bool{false, true} {
		name := "late result"
		if useFence {
			name = "lost result fenced"
		}
		t.Run(name, func(t *testing.T) {
			f := newLateFixture(t)
			id := f.create(t)
			f.suspendedPass(t, id)
			f.waitPauses(t, 1)
			f.recoverWhileRunning(t, id)
			if _, err := pauseRPC(f.org.OwnerClient, f.org.ID, id); connect.CodeOf(err) != connect.CodeUnavailable {
				t.Fatalf("PauseSandbox = %v, want unavailable", err)
			}
			pauseID := f.waitPauses(t, 2)[1]

			f.env.Restart()
			select {
			case <-f.agent.Closed():
			case <-time.After(10 * time.Second):
				t.Fatal("original agent channel stayed open after restart")
			}
			f.agent.ResumeFenceSupported = true // Legacy resume support alone cannot fence a pause.
			f.agent.PauseFenceSupported = useFence
			f.agent.Connect()
			enforceBilling(t, f.env)
			if got := pendingCallerPause(t, f.env, id); got != pauseID {
				t.Fatalf("the reconnect report released the pending pause: got %q, want %q", got, pauseID)
			}

			if useFence {
				fence := f.agent.WaitFor("caller pause fence", func(e *ownsandv1.AgentEnvelope) bool {
					return e.GetCommand().GetFenceResume().GetResumeCommandId() == pauseID
				}).GetCommand()
				entry := f.agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0)
				// The update arrives ahead of the fence reply. Billing still
				// has the old mark and must not resume the sandbox.
				f.agent.SendUpdate(entry)
				waitState(t, f.env.User(f.org.Owner), f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
				enforceBilling(t, f.env)
				if got := resumeCommands(f.agent, id); got != 0 {
					t.Fatalf("automatic resume before the fence reply = %d, want 0", got)
				}
				f.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
					CommandId: fence.GetCommandId(),
					Result: &ownsandv1.AgentCommandResult_FenceResume{FenceResume: &ownsandv1.FenceResumeResult{
						ResumeCommandId: pauseID, Sandbox: entry,
					}},
				}}})
			} else {
				// The send only enqueues the fence. The acknowledgement
				// orders after it, so the history below is complete.
				waitStreamDrained(t, f.agent, 573, "heartbeat after the legacy billing pass")
				for _, cmd := range f.agent.Commands() {
					if cmd.GetFenceResume().GetResumeCommandId() == pauseID {
						t.Fatal("the control plane sent a pause fence to a legacy agent")
					}
				}
				sendPauseResult(f.agent, pauseID, id)
			}

			c := f.env.User(f.org.Owner)
			waitState(t, c, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
			testenv.Eventually(t, "caller pause settles", func() bool { return pendingCallerPause(t, f.env, id) == "" })
			enforceBilling(t, f.env)
			if pausedByBilling(t, f.env, id) || resumeCommands(f.agent, id) != 0 {
				t.Fatal("billing owned or resumed the reconciled caller pause")
			}
		})
	}
}

// TestLateBillingPauseUpdateAfterControlPlaneReplacement recreates the
// service between the sent pause and the late update, so every in-memory
// command record is gone, and checks that the persisted mark alone makes the
// recovery resume the late PAUSED state.
func TestLateBillingPauseUpdateAfterControlPlaneReplacement(t *testing.T) {
	t.Parallel()
	f := newLateFixture(t)
	id := f.create(t)
	f.suspendedPass(t, id)
	f.waitPauses(t, 1)

	f.env.Restart()
	select {
	case <-f.agent.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("the channel stayed open after the control plane restarted")
	}
	f.agent.Connect()
	c := f.env.User(f.org.Owner)
	f.agent.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateAck().GetStateReport() != nil })
	if got := f.env.App.Service.PendingCommands(); got != 0 {
		t.Fatalf("the new service remembers %d commands", got)
	}
	f.expectRunningMarked(t, id)
	// The new instance's recovery pass finds the RUNNING sandbox marked.
	f.recoverWhileRunning(t, id)

	f.agent.SendUpdate(f.agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED))
	f.resumeLatePause(t, c, id, 1)
}

// TestTwoInFlightBillingPausesKeepOwnership lets two suspended passes send
// two pauses while the sandbox stays RUNNING, and finishes them on opposite
// sides of the recovery's resume. Both resulting pauses are resumed.
func TestTwoInFlightBillingPausesKeepOwnership(t *testing.T) {
	t.Parallel()
	f := newLateFixture(t)
	c := f.org.OwnerClient
	id := f.create(t)
	f.suspendedPass(t, id)
	// The second suspended pass dispatches again: the sandbox is still
	// RUNNING and the mark is already set.
	enforceBilling(t, f.env)
	f.expectRunningMarked(t, id)
	pauses := f.waitPauses(t, 2)
	if pauses[0] == pauses[1] {
		t.Fatalf("the two passes sent the same command %s", pauses[0])
	}
	f.recoverWhileRunning(t, id)

	// The first pause finishes; recovery resumes it, and the ownership stays.
	sendPauseResult(f.agent, pauses[0], id)
	f.resumeLatePause(t, c, id, 1)

	// The second pause finishes after the resume, with a newer revision. A
	// flag cleared by the first resume would strand the sandbox here.
	sendPauseResult(f.agent, pauses[1], id)
	f.resumeLatePause(t, c, id, 2)
}

// TestCallerPauseAfterRecoveryTakesOwnership checks that the retained mark
// of a recovered RUNNING sandbox is taken over by a caller's pause (the
// dispatching path), and that the sandbox then stays paused through later
// passes and a second suspension and recovery. A sandbox that a caller paused
// before the suspension never gets a mark.
func TestCallerPauseAfterRecoveryTakesOwnership(t *testing.T) {
	t.Parallel()
	f := newMarkerFixture(t)
	c := f.org.OwnerClient
	owned, callerFirst := f.create(t), f.create(t)
	if _, err := pauseRPC(c, f.org.ID, callerFirst); err != nil {
		t.Fatal(err)
	}
	f.suspendAll(t, owned)
	if pausedByBilling(t, f.env, callerFirst) {
		t.Fatal("the suspension marked a caller-paused sandbox")
	}
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	enforceBilling(t, f.env)
	waitState(t, c, f.org.ID, owned, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	expectMarkRetained(t, f, owned)

	pauses := pauseCommands(f.agent, owned)
	sb, err := pauseRPC(c, f.org.ID, owned)
	if err != nil || sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("PauseSandbox = %v, %v", sb.GetState(), err)
	}
	if pausedByBilling(t, f.env, owned) || pauseCommands(f.agent, owned) != pauses+1 {
		t.Fatalf("after the caller's pause: marked=%v pause commands=%d, want unmarked and %d", pausedByBilling(t, f.env, owned), pauseCommands(f.agent, owned), pauses+1)
	}
	resumes := resumeCommands(f.agent, owned)
	for range 2 {
		enforceBilling(t, f.env)
	}
	// A suspension and a second recovery leave both caller-paused sandboxes
	// alone: neither is RUNNING for the suspension, and neither is marked.
	setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)
	enforceBilling(t, f.env)
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	enforceBilling(t, f.env)
	for _, id := range []string{owned, callerFirst} {
		if pausedByBilling(t, f.env, id) {
			t.Fatalf("sandbox %s is marked", id)
		}
		if s := getSandbox(t, c, f.org.ID, id); s.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
			t.Fatalf("sandbox %s is %v, want PAUSED", id, s.GetState())
		}
	}
	if got := resumeCommands(f.agent, owned); got != resumes {
		t.Fatalf("resume commands for the caller-paused sandbox = %d, want %d", got, resumes)
	}
	if got := resumeCommands(f.agent, callerFirst); got != 0 {
		t.Fatalf("resume commands for the sandbox paused before the suspension = %d, want 0", got)
	}
}

// callerConfirmationBudget is the command wait of the caller pause in
// TestCallerPauseOfLateBillingPauseTakesOwnership. It is the normal fixture
// confirmation budget and far above the 300 ms wait that makes the first
// billing pause late, so the caller's result can arrive after the old
// deadline without the handler giving up.
const callerConfirmationBudget = 5 * time.Second

// TestCallerPauseOfLateBillingPauseTakesOwnership covers the caller pause
// that follows a late billing pause: the sandbox is marked and PAUSED, and
// the idempotent caller pause confirms the state and clears the mark, so the
// recovery leaves it paused.
//
// The short command wait of the fixture only makes the first billing pause
// late. The caller pause gets callerConfirmationBudget, and the fake agent
// holds its result past the old 300 ms wait, so the test does not depend on
// how fast the agent round trip is. Timing.CommandWait is a plain field that
// the handlers read, so the test changes it only while no request is in
// flight: the first pass has returned and the caller's request starts after
// the write, and the old value is restored after that request returned.
func TestCallerPauseOfLateBillingPauseTakesOwnership(t *testing.T) {
	t.Parallel()
	f := newLateFixture(t)
	c := f.org.OwnerClient
	id := f.create(t)
	f.suspendedPass(t, id)
	pauseID := f.waitPauses(t, 1)[0]
	sendPauseResult(f.agent, pauseID, id)
	waitState(t, c, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)

	// The hook of the fixture keeps withholding pause results, so the
	// caller's pause is captured and held like the billing pause was.
	pauses := pauseCommands(f.agent, id)
	shortWait := f.env.App.Service.Timing.CommandWait
	f.env.App.Service.Timing.CommandWait = callerConfirmationBudget
	type pauseOutcome struct {
		sb  *ownsandv1.Sandbox
		err error
	}
	started := time.Now()
	outcome := make(chan pauseOutcome, 1)
	go func() {
		sb, err := pauseRPC(c, f.org.ID, id)
		outcome <- pauseOutcome{sb, err}
	}()
	callerPauseID := f.waitPauses(t, 2)[1]
	// Release the result after the old 300 ms wait would have ended the
	// request. The wait is on the clock of the request, not a guess about
	// the speed of the round trip.
	if remaining := 2*shortWait - time.Since(started); remaining > 0 {
		time.Sleep(remaining)
	}
	select {
	case got := <-outcome:
		t.Fatalf("PauseSandbox returned before the agent's result was released: %v, %v", got.sb.GetState(), got.err)
	default:
	}
	sendPauseResult(f.agent, callerPauseID, id)
	var got pauseOutcome
	select {
	case got = <-outcome:
	case <-time.After(callerConfirmationBudget + 5*time.Second):
		t.Fatal("PauseSandbox did not return after the agent's result was released")
	}
	// The request has returned, so no handler reads the wait any more.
	f.env.App.Service.Timing.CommandWait = shortWait
	if elapsed := time.Since(started); elapsed <= shortWait {
		t.Fatalf("PauseSandbox returned after %v, want a result later than the old %v wait", elapsed, shortWait)
	}
	if got.err != nil || got.sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("PauseSandbox = %v, %v", got.sb.GetState(), got.err)
	}
	if pausedByBilling(t, f.env, id) || pauseCommands(f.agent, id) != pauses+1 {
		t.Fatalf("after the idempotent pause: marked=%v pause commands=%d, want unmarked and %d", pausedByBilling(t, f.env, id), pauseCommands(f.agent, id), pauses+1)
	}
	f.agent.SetOnCommand(nil)
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	enforceBilling(t, f.env)
	if got := resumeCommands(f.agent, id); got != 0 {
		t.Fatalf("resume commands = %d, want 0", got)
	}
}

// TestBillingOwnershipBoundaries checks, in one organization, how the
// recovery treats each kind of sandbox: a caller-paused sandbox stays
// unmarked and paused, a marked PAUSED sandbox with a pending delete keeps
// its mark and is not resumed, an ended sandbox loses its mark without a
// command (DELETED and FAILED, idempotently), and only a marked PAUSED
// sandbox without a pending delete resumes and keeps its mark. Nothing clears
// a mark while the organization stays suspended.
func TestBillingOwnershipBoundaries(t *testing.T) {
	t.Parallel()
	f := newMarkerFixture(t)
	c := f.org.OwnerClient
	callerPaused, resumable, deleting, deleted, failed := f.create(t), f.create(t), f.create(t), f.create(t), f.create(t)
	if _, err := pauseRPC(c, f.org.ID, callerPaused); err != nil {
		t.Fatal(err)
	}
	f.suspendAll(t, resumable, deleting, deleted, failed)
	if _, err := f.env.DB.Pool.Exec(context.Background(), "UPDATE sandboxes SET delete_pending = true WHERE sandbox_id = $1", deleting); err != nil {
		t.Fatal(err)
	}
	f.agent.SendUpdate(f.agent.SetSandbox(deleted, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER))
	f.agent.SendUpdate(f.agent.SetSandbox(failed, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE))
	waitState(t, c, f.org.ID, deleted, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	waitState(t, c, f.org.ID, failed, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)

	// While the organization is suspended, a pass changes no mark.
	enforceBilling(t, f.env)
	for _, id := range []string{resumable, deleting, deleted, failed} {
		if !pausedByBilling(t, f.env, id) {
			t.Fatalf("a suspended pass cleared the mark of %s", id)
		}
	}
	if pausedByBilling(t, f.env, callerPaused) {
		t.Fatal("the caller-paused sandbox was marked")
	}

	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	for pass := 0; pass < 3; pass++ {
		enforceBilling(t, f.env)
		if pass == 0 {
			waitState(t, c, f.org.ID, resumable, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		}
	}
	for id, want := range map[string]bool{callerPaused: false, resumable: true, deleting: true, deleted: false, failed: false} {
		if got := pausedByBilling(t, f.env, id); got != want {
			t.Fatalf("mark of %s = %v, want %v", id, got, want)
		}
	}
	for id, want := range map[string]int{callerPaused: 0, resumable: 1, deleting: 0, deleted: 0, failed: 0} {
		if got := resumeCommands(f.agent, id); got != want {
			t.Fatalf("resume commands for %s = %d, want %d", id, got, want)
		}
	}
	var state int16
	if err := f.env.DB.Pool.QueryRow(context.Background(), "SELECT agent_state FROM sandboxes WHERE sandbox_id = $1", deleting).Scan(&state); err != nil || ownsandv1.SandboxState(state) != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("the marked sandbox with a pending delete is %v, %v, want PAUSED", ownsandv1.SandboxState(state), err)
	}
	// Terminal cleanup is logged once per ended sandbox, the resume once.
	if got := countLogs(f.env, `"msg":"billing_sandbox_unmarked"`); got != 2 {
		t.Fatalf("billing_sandbox_unmarked logged %d times, want 2", got)
	}
	if got := countLogs(f.env, `"msg":"billing_sandbox_resumed"`); got != 1 {
		t.Fatalf("billing_sandbox_resumed logged %d times, want 1", got)
	}
}

// TestBillingOwnershipSurvivesOfflineAndResuspension keeps a recovered
// sandbox marked while its device is offline (no command, no write), and
// pauses it again, with the mark it already has, when the organization is
// suspended again.
func TestBillingOwnershipSurvivesOfflineAndResuspension(t *testing.T) {
	t.Parallel()
	f := newMarkerFixture(t)
	c := f.org.OwnerClient
	id := f.create(t)
	f.suspendAll(t, id)
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	enforceBilling(t, f.env)
	waitState(t, c, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	expectMarkRetained(t, f, id)

	f.agent.Close()
	testenv.Eventually(t, "the device is offline", func() bool {
		return getSandbox(t, c, f.org.ID, id).GetState() == ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE
	})
	commands := len(f.agent.Commands())
	for range 2 {
		enforceBilling(t, f.env)
	}
	if !pausedByBilling(t, f.env, id) || len(f.agent.Commands()) != commands {
		t.Fatalf("an offline marked sandbox changed: marked=%v commands %d -> %d", pausedByBilling(t, f.env, id), commands, len(f.agent.Commands()))
	}

	f.agent.Connect()
	waitState(t, c, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	pauses := pauseCommands(f.agent, id)
	setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)
	enforceBilling(t, f.env)
	waitState(t, c, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if !pausedByBilling(t, f.env, id) || pauseCommands(f.agent, id) != pauses+1 {
		t.Fatalf("after the second suspension: marked=%v pause commands=%d, want marked and %d", pausedByBilling(t, f.env, id), pauseCommands(f.agent, id), pauses+1)
	}
	// A caller's pause with an unavailable dispatch keeps the mark.
	f.agent.Close()
	testenv.Eventually(t, "the device is offline again", func() bool {
		return getSandbox(t, c, f.org.ID, id).GetState() == ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE
	})
	if _, err := pauseRPC(c, f.org.ID, id); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("PauseSandbox of an unreachable sandbox = %v, want unavailable", err)
	}
	if !pausedByBilling(t, f.env, id) {
		t.Fatal("an unavailable caller pause cleared the mark")
	}
}

// TestCallerPauseRejectionAfterSettlementFailureKeepsBillingOwnership covers a
// definitive rejection that the control plane received but could not record.
// The sandbox is still PAUSED by billing, so the agent can report that state
// later, in the rejection itself and in a fence answer. Neither may give the
// pause to the caller: billing keeps its mark and resumes the sandbox.
func TestCallerPauseRejectionAfterSettlementFailureKeepsBillingOwnership(t *testing.T) {
	t.Parallel()
	f := newLateFixture(t, func(o *app.Options) { o.Timing.CommandWait = 30 * time.Second })
	// The replacement channel advertises the fence support, and the agent
	// answers a fence with the current state of the sandbox.
	f.agent.PauseFenceSupported, f.agent.ResumeFenceSupported = true, true
	f.agent.Connect()
	id := f.create(t)
	var fences atomic.Int32
	f.agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if fence := cmd.GetFenceResume(); fence != nil {
			fences.Add(1)
			return &ownsandv1.AgentCommandResult{Result: &ownsandv1.AgentCommandResult_FenceResume{FenceResume: &ownsandv1.FenceResumeResult{
				ResumeCommandId: fence.GetResumeCommandId(), Sandbox: a.Sandbox(fence.GetSandboxId()),
			}}}
		}
		return f.hook(a, cmd)
	})
	// Billing paused the sandbox and owns that pause.
	f.agent.SendUpdate(f.agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0))
	waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if _, err := f.env.DB.Pool.Exec(t.Context(), `UPDATE sandboxes SET paused_by_billing = true WHERE sandbox_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)
	done := make(chan error, 1)
	go func() {
		_, err := pauseRPC(f.org.OwnerClient, f.org.ID, id)
		done <- err
	}()
	pauseID := f.waitPauses(t, 1)[0]
	// The UPDATE that releases the attempt succeeds, and the commit fails.
	for _, sql := range []string{
		`CREATE FUNCTION reject_pause_release() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				RAISE EXCEPTION 'test: the pause settlement commit failed';
			END $$`,
		`CREATE CONSTRAINT TRIGGER reject_pause_release AFTER UPDATE ON sandboxes
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
			WHEN (OLD.caller_pause_command_id IS NOT NULL AND NEW.caller_pause_command_id IS NULL)
			EXECUTE FUNCTION reject_pause_release()`,
	} {
		if _, err := f.env.DB.Pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	f.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
		CommandId: pauseID,
		Error:     &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
		Result: &ownsandv1.AgentCommandResult_Sandbox{Sandbox: &ownsandv1.SandboxCommandResult{
			Sandbox: f.agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0),
		}},
	}}})
	select {
	case err := <-done:
		if connect.CodeOf(err) != connect.CodeInternal {
			t.Fatalf("PauseSandbox = %v, want internal", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the waiting caller did not get an answer")
	}
	if got := pendingCallerPause(t, f.env, id); got != pauseID {
		t.Fatalf("pending attempt = %q, want %q", got, pauseID)
	}
	if _, err := f.env.DB.Pool.Exec(t.Context(), `DROP TRIGGER reject_pause_release ON sandboxes`); err != nil {
		t.Fatal(err)
	}

	// Recovery reconciles the attempt and then resumes the sandbox.
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	testenv.Eventually(t, "billing resumes the sandbox", func() bool {
		enforceBilling(t, f.env)
		if !pausedByBilling(t, f.env, id) {
			t.Fatal("the rejected caller pause took the billing ownership")
		}
		return getSandbox(t, f.org.OwnerClient, f.org.ID, id).GetState() == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
	})
	if got := pendingCallerPause(t, f.env, id); got != "" {
		t.Fatalf("billing left marker %s", got)
	}
	if got := resumeCommands(f.agent, id); got != 1 {
		t.Fatalf("resume commands = %d, want 1", got)
	}
	if got := fences.Load(); got != 0 {
		t.Fatalf("fence commands = %d, want 0 for a known rejection", got)
	}
	if got := countLogs(f.env, `"msg":"caller_pause_rejected_marker_retired"`); got != 1 {
		t.Fatalf("retirements logged = %d, want 1", got)
	}
}
