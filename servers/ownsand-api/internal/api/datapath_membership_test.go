// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func replaceMembership(t *testing.T, peer *testenv.Env, org *testenv.Org) {
	t.Helper()
	ctx := t.Context()
	owner := peer.User(org.Owner)
	if _, err := owner.Member.RemoveMember(ctx, connect.NewRequest(&ownsandv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Member})); err != nil {
		t.Fatal(err)
	}
	invite, err := owner.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{
		OrganizationId: org.ID, Role: ownsandv1.Role_ROLE_MEMBER,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := peer.User(org.Member).Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{
		InvitationSecret: invite.Msg.GetInvitationSecret(),
	})); err != nil {
		t.Fatal(err)
	}
}

func membershipGrantRequest(exec *ownsandv1.ExecRequest) *ownsandv1.AuthorizeRelayRequest {
	authID, _ := uuidv7.NewString()
	return &ownsandv1.AuthorizeRelayRequest{
		OrganizationId: exec.GetOrganizationId(), SandboxId: exec.GetSandboxId(), AuthorizationId: authID,
		OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, OperationId: exec.GetExecId(),
		RequestDigest: relaybinding.ExecDigest(exec),
	}
}

// The peer commits the removal without waking the lease holder. Deliver the
// event only after the replacement membership has authorized new work.
func TestDelayedMembershipRevocation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) {
		o.Timing.EventPoll = time.Hour
		o.RelayTiming.Signaling = 20 * time.Second
		o.RelayTiming.GrantAck = 20 * time.Second
	})
	org, agent, sandboxID := runningSandbox(t, env)
	peer := env.StartPeer()
	agent.ConnectRelay(serveExec)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	member := env.User(org.Member)
	openRequest := func(sdp string) *connect.Request[ownsandv1.OpenSessionRequest] {
		return connect.NewRequest(&ownsandv1.OpenSessionRequest{OrganizationId: org.ID, SandboxId: sandboxID, SdpOffer: sdp})
	}
	open := func(c *testenv.Clients) string {
		t.Helper()
		resp, err := c.DataPath.OpenSession(ctx, openRequest("v=0"))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetSessionId()
	}
	issueGrant := func(c *testenv.Clients, req *ownsandv1.AuthorizeRelayRequest) string {
		t.Helper()
		resp, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(req))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetGrantId()
	}
	execWith := func(grantID string, req *ownsandv1.ExecRequest) ([]*ownsandv1.ExecEvent, error) {
		c := env.ClientsWith(testenv.UserToken(org.Member), grantHeader(grantID))
		stream, err := c.Relay.Exec(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		return collectExec(t, stream)
	}
	requireSuccessfulExec := func(phase, grantID string, req *ownsandv1.ExecRequest) {
		t.Helper()
		events, err := execWith(grantID, req)
		if err != nil {
			t.Fatalf("%s: relay exec RPC: %v", phase, err)
		}
		events = slices.DeleteFunc(events, func(event *ownsandv1.ExecEvent) bool {
			return event.GetKeepalive() != nil
		})
		want := []*ownsandv1.ExecEvent{
			{Event: &ownsandv1.ExecEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}},
			{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{ExecId: req.GetExecId()}}},
			{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 0, Data: []byte("secret-output\n")}}},
			{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}}},
		}
		if len(events) != len(want) {
			t.Fatalf("%s: got %d relay exec events %v, want %d %v", phase, len(events), events, len(want), want)
		}
		for i, event := range events {
			if !proto.Equal(event, want[i]) {
				t.Fatalf("%s: relay exec event %d = %v, want %v", phase, i+1, event, want[i])
			}
		}
	}

	oldSession := open(member)
	ownerSession := open(org.OwnerClient)
	oldExec := newExec(org.ID, sandboxID)
	oldRequest := membershipGrantRequest(oldExec)
	oldGrant := issueGrant(member, oldRequest)
	ownerGrant := issueGrant(org.OwnerClient, membershipGrantRequest(newExec(org.ID, sandboxID)))
	requireSuccessfulExec("original membership", oldGrant, oldExec)

	pendingRequest := membershipGrantRequest(newExec(org.ID, sandboxID))
	agent.SetOnOffer(func(o *ownsandv1.SignalingOffer) *ownsandv1.SignalingAnswer {
		if o.GetSdp() == "pending" {
			return nil
		}
		return &ownsandv1.SignalingAnswer{SessionId: o.GetSessionId(), Sdp: "v=0 answer"}
	})
	agent.SetOnGrant(func(g *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck {
		if g.GetOperationId() == pendingRequest.GetOperationId() {
			return nil
		}
		return &ownsandv1.RelayGrantAck{GrantId: g.GetGrantId(), Result: ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED, ReplacedGrantId: g.GetReplacesGrantId()}
	})
	sessionResult := make(chan error, 1)
	grantResult := make(chan error, 1)
	go func() {
		_, err := member.DataPath.OpenSession(ctx, openRequest("pending"))
		sessionResult <- err
	}()
	go func() {
		_, err := member.DataPath.AuthorizeRelay(ctx, connect.NewRequest(pendingRequest))
		grantResult <- err
	}()
	pendingSession := agent.WaitFor("pending offer", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSignaling().GetOffer().GetSdp() == "pending"
	}).GetSignaling().GetOffer().GetSessionId()
	pendingGrant := agent.WaitFor("pending grant", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetRelayGrant().GetOperationId() == pendingRequest.GetOperationId()
	}).GetRelayGrant().GetGrantId()

	replaceMembership(t, peer, org)
	eventID, err := events.LatestID(ctx, env.DB.Pool)
	if err != nil {
		t.Fatal(err)
	}
	if cursor, ok := env.App.Control.ProcessedCursor(); !ok || cursor >= eventID {
		t.Fatalf("membership event %d was not paused: cursor = %d, initialized = %t", eventID, cursor, ok)
	}
	if _, err := execWith(oldGrant, oldExec); testenv.Code(err) != connect.CodeUnavailable ||
		errDetail(err).GetSessionEndReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_GRANT_INVALID {
		t.Fatalf("replacement membership used the original grant: %v", err)
	}
	if _, err := member.DataPath.AuthorizeRelay(ctx, connect.NewRequest(oldRequest)); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("retry with the original authorization ID: %v", err)
	}

	newSession := open(member)
	newRequest := membershipGrantRequest(oldExec)
	newRequest.ReplacesGrantId = &oldGrant
	newGrant := issueGrant(member, newRequest)
	if got := issueGrant(member, newRequest); got != newGrant {
		t.Fatalf("same-membership retry = %s, want %s", got, newGrant)
	}
	newEnvelope := agent.WaitFor("replacement membership grant", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetRelayGrant().GetGrantId() == newGrant
	})
	if predecessor := newEnvelope.GetRelayGrant().GetReplacesGrantId(); predecessor != "" {
		t.Fatalf("grant names predecessor %s from the ended membership", predecessor)
	}

	env.App.Control.Kick()
	testenv.Eventually(t, "membership event processed", func() bool {
		cursor, ok := env.App.Control.ProcessedCursor()
		return ok && cursor >= eventID
	})
	want := map[string]bool{oldSession: true, pendingSession: true, oldGrant: true, pendingGrant: true}
	for target := range want {
		agent.WaitFor("revocation of "+target, func(e *ownsandv1.AgentEnvelope) bool {
			r := e.GetSessionRevocation()
			return r.GetSessionId() == target || r.GetRelayGrantId() == target
		})
	}
	got := make(map[string]bool)
	for _, e := range agent.Received() {
		if r := e.GetSessionRevocation(); r != nil {
			id := r.GetSessionId() + r.GetRelayGrantId()
			if got[id] {
				t.Errorf("duplicate revocation for %s", id)
			}
			got[id] = true
		}
	}
	if !maps.Equal(got, want) {
		t.Fatalf("revoked targets = %v, want %v (preserve sessions %s, %s and grants %s, %s)", got, want, newSession, ownerSession, newGrant, ownerGrant)
	}
	plane := env.App.Plane
	testenv.Eventually(t, "all four revocations acknowledged", func() bool { return plane.PendingRevocations() == 0 })
	if n := plane.SessionCount(); n != 2 {
		t.Fatalf("remaining session count = %d, want 2", n)
	}
	if plane.Grants.Admittable(newGrant) == nil || plane.Grants.Admittable(ownerGrant) == nil {
		t.Fatal("revocation removed an unrelated grant")
	}
	agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Signaling{Signaling: &ownsandv1.SignalingMessage{
		Message: &ownsandv1.SignalingMessage_Answer{Answer: &ownsandv1.SignalingAnswer{SessionId: pendingSession, Sdp: "v=0 answer"}},
	}}})
	if err := <-sessionResult; testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("pending session returned %v, want unavailable", err)
	}
	if err := <-grantResult; testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("pending grant returned %v, want unavailable", err)
	}
	requireSuccessfulExec("replacement membership after revocation", newGrant, oldExec)
	nextRequest := proto.CloneOf(newRequest)
	nextRequest.AuthorizationId, _ = uuidv7.NewString()
	nextRequest.ReplacesGrantId = &newGrant
	nextGrant := issueGrant(member, nextRequest)
	nextEnvelope := agent.WaitFor("same-membership replacement", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetRelayGrant().GetGrantId() == nextGrant
	})
	if predecessor := nextEnvelope.GetRelayGrant().GetReplacesGrantId(); predecessor != newGrant {
		t.Fatalf("same-membership predecessor = %q, want %q", predecessor, newGrant)
	}
	t.Log("the HTTP/2 agent acknowledged four old targets; two unaffected sessions and both unaffected grants survived")
}

func TestReauthorizeDataPathAfterMembershipReplacement(t *testing.T) {
	t.Parallel()
	t.Run("ordinary", func(t *testing.T) { testDataPathMembershipReplacement(t, false) })
	t.Run("with_billing_waiter", func(t *testing.T) { testDataPathMembershipReplacement(t, true) })
}

func testDataPathMembershipReplacement(t *testing.T, withBillingWaiter bool) {
	t.Helper()
	// The lock holder, the OpenSession handler and the AuthorizeRelay handler
	// each hold one pool connection while they wait. The billing waiter needs
	// a fourth. A caller pool_max_conns below this would starve the probe and
	// the test would time out instead of reaching its lock observations.
	minPoolConns := int32(3)
	if withBillingWaiter {
		minPoolConns = 4
	}
	env := testenv.New(t, func(o *app.Options) {
		o.Timing.EventPoll = time.Hour
		if withBillingWaiter {
			// The test starts its own pass so it can observe and join it.
			o.ManualBillingEnforcement = true
		}
		cfg := o.DB.Pool.Config()
		if cfg.MaxConns >= minPoolConns {
			return
		}
		pool := newSandboxOrderTestPool(t, cfg, minPoolConns)
		o.DB.Pool.Close()
		// The fixture and app share this DB. The fixture already registers
		// DB.Close, which closes the replacement pool.
		o.DB.Pool = pool
	})
	if poolMax := env.DB.Pool.Config().MaxConns; poolMax < minPoolConns {
		t.Fatalf("membership replacement pool has %d connections, want at least %d", poolMax, minPoolConns)
	}
	org, agent, sandboxID := runningSandbox(t, env)
	peer := env.StartPeer()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	// Both handlers read the sandbox after their first authorization and
	// before pending registration. Hold that read while the membership changes.
	tx, err := env.DB.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var billingResult chan error
	defer func() {
		_ = tx.Rollback(context.Background())
		if billingResult != nil {
			if err := <-billingResult; err != nil {
				t.Errorf("billing enforcer pass: %v", err)
			}
		}
	}()
	if _, err := tx.Exec(ctx, "LOCK TABLE sandboxes IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}

	var billingPID int32
	if withBillingWaiter {
		billingResult = make(chan error, 1)
		go func() { billingResult <- env.App.Enforcer.Pass(ctx) }()
		testenv.Eventually(t, "billing suspension SELECT waiting for the holder", func() bool {
			_, billingPIDs := blockedSandboxReads(t, ctx, tx)
			if len(billingPIDs) != 1 {
				return false
			}
			billingPID = billingPIDs[0]
			return true
		})
	}
	lookupWaiters := func() []int32 {
		lookupPIDs, billingPIDs := blockedSandboxReads(t, ctx, tx)
		if withBillingWaiter && !slices.Contains(billingPIDs, billingPID) {
			t.Fatalf("billing suspension SELECT on backend %d stopped waiting for the holder", billingPID)
		}
		return lookupPIDs
	}

	member := env.User(org.Member)
	sessionResult := make(chan error, 1)
	grantResult := make(chan error, 1)
	go func() {
		_, err := member.DataPath.OpenSession(ctx, connect.NewRequest(&ownsandv1.OpenSessionRequest{
			OrganizationId: org.ID, SandboxId: sandboxID, SdpOffer: "v=0",
		}))
		sessionResult <- err
	}()
	var sessionPID int32
	testenv.Eventually(t, "OpenSession waiting for the sandbox read", func() bool {
		pids := lookupWaiters()
		if len(pids) != 1 {
			return false
		}
		sessionPID = pids[0]
		return true
	})
	go func() {
		_, err := member.DataPath.AuthorizeRelay(ctx, connect.NewRequest(membershipGrantRequest(newExec(org.ID, sandboxID))))
		grantResult <- err
	}()
	testenv.Eventually(t, "both handlers waiting for the sandbox read", func() bool {
		pids := lookupWaiters()
		return len(pids) == 2 && slices.Contains(pids, sessionPID)
	})
	if withBillingWaiter {
		t.Log("the billing SELECT stayed blocked while the probe observed one RPC, then both RPCs")
	}
	replaceMembership(t, peer, org)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-sessionResult; testenv.Code(err) != connect.CodeNotFound {
		t.Errorf("OpenSession returned %v, want not_found", err)
	}
	if err := <-grantResult; testenv.Code(err) != connect.CodeNotFound {
		t.Errorf("AuthorizeRelay returned %v, want not_found", err)
	}
	plane := env.App.Plane
	if plane.SessionCount() != 0 || plane.Grants.Len() != 0 || offersReceived(agent) != 0 || len(grantsReceived(agent)) != 0 {
		t.Fatal("a rejected handler kept pending work or sent it to the agent")
	}
	t.Log("both HTTP/2 calls returned not_found without leaving a grant, session, or agent message")
}

func blockedSandboxReads(t *testing.T, ctx context.Context, holder pgx.Tx) (lookupPIDs, billingPIDs []int32) {
	t.Helper()
	// PostgreSQL caches activity for the transaction. Refresh it before each poll.
	if _, err := holder.Exec(ctx, "SELECT pg_stat_clear_snapshot()"); err != nil {
		t.Fatal(err)
	}
	// A backend waits for the holder while its lock request on sandboxes is
	// not granted and the holder blocks it. Do not filter on
	// pg_stat_activity.wait_event_type: PostgreSQL reads it live, and clears
	// it each time a lock waiter wakes on its latch (for example for a
	// signal, a configuration reload or a ProcSignalBarrier of another
	// test's CREATE or DROP DATABASE) until the waiter sleeps again. A probe
	// at that moment misses a backend that still waits.
	rows, err := holder.Query(ctx, `SELECT DISTINCT a.pid, a.query
		FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
		WHERE a.datname = current_database() AND a.state = 'active'
		  AND l.locktype = 'relation' AND l.relation = 'sandboxes'::regclass
		  AND l.mode = 'AccessShareLock' AND NOT l.granted
		  AND pg_backend_pid() = ANY(pg_blocking_pids(a.pid))`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	const billingSuspensionSelect = "SELECT s.organization_id::text, s.sandbox_id::text, s.device_id::text, s.agent_state, s.delete_pending, false\n\t\tFROM sandboxes s JOIN organization_billing"
	for rows.Next() {
		var pid int32
		var statement string
		if err := rows.Scan(&pid, &statement); err != nil {
			t.Fatal(err)
		}
		switch {
		case statement == api.SandboxPointLookupForTest:
			lookupPIDs = append(lookupPIDs, pid)
		case strings.HasPrefix(statement, billingSuspensionSelect):
			billingPIDs = append(billingPIDs, pid)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return lookupPIDs, billingPIDs
}
