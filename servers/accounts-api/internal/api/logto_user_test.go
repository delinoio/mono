// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func TestLogtoDeleteAccountRequiresConfirmedAbsence(t *testing.T) {
	t.Parallel()
	const userID = "usr_alex"
	const displayName = "Alex Kim"
	const proxyBody = "proxy route not found"
	const memberID = "01900000-0000-7000-8000-000000000001"
	const invitationID = "01900000-0000-7000-8000-000000000002"
	var logtoUserMissing atomic.Bool
	management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/oidc/token":
			_, _ = io.WriteString(w, `{"access_token":"test-token","expires_in":3600}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/users/"+userID:
			_, _ = io.WriteString(w, `{"name":"Alex"}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/users/"+userID:
			if !logtoUserMissing.Load() {
				http.Error(w, proxyBody, http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"code":"entity.not_found"}`)
		default:
			t.Errorf("unexpected Management API request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(management.Close)
	lookup := directory.NewLogto(directory.LogtoConfig{
		Endpoint: management.URL, ClientID: "test-client", ClientSecret: "test-secret",
	})
	env := testenv.NewWithDirectory(t, lookup)
	ctx := t.Context()
	account := env.AccountClient(env.Issuer.UserToken(t, userID))
	if _, err := account.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{DisplayName: displayName})); err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}
	personal, err := env.Organizations(userID).EnsurePersonalOrganization(ctx, connect.NewRequest(&accountsv1.EnsurePersonalOrganizationRequest{}))
	wantCode(t, err, 0)
	teamOwner := env.Organizations("team_owner")
	team, err := teamOwner.CreateOrganization(ctx, connect.NewRequest(&accountsv1.CreateOrganizationRequest{Slug: "studio", Name: "Studio"}))
	wantCode(t, err, 0)
	teamID := team.Msg.Organization.OrganizationId
	_, err = env.DB.Pool.Exec(ctx, `INSERT INTO organization_members (membership_id, organization_id, user_id, role)
		VALUES ($1, $2, $3, $4)`, memberID, teamID, userID, accountsv1.OrganizationRole_ORGANIZATION_ROLE_ADMIN)
	wantCode(t, err, 0)
	_, err = env.DB.Pool.Exec(ctx, `INSERT INTO organization_grants (membership_id, product, role) VALUES ($1, $2, $3)`,
		memberID, accountsv1.Product_PRODUCT_OWNSAND, accountsv1.ProductRole_PRODUCT_ROLE_MEMBER)
	wantCode(t, err, 0)
	_, err = env.DB.Pool.Exec(ctx, `INSERT INTO organization_invitations (invitation_id, organization_id, inviter_id, email_key, expire_time)
		VALUES ($1, $2, $3, 'invitee@example.test', $4)`, invitationID, teamID, memberID, env.Clock.Now().Add(time.Hour))
	wantCode(t, err, 0)

	_, err = account.DeleteAccount(ctx, connect.NewRequest(&accountsv1.DeleteAccountRequest{}))
	assertCode(t, err, connect.CodeUnavailable)
	if strings.Contains(err.Error(), proxyBody) {
		t.Error("proxy response body appeared in the API error")
	}
	type deletionState struct {
		completed, personalLive, personalMember, teamMember, grant, invitation bool
		profileName                                                            string
	}
	assertState := func(want deletionState) {
		t.Helper()
		var got deletionState
		err := env.DB.Pool.QueryRow(ctx, `SELECT complete_time IS NOT NULL,
			COALESCE((SELECT display_name FROM account_profiles WHERE user_id = $1), ''),
			EXISTS (SELECT 1 FROM organizations WHERE organization_id = $2 AND delete_time IS NULL),
			EXISTS (SELECT 1 FROM organization_members WHERE membership_id = $3),
			EXISTS (SELECT 1 FROM organization_members WHERE membership_id = $4),
			EXISTS (SELECT 1 FROM organization_grants WHERE membership_id = $4),
			EXISTS (SELECT 1 FROM organization_invitations WHERE invitation_id = $5)
			FROM account_deletions WHERE user_id = $1`, userID, personal.Msg.Organization.OrganizationId,
			personal.Msg.Organization.Membership.MembershipId, memberID, invitationID).
			Scan(&got.completed, &got.profileName, &got.personalLive, &got.personalMember, &got.teamMember, &got.grant, &got.invitation)
		if err != nil || got != want {
			t.Fatalf("account deletion state = %+v, want %+v (query error: %v)", got, want, err)
		}
	}
	pending := deletionState{profileName: displayName, personalLive: true, personalMember: true, teamMember: true, grant: true, invitation: true}
	assertState(pending)
	if err := env.Billing.ReconcilePendingAccountDeletions(ctx); err == nil || err.Error() != "logto delete user status 404" {
		t.Fatalf("reconcile after proxy 404: error = %v, want a status 404 error", err)
	}
	_, err = teamOwner.TransferOrganizationOwnership(ctx, connect.NewRequest(&accountsv1.TransferOrganizationOwnershipRequest{
		OrganizationId: teamID, MembershipId: memberID,
	}))
	assertCode(t, err, connect.CodeFailedPrecondition)
	assertState(pending)
	if strings.Contains(env.Logs.String(), proxyBody) {
		t.Error("proxy response body appeared in the logs")
	}

	logtoUserMissing.Store(true)
	// Fail after cleanup statements to check that their effects roll back together.
	_, err = env.DB.Pool.Exec(ctx, `ALTER TABLE account_deletions ADD CONSTRAINT test_pending_only CHECK (complete_time IS NULL)`)
	wantCode(t, err, 0)
	if err := env.Billing.ReconcilePendingAccountDeletions(ctx); err == nil || !strings.Contains(err.Error(), "test_pending_only") {
		t.Fatalf("reconcile with completion blocked: error = %v, want the injected constraint violation", err)
	}
	assertState(pending)
	_, err = env.DB.Pool.Exec(ctx, `ALTER TABLE account_deletions DROP CONSTRAINT test_pending_only`)
	wantCode(t, err, 0)
	if err := env.Billing.ReconcilePendingAccountDeletions(ctx); err != nil {
		t.Fatalf("reconcile after confirmed absence: %v", err)
	}
	assertState(deletionState{completed: true})
}

func TestAccountDeletionWithoutDirectoryDeleteSupportStaysPending(t *testing.T) {
	t.Parallel()
	const userID = "profile_only"
	lookup := struct{ directory.Directory }{directory.NewFake()}
	env := testenv.NewWithDirectory(t, lookup)
	ctx := t.Context()
	orgs := env.Organizations(userID)
	personal, err := orgs.EnsurePersonalOrganization(ctx, connect.NewRequest(&accountsv1.EnsurePersonalOrganizationRequest{}))
	wantCode(t, err, 0)
	account := env.AccountClient(env.Issuer.UserToken(t, userID))
	_, err = account.DeleteAccount(ctx, connect.NewRequest(&accountsv1.DeleteAccountRequest{}))
	assertCode(t, err, connect.CodeUnavailable)
	if err := env.Billing.ReconcilePendingAccountDeletions(ctx); err == nil {
		t.Fatal("reconciliation succeeded without directory deletion support")
	}
	var completed bool
	err = env.DB.Pool.QueryRow(ctx, `SELECT complete_time IS NOT NULL FROM account_deletions WHERE user_id = $1`, userID).Scan(&completed)
	if err != nil || completed {
		t.Fatalf("deletion completed=%t, query error=%v", completed, err)
	}
	_, err = orgs.GetOrganization(ctx, connect.NewRequest(&accountsv1.GetOrganizationRequest{
		Key: &accountsv1.GetOrganizationRequest_OrganizationId{OrganizationId: personal.Msg.Organization.OrganizationId},
	}))
	wantCode(t, err, 0)
}

// This test uses the HTTP directory client in the API and the billing worker
// so a null profile passes through the same decoder in both flows.
func TestLogtoUserNullProfile(t *testing.T) {
	t.Parallel()
	const ownerEmail = "owner@example.com"
	const inviteeEmail = "invitee@example.com"
	var ownerLookups, inviteeLookups atomic.Int32
	management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oidc/token":
			_, _ = io.WriteString(w, `{"access_token":"test-token","expires_in":3600}`)
		case "/api/users/owner", "/api/users/invitee":
			count, address := &ownerLookups, ownerEmail
			if r.URL.Path == "/api/users/invitee" {
				count, address = &inviteeLookups, inviteeEmail
			}
			if count.Add(1) == 1 {
				_, _ = io.WriteString(w, "null")
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"primaryEmail": address})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(management.Close)

	lookup := directory.NewLogto(directory.LogtoConfig{
		Endpoint: management.URL, ClientID: "test-client", ClientSecret: "test-secret",
	})
	env := testenv.NewWithDirectory(t, lookup)
	owner := person{ID: "owner", Email: ownerEmail, Client: env.Client(env.Issuer.UserToken(t, "owner"))}
	invitee := person{ID: "invitee", Email: inviteeEmail, Client: env.Client(env.Issuer.UserToken(t, "invitee"))}
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()

	t.Run("invitation remains pending until retry", func(t *testing.T) {
		inv := invite(t, owner, accountID, invitee.Email, roleViewer)
		token := env.InvitationTokenT(t, invitee.Email)
		_, err := accept(invitee, token)
		wantCode(t, err, connect.CodeUnavailable)

		list, err := owner.Client.ListInvitations(ctx(), connect.NewRequest(&accountsv1.ListInvitationsRequest{BillingAccountId: accountID}))
		if err != nil {
			t.Fatal(err)
		}
		invitations := list.Msg.GetInvitations()
		if len(invitations) != 1 || invitations[0].GetInvitationId() != inv.GetInvitationId() ||
			invitations[0].GetState() != accountsv1.InvitationState_INVITATION_STATE_PENDING {
			t.Fatalf("invitation did not stay pending: %v", invitations)
		}
		if _, err := accept(invitee, token); err != nil {
			t.Fatalf("retry with the same token: %v", err)
		}
	})

	t.Run("billing recipient remains pending until retry", func(t *testing.T) {
		subscribe(t, env, fixture{Owner: owner, AccountID: accountID})
		// Expire the grant on an unlinked account so only the low-balance
		// notification can consume the owner's null response.
		now := env.Clock.Now()
		env.Clock.Advance(billing.GrantExpireTime(now).Sub(now))
		if err := env.Billing.ExpireGrants(ctx()); err != nil {
			t.Fatal(err)
		}

		if err := env.Billing.DeliverNotifications(ctx()); err != nil {
			t.Fatal(err)
		}
		if lookups := ownerLookups.Load(); lookups != 1 {
			t.Fatalf("owner profile lookups on first delivery pass = %d, want 1", lookups)
		}
		var attempts, deliveries int
		var settled bool
		err := env.DB.Pool.QueryRow(ctx(), `
			SELECT attempts, send_time IS NOT NULL OR abandon_time IS NOT NULL,
				(SELECT count(*) FROM billing_notification_deliveries d WHERE d.notification_id = n.notification_id)
			FROM billing_notifications n WHERE billing_account_id = $1 AND kind = $2`,
			accountID, string(billing.NotifyLowBalance)).Scan(&attempts, &settled, &deliveries)
		if err != nil || attempts != 1 || settled || deliveries != 0 {
			t.Fatalf("notification after null lookup: attempts=%d settled=%t deliveries=%d err=%v", attempts, settled, deliveries, err)
		}

		env.Clock.Advance(time.Minute)
		if err := env.Billing.DeliverNotifications(ctx()); err != nil {
			t.Fatal(err)
		}
		var sent int
		for _, msg := range env.Email.Messages() {
			if msg.Kind == email.KindLowBalance && msg.To == owner.Email {
				sent++
			}
		}
		if sent != 1 {
			t.Fatalf("sent %d low-balance emails to owner after retry, want 1", sent)
		}
	})
}
