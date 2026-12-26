// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"encoding/base64"
	"testing"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// TestMemberLeaveRefreshesOnce checks that member leave refreshes an expired
// access token once and uses the new token for both the caller ID and
// RemoveMember. The fake Logto revokes the sign-in when a spent refresh token
// returns.
func TestMemberLeaveRefreshesOnce(t *testing.T) {
	f := newFixture(t)
	// The seeded owner cannot leave, so the caller is a plain member.
	const memberID = "member-2"
	if !f.srv.AddMember(f.org, memberID, sandrunv1.Role_ROLE_MEMBER) {
		t.Fatal("AddMember: unknown organization")
	}
	jwt := "e30." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"`+memberID+`"}`)) + ".sig"
	f.srv.AccessToken = jwt
	l := signintest.NewLogto(t)
	l.SetAccessToken(jwt)
	l.SignIn(t, f.dir, nil)

	f.ok("", "--org", f.org, "member", "leave")
	if calls := f.srv.Calls(sandrunv1connect.MemberServiceRemoveMemberProcedure); calls != 1 {
		t.Fatalf("RemoveMember calls = %d, want 1", calls)
	}
	if n := l.Refreshes(signin.SandRun.Resource); n != 1 || l.Revoked() {
		t.Fatalf("Logto refreshes = %d, revoked %v; want 1 and false", n, l.Revoked())
	}
}
