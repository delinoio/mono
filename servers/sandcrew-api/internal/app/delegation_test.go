// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/auth"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
)

func (e *env) delegate(client, scope string) api4 {
	return e.with(e.token(client, func(claims map[string]any) {
		claims["client_id"] = client
		claims["scope"] = scope
	}))
}

func actingFor[T any](user string, msg *T) *connect.Request[T] {
	r := connect.NewRequest(msg)
	r.Header().Set("Delino-Acting-User", user)
	return r
}

func TestDelegatedAuthentication(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	workflow := e.delegate("workflow", auth.DelegatedScope)
	msg := &pb.GetSessionRequest{OrganizationId: e.org, SessionId: dbtest.ID(t)}
	fails(t, connect.CodeUnauthenticated, workflow.GetSession, msg)
	for _, scope := range []string{auth.RequiredScope, auth.DelegatedScope + "-other", auth.DelegatedScope + " " + auth.ReadOnlyScope} {
		if _, err := e.delegate("machine", scope).GetSession(ctx, actingFor(alice, msg)); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Errorf("scope %q: %v", scope, err)
		}
	}
	for _, user := range []string{"", bob} {
		if _, err := e.as(alice).GetSession(ctx, actingFor(user, msg)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("direct user with acting user %q: %v", user, err)
		}
	}
	if _, err := workflow.orgs.GetOrganizationSettings(ctx, actingFor(alice, &pb.GetOrganizationSettingsRequest{OrganizationId: e.org})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal(err)
	}
	if calls := e.fake.Calls(); len(calls) != 0 {
		t.Fatal(calls)
	}
	if _, err := workflow.GetSession(ctx, actingFor(dave, msg)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal(err)
	}
	if calls := e.fake.Calls(); len(calls) != 1 || calls[0].User != dave || calls[0].RPC != "CheckProductAccess" {
		t.Fatal(calls)
	}
}

func TestDelegatedSessionOwnership(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	ctx := t.Context()
	workflow := e.delegate("workflow", auth.DelegatedScope)
	other := e.delegate("other", auth.DelegatedScope)
	create := e.creation("work")
	first, err := workflow.CreateSession(ctx, actingFor(carol, create))
	if err != nil {
		t.Fatal(err)
	}
	session := first.Msg.Session
	if session.OwnerUserId != carol {
		t.Fatal("wrong owner", session.OwnerUserId)
	}
	if _, err := other.CreateSession(ctx, actingFor(carol, create)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal(err)
	}
	fails(t, connect.CodeInvalidArgument, e.as(carol).CreateSession, create)
	e.restart()
	workflow = e.delegate("workflow", auth.DelegatedScope)
	other = e.delegate("other", auth.DelegatedScope)
	again, err := workflow.CreateSession(ctx, actingFor(carol, create))
	if err != nil || again.Msg.Session.SessionId != session.SessionId {
		t.Fatalf("retry: %v", err)
	}
	get := &pb.GetSessionRequest{OrganizationId: e.org, SessionId: session.SessionId}
	if _, err := other.GetSession(ctx, actingFor(carol, get)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal("another service", err)
	}
	if _, err := workflow.GetSession(ctx, actingFor(alice, get)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal("another acting user", err)
	}
	if _, err := workflow.GetSession(ctx, actingFor(carol, get)); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.ListSessionEvents(ctx, actingFor(carol, &pb.ListSessionEventsRequest{OrganizationId: e.org, SessionId: session.SessionId})); err != nil {
		t.Fatal(err)
	}
	e.get(carol, session.SessionId)
	direct := e.create(carol, "personal")
	get.SessionId = direct.SessionId
	if _, err := workflow.GetSession(ctx, actingFor(carol, get)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal("direct session", err)
	}
	req := e.creation("work")
	req.SessionSecretIds = []string{dbtest.ID(t)}
	if _, err := workflow.CreateSession(ctx, actingFor(carol, req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal(err)
	}
	for _, r := range e.logs.records("rpc") {
		if r["actor_user_id"] == carol && r["actor_client_id"] == "workflow" && r["code"] == "ok" {
			return
		}
	}
	t.Fatal("missing delegated actor log")
}

func TestReadOnlyDelegation(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	ctx := t.Context()
	lino := e.delegate("lino", auth.ReadOnlyScope)
	req := e.creation("look up events")
	if _, err := lino.CreateSession(ctx, actingFor(carol, req)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("missing read-only mode", err)
	}
	req.PermissionMode = pb.PermissionMode_PERMISSION_MODE_READ_ONLY
	created, err := lino.CreateSession(ctx, actingFor(carol, req))
	if err != nil {
		t.Fatal(err)
	}
	session := created.Msg.Session
	if session.PermissionMode != pb.PermissionMode_PERMISSION_MODE_READ_ONLY {
		t.Fatal(session.PermissionMode)
	}
	if _, err := lino.SendMessage(ctx, actingFor(carol, &pb.SendMessageRequest{OrganizationId: e.org, SessionId: session.SessionId})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("additional input", err)
	}
	del := &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: session.SessionId}
	if _, err := e.delegate("another", auth.ReadOnlyScope).DeleteSession(ctx, actingFor(carol, del)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal("another service", err)
	}
	if _, err := lino.DeleteSession(ctx, actingFor(carol, del)); err != nil {
		t.Fatal(err)
	}
}

func TestDelegatedCreationRecovery(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	ctx := t.Context()
	e.fake.After("CreateDevSession", lost)
	req := e.creation("monitor launch")
	req.PermissionMode = pb.PermissionMode_PERMISSION_MODE_READ_ONLY
	if _, err := e.delegate("lino", auth.ReadOnlyScope).CreateSession(ctx, actingFor(carol, req)); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatal(err)
	}
	e.stop()
	e.settle()
	e.start()
	if _, err := e.delegate("other", auth.ReadOnlyScope).CreateSession(ctx, actingFor(carol, req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal("another client adopted a pending session", err)
	}
	if e.count("session_creation_intents") != 1 {
		t.Fatal("intent lost")
	}
	lino := e.delegate("lino", auth.ReadOnlyScope)
	result, err := lino.CreateSession(ctx, actingFor(carol, req))
	if err != nil || len(e.fake.Calls("CreateDevSession")) != 1 {
		t.Fatalf("recovery: %v", err)
	}
	get := &pb.GetSessionRequest{OrganizationId: e.org, SessionId: result.Msg.Session.SessionId}
	if _, err := lino.GetSession(ctx, actingFor(carol, get)); err != nil {
		t.Fatal(err)
	}
}

func TestDelegatedCancellationByRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	ctx := t.Context()
	lino := e.delegate("lino", auth.ReadOnlyScope)
	req := e.creation("temporary task")
	req.PermissionMode = pb.PermissionMode_PERMISSION_MODE_READ_ONLY
	del := &pb.DeleteSessionRequest{OrganizationId: e.org, ClientRequestId: req.ClientRequestId}
	created, err := lino.CreateSession(ctx, actingFor(carol, req))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.delegate("other", auth.ReadOnlyScope).DeleteSession(ctx, actingFor(carol, del)); err != nil {
		t.Fatal(err)
	}
	get := &pb.GetSessionRequest{OrganizationId: e.org, SessionId: created.Msg.Session.SessionId}
	if _, err := lino.GetSession(ctx, actingFor(carol, get)); err != nil {
		t.Fatal("other client canceled session", err)
	}
	for range 2 {
		if _, err := lino.DeleteSession(ctx, actingFor(carol, del)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := lino.GetSession(ctx, actingFor(carol, get)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal("session not removed", err)
	}
	if _, err := lino.CreateSession(ctx, actingFor(carol, req)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal("late request recreated work", err)
	}
	if len(e.fake.Calls("CreateDevSession")) != 1 {
		t.Fatal("duplicate allocation")
	}
}

func TestCancelPendingDelegatedCreation(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	ctx := t.Context()
	lino := e.delegate("lino", auth.ReadOnlyScope)
	e.fake.After("CreateDevSession", lost)
	req := e.creation("pending")
	req.PermissionMode = pb.PermissionMode_PERMISSION_MODE_READ_ONLY
	if _, err := lino.CreateSession(ctx, actingFor(carol, req)); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatal(err)
	}
	del := &pb.DeleteSessionRequest{OrganizationId: e.org, ClientRequestId: req.ClientRequestId}
	if _, err := lino.DeleteSession(ctx, actingFor(carol, del)); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatal("cleanup completed too early", err)
	}
	e.stop()
	e.settle()
	recovering(e)
	e.start()
	e.eventually("canceled creation cleanup", func() bool { return e.count("session_creation_intents") == 0 })
	lino = e.delegate("lino", auth.ReadOnlyScope)
	if _, err := lino.DeleteSession(ctx, actingFor(carol, del)); err != nil {
		t.Fatal(err)
	}
	if e.count("sessions") != 0 || len(e.fake.Calls("CreateDevSession")) != 1 {
		t.Fatal("failed recovery")
	}
}

func TestReconcileDelegatedCancellations(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	ctx := t.Context()
	otherOrg := dbtest.ID(t)
	e.fake.SetMember(otherOrg, carol, sandrunv1.Role_ROLE_MEMBER)
	e.fake.SetMember(otherOrg, bob, sandrunv1.Role_ROLE_MEMBER)
	e.fake.SetMember(otherOrg, alice, sandrunv1.Role_ROLE_MEMBER)

	lino := e.delegate("lino", auth.ReadOnlyScope)
	late := e.creation("canceled task")
	late.PermissionMode = pb.PermissionMode_PERMISSION_MODE_READ_ONLY
	cancelCreation := func(org, user string) {
		t.Helper()
		if _, err := lino.DeleteSession(ctx, actingFor(user, &pb.DeleteSessionRequest{
			OrganizationId: org, ClientRequestId: late.ClientRequestId,
		})); err != nil {
			t.Fatal(err)
		}
	}
	cancelCreation(e.org, carol)
	cancelCreation(otherOrg, carol)
	cancelCreation(otherOrg, bob)
	oldMember := scalar[string](e, `SELECT membership_id::text FROM directory_members WHERE organization_id=$1 AND user_id=$2`, otherOrg, carol)
	// Older cancellations can exist without a directory binding.
	e.exec(`INSERT INTO delegated_cancellations(organization_id,owner_user_id,delegate_client_id,client_request_id)
 VALUES ($1,$2,'lino',$4), ($1,$3,'lino',$4)`, otherOrg, dave, alice, late.ClientRequestId)

	instance, err := New(ctx, e.config, e.db, e.options)
	if err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		if err := instance.runner.Reconciler.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	checkRows := func(org, user string, want int) {
		t.Helper()
		if got := scalar[int](e, `SELECT count(*) FROM delegated_cancellations WHERE organization_id=$1 AND owner_user_id=$2`, org, user); got != want {
			t.Errorf("cancellation rows for (%s, %s) = %d, want %d", org, user, got, want)
		}
	}

	e.fake.SetMember(otherOrg, carol, sandrunv1.Role_ROLE_UNSPECIFIED)
	e.fake.Before("GetMembershipState", func(_ context.Context, c sandrunfake.Call) error {
		if c.Org == otherOrg {
			return connect.NewError(connect.CodeUnavailable, errors.New("down"))
		}
		return nil
	})
	run()
	checkRows(otherOrg, carol, 1)
	checkRows(otherOrg, dave, 1)
	e.fake.Before("GetMembershipState", nil)

	run()
	checkRows(otherOrg, carol, 0)
	checkRows(otherOrg, dave, 0)
	checkRows(otherOrg, bob, 1)
	checkRows(otherOrg, alice, 1)
	checkRows(e.org, carol, 1)
	for _, user := range []string{carol, dave} {
		logged := false
		for _, record := range e.logs.records("membership_reconciled") {
			if record["organization_id"] == otherOrg && record["user_id"] == user && record["delegated_cancellations"] == float64(1) {
				logged = true
			}
		}
		if !logged {
			t.Errorf("missing cancellation deletion count for %s", user)
		}
	}
	if _, err := lino.CreateSession(ctx, actingFor(carol, late)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal("late request should stay canceled", err)
	}
	if len(e.fake.Calls("CreateDevSession")) != 0 || e.count("session_creation_intents") != 0 || e.count("sessions") != 0 {
		t.Fatal("late request created work")
	}

	// A cancel that passed the earlier RPC check can reach the service after
	// reconciliation. Its former membership can no longer write a row.
	if _, err := instance.runner.Sessions.CancelCreation(ctx, otherOrg, carol, oldMember, "lino", late.ClientRequestId); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal("former membership could cancel a creation", err)
	}
	checkRows(otherOrg, carol, 0)
}

func TestDelegatedPauseAndDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	ctx := t.Context()
	e.fake.Auto(true, false, false)
	c := e.manual()
	workflow := e.delegate("workflow", auth.DelegatedScope)
	created, err := workflow.CreateSession(ctx, actingFor(alice, e.creation("work")))
	if err != nil {
		t.Fatal(err)
	}
	s := created.Msg.Session
	m := e.next(c)
	boot(m.g, m.x)
	m.emit(accepted(m.g.TakeInput(ctx).InputId), activity(working), turnEnded(), activity(idle))
	e.reach(s.SessionId, waiting)
	pause := &pb.PauseSessionRequest{OrganizationId: e.org, SessionId: s.SessionId}
	del := &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: s.SessionId}
	for _, tc := range []struct {
		client   api4
		user, id string
	}{
		{e.delegate("other", auth.DelegatedScope), alice, s.SessionId},
		{workflow, carol, s.SessionId},
		{workflow, alice, e.create(alice, "personal").SessionId},
	} {
		if _, err := tc.client.PauseSession(ctx, actingFor(tc.user, &pb.PauseSessionRequest{OrganizationId: e.org, SessionId: tc.id})); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatal("foreign pause", err)
		}
		if _, err := tc.client.DeleteSession(ctx, actingFor(tc.user, &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: tc.id})); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatal("foreign delete", err)
		}
	}
	if _, err := workflow.PauseSession(ctx, actingFor(alice, pause)); err != nil {
		t.Fatal(err)
	}
	e.eventually("pause", func() bool { return m.g.State() == devPausing })
	if _, err := workflow.SendMessage(ctx, actingFor(alice, e.message(s, "queued"))); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.PauseSession(ctx, actingFor(alice, pause)); err != nil {
		t.Fatal(err)
	}
	if len(e.fake.Calls("ResumeDevSession")) != 0 {
		t.Fatal("early resume")
	}
	m.g.SetState(devPaused)
	e.eventually("resume", func() bool { return len(e.fake.Calls("ResumeDevSession")) == 1 })
	m.g.SetState(devRunning)
	if got := m.g.TakeInput(ctx).GetPrompt().GetText(); got != "queued" {
		t.Fatal(got)
	}
	if _, err := workflow.DeleteSession(ctx, actingFor(alice, del)); err != nil {
		t.Fatal(err)
	}
	fails(t, connect.CodeNotFound, e.as(alice).GetSession, &pb.GetSessionRequest{OrganizationId: e.org, SessionId: s.SessionId})
}

func (e *env) delegatedIdle(client string) (*pb.Session, manual) {
	e.t.Helper()
	c := e.manual()
	workflow := e.delegate(client, auth.DelegatedScope)
	created, err := workflow.CreateSession(e.t.Context(), actingFor(alice, e.creation("work")))
	if err != nil {
		e.t.Fatal(err)
	}
	s := created.Msg.Session
	m := e.next(c)
	boot(m.g, m.x)
	m.emit(accepted(m.g.TakeInput(e.t.Context()).InputId), activity(working), turnEnded(), activity(idle))
	e.reach(s.SessionId, waiting)
	e.eventually("the flush", func() bool { return e.tail(s.SessionId) == 0 })
	return s, m
}

func TestDelegatedAgentExitCleansUpWithOrigin(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.delegatedIdle("workflow")
	m.emit(&pb.BridgeEvent{Event: &pb.BridgeEvent_AgentExited{AgentExited: &pb.AgentExited{}}})
	m.g.Exit(m.x, 0)
	if got := e.reason(s.SessionId); got != pb.SessionEndReason_SESSION_END_REASON_AGENT_EXITED {
		t.Fatal(got)
	}
	e.eventually("the cleanup", func() bool {
		return !scalar[bool](e, "SELECT dev_cleanup FROM sessions") && e.tail(s.SessionId) == 0
	})
	if got := m.g.State(); got != devEnded {
		t.Fatal(got)
	}
	if calls := e.fake.Calls("DeleteDevSession"); len(calls) != 1 || calls[0].Origin != "workflow" {
		t.Fatal(calls)
	}
}

func TestDelegatedPausedRetentionCleansUpWithOrigin(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.delegatedIdle("workflow")
	e.pause(s.SessionId)
	e.exec("UPDATE sessions SET paused_at=paused_at-interval '40 days',scheduled_deletion_at=scheduled_deletion_at-interval '40 days'")
	if got := e.reason(s.SessionId); got != pb.SessionEndReason_SESSION_END_REASON_PAUSED_RETENTION_EXPIRED {
		t.Fatal(got)
	}
	e.eventually("the deletion", func() bool {
		return m.g.State() == devEnded && !scalar[bool](e, "SELECT dev_cleanup FROM sessions")
	})
	if calls := e.fake.Calls("DeleteDevSession"); len(calls) != 1 || calls[0].Origin != "workflow" {
		t.Fatal(calls)
	}
}

func TestDelegatedOwnerResumeUsesStoredOrigin(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.delegatedIdle("workflow")
	e.pause(s.SessionId)
	got := call(t, e.as(alice).ResumeSession, e.resume(s)).Session
	if got.State == ended {
		t.Fatal(got)
	}
	e.eventually("the resume", func() bool { return m.g.State() == devRunning })
	e.quiet("an ended session", func() bool { return e.state(s.SessionId) == ended || m.g.State() == devEnded })
	if calls := e.fake.Calls("ResumeDevSession"); len(calls) != 1 || calls[0].Origin != "workflow" {
		t.Fatal(calls)
	}
}

func TestDelegatedSessionSecrets(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	ctx := t.Context()
	workflow := e.delegate("workflow", auth.DelegatedScope)
	lino := e.delegate("lino", auth.ReadOnlyScope)
	req := e.creation("with secrets")
	req.SessionSecretIds = e.execBytes(alice, 100000, (256<<10)+1)
	req.PermissionMode = pb.PermissionMode_PERMISSION_MODE_READ_ONLY
	if _, err := lino.CreateSession(ctx, actingFor(alice, req)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal(err)
	}
	if _, err := workflow.CreateSession(ctx, actingFor(alice, req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal(err)
	}
	req.PermissionMode = pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	if _, err := workflow.CreateSession(ctx, actingFor(alice, req)); connect.CodeOf(err) != connect.CodeInvalidArgument || e.metric("bridge_exec_too_large", "CREATE") != 1 {
		t.Fatal("oversized exec", err)
	}
	req.SessionSecretIds = req.SessionSecretIds[:1]
	if _, err := workflow.CreateSession(ctx, actingFor(carol, req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal("foreign secret", err)
	}
	if len(e.fake.Calls("CreateDevSession")) != 0 {
		t.Fatal("unexpected creation")
	}
	c := e.manual()
	if _, err := workflow.CreateSession(ctx, actingFor(alice, req)); err != nil {
		t.Fatal(err)
	}
	if e.next(c).x.Env["CANARY_NAME_0"] == "" {
		t.Fatal("missing selected secret")
	}
}
