// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func TestMembersRevokePendingInvitations(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"remove", "leave", "demote"} {
		t.Run(action, func(t *testing.T) {
			env := testenv.New(t)
			f := newFixture(t, env)
			recipient := newPerson(env, "recipient")
			invitation := invite(t, f.Admin, f.AccountID, recipient.Email, roleAdmin)
			before := invitationRowSnapshot(t, env, invitation.GetInvitationId())

			ownerRecipient := newPerson(env, "owner-recipient")
			ownerInvite := invite(t, f.Owner, f.AccountID, ownerRecipient.Email, roleViewer)
			otherAccount := createAccount(t, f.Owner, "Other").GetBillingAccountId()
			join(t, env, f.Owner, otherAccount, f.Admin, roleAdmin)
			otherRecipient := newPerson(env, "other-recipient")
			otherInvite := invite(t, f.Admin, otherAccount, otherRecipient.Email, roleViewer)

			actor := f.Owner
			if action == "leave" {
				actor = f.Admin
			}
			changeRole := func(role accountsv1.BillingAccountRole) error {
				_, err := actor.Client.UpdateMemberRole(ctx(), connect.NewRequest(&accountsv1.UpdateMemberRoleRequest{
					BillingAccountId: f.AccountID, UserId: f.Admin.ID, Role: role,
				}))
				return err
			}
			mutate := func() error {
				if action == "demote" {
					return changeRole(roleViewer)
				}
				_, err := actor.Client.RemoveMember(ctx(), connect.NewRequest(&accountsv1.RemoveMemberRequest{
					BillingAccountId: f.AccountID, UserId: f.Admin.ID,
				}))
				return err
			}

			if action == "remove" {
				restore := failCommitOfAudit(t, env, api.AuditInvitationRevoked)
				wantCode(t, mutate(), connect.CodeInternal)
				restore()
				requireInvitationRowUnchanged(t, env, before)
				_, err := f.Admin.Client.ListInvitations(ctx(), connect.NewRequest(&accountsv1.ListInvitationsRequest{
					BillingAccountId: f.AccountID,
				}))
				wantCode(t, err, 0)
				if n := auditRecordCount(env.Logs.String(), api.AuditInvitationRevoked); n != 0 {
					t.Fatalf("revocation log count after rollback = %d, want 0", n)
				}
			}

			wantCode(t, mutate(), 0)
			membershipAudit := api.AuditMemberRemoved
			if action == "demote" {
				membershipAudit = api.AuditMemberRoleChanged
			}
			requireInvitationRevocation(t, env, f.AccountID, invitation.GetInvitationId(), actor.ID, f.Admin.ID, membershipAudit)

			if action == "demote" {
				wantCode(t, changeRole(roleAdmin), 0)
			}
			_, err := accept(recipient, env.InvitationToken(recipient.Email))
			wantCode(t, err, connect.CodeFailedPrecondition)
			_, err = recipient.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{
				BillingAccountId: f.AccountID,
			}))
			wantCode(t, err, connect.CodeNotFound)

			for _, control := range []struct {
				invitation *accountsv1.BillingAccountInvitation
				recipient  person
			}{{ownerInvite, ownerRecipient}, {otherInvite, otherRecipient}} {
				got, err := accept(control.recipient, env.InvitationToken(control.recipient.Email))
				if err != nil {
					t.Fatalf("accept unaffected invitation %s: %v", control.invitation.GetInvitationId(), err)
				}
				if got.Msg.GetBillingAccount().GetBillingAccountId() != control.invitation.GetBillingAccountId() {
					t.Fatal("unaffected invitation joined a different billing account")
				}
			}
		})
	}
}

func TestMembersRevocationPreservesInvitationHistory(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	var acceptedID string
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT invitation_id::text FROM billing_account_invitations
		WHERE billing_account_id = $1 AND inviter_user_id = $2 AND accepted_user_id = $3`,
		f.AccountID, f.Admin.ID, f.Viewer2.ID,
	).Scan(&acceptedID); err != nil {
		t.Fatalf("read accepted invitation: %v", err)
	}
	expired := invite(t, f.Admin, f.AccountID, "expired@example.com", roleViewer).GetInvitationId()
	revoked := invite(t, f.Admin, f.AccountID, "revoked@example.com", roleViewer).GetInvitationId()
	db := env.DB.Pool
	if _, err := db.Exec(ctx(), `UPDATE billing_account_invitations SET expire_time = create_time WHERE invitation_id = $1`, expired); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx(), `UPDATE billing_account_invitations SET revoke_time = create_time WHERE invitation_id = $1`, revoked); err != nil {
		t.Fatal(err)
	}
	var snapshots []invitationRow
	for _, id := range []string{acceptedID, expired, revoked} {
		snapshots = append(snapshots, invitationRowSnapshot(t, env, id))
	}

	_, err := f.Owner.Client.RemoveMember(ctx(), connect.NewRequest(&accountsv1.RemoveMemberRequest{
		BillingAccountId: f.AccountID, UserId: f.Admin.ID,
	}))
	wantCode(t, err, 0)
	for _, snapshot := range snapshots {
		requireInvitationRowUnchanged(t, env, snapshot)
	}
	if n := auditRowCount(t, env, f.AccountID, api.AuditInvitationRevoked); n != 0 {
		t.Fatalf("revocation audit row count for invitation history = %d, want 0", n)
	}
}

func TestAccountDeletionRevokesPendingInvitations(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	otherAccount := createAccount(t, f.Owner, "Other").GetBillingAccountId()
	join(t, env, f.Owner, otherAccount, f.Admin, roleAdmin)
	recipient := newPerson(env, "recipient")
	first := invite(t, f.Admin, f.AccountID, recipient.Email, roleAdmin)
	firstToken := env.InvitationToken(recipient.Email)
	second := invite(t, f.Admin, otherAccount, recipient.Email, roleAdmin)
	secondToken := env.InvitationToken(recipient.Email)

	client := env.AccountClient(env.Issuer.UserToken(t, f.Admin.ID))
	_, err := client.DeleteAccount(ctx(), connect.NewRequest(&accountsv1.DeleteAccountRequest{}))
	wantCode(t, err, 0)
	for _, inv := range []*accountsv1.BillingAccountInvitation{first, second} {
		requireInvitationRevocation(t, env, inv.GetBillingAccountId(), inv.GetInvitationId(), f.Admin.ID, f.Admin.ID, api.AuditMemberRemoved)
	}
	for _, token := range []string{firstToken, secondToken} {
		_, err := accept(recipient, token)
		wantCode(t, err, connect.CodeFailedPrecondition)
	}
}

func requireInvitationRevocation(t *testing.T, env *testenv.Env, accountID, invitationID, actorID, creatorID string, membershipAudit api.AuditKind) {
	t.Helper()
	var revoked, audited, changed time.Time
	var actor string
	var noDetails bool
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT i.revoke_time, a.create_time, m.create_time, a.actor_user_id, a.details = '{}'::jsonb
		FROM billing_account_invitations i
		JOIN billing_audit_events a USING (billing_account_id, invitation_id)
		JOIN billing_audit_events m ON m.billing_account_id = i.billing_account_id AND m.target_user_id = $3 AND m.kind = $4
		WHERE i.billing_account_id = $1 AND i.invitation_id = $2 AND a.kind = 'invitation_revoked'`,
		accountID, invitationID, creatorID, membershipAudit,
	).Scan(&revoked, &audited, &changed, &actor, &noDetails); err != nil {
		t.Fatalf("read invitation revocation: %v", err)
	}
	if !revoked.Equal(audited) || !revoked.Equal(changed) || actor != actorID || !noDetails {
		t.Fatalf("revocation time = %v, audit time = %v, change time = %v, actor = %s, empty details = %t", revoked, audited, changed, actor, noDetails)
	}
	if n := auditRowCount(t, env, accountID, api.AuditInvitationRevoked); n != 1 {
		t.Fatalf("revocation audit row count = %d, want 1", n)
	}
	var logs int
	for _, log := range auditLogRecords(t, env.Logs.String(), api.AuditInvitationRevoked) {
		if log["invitation_id"] == invitationID {
			logs++
			if _, ok := log["reason"]; ok || log["actor_user_id"] != actorID {
				t.Fatalf("unexpected revocation log: %v", log)
			}
		}
	}
	if logs != 1 {
		t.Fatalf("revocation log count for %s = %d, want 1", invitationID, logs)
	}
}
