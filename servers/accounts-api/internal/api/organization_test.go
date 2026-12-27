// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func TestOrganizationPersonal(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	client := env.Organizations("alice")
	ctx := t.Context()
	type result struct {
		org *v1.Organization
		err error
	}
	results := make(chan result, 8)
	for range cap(results) {
		go func() {
			response, err := client.EnsurePersonalOrganization(ctx, connect.NewRequest(&v1.EnsurePersonalOrganizationRequest{}))
			if err != nil {
				results <- result{err: err}
				return
			}
			results <- result{org: response.Msg.Organization}
		}()
	}
	var personal *v1.Organization
	for range cap(results) {
		entry := <-results
		if entry.err != nil {
			t.Fatal(entry.err)
		}
		if personal != nil && personal.Membership.MembershipId != entry.org.Membership.MembershipId {
			t.Fatal("duplicate personal memberships")
		}
		personal = entry.org
	}
	if personal.Kind != v1.OrganizationKind_ORGANIZATION_KIND_PERSONAL || personal.Membership.Role != v1.OrganizationRole_ORGANIZATION_ROLE_OWNER || len(personal.Activations) != 0 {
		t.Fatal(personal)
	}
	_, err := client.DeleteOrganization(ctx, connect.NewRequest(&v1.DeleteOrganizationRequest{OrganizationId: personal.OrganizationId}))
	assertCode(t, err, connect.CodeFailedPrecondition)
	_, err = client.CreateOrganization(ctx, connect.NewRequest(&v1.CreateOrganizationRequest{Slug: "callback", Name: "Team"}))
	assertCode(t, err, connect.CodeInvalidArgument)
	_, err = env.Organizations("bob").GetOrganization(ctx, connect.NewRequest(&v1.GetOrganizationRequest{Key: &v1.GetOrganizationRequest_Slug{Slug: personal.Slug}}))
	assertCode(t, err, connect.CodeNotFound)
}

func TestOrganizationGrantLifecycle(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := env.Organizations("alice")
	member := env.Organizations("bob")
	ctx := t.Context()
	created, err := owner.CreateOrganization(ctx, connect.NewRequest(&v1.CreateOrganizationRequest{Slug: "acme", Name: "Acme"}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.Organization.OrganizationId
	account := env.AccountClient(env.Issuer.UserToken(t, "alice"))
	status, err := account.GetAccountDeletionStatus(ctx, connect.NewRequest(&v1.GetAccountDeletionStatusRequest{}))
	if err != nil || status.Msg.CanDelete {
		t.Fatalf("team ownership did not block account deletion: %v %v", status, err)
	}
	_, err = account.DeleteAccount(ctx, connect.NewRequest(&v1.DeleteAccountRequest{}))
	assertCode(t, err, connect.CodeFailedPrecondition)
	invite := func() string {
		t.Helper()
		response, err := owner.InviteOrganizationMember(ctx, connect.NewRequest(&v1.InviteOrganizationMemberRequest{OrganizationId: id, Email: "Bob@example.org"}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.InvitationId
	}
	join := func(invitation string) (string, error) {
		response, err := member.AcceptOrganizationInvitation(ctx, connect.NewRequest(&v1.AcceptOrganizationInvitationRequest{InvitationId: invitation}))
		if err != nil {
			return "", err
		}
		return response.Msg.Organization.Membership.MembershipId, nil
	}
	invitation := invite()
	env.Directory.Set("bob", directory.User{PrimaryEmail: "other@example.org", EmailVerified: true})
	_, err = join(invitation)
	assertCode(t, err, connect.CodeNotFound)
	env.Directory.Set("bob", directory.User{PrimaryEmail: "bob@example.org", EmailVerified: true})
	membership, err := join(invitation)
	if err != nil {
		t.Fatal(err)
	}
	_, err = join(invitation)
	assertCode(t, err, connect.CodeNotFound)
	const product = v1.Product_PRODUCT_OWNSAND
	service := env.ProductAccess(testenv.UsageClientID)
	managed := connect.NewRequest(&v1.CheckProductAccessRequest{OrganizationId: id, Product: product, DelegatingClientId: "sandrun-test"})
	proof, err := service.CheckProductAccess(ctx, managed)
	if err != nil || !proof.Msg.CreateTime.IsValid() || proof.Msg.MembershipId != "" || proof.Msg.Owner || proof.Msg.Role != 0 {
		t.Fatalf("service authority: %v %v", proof, err)
	}
	_, err = env.ProductAccess("sandrun-test").CheckProductAccess(ctx, managed)
	assertCode(t, err, connect.CodePermissionDenied)
	managed.Msg.DelegatingClientId = "sandcrew-test"
	_, err = service.CheckProductAccess(ctx, managed)
	assertCode(t, err, connect.CodePermissionDenied)
	managed.Msg.DelegatingClientId = "sandrun-test"
	managed.Msg.UserId = "alice"
	_, err = service.CheckProductAccess(ctx, managed)
	assertCode(t, err, connect.CodePermissionDenied)
	managed.Msg.UserId = ""
	state := connect.NewRequest(&v1.GetMembershipStateRequest{OrganizationId: id, Product: product, UserId: "bob"})
	assertState := func(want v1.MembershipState, memberID string) {
		t.Helper()
		result, err := service.GetMembershipState(ctx, state)
		if err != nil || result.Msg.State != want || result.Msg.MembershipId != memberID {
			t.Fatalf("membership state: %v %v", result, err)
		}
	}
	_, err = env.ProductAccess("sandrun-test").GetMembershipState(ctx, state)
	assertCode(t, err, connect.CodePermissionDenied)
	assertState(v1.MembershipState_MEMBERSHIP_STATE_CURRENT, membership)
	_, err = service.CheckProductAccess(ctx, connect.NewRequest(&v1.CheckProductAccessRequest{OrganizationId: id, Product: v1.Product_PRODUCT_SANDRUN, UserId: "alice"}))
	assertCode(t, err, connect.CodePermissionDenied)
	access := connect.NewRequest(&v1.CheckProductAccessRequest{OrganizationId: id, Product: product, UserId: "bob"})
	_, err = service.CheckProductAccess(ctx, access)
	assertCode(t, err, connect.CodeNotFound)
	list := connect.NewRequest(&v1.ListProductOrganizationsRequest{UserId: "bob", Product: product})
	empty, err := service.ListProductOrganizations(ctx, list)
	if err != nil || len(empty.Msg.Organizations) != 0 {
		t.Fatalf("ungranted organization visible: %v %v", empty, err)
	}
	_, err = env.ProductAccess("sandrun-test").ListProductOrganizations(ctx, list)
	assertCode(t, err, connect.CodePermissionDenied)
	request := connect.NewRequest(&v1.SetProductAccessRequest{OrganizationId: id, MembershipId: membership, Grant: &v1.ProductGrant{Product: product, Role: v1.ProductRole_PRODUCT_ROLE_MEMBER}})
	_, err = member.SetProductAccess(ctx, request)
	assertCode(t, err, connect.CodePermissionDenied)
	if _, err = owner.SetProductAccess(ctx, request); err != nil {
		t.Fatal(err)
	}
	_, err = env.ProductAccess("wrong-service").CheckProductAccess(ctx, access)
	assertCode(t, err, connect.CodePermissionDenied)
	checked, err := service.CheckProductAccess(ctx, access)
	if err != nil || checked.Msg.MembershipId != membership || checked.Msg.Role != request.Msg.Grant.Role {
		t.Fatalf("access: %v %v", checked, err)
	}
	visible, err := service.ListProductOrganizations(ctx, list)
	if err != nil || len(visible.Msg.Organizations) != 1 || visible.Msg.Organizations[0].OrganizationId != id || visible.Msg.Organizations[0].Owner || visible.Msg.Organizations[0].MembershipId != membership || visible.Msg.Organizations[0].Name != "Acme" {
		t.Fatalf("product directory: %v %v", visible, err)
	}
	delegated := connect.NewRequest(&v1.CheckProductAccessRequest{OrganizationId: id, Product: v1.Product_PRODUCT_SANDRUN, UserId: "bob", DelegatingClientId: "sandcrew-test"})
	run := env.ProductAccess("sandrun-test")
	_, err = run.CheckProductAccess(ctx, delegated)
	assertCode(t, err, connect.CodeNotFound)
	crew := connect.NewRequest(&v1.SetProductAccessRequest{OrganizationId: id, MembershipId: membership, Grant: &v1.ProductGrant{Product: v1.Product_PRODUCT_SANDCREW, Role: v1.ProductRole_PRODUCT_ROLE_ADMIN}})
	if _, err = owner.SetProductAccess(ctx, crew); err != nil {
		t.Fatal(err)
	}
	limited, err := run.CheckProductAccess(ctx, delegated)
	if err != nil || limited.Msg.Role != v1.ProductRole_PRODUCT_ROLE_MEMBER || limited.Msg.Owner || limited.Msg.MembershipId != membership {
		t.Fatalf("delegated access: %v %v", limited, err)
	}
	delegated.Msg.DelegatingClientId = ""
	_, err = run.CheckProductAccess(ctx, delegated)
	assertCode(t, err, connect.CodeNotFound)
	delegated.Msg.DelegatingClientId = testenv.UsageClientID
	_, err = run.CheckProductAccess(ctx, delegated)
	assertCode(t, err, connect.CodePermissionDenied)
	if _, err = owner.RevokeProductAccess(ctx, connect.NewRequest(&v1.RevokeProductAccessRequest{OrganizationId: id, MembershipId: membership, Product: v1.Product_PRODUCT_SANDCREW})); err != nil {
		t.Fatal(err)
	}
	before, err := member.ListOrganizations(ctx, connect.NewRequest(&v1.ListOrganizationsRequest{}))
	if err != nil || len(before.Msg.Organizations) != 1 || len(before.Msg.Organizations[0].Activations) != 0 || len(before.Msg.Organizations[0].Membership.Grants) != 1 {
		t.Fatalf("unexpected organization state: %v %v", before, err)
	}
	activation := connect.NewRequest(&v1.RecordProductActivationRequest{OrganizationId: id, MembershipId: membership, Product: product})
	first, err := service.RecordProductActivation(ctx, activation)
	if err != nil {
		t.Fatal(err)
	}
	env.Clock.Advance(time.Hour)
	retry, err := service.RecordProductActivation(ctx, activation)
	if err != nil || !retry.Msg.Activation.ActivateTime.AsTime().Equal(first.Msg.Activation.ActivateTime.AsTime()) {
		t.Fatalf("activation retry: %v %v", retry, err)
	}
	roster, err := owner.ListOrganizationMembers(ctx, connect.NewRequest(&v1.ListOrganizationMembersRequest{OrganizationId: id, PageSize: 1}))
	if err != nil || len(roster.Msg.Members) != 1 || roster.Msg.NextPageToken == "" {
		t.Fatalf("roster: %v %v", roster, err)
	}
	_, err = member.ListOrganizationMembers(ctx, connect.NewRequest(&v1.ListOrganizationMembersRequest{OrganizationId: id, PageToken: roster.Msg.NextPageToken}))
	assertCode(t, err, connect.CodeInvalidArgument)
	if _, err = owner.RevokeProductAccess(ctx, connect.NewRequest(&v1.RevokeProductAccessRequest{OrganizationId: id, MembershipId: membership, Product: product})); err != nil {
		t.Fatal(err)
	}
	_, err = service.RecordProductActivation(ctx, activation)
	assertCode(t, err, connect.CodeNotFound)
	assertState(v1.MembershipState_MEMBERSHIP_STATE_CURRENT, membership)
	if _, err = owner.SetProductAccess(ctx, request); err != nil {
		t.Fatal(err)
	}
	if _, err = owner.RemoveOrganizationMember(ctx, connect.NewRequest(&v1.RemoveOrganizationMemberRequest{OrganizationId: id, MembershipId: membership})); err != nil {
		t.Fatal(err)
	}
	assertState(v1.MembershipState_MEMBERSHIP_STATE_ABSENT, "")
	newMember, err := join(invite())
	if err != nil || newMember == membership {
		t.Fatalf("rejoined: %s %v", newMember, err)
	}
	assertState(v1.MembershipState_MEMBERSHIP_STATE_CURRENT, newMember)
	_, err = service.CheckProductAccess(ctx, access)
	assertCode(t, err, connect.CodeNotFound)
	_, err = owner.SetProductAccess(ctx, request)
	assertCode(t, err, connect.CodeNotFound)
	if _, err = owner.TransferOrganizationOwnership(ctx, connect.NewRequest(&v1.TransferOrganizationOwnershipRequest{OrganizationId: id, MembershipId: newMember})); err != nil {
		t.Fatal(err)
	}
	promoted, err := service.CheckProductAccess(ctx, access)
	if err != nil || promoted.Msg.Role != v1.ProductRole_PRODUCT_ROLE_ADMIN {
		t.Fatalf("owner access: %v %v", promoted, err)
	}
	if _, err = member.DeleteOrganization(ctx, connect.NewRequest(&v1.DeleteOrganizationRequest{OrganizationId: id})); err != nil {
		t.Fatal(err)
	}
	assertState(v1.MembershipState_MEMBERSHIP_STATE_ORGANIZATION_DELETED, "")
	_, err = service.CheckProductAccess(ctx, managed)
	assertCode(t, err, connect.CodeNotFound)
	_, err = service.CheckProductAccess(ctx, access)
	assertCode(t, err, connect.CodeNotFound)
}

func TestOrganizationSelfInvitation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := env.Organizations("alice")
	ctx := t.Context()
	created, err := owner.CreateOrganization(ctx, connect.NewRequest(&v1.CreateOrganizationRequest{Slug: "acme", Name: "Acme"}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.Organization.OrganizationId
	invite := func(address string) error {
		_, err := owner.InviteOrganizationMember(ctx, connect.NewRequest(&v1.InviteOrganizationMemberRequest{OrganizationId: id, Email: address}))
		return err
	}
	invitations := func() (count int) {
		t.Helper()
		if err := env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM organization_invitations WHERE organization_id=$1`, id).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}

	env.Directory.Set("alice", directory.User{PrimaryEmail: "Alice@Example.org", EmailVerified: true})
	assertCode(t, invite(" alice@example.ORG "), connect.CodeAlreadyExists)
	if got := invitations(); got != 0 {
		t.Fatalf("self-invitation stored %d invitations", got)
	}
	if err := invite("bob@example.org"); err != nil {
		t.Fatal(err)
	}
	if got := invitations(); got != 1 {
		t.Fatalf("eligible invitation stored %d invitations", got)
	}
	// The membership check comes first, so an outsider learns nothing about the
	// organization from inviting their own address.
	env.Directory.Set("carol", directory.User{PrimaryEmail: "carol@example.org", EmailVerified: true})
	_, err = env.Organizations("carol").InviteOrganizationMember(ctx, connect.NewRequest(&v1.InviteOrganizationMemberRequest{OrganizationId: id, Email: "carol@example.org"}))
	assertCode(t, err, connect.CodeNotFound)
	// An unreadable profile does not block invitations.
	env.Directory.SetErr(errors.New("directory down"))
	if err := invite("alice@example.org"); err != nil {
		t.Fatal(err)
	}
}
