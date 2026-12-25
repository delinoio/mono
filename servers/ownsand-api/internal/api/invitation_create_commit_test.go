// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/prototext"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// invitationCreateCounts returns the number of invitation rows and of
// INVITATION_CREATED audit events of the organization.
func invitationCreateCounts(t *testing.T, env *testenv.Env, orgID string) (invitations, audits int) {
	t.Helper()
	if err := env.DB.Pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM invitations WHERE organization_id = $1),
		(SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2)`,
		orgID, int16(ownsandv1.AuditAction_AUDIT_ACTION_INVITATION_CREATED)).Scan(&invitations, &audits); err != nil {
		t.Fatal(err)
	}
	return invitations, audits
}

type createInvitationResult struct {
	resp *connect.Response[ownsandv1.CreateInvitationResponse]
	err  error
}

func TestCreateInvitationCommitRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		rollback bool
		// early drops the API connection first and holds COMMIT, so the
		// original transaction is still settling when recovery starts.
		early bool
		// stayHeld keeps COMMIT held until the RPC has returned, so the
		// recovery wait outlasts its budget.
		stayHeld bool
		// finalizeFails makes the COMMIT of the recovery's read-only lookup
		// transaction fail after the audit row was read. The observation is
		// complete and must not be discarded or repeated.
		finalizeFails bool
		budget        time.Duration
		wantStore     int
	}{
		// PostgreSQL commits, but the COMMIT reply never reaches the API.
		{name: "lost commit reply returns the committed invitation and its secret", wantStore: 1},
		// The lookup finds the event, then the lookup transaction's own
		// COMMIT fails: the confirmed outcome is kept and read only once.
		{name: "lookup finalization failure keeps the committed invitation and its secret", finalizeFails: true, wantStore: 1},
		// PostgreSQL confirms that COMMIT rolled the transaction back.
		{name: "acknowledged rollback fails", rollback: true},
		// The connection drops while COMMIT is still settling. Recovery
		// waits for it, so the first observation is not a rollback verdict.
		{name: "delayed commit returns the committed invitation and its secret", early: true, wantStore: 1},
		// The same wait ends in a rollback: the original error, no records.
		{name: "delayed rollback fails", early: true, rollback: true},
		// COMMIT settles after the recovery budget: the outcome is
		// unresolved and reported as an error, with a distinct log.
		{name: "settlement beyond the budget is unresolved", early: true, stayHeld: true, budget: 400 * time.Millisecond, wantStore: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The fixture joins its members through invitations, so the fault
			// stays off until the organization exists.
			var armed atomic.Bool
			fault := newCommitReplyFault(t, func(query string) bool {
				return armed.Load() && strings.HasPrefix(query, "INSERT INTO invitations (")
			}, tc.early, tc.rollback)
			fault.deliverReply = tc.rollback && !tc.early
			budget := tc.budget
			if budget == 0 {
				budget = 8 * time.Second
			}
			env := testenv.New(t, createFailTiming(budget, 20*time.Millisecond), func(o *app.Options) { fault.install(t, o) })
			org := env.NewOrg("alice")
			ctx := t.Context()
			admin := env.User(org.Admin)
			beforeInvitations, beforeAudits := invitationCreateCounts(t, env, org.ID)
			if tc.finalizeFails {
				fault.armRecovery(recoveryFaultFinalizeError, -1)
			}
			armed.Store(true)

			done := make(chan createInvitationResult, 1)
			go func() {
				resp, err := admin.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{
					OrganizationId: org.ID, Role: ownsandv1.Role_ROLE_MEMBER,
				}))
				done <- createInvitationResult{resp, err}
			}()
			wait := func() createInvitationResult {
				select {
				case got := <-done:
					return got
				case <-time.After(10 * time.Second):
					t.Fatal("CreateInvitation did not return")
					return createInvitationResult{}
				}
			}
			var got createInvitationResult
			switch {
			case tc.stayHeld:
				got = wait()
				fault.release()
				fault.wantOutcome(t, "COMMIT")
			case tc.early:
				// Release the held COMMIT only after the recovery waits
				// for the lock of the original transaction.
				waitForCreateKeyLock(t, env)
				fault.release()
				if tc.rollback {
					fault.wantOutcome(t, "ROLLBACK")
				} else {
					fault.wantOutcome(t, "COMMIT")
				}
				got = wait()
			default:
				if tc.rollback {
					fault.wantOutcome(t, "ROLLBACK")
				} else {
					fault.wantOutcome(t, "COMMIT")
					fault.release()
				}
				got = wait()
			}

			stored, audits := invitationCreateCounts(t, env, org.ID)
			if stored-beforeInvitations != tc.wantStore || audits-beforeAudits != tc.wantStore {
				t.Fatalf("new invitations/creation audits = %d/%d, want %d each", stored-beforeInvitations, audits-beforeAudits, tc.wantStore)
			}
			logs := env.Logs.String()
			if tc.rollback || tc.stayHeld {
				if connect.CodeOf(got.err) != connect.CodeInternal {
					t.Fatalf("CreateInvitation error = %v, want internal", got.err)
				}
				if got.resp != nil {
					t.Fatalf("CreateInvitation returned a response with an error: %v", got.resp.Msg)
				}
				if tc.stayHeld && (!strings.Contains(logs, `"msg":"invitation_create_commit_lookup_failed"`) || !strings.Contains(logs, `"outcome":"unresolved"`) ||
					strings.Contains(logs, "invitation_create_commit_not_found")) {
					t.Fatalf("unresolved settlement was not logged as lookup_failed:\n%s", logs)
				}
				if tc.rollback && !tc.early && strings.Contains(logs, "invitation_create_commit_") {
					t.Fatalf("a confirmed rollback started a lookup:\n%s", logs)
				}
				if tc.rollback && tc.early && !strings.Contains(logs, `"msg":"invitation_create_commit_not_found"`) {
					t.Fatalf("the settled rollback was not logged as not_found:\n%s", logs)
				}
				return
			}
			if got.err != nil {
				t.Fatalf("CreateInvitation after lost COMMIT reply: %v", got.err)
			}
			inv, secret := got.resp.Msg.GetInvitation(), got.resp.Msg.GetInvitationSecret()
			if inv.GetOrganizationId() != org.ID || inv.GetRole() != ownsandv1.Role_ROLE_MEMBER ||
				inv.GetState() != ownsandv1.InvitationState_INVITATION_STATE_PENDING {
				t.Fatalf("response invitation = %v, want a pending member invitation", inv)
			}
			var storedID string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT invitation_id::text FROM invitations WHERE organization_id = $1 AND secret_sha256 = $2 AND secret_prefix = $3",
				org.ID, auth.HashSecret(secret), inv.GetSecretPrefix()).Scan(&storedID); err != nil || storedID != inv.GetInvitationId() {
				t.Fatalf("no stored invitation matches the response secret hash and prefix: id %q, error %v, want %q", storedID, err, inv.GetInvitationId())
			}
			if !auth.WellFormed(auth.SecretInvitation, secret) || auth.DisplayPrefix(secret) != inv.GetSecretPrefix() {
				t.Fatal("the response secret is malformed or does not match its display prefix")
			}
			if !strings.Contains(logs, `"msg":"invitation_create_commit_recovered"`) {
				t.Fatalf("recovery was not logged:\n%s", logs)
			}
			if tc.finalizeFails {
				if got := fault.recoveryAuditReads.Load(); got != 1 {
					t.Fatalf("audit reads = %d, want 1: a completed read was repeated", got)
				}
				if !strings.Contains(logs, "lookup_finalization_error") {
					t.Fatalf("the recovery record keeps no finalization error for diagnosis:\n%s", logs)
				}
			}
			if strings.Contains(logs, secret) {
				t.Fatal("the logs contain the invitation secret")
			}
			// The original secret works: the invitee accepts it once.
			bob := env.User("bob")
			if _, err := bob.Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{InvitationSecret: secret})); err != nil {
				t.Fatalf("AcceptInvitation with the recovered secret: %v", err)
			}
		})
	}
}

// A lost COMMIT reply must not merge independent creations: every request
// that commits returns its own invitation, secret and audit event, and the
// list responses carry metadata only.
func TestCreateInvitationIndependentRequestsStayDistinct(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	ctx := t.Context()
	admin := env.User(org.Admin)

	beforeInvitations, beforeAudits := invitationCreateCounts(t, env, org.ID)
	var secrets, ids []string
	for range 2 {
		resp, err := admin.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{
			OrganizationId: org.ID, Role: ownsandv1.Role_ROLE_MEMBER,
		}))
		if err != nil {
			t.Fatal(err)
		}
		secrets = append(secrets, resp.Msg.GetInvitationSecret())
		ids = append(ids, resp.Msg.GetInvitation().GetInvitationId())
	}
	if secrets[0] == secrets[1] || ids[0] == ids[1] {
		t.Fatalf("two creations returned the same invitation or secret: %v %v", ids, secrets)
	}
	var pending int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM invitations WHERE organization_id = $1 AND invitation_id = ANY($2::uuid[]) AND accept_time IS NULL AND revoke_time IS NULL", org.ID, ids).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if stored, audits := invitationCreateCounts(t, env, org.ID); pending != 2 || stored-beforeInvitations != 2 || audits-beforeAudits != 2 {
		t.Fatalf("pending invitations/new invitations/new creation audits = %d/%d/%d, want 2/2/2", pending, stored-beforeInvitations, audits-beforeAudits)
	}
	listed, err := admin.Member.ListInvitations(ctx, connect.NewRequest(&ownsandv1.ListInvitationsRequest{OrganizationId: org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Msg.GetInvitations()) != 2 {
		t.Fatalf("listed invitations = %v, want the 2 pending ones", listed.Msg.GetInvitations())
	}
	text := prototext.Format(listed.Msg)
	for i, secret := range secrets {
		if strings.Contains(text, secret) {
			t.Fatalf("the list response carries the secret of invitation %s", ids[i])
		}
	}
	for _, inv := range listed.Msg.GetInvitations() {
		if inv.GetSecretPrefix() == "" || inv.GetState() != ownsandv1.InvitationState_INVITATION_STATE_PENDING {
			t.Fatalf("listed invitation = %v, want a pending invitation with a display prefix", inv)
		}
	}
}
