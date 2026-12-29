// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"context"
	"errors"
	"sync/atomic"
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
	if calls := e.fake.Calls(); len(calls) != 1 || calls[0].User != dave || calls[0].RPC != "GetOrganization" {
		t.Fatal(calls)
	}
}

func TestDelegatedSessionOwnership(t *testing.T) {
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
	if _, err := workflow.CreateSession(ctx, actingFor(carol, req)); connect.CodeOf(err) != connect.CodePermissionDenied {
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

func TestReconcileDelegatedCancellations(t *testing.T) {
	e := newEnv(t).setup()
	ctx := t.Context()
	lino := e.delegate("lino", auth.ReadOnlyScope)
	otherOrg := dbtest.ID(t)
	e.fake.SetMember(otherOrg, carol, sandrunv1.Role_ROLE_MEMBER)
	req := e.creation("temporary task")
	req.PermissionMode = pb.PermissionMode_PERMISSION_MODE_READ_ONLY
	cancel := func(org, user, requestID string) {
		t.Helper()
		del := &pb.DeleteSessionRequest{OrganizationId: org, ClientRequestId: requestID}
		if _, err := lino.DeleteSession(ctx, actingFor(user, del)); err != nil {
			t.Fatal(err)
		}
	}
	cancel(e.org, carol, req.ClientRequestId)
	cancel(e.org, carol, dbtest.ID(t))
	cancel(e.org, bob, req.ClientRequestId)
	cancel(otherOrg, carol, req.ClientRequestId)

	a, err := New(ctx, e.config, e.db, e.options)
	if err != nil {
		t.Fatal(err)
	}
	e.fake.SetMember(e.org, carol, sandrunv1.Role_ROLE_UNSPECIFIED)
	e.fake.Before("GetOrganization", func(_ context.Context, c sandrunfake.Call) error {
		if c.Org == e.org && c.User == carol {
			return connect.NewError(connect.CodeUnavailable, errors.New("down"))
		}
		return nil
	})
	if err := a.runner.Reconciler.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.count("delegated_cancellations"); got != 4 {
		t.Fatalf("cancellations after unavailable lookup = %d, want 4", got)
	}

	e.fake.Before("GetOrganization", nil)
	if err := a.runner.Reconciler.Run(ctx); err != nil {
		t.Fatal(err)
	}
	count := func(org, user string) int {
		return scalar[int](e, `SELECT count(*) FROM delegated_cancellations WHERE organization_id=$1 AND owner_user_id=$2`, org, user)
	}
	if got := count(e.org, carol); got != 0 {
		t.Fatalf("former member's cancellations = %d, want 0", got)
	}
	if count(e.org, bob) != 1 || count(otherOrg, carol) != 1 {
		t.Fatal("reconciliation removed a current member's cancellation")
	}
	records := e.logs.records("membership_reconciled")
	if len(records) != 1 || records[0]["organization_id"] != e.org || records[0]["user_id"] != carol || records[0]["delegated_cancellations"] != float64(2) {
		t.Fatalf("unexpected reconciliation records: %v", records)
	}
	if _, err := lino.CreateSession(ctx, actingFor(bob, req)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("late create for a current member: %v", err)
	}
	if e.count("sessions") != 0 || len(e.fake.Calls("CreateDevSession")) != 0 {
		t.Fatal("late create started work")
	}
}

func TestReconcileKeepsDelegatedCancellationAfterMembershipReturns(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	lino := e.delegate("lino", auth.ReadOnlyScope)
	del := &pb.DeleteSessionRequest{OrganizationId: e.org, ClientRequestId: dbtest.ID(t)}
	if _, err := lino.DeleteSession(ctx, actingFor(carol, del)); err != nil {
		t.Fatal(err)
	}
	a, err := New(ctx, e.config, e.db, e.options)
	if err != nil {
		t.Fatal(err)
	}
	var checked atomic.Bool
	e.fake.Before("GetOrganization", func(_ context.Context, c sandrunfake.Call) error {
		if c.Org == e.org && c.User == carol && !checked.Swap(true) {
			return connect.NewError(connect.CodeNotFound, errors.New("membership ended"))
		}
		return nil
	})
	if err := a.runner.Reconciler.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.count("delegated_cancellations"); !checked.Load() || got != 1 {
		t.Fatalf("cancellations after membership returned = %d, want 1", got)
	}
}

func TestCancelPendingDelegatedCreation(t *testing.T) {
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
