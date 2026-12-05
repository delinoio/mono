// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

// The tests in this file cover an automatic billing resume whose marker write
// commits but loses its acknowledgement (docs/servers-ownsand-api-foundation.md#suspension-and-resume).
// The fake agent does not support resume fences, so only the API can retire
// the marker. A SQL proxy holds the COMMIT reply of the marker transaction
// and then drops the connection.

const resumeMarkerWritePrefix = "UPDATE sandboxes s SET billing_resume_command_id"

func resumeMarkerID(t *testing.T, f *markerFixture, sandboxID string) string {
	t.Helper()
	var id string
	if err := f.env.DB.Pool.QueryRow(t.Context(), "SELECT COALESCE(billing_resume_command_id::text, '') FROM sandboxes WHERE sandbox_id = $1", sandboxID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// lostMarkerAckFixture suspends one sandbox, recovers the organization, and
// returns the sandbox after a pass whose marker COMMIT reply was lost.
func lostMarkerAckFixture(t *testing.T) (f *markerFixture, sandboxID, stale string) {
	t.Helper()
	var armed atomic.Bool
	fault := newTransactionCommitFault(t, false, false, func(query string) bool {
		return armed.Load() && strings.HasPrefix(query, resumeMarkerWritePrefix)
	})
	f = newMarkerFixtureWith(t, func(o *app.Options) {
		fault.install(t, o)
	})
	if f.agent.ResumeFenceSupported {
		t.Fatal("the fixture agent supports resume fences")
	}
	sandboxID = f.create(t)
	f.suspendAll(t, sandboxID)
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)

	armed.Store(true)
	passDone := make(chan error, 1)
	go func() { passDone <- f.env.App.Enforcer.PassUnderLeaseForTest(t.Context()) }()
	select {
	case <-fault.intercepted:
	case err := <-passDone:
		t.Fatalf("the pass returned before the marker commit: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("the marker write did not reach the commit fault proxy")
	}
	fault.wantOutcome(t, "COMMIT")
	fault.release()
	waitPass(t, passDone)

	stale = resumeMarkerID(t, f, sandboxID)
	if stale == "" || !uuidv7.Valid(stale) {
		t.Fatalf("the committed marker is %q, want a command ID", stale)
	}
	if n := resumeCommands(f.agent, sandboxID); n != 0 {
		t.Fatalf("the attempt that lost the marker acknowledgement sent %d resumes", n)
	}
	if !pausedByBilling(t, f.env, sandboxID) {
		t.Fatal("the failed attempt cleared the billing mark")
	}
	return f, sandboxID, stale
}

// TestBillingResumeRetiresMarkerAfterLostAcknowledgement drives the lost
// acknowledgement through the database transport. The attempt that saw the
// error sends nothing, the next pass retires exactly its marker without
// fence support, and the same pass sends one new resume.
func TestBillingResumeRetiresMarkerAfterLostAcknowledgement(t *testing.T) {
	t.Parallel()
	f, id, stale := lostMarkerAckFixture(t)

	// The marker blocks a caller pause until the next pass retires it.
	if _, err := pauseRPC(f.org.OwnerClient, f.org.ID, id); connect.CodeOf(err) != connect.CodeUnavailable || !strings.Contains(err.Error(), "automatic billing resume") {
		t.Fatalf("PauseSandbox with the stale marker = %v, want unresolved billing resume", err)
	}

	if err := f.env.App.Enforcer.PassUnderLeaseForTest(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if n := resumeCommands(f.agent, id); n != 1 {
		t.Fatalf("resumes after the retiring pass = %d, want 1", n)
	}
	for _, cmd := range f.agent.Commands() {
		if cmd.GetResumeSandbox().GetSandboxId() == id && cmd.GetCommandId() == stale {
			t.Fatal("the retired attempt's command ID reached the agent")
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

// TestBillingResumeKeepsLaterMarkerAfterLostAcknowledgement replaces the
// stale marker with the ID of a later command before the next pass. The pass
// must keep that ID, because the command may have reached a device, and must
// send nothing.
func TestBillingResumeKeepsLaterMarkerAfterLostAcknowledgement(t *testing.T) {
	t.Parallel()
	f, id, stale := lostMarkerAckFixture(t)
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

// TestBillingResumeDeliveredCommandWithLostResultStaysPending is the control:
// a resume that reached the agent and lost its result keeps its marker. No
// pass retires it or sends another resume to an agent without fence support.
func TestBillingResumeDeliveredCommandWithLostResultStaysPending(t *testing.T) {
	t.Parallel()
	f := newMarkerFixtureWith(t, func(o *app.Options) {
		// The pass stops waiting for the withheld result quickly.
		o.Timing.CommandWait = 300 * time.Millisecond
	})
	adopted, control, hold, passDone := startResumeInFlight(t, f)
	waitPass(t, passDone)
	waitState(t, f.org.OwnerClient, f.org.ID, control, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	pending := resumeMarkerID(t, f, adopted)
	if pending != hold.command().GetCommandId() {
		t.Fatalf("marker = %q, want the delivered command %s", pending, hold.command().GetCommandId())
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for range 2 {
		if err := f.env.App.Enforcer.PassUnderLeaseForTest(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := resumeMarkerID(t, f, adopted); got != pending {
		t.Fatalf("a pass changed the delivered command's marker to %q", got)
	}
	if n := resumeCommands(f.agent, adopted); n != 1 {
		t.Fatalf("resumes for the delivered command = %d, want 1", n)
	}
	if got := countLogs(f.env, `"msg":"billing_resume_undispatched_marker_retired"`); got != 0 {
		t.Fatalf("a delivered command was retired as undispatched (%d)", got)
	}
	// The result settles the command through the existing path.
	hold.Release()
	waitResumeMarkerCleared(t, f, adopted)
}

func waitResumeMarkerCleared(t *testing.T, f *markerFixture, sandboxID string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for resumeMarkerID(t, f, sandboxID) != "" {
		if time.Now().After(deadline) {
			t.Fatal("the delivered result did not clear the marker")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
