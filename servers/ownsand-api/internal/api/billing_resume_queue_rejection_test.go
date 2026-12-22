// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

// The tests in this file cover an automatic billing resume whose command the
// agent queue rejects before publication and whose exact-ID marker clean-up
// fails (docs/servers-ownsand-api-foundation.md#suspension-and-resume). The
// fake agent does not support resume fences, so only the API can retire the
// marker.

type resumeMarkerWriteKey struct{}

// afterResumeMarkerTrace runs a one-shot hook after the statement that
// records an automatic resume marker succeeds, which is before the command is
// queued.
type afterResumeMarkerTrace struct{ hook *atomic.Pointer[func()] }

func (afterResumeMarkerTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, query pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(query.SQL, resumeMarkerWritePrefix) {
		return context.WithValue(ctx, resumeMarkerWriteKey{}, true)
	}
	return ctx
}

func (tr afterResumeMarkerTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, query pgx.TraceQueryEndData) {
	if ctx.Value(resumeMarkerWriteKey{}) == nil || query.Err != nil || query.CommandTag.RowsAffected() != 1 {
		return
	}
	if fn := tr.hook.Swap(nil); fn != nil {
		(*fn)()
	}
}

// failResumeMarkerCleanups makes every write that clears a billing resume
// marker fail with a transient error until dropResumeCleanupFault runs.
func failResumeMarkerCleanups(t *testing.T, f *markerFixture) {
	t.Helper()
	for _, sql := range []string{
		`CREATE FUNCTION fail_resume_cleanup() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				RAISE EXCEPTION 'test: lock timeout' USING ERRCODE = '55P03';
			END $$`,
		`CREATE TRIGGER fail_resume_cleanup BEFORE UPDATE ON sandboxes
			FOR EACH ROW WHEN (OLD.billing_resume_command_id IS NOT NULL AND NEW.billing_resume_command_id IS NULL)
			EXECUTE FUNCTION fail_resume_cleanup()`,
	} {
		if _, err := f.env.DB.Pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
}

func dropResumeCleanupFault(t *testing.T, f *markerFixture) {
	t.Helper()
	if _, err := f.env.DB.Pool.Exec(t.Context(), `DROP TRIGGER fail_resume_cleanup ON sandboxes`); err != nil {
		t.Fatal(err)
	}
}

// rejectedResumeFixture suspends one sandbox, recovers the organization and
// runs a pass whose resume command the queue rejects after the marker commit,
// while the exact-ID clean-up of the marker fails. The marker stays. The
// clean-up fault is dropped on return, so database writes work again.
func rejectedResumeFixture(t *testing.T) (f *markerFixture, sandboxID, stale string) {
	t.Helper()
	var after atomic.Pointer[func()]
	f = newMarkerFixtureWith(t, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = afterResumeMarkerTrace{hook: &after}
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
	if f.agent.ResumeFenceSupported {
		t.Fatal("the fixture agent supports resume fences")
	}
	sandboxID = f.create(t)
	f.suspendAll(t, sandboxID)
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)

	conn := f.env.App.Service.Hub.Live(f.dev.ID)
	if conn == nil {
		t.Fatal("need a live channel for the resume")
	}
	failResumeMarkerCleanups(t, f)
	hook := func() { conn.Close(errors.New("test: close before enqueue")) }
	after.Store(&hook)
	resumes := resumeCommands(f.agent, sandboxID)
	if err := f.env.App.Enforcer.PassUnderLeaseForTest(t.Context()); err != nil {
		t.Fatal(err)
	}
	if after.Load() != nil {
		t.Fatal("the pass never wrote the resume marker")
	}

	stale = resumeMarkerID(t, f, sandboxID)
	if stale == "" || !uuidv7.Valid(stale) {
		t.Fatalf("the rejected attempt left marker %q, want its command ID", stale)
	}
	if got := countLogs(f.env, `"msg":"billing_resume_queue_rejection_cleanup_failed"`); got != 1 {
		t.Fatalf("clean-up failures logged = %d, want 1", got)
	}
	if got := resumeCommands(f.agent, sandboxID); got != resumes {
		t.Fatalf("the rejected attempt delivered a resume (%d -> %d)", resumes, got)
	}
	if !pausedByBilling(t, f.env, sandboxID) {
		t.Fatal("the failed attempt cleared the billing mark")
	}
	dropResumeCleanupFault(t, f)

	// The agent reconnects with the sandbox still PAUSED and no fence support.
	replacement := f.env.NewFakeAgent(f.dev)
	replacement.SetSandbox(sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0)
	replacement.Connect()
	replacement.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateAck().GetStateReport() != nil })
	f.agent = replacement
	// The agent reports a newer revision than the reconnect baseline, so the
	// result of the resume that follows is newer than the stored state.
	f.agent.SendUpdate(f.agent.SetSandbox(sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0))
	if f.agent.ResumeFenceSupported {
		t.Fatal("the replacement agent supports resume fences")
	}
	return f, sandboxID, stale
}

// TestBillingResumeRetiresMarkerAfterQueueRejectionCleanupFailure rejects the
// queued resume after the marker commit and fails the immediate clean-up. The
// next pass on the same instance retires exactly that marker without fence
// support, keeps the billing mark, and sends one fresh resume.
func TestBillingResumeRetiresMarkerAfterQueueRejectionCleanupFailure(t *testing.T) {
	t.Parallel()
	f, id, stale := rejectedResumeFixture(t)

	if err := f.env.App.Enforcer.PassUnderLeaseForTest(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if n := resumeCommands(f.agent, id); n != 1 {
		t.Fatalf("resumes after the retiring pass = %d, want 1", n)
	}
	for _, cmd := range f.agent.Commands() {
		if cmd.GetResumeSandbox().GetSandboxId() == id && cmd.GetCommandId() == stale {
			t.Fatal("the rejected attempt's command ID reached the agent")
		}
		if cmd.GetFenceResume() != nil {
			t.Fatal("the API sent a fence to the agent without fence support")
		}
	}
	if got := resumeMarkerID(t, f, id); got != "" {
		t.Fatalf("the resume result left marker %s", got)
	}
	if !pausedByBilling(t, f.env, id) {
		t.Fatal("the retirement cleared the billing mark")
	}
	if got := countLogs(f.env, `"msg":"billing_resume_undispatched_marker_retired"`); got != 1 {
		t.Fatalf("retirement was logged %d times, want 1", got)
	}
	// A further pass has nothing to retire or resume.
	enforceBilling(t, f.env)
	if n := resumeCommands(f.agent, id); n != 1 {
		t.Fatalf("resumes after another pass = %d, want 1", n)
	}
}

// TestBillingResumeKeepsLaterMarkerAfterQueueRejectionCleanupFailure replaces
// the rejected marker with the ID of a later command before the next pass.
// The pass must keep that ID, because the command may have reached a device,
// and must send nothing.
func TestBillingResumeKeepsLaterMarkerAfterQueueRejectionCleanupFailure(t *testing.T) {
	t.Parallel()
	f, id, stale := rejectedResumeFixture(t)
	later, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	tag, err := f.env.DB.Pool.Exec(t.Context(), "UPDATE sandboxes SET billing_resume_command_id = $2 WHERE sandbox_id = $1 AND billing_resume_command_id = $3", id, later, stale)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("replace the marker: %v (rows %d)", err, tag.RowsAffected())
	}
	for range 2 {
		if err := f.env.App.Enforcer.PassUnderLeaseForTest(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if got := resumeMarkerID(t, f, id); got != later {
		t.Fatalf("marker = %q, want the later command %s", got, later)
	}
	if n := resumeCommands(f.agent, id); n != 0 || !pausedByBilling(t, f.env, id) {
		t.Fatalf("a later command was disturbed: resumes=%d", n)
	}
}
