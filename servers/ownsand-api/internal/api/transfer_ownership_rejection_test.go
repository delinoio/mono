// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TransferOwnership authorizes the caller before it validates the target, like
// the other member RPCs, so a caller without the owner role learns nothing
// about the request fields. No rejection changes a role or the billing link.
func TestTransferOwnershipAuthorizesBeforeItValidatesTheTarget(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	owner, admin := org.OwnerClient, env.User(org.Admin)
	state := func() (owners, admins, links int) {
		q := "SELECT count(*) FROM memberships WHERE organization_id = $1 AND role = $2"
		return countRows(t, env, q, org.ID, int16(ownsandv1.Role_ROLE_OWNER)),
			countRows(t, env, q, org.ID, int16(ownsandv1.Role_ROLE_ADMIN)),
			countRows(t, env, "SELECT count(*) FROM organization_billing WHERE organization_id = $1 AND billing_account_id IS NOT NULL", org.ID)
	}
	owners, admins, links := state()
	if links != 1 {
		t.Fatalf("billing links before the calls = %d, want 1", links)
	}
	for _, tc := range []struct {
		name   string
		caller *testenv.Clients
		target string
		want   connect.Code
	}{
		{name: "admin, empty target", caller: admin, target: "", want: connect.CodePermissionDenied},
		{name: "admin, NUL target", caller: admin, target: "a\x00", want: connect.CodePermissionDenied},
		{name: "admin, valid target", caller: admin, target: org.Member, want: connect.CodePermissionDenied},
		{name: "owner, empty target", caller: owner, target: "", want: connect.CodeInvalidArgument},
		{name: "owner, NUL target", caller: owner, target: "a\x00", want: connect.CodeInvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.caller.Organization.TransferOwnership(context.Background(), connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: org.ID, UserId: tc.target}))
			if testenv.Code(err) != tc.want {
				t.Fatalf("TransferOwnership error = %v, want %v", err, tc.want)
			}
			if o, a, l := state(); o != owners || a != admins || l != links {
				t.Fatalf("owners, admins and billing links = %d, %d, %d, want %d, %d, %d", o, a, l, owners, admins, links)
			}
		})
	}
}
