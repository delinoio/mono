// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/auth"
	"github.com/delinoio/mono/servers/accounts-api/internal/auth/authtest"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

const (
	roleOwner  = accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER
	roleAdmin  = accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN
	roleViewer = accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_VIEWER
)

var userSeq atomic.Int64

// person is a test user with a client.
type person struct {
	ID     string
	Email  string
	Client accountsv1connect.BillingAccountServiceClient
}

func newPerson(env *testenv.Env, label string) person {
	n := userSeq.Add(1)
	id := fmt.Sprintf("%s-%d", label, n)
	addr := fmt.Sprintf("%s-%d@example.com", label, n)
	return person{ID: id, Email: addr, Client: env.User(id, addr, "Name of "+id)}
}

func ctx() context.Context { return context.Background() }

func wantCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if want == 0 {
		if err != nil {
			t.Fatalf("error = %v, want success", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("error = nil, want %s", want)
	}
	if got := connect.CodeOf(err); got != want {
		t.Fatalf("code = %s (%v), want %s", got, err, want)
	}
}

func createAccount(t *testing.T, p person, name string) *accountsv1.BillingAccount {
	t.Helper()
	resp, err := p.Client.CreateBillingAccount(ctx(), connect.NewRequest(&accountsv1.CreateBillingAccountRequest{Name: name}))
	if err != nil {
		t.Fatalf("CreateBillingAccount: %v", err)
	}
	return resp.Msg.GetBillingAccount()
}

func invite(t *testing.T, inviter person, accountID, addr string, role accountsv1.BillingAccountRole) *accountsv1.BillingAccountInvitation {
	t.Helper()
	resp, err := inviter.Client.CreateInvitation(ctx(), connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: accountID, Email: addr, Role: role,
	}))
	if err != nil {
		t.Fatalf("CreateInvitation: %v", err)
	}
	return resp.Msg.GetInvitation()
}

func accept(p person, token string) (*connect.Response[accountsv1.AcceptInvitationResponse], error) {
	return p.Client.AcceptInvitation(ctx(), connect.NewRequest(&accountsv1.AcceptInvitationRequest{InvitationToken: token}))
}

// join invites p with the role and accepts the invitation.
func join(t *testing.T, env *testenv.Env, inviter person, accountID string, p person, role accountsv1.BillingAccountRole) {
	t.Helper()
	invite(t, inviter, accountID, p.Email, role)
	if _, err := accept(p, env.InvitationToken(p.Email)); err != nil {
		t.Fatalf("AcceptInvitation: %v", err)
	}
}

// fixture is a billing account with an owner, an admin, two viewers, an
// outsider and one pending invitation.
type fixture struct {
	AccountID    string
	Owner        person
	Admin        person
	Viewer       person
	Viewer2      person
	Outsider     person
	InvitationID string
}

func newFixture(t *testing.T, env *testenv.Env) fixture {
	t.Helper()
	f := fixture{
		Owner: newPerson(env, "owner"), Admin: newPerson(env, "admin"), Viewer: newPerson(env, "viewer"),
		Viewer2: newPerson(env, "viewer2"), Outsider: newPerson(env, "outsider"),
	}
	f.AccountID = createAccount(t, f.Owner, "Fixture").GetBillingAccountId()
	join(t, env, f.Owner, f.AccountID, f.Admin, roleAdmin)
	join(t, env, f.Owner, f.AccountID, f.Viewer, roleViewer)
	join(t, env, f.Admin, f.AccountID, f.Viewer2, roleViewer)
	f.InvitationID = invite(t, f.Owner, f.AccountID, fmt.Sprintf("pending-%d@example.com", userSeq.Add(1)), roleViewer).GetInvitationId()
	return f
}

func (f fixture) person(role string) person {
	switch role {
	case "owner":
		return f.Owner
	case "admin":
		return f.Admin
	case "viewer":
		return f.Viewer
	default:
		return f.Outsider
	}
}

func TestRoleMatrix(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	const (
		ok   = connect.Code(0)
		perm = connect.CodePermissionDenied
		nf   = connect.CodeNotFound
		pre  = connect.CodeFailedPrecondition
	)
	type op func(f fixture, c accountsv1connect.BillingAccountServiceClient) error
	ops := []struct {
		name string
		run  op
		// want is the result for owner, admin, viewer and outsider.
		want [4]connect.Code
	}{
		{"GetBillingAccount", func(f fixture, c accountsv1connect.BillingAccountServiceClient) error {
			_, err := c.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: f.AccountID}))
			return err
		}, [4]connect.Code{ok, ok, ok, nf}},
		{"UpdateBillingAccount", func(f fixture, c accountsv1connect.BillingAccountServiceClient) error {
			_, err := c.UpdateBillingAccount(ctx(), connect.NewRequest(&accountsv1.UpdateBillingAccountRequest{BillingAccountId: f.AccountID, Name: "Renamed"}))
			return err
		}, [4]connect.Code{ok, ok, perm, nf}},
		{"DeleteBillingAccount", func(f fixture, c accountsv1connect.BillingAccountServiceClient) error {
			_, err := c.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
			return err
		}, [4]connect.Code{ok, perm, perm, nf}},
		{"CreateInvitation", func(f fixture, c accountsv1connect.BillingAccountServiceClient) error {
			_, err := c.CreateInvitation(ctx(), connect.NewRequest(&accountsv1.CreateInvitationRequest{BillingAccountId: f.AccountID, Email: "new@example.com", Role: roleViewer}))
			return err
		}, [4]connect.Code{ok, ok, perm, nf}},
		{"ListInvitations", func(f fixture, c accountsv1connect.BillingAccountServiceClient) error {
			_, err := c.ListInvitations(ctx(), connect.NewRequest(&accountsv1.ListInvitationsRequest{BillingAccountId: f.AccountID}))
			return err
		}, [4]connect.Code{ok, ok, perm, nf}},
		{"RevokeInvitation", func(f fixture, c accountsv1connect.BillingAccountServiceClient) error {
			_, err := c.RevokeInvitation(ctx(), connect.NewRequest(&accountsv1.RevokeInvitationRequest{BillingAccountId: f.AccountID, InvitationId: f.InvitationID}))
			return err
		}, [4]connect.Code{ok, ok, perm, nf}},
		{"ListMembers", func(f fixture, c accountsv1connect.BillingAccountServiceClient) error {
			_, err := c.ListMembers(ctx(), connect.NewRequest(&accountsv1.ListMembersRequest{BillingAccountId: f.AccountID}))
			return err
		}, [4]connect.Code{ok, ok, ok, nf}},
		{"UpdateMemberRole", func(f fixture, c accountsv1connect.BillingAccountServiceClient) error {
			_, err := c.UpdateMemberRole(ctx(), connect.NewRequest(&accountsv1.UpdateMemberRoleRequest{BillingAccountId: f.AccountID, UserId: f.Viewer2.ID, Role: roleAdmin}))
			return err
		}, [4]connect.Code{ok, ok, perm, nf}},
		{"RemoveMember other", func(f fixture, c accountsv1connect.BillingAccountServiceClient) error {
			_, err := c.RemoveMember(ctx(), connect.NewRequest(&accountsv1.RemoveMemberRequest{BillingAccountId: f.AccountID, UserId: f.Viewer2.ID}))
			return err
		}, [4]connect.Code{ok, ok, perm, nf}},
		{"RemoveMember admin", func(f fixture, c accountsv1connect.BillingAccountServiceClient) error {
			_, err := c.RemoveMember(ctx(), connect.NewRequest(&accountsv1.RemoveMemberRequest{BillingAccountId: f.AccountID, UserId: f.Admin.ID}))
			return err
		}, [4]connect.Code{ok, ok, perm, nf}},
		{"RemoveMember owner", func(f fixture, c accountsv1connect.BillingAccountServiceClient) error {
			_, err := c.RemoveMember(ctx(), connect.NewRequest(&accountsv1.RemoveMemberRequest{BillingAccountId: f.AccountID, UserId: f.Owner.ID}))
			return err
		}, [4]connect.Code{pre, pre, perm, nf}},
		{"TransferOwnership", func(f fixture, c accountsv1connect.BillingAccountServiceClient) error {
			_, err := c.TransferOwnership(ctx(), connect.NewRequest(&accountsv1.TransferOwnershipRequest{BillingAccountId: f.AccountID, UserId: f.Viewer2.ID}))
			return err
		}, [4]connect.Code{ok, perm, perm, nf}},
	}
	roles := []string{"owner", "admin", "viewer", "outsider"}
	for _, o := range ops {
		for i, role := range roles {
			t.Run(o.name+"/"+role, func(t *testing.T) {
				f := newFixture(t, env)
				wantCode(t, o.run(f, f.person(role).Client), o.want[i])
			})
		}
	}
	// Self-removal: the owner cannot leave; admins and viewers can.
	for role, want := range map[string]connect.Code{"owner": pre, "admin": ok, "viewer": ok, "outsider": nf} {
		t.Run("RemoveMember self/"+role, func(t *testing.T) {
			f := newFixture(t, env)
			p := f.person(role)
			_, err := p.Client.RemoveMember(ctx(), connect.NewRequest(&accountsv1.RemoveMemberRequest{BillingAccountId: f.AccountID, UserId: p.ID}))
			wantCode(t, err, want)
			if want == ok {
				_, err := p.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: f.AccountID}))
				wantCode(t, err, nf)
			}
		})
	}
}

func TestListBillingAccountsCreationTimePagination(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	alice := newPerson(env, "alice")
	bob := newPerson(env, "bob")

	const (
		rpc     = "ListBillingAccounts"
		a       = "01900000-0000-7000-8000-000000000001"
		b       = "01900000-0001-7000-8000-000000000001"
		c       = "01900000-0002-7000-8000-000000000001"
		deleted = "01900000-0003-7000-8000-000000000001"
		other   = "01900000-0004-7000-8000-000000000001"
	)
	earlier := time.Date(2026, time.January, 1, 0, 0, 0, 2000, time.UTC)
	later := earlier.Add(time.Microsecond)
	seed := func(id, userID string, created time.Time, deleteTime *time.Time) {
		t.Helper()
		if _, err := env.DB.Pool.Exec(ctx(), `WITH account AS (
			INSERT INTO billing_accounts (billing_account_id, name, create_time, update_time, delete_time)
			VALUES ($1, 'Account', $2, $2, $3)
			RETURNING billing_account_id
		)
		INSERT INTO billing_account_members (billing_account_id, user_id, role, create_time)
		SELECT billing_account_id, $4, 'owner', $2 FROM account`, id, created, deleteTime, userID); err != nil {
			t.Fatal(err)
		}
	}
	// Creation order is a, c (tied on time, ordered by ID), then b. The legacy
	// ID-only cursor After=a must resume in ID order (b, c), which differs from
	// creation order, so a time-sorted legacy query fails the test.
	seed(a, alice.ID, earlier, nil)
	seed(b, alice.ID, later, nil)
	seed(c, alice.ID, earlier, nil)
	seed(deleted, alice.ID, earlier, &later)
	seed(other, bob.ID, earlier, nil)

	type cursor struct {
		RPC   string `json:"r"`
		Scope string `json:"s"`
		ID    string `json:"a"`
		Time  int64  `json:"t,omitempty"`
	}
	encode := func(c cursor) string {
		body, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(body)
	}
	list := func(p person, token string) (*connect.Response[accountsv1.ListBillingAccountsResponse], error) {
		return p.Client.ListBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListBillingAccountsRequest{
			PageSize: 1, PageToken: token,
		}))
	}

	for _, tc := range []struct {
		name     string
		start    string
		want     []string
		wantTime int64
	}{
		{"fresh", "", []string{a, c, b}, earlier.UnixMicro()},
		{"legacy", encode(cursor{RPC: rpc, Scope: alice.ID, ID: a}), []string{b, c}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := tc.start
			if token != "" {
				_, err := list(bob, token)
				wantCode(t, err, connect.CodeInvalidArgument)
			}
			for i, id := range tc.want {
				page, err := list(alice, token)
				if err != nil {
					t.Fatalf("page %d: %v", i+1, err)
				}
				rows := page.Msg.GetBillingAccounts()
				if len(rows) != 1 || rows[0].GetBillingAccountId() != id {
					t.Fatalf("page %d: accounts = %v, want only %s", i+1, rows, id)
				}
				wantToken := ""
				if i+1 < len(tc.want) {
					wantToken = encode(cursor{RPC: rpc, Scope: alice.ID, ID: id, Time: tc.wantTime})
				}
				if token = page.Msg.GetNextPageToken(); token != wantToken {
					t.Fatalf("page %d: token = %q, want %q", i+1, token, wantToken)
				}
				if token != "" {
					_, err := list(bob, token)
					wantCode(t, err, connect.CodeInvalidArgument)
				}
			}
		})
	}

	for _, token := range []cursor{
		{RPC: "ListInvitations", Scope: alice.ID, ID: a, Time: later.UnixMicro()},
		{RPC: rpc, Scope: alice.ID, ID: "not-a-uuid", Time: later.UnixMicro()},
	} {
		_, err := list(alice, encode(token))
		wantCode(t, err, connect.CodeInvalidArgument)
	}
}

func TestCreateGetListBillingAccounts(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	alice := newPerson(env, "alice")
	bob := newPerson(env, "bob")

	created := createAccount(t, alice, "  Alice's account \t")
	if created.GetName() != "Alice's account" || created.GetCallerRole() != roleOwner || created.GetCreateTime() == nil {
		t.Fatalf("created = %v", created)
	}
	id := created.GetBillingAccountId()
	if id != strings.ToLower(id) {
		t.Fatalf("billing_account_id %q is not lowercase", id)
	}

	got, err := alice.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: strings.ToUpper(id)}))
	if err != nil {
		t.Fatalf("GetBillingAccount with an uppercase ID: %v", err)
	}
	if got.Msg.GetBillingAccount().GetBillingAccountId() != id || !got.Msg.GetBillingAccount().GetCreateTime().AsTime().Equal(created.GetCreateTime().AsTime()) {
		t.Fatalf("got = %v", got.Msg.GetBillingAccount())
	}

	_, err = alice.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: "not-a-uuid"}))
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = alice.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: "01900000-0000-4000-8000-000000000000"}))
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = alice.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: "01900000-0000-7000-8000-000000000000"}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = bob.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: id}))
	wantCode(t, err, connect.CodeNotFound)

	for _, name := range []string{"", "   ", strings.Repeat("a", 101), "bad\x07name", "line\nbreak"} {
		_, err := alice.Client.CreateBillingAccount(ctx(), connect.NewRequest(&accountsv1.CreateBillingAccountRequest{Name: name}))
		wantCode(t, err, connect.CodeInvalidArgument)
	}
	// 100 code points of a multi-byte character are valid.
	createAccount(t, bob, strings.Repeat("가", 100))

	ids := []string{id}
	for i := range 4 {
		ids = append(ids, createAccount(t, alice, fmt.Sprintf("Account %d", i)).GetBillingAccountId())
	}
	// Pages of 2 return every account in creation order.
	var listed []string
	token := ""
	pageSizes := []int{2, 2, 1}
	for page, wantSize := range pageSizes {
		resp, err := alice.Client.ListBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListBillingAccountsRequest{PageSize: 2, PageToken: token}))
		if err != nil {
			t.Fatalf("ListBillingAccounts(2) page %d: %v", page+1, err)
		}
		accounts := resp.Msg.GetBillingAccounts()
		if len(accounts) != wantSize {
			t.Fatalf("ListBillingAccounts(2) page %d has %d accounts, want %d", page+1, len(accounts), wantSize)
		}
		for _, a := range accounts {
			if a.GetCallerRole() != roleOwner {
				t.Fatalf("caller_role = %v", a.GetCallerRole())
			}
			listed = append(listed, a.GetBillingAccountId())
		}
		token = resp.Msg.GetNextPageToken()
		wantToken := page < len(pageSizes)-1
		if (token != "") != wantToken {
			t.Fatalf("ListBillingAccounts(2) page %d has next page token = %t, want %t", page+1, token != "", wantToken)
		}
		if wantToken {
			// Another caller cannot use the token.
			_, err = bob.Client.ListBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListBillingAccountsRequest{PageToken: token}))
			wantCode(t, err, connect.CodeInvalidArgument)
		}
	}
	if strings.Join(listed, ",") != strings.Join(ids, ",") {
		t.Fatalf("listed %v, want %v", listed, ids)
	}
	_, err = alice.Client.ListBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListBillingAccountsRequest{PageSize: -1}))
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = alice.Client.ListBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListBillingAccountsRequest{PageToken: "garbage"}))
	wantCode(t, err, connect.CodeInvalidArgument)

	for i := range 196 {
		ids = append(ids, createAccount(t, alice, fmt.Sprintf("Extra account %d", i)).GetBillingAccountId())
	}
	// A request above the cap returns 200 accounts and leaves the last account for the next page.
	token = ""
	for page, wantIDs := range [][]string{ids[:200], ids[200:]} {
		resp, err := alice.Client.ListBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListBillingAccountsRequest{PageSize: 500, PageToken: token}))
		if err != nil {
			t.Fatalf("ListBillingAccounts(500) page %d: %v", page+1, err)
		}
		accounts := resp.Msg.GetBillingAccounts()
		if len(accounts) != len(wantIDs) {
			t.Fatalf("ListBillingAccounts(500) page %d has %d accounts, want %d", page+1, len(accounts), len(wantIDs))
		}
		for i, account := range accounts {
			if gotID := account.GetBillingAccountId(); gotID != wantIDs[i] {
				t.Fatalf("ListBillingAccounts(500) page %d account %d ID = %q, want %q", page+1, i+1, gotID, wantIDs[i])
			}
		}
		token = resp.Msg.GetNextPageToken()
		wantToken := page == 0
		if (token != "") != wantToken {
			t.Fatalf("ListBillingAccounts(500) page %d has next page token = %t, want %t", page+1, token != "", wantToken)
		}
	}

	renamed, err := alice.Client.UpdateBillingAccount(ctx(), connect.NewRequest(&accountsv1.UpdateBillingAccountRequest{BillingAccountId: id, Name: " New name "}))
	if err != nil || renamed.Msg.GetBillingAccount().GetName() != "New name" {
		t.Fatalf("UpdateBillingAccount = %v, %v", renamed, err)
	}
	_, err = alice.Client.UpdateBillingAccount(ctx(), connect.NewRequest(&accountsv1.UpdateBillingAccountRequest{BillingAccountId: id, Name: ""}))
	wantCode(t, err, connect.CodeInvalidArgument)
}

func TestInvitationAcceptance(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	invitee := newPerson(env, "invitee")
	other := newPerson(env, "other")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()

	before := len(env.Email.Messages())
	// The inviter enters the address in another letter case.
	inv := invite(t, owner, accountID, "  "+strings.ToUpper(invitee.Email)+" ", roleAdmin)
	if inv.GetState() != accountsv1.InvitationState_INVITATION_STATE_PENDING || inv.GetEmail() != strings.ToUpper(invitee.Email) ||
		inv.GetRole() != roleAdmin || inv.GetInviterUserId() != owner.ID {
		t.Fatalf("invitation = %v", inv)
	}
	if got := inv.GetExpireTime().AsTime().Sub(inv.GetCreateTime().AsTime()); got != 7*24*time.Hour {
		t.Fatalf("lifetime = %v, want 7 days", got)
	}
	msgs := env.Email.Messages()[before:]
	if len(msgs) != 1 {
		t.Fatalf("%d invitation emails, want exactly 1", len(msgs))
	}
	msg := msgs[0]
	if msg.To != strings.ToUpper(invitee.Email) || msg.Kind != "invitation" || msg.IdempotencyKey != "invitation/"+inv.GetInvitationId() {
		t.Fatalf("email = %+v", msg)
	}
	token := env.InvitationToken(strings.ToUpper(invitee.Email))
	if !strings.HasPrefix(token, "bai_") || len(token) != 4+43 {
		t.Fatalf("token %q has the wrong format", token)
	}
	if !strings.Contains(msg.Text, testenv.WebOrigin+"/billing/invitations/accept#token="+token) {
		t.Fatalf("email text misses the link: %s", msg.Text)
	}
	// The response never carries the token.
	if strings.Contains(inv.String(), token) {
		t.Fatal("the CreateInvitation response contains the token")
	}

	// Another signed-in user cannot accept; the invitation stays pending.
	_, err := accept(other, token)
	wantCode(t, err, connect.CodePermissionDenied)
	list, err := owner.Client.ListInvitations(ctx(), connect.NewRequest(&accountsv1.ListInvitationsRequest{BillingAccountId: accountID}))
	if err != nil || len(list.Msg.GetInvitations()) != 1 {
		t.Fatalf("ListInvitations after the rejected accept = %v, %v", list, err)
	}

	// The invited user accepts and gets the invited role.
	resp, err := accept(invitee, token)
	if err != nil {
		t.Fatalf("AcceptInvitation: %v", err)
	}
	if resp.Msg.GetBillingAccount().GetCallerRole() != roleAdmin || resp.Msg.GetMember().GetRole() != roleAdmin ||
		resp.Msg.GetMember().GetUserId() != invitee.ID || resp.Msg.GetMember().GetDisplayName() != "Name of "+invitee.ID {
		t.Fatalf("AcceptInvitation = %v", resp.Msg)
	}
	got, err := invitee.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: accountID}))
	if err != nil || got.Msg.GetBillingAccount().GetCallerRole() != roleAdmin {
		t.Fatalf("GetBillingAccount as the new member = %v, %v", got, err)
	}

	// A reused invitation fails, also for the user who accepted it.
	_, err = accept(invitee, token)
	wantCode(t, err, connect.CodeFailedPrecondition)
	_, err = accept(other, token)
	wantCode(t, err, connect.CodeFailedPrecondition)

	// Unknown and malformed tokens.
	_, err = accept(invitee, "bai_"+strings.Repeat("A", 43))
	wantCode(t, err, connect.CodeNotFound)
	_, err = accept(invitee, "nonsense")
	wantCode(t, err, connect.CodeNotFound)
	_, err = accept(invitee, "")
	wantCode(t, err, connect.CodeInvalidArgument)

	// An existing member gets already_exists, and the invitation stays
	// pending.
	invite(t, owner, accountID, invitee.Email, roleViewer)
	second := env.InvitationToken(invitee.Email)
	_, err = accept(invitee, second)
	wantCode(t, err, connect.CodeAlreadyExists)
	list, err = owner.Client.ListInvitations(ctx(), connect.NewRequest(&accountsv1.ListInvitationsRequest{BillingAccountId: accountID}))
	if err != nil || len(list.Msg.GetInvitations()) != 1 {
		t.Fatalf("ListInvitations after already_exists = %v, %v", list, err)
	}

	// The invited user's Logto account without the primary email cannot
	// accept, and an unreadable profile is unavailable.
	late := newPerson(env, "late")
	invite(t, owner, accountID, late.Email, roleViewer)
	lateToken := env.InvitationToken(late.Email)
	env.Directory.SetErr(errors.New("logto down"))
	_, err = accept(late, lateToken)
	wantCode(t, err, connect.CodeUnavailable)
	env.Directory.SetErr(nil)
	unknown := env.Client(env.Issuer.UserToken(t, "not-in-logto"))
	_, err = unknown.AcceptInvitation(ctx(), connect.NewRequest(&accountsv1.AcceptInvitationRequest{InvitationToken: lateToken}))
	wantCode(t, err, connect.CodePermissionDenied)

	// An expired invitation fails.
	env.Clock.Advance(7*24*time.Hour + time.Second)
	_, err = accept(late, lateToken)
	wantCode(t, err, connect.CodeFailedPrecondition)
	list, err = owner.Client.ListInvitations(ctx(), connect.NewRequest(&accountsv1.ListInvitationsRequest{BillingAccountId: accountID}))
	if err != nil || len(list.Msg.GetInvitations()) != 0 {
		t.Fatalf("ListInvitations after expiry = %v, %v", list, err)
	}
	// After expiry, the same address can be invited again.
	invite(t, owner, accountID, late.Email, roleViewer)
	if _, err := accept(late, env.InvitationToken(late.Email)); err != nil {
		t.Fatalf("AcceptInvitation of the new invitation: %v", err)
	}
}

// TestInvitationTokenHelperIgnoresOtherEmails covers the InvitationToken test
// helper: a later billing notice to the same address, whose body holds the
// "#token=" marker, must not hide or replace the token of the newest
// invitation.
func TestInvitationTokenHelperIgnoresOtherEmails(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	invitee := newPerson(env, "invitee")
	accountID := createAccount(t, owner, "Acme").GetBillingAccountId()
	invite(t, owner, accountID, invitee.Email, roleViewer)
	token := env.InvitationToken(invitee.Email)
	if !strings.HasPrefix(token, "bai_") || len(token) != 4+43 {
		t.Fatalf("token %q has the wrong format", token)
	}

	// A later billing notice to the same address comes after the invitation.
	notice, err := email.NoticeMessage(email.Notice{
		Kind:               email.KindLowBalance,
		BillingAccountID:   accountID,
		BillingAccountName: "Acme",
		To:                 invitee.Email,
		Link:               email.BillingAccountPath(testenv.WebOrigin, accountID),
		Lines:              []string{"Your balance is low. #token=bai_forged"},
		IdempotencyKey:     "low_balance/" + accountID + "/helper",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Email.Send(ctx(), notice); err != nil {
		t.Fatal(err)
	}
	if got := env.InvitationToken(invitee.Email); got != token {
		t.Fatalf("token after a billing notice = %q, want %q", got, token)
	}

	// The newest invitation to the address wins over the older one.
	secondID := createAccount(t, owner, "Second").GetBillingAccountId()
	invite(t, owner, secondID, invitee.Email, roleAdmin)
	newest := env.InvitationToken(invitee.Email)
	if newest == token || !strings.HasPrefix(newest, "bai_") || len(newest) != 4+43 {
		t.Fatalf("newest token = %q, previous %q", newest, token)
	}
	if _, err := accept(invitee, newest); err != nil {
		t.Fatalf("AcceptInvitation with the newest token: %v", err)
	}
}

// TestInvitationTokenHelperIgnoresMarkerInAccountName covers a billing
// account name that holds the "#token=" marker: the invitation email shows
// the name before the acceptance link, and the helper must still return the
// token of the link.
func TestInvitationTokenHelperIgnoresMarkerInAccountName(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	invitee := newPerson(env, "invitee")
	accountID := createAccount(t, owner, "Acme #token=bai_forged").GetBillingAccountId()
	invite(t, owner, accountID, invitee.Email, roleViewer)
	token := env.InvitationToken(invitee.Email)
	if !strings.HasPrefix(token, "bai_") || len(token) != 4+43 || strings.Contains(token, "forged") {
		t.Fatalf("token %q is not the link token", token)
	}
	if _, err := accept(invitee, token); err != nil {
		t.Fatalf("AcceptInvitation: %v", err)
	}
}

func TestInvitationRules(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()

	for _, tc := range []struct {
		email string
		role  accountsv1.BillingAccountRole
	}{
		{"", roleViewer},
		{"no-at-sign", roleViewer},
		{"a@", roleViewer},
		{"@b", roleViewer},
		{"Name <a@example.com>", roleViewer},
		{"a b@example.com", roleViewer},
		{strings.Repeat("a", 250) + "@b.co", roleViewer},
		{"ok@example.com", roleOwner},
		{"ok@example.com", accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_UNSPECIFIED},
	} {
		_, err := owner.Client.CreateInvitation(ctx(), connect.NewRequest(&accountsv1.CreateInvitationRequest{
			BillingAccountId: accountID, Email: tc.email, Role: tc.role,
		}))
		wantCode(t, err, connect.CodeInvalidArgument)
	}
	if n := len(env.Email.Messages()); n != 0 {
		t.Fatalf("%d emails for invalid invitations", n)
	}

	// Duplicate pending invitations differ only in letter case.
	first := invite(t, owner, accountID, "dup@example.com", roleViewer)
	_, err := owner.Client.CreateInvitation(ctx(), connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: accountID, Email: "DUP@example.com", Role: roleAdmin,
	}))
	wantCode(t, err, connect.CodeAlreadyExists)
	if n := len(env.Email.Messages()); n != 1 {
		t.Fatalf("%d emails, want 1", n)
	}

	// A failed delivery leaves no pending invitation: the invitation is
	// revoked, so the list below does not show it and the address can be
	// invited again.
	env.Email.SetErr(errors.New("resend down"))
	_, err = owner.Client.CreateInvitation(ctx(), connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: accountID, Email: "undelivered@example.com", Role: roleViewer,
	}))
	wantCode(t, err, connect.CodeUnavailable)
	env.Email.SetErr(nil)

	// Newest first, pending only, paginated.
	second := invite(t, owner, accountID, "second@example.com", roleAdmin)
	third := invite(t, owner, accountID, "third@example.com", roleViewer)
	want := []string{third.GetInvitationId(), second.GetInvitationId(), first.GetInvitationId()}
	var ids []string
	token := ""
	seenTokens := make(map[string]struct{})
	for page := 1; page <= len(want); page++ {
		resp, err := owner.Client.ListInvitations(ctx(), connect.NewRequest(&accountsv1.ListInvitationsRequest{BillingAccountId: accountID, PageSize: 1, PageToken: token}))
		if err != nil {
			t.Fatalf("ListInvitations page %d: %v", page, err)
		}
		invitations := resp.Msg.GetInvitations()
		if len(invitations) != 1 {
			t.Fatalf("ListInvitations page %d returned %d invitations, want 1", page, len(invitations))
		}
		ids = append(ids, invitations[0].GetInvitationId())
		if token = resp.Msg.GetNextPageToken(); token == "" {
			break
		}
		if _, seen := seenTokens[token]; seen {
			t.Fatalf("ListInvitations page %d returned a repeated continuation token", page)
		}
		if page == len(want) {
			t.Fatalf("ListInvitations page %d returned a continuation token at the page limit", page)
		}
		seenTokens[token] = struct{}{}
	}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("ListInvitations = %v, want %v", ids, want)
	}

	revoked, err := owner.Client.RevokeInvitation(ctx(), connect.NewRequest(&accountsv1.RevokeInvitationRequest{BillingAccountId: accountID, InvitationId: second.GetInvitationId()}))
	if err != nil || revoked.Msg.GetInvitation().GetState() != accountsv1.InvitationState_INVITATION_STATE_REVOKED {
		t.Fatalf("RevokeInvitation = %v, %v", revoked, err)
	}
	_, err = owner.Client.RevokeInvitation(ctx(), connect.NewRequest(&accountsv1.RevokeInvitationRequest{BillingAccountId: accountID, InvitationId: second.GetInvitationId()}))
	wantCode(t, err, connect.CodeFailedPrecondition)
	_, err = owner.Client.RevokeInvitation(ctx(), connect.NewRequest(&accountsv1.RevokeInvitationRequest{BillingAccountId: accountID, InvitationId: "01900000-0000-7000-8000-000000000000"}))
	wantCode(t, err, connect.CodeNotFound)
	secondUser := newPerson(env, "second")
	env.Directory.Set(secondUser.ID, directoryUser("second@example.com"))
	_, err = accept(secondUser, env.InvitationToken("second@example.com"))
	wantCode(t, err, connect.CodeFailedPrecondition)

	// An invitation of another billing account is not found.
	otherAccount := createAccount(t, owner, "Other").GetBillingAccountId()
	_, err = owner.Client.RevokeInvitation(ctx(), connect.NewRequest(&accountsv1.RevokeInvitationRequest{BillingAccountId: otherAccount, InvitationId: third.GetInvitationId()}))
	wantCode(t, err, connect.CodeNotFound)
}

// auditRecordCount counts the billing_audit_event log records of kind in logs.
// It matches the decoded msg and kind attributes, so the count does not depend
// on the order of the JSON fields. Lines that are not JSON objects are not
// audit records and are skipped.
func auditRecordCount(logs string, kind api.AuditKind) int {
	records, _ := decodeAuditLogRecords(logs, kind)
	return len(records)
}

// auditLogRecords returns the billing_audit_event log records of kind in logs,
// decoded to their attributes, in log order.
func auditLogRecords(t *testing.T, logs string, kind api.AuditKind) []map[string]any {
	t.Helper()
	records, err := decodeAuditLogRecords(logs, kind)
	if err != nil {
		t.Fatalf("decode log record: %v", err)
	}
	return records
}

// decodeAuditLogRecords decodes every JSON line of logs and returns the
// billing_audit_event records of kind. It returns the first decode error
// together with the records found on the lines that decoded.
func decodeAuditLogRecords(logs string, kind api.AuditKind) ([]map[string]any, error) {
	var records []map[string]any
	var firstErr error
	for line := range strings.SplitSeq(logs, "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if record["msg"] == "billing_audit_event" && record["kind"] == string(kind) {
			records = append(records, record)
		}
	}
	return records, firstErr
}

// auditRowCount counts the stored audit events of kind for the billing
// account.
func auditRowCount(t *testing.T, env *testenv.Env, accountID string, kind api.AuditKind) int {
	t.Helper()
	n, err := queryAuditRowCount(env, accountID, kind)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func queryAuditRowCount(env *testenv.Env, accountID string, kind api.AuditKind) (int, error) {
	var n int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_audit_events
		WHERE billing_account_id = $1 AND kind = $2`, accountID, string(kind)).Scan(&n); err != nil {
		return 0, fmt.Errorf("count audit events: %w", err)
	}
	return n, nil
}

// invitationRows returns the stored invitations of the billing account as
// "<email>=<state>" in creation order, where the state is pending, revoked or
// accepted.
func invitationRows(t *testing.T, env *testenv.Env, accountID string) []string {
	t.Helper()
	rows, err := queryInvitationRows(env, accountID)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func queryInvitationRows(env *testenv.Env, accountID string) ([]string, error) {
	rows, err := env.DB.Pool.Query(ctx(), `SELECT email || '=' || CASE
			WHEN accept_time IS NOT NULL THEN 'accepted'
			WHEN revoke_time IS NOT NULL THEN 'revoked' ELSE 'pending' END
		FROM billing_account_invitations WHERE billing_account_id = $1 ORDER BY invitation_id`, accountID)
	if err != nil {
		return nil, fmt.Errorf("read invitations: %w", err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read invitations: %w", err)
	}
	return got, nil
}

// An audit event is logged only after its transaction committed. The
// invitation_created event is stored with the invitation, before the email is
// sent, so a failed send, which revokes the invitation, leaves the creation
// record and row and then the revocation with its reason.
func TestInvitationCreateFailureAuditsCreationThenRevocation(t *testing.T) {
	t.Parallel()
	var keys []string
	var keysMu sync.Mutex
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keysMu.Lock()
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		firstSend := len(keys) == 1
		keysMu.Unlock()
		if firstSend {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"name":"validation_error","message":"provider-only-text: undelivered@example.com"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"invitation-email"}`))
	}))
	defer provider.Close()
	env := testenv.NewWithResend(t, provider.URL)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()

	_, err := owner.Client.CreateInvitation(ctx(), connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: accountID, Email: "undelivered@example.com", Role: roleViewer,
	}))
	wantCode(t, err, connect.CodeUnavailable)

	logs := env.Logs.String()
	if !strings.Contains(logs, `"msg":"invitation_email_failed"`) {
		t.Errorf("no invitation_email_failed record:\n%s", logs)
	}
	if n := auditRecordCount(logs, api.AuditInvitationCreated); n != 1 {
		t.Errorf("%d invitation_created audit records after a failed send, want 1", n)
	}
	if n := auditRowCount(t, env, accountID, api.AuditInvitationCreated); n != 1 {
		t.Errorf("%d invitation_created audit rows after a failed send, want 1", n)
	}
	if n := auditRecordCount(logs, api.AuditInvitationRevoked); n != 1 {
		t.Errorf("%d invitation_revoked audit records after a failed send, want 1", n)
	}
	if n := auditRowCount(t, env, accountID, api.AuditInvitationRevoked); n != 1 {
		t.Errorf("%d invitation_revoked audit rows after a failed send, want 1", n)
	}
	if revoked := auditLogRecords(t, logs, api.AuditInvitationRevoked); len(revoked) != 1 || revoked[0]["reason"] != "delivery_failed" {
		t.Errorf("invitation_revoked log records after a failed send = %v, want one with reason delivery_failed", revoked)
	}
	// The counts above prove that both records exist. The creation record must
	// also come first.
	createdAt := strings.Index(logs, `"msg":"billing_audit_event","kind":"`+string(api.AuditInvitationCreated)+`"`)
	revokedAt := strings.Index(logs, `"msg":"billing_audit_event","kind":"`+string(api.AuditInvitationRevoked)+`"`)
	if createdAt > revokedAt {
		t.Errorf("invitation_revoked was logged before invitation_created:\n%s", logs)
	}
	var reason string
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT details->>'reason' FROM billing_audit_events
		WHERE billing_account_id = $1 AND kind = $2`, accountID, string(api.AuditInvitationRevoked)).Scan(&reason); err != nil || reason != "delivery_failed" {
		t.Errorf("revocation reason = %q, %v, want delivery_failed", reason, err)
	}
	if got := invitationRows(t, env, accountID); strings.Join(got, ",") != "undelivered@example.com=revoked" {
		t.Errorf("invitations after a failed send = %v, want one revoked", got)
	}
	if strings.Contains(logs, "provider-only-text") || strings.Contains(logs, "billing_email_sent") || !strings.Contains(logs, `"error_kind":"provider"`) {
		t.Error("explicit rejection should log only a provider failure")
	}

	// The retry succeeds and logs one more creation record, with the new
	// invitation.
	inv := invite(t, owner, accountID, "undelivered@example.com", roleViewer)
	keysMu.Lock()
	defer keysMu.Unlock()
	if len(keys) != 2 {
		t.Fatalf("provider requests = %d, want 2", len(keys))
	}
	firstKey, nextKey := keys[0], keys[1]
	if !strings.HasPrefix(firstKey, "invitation/") || firstKey == nextKey || nextKey != "invitation/"+inv.GetInvitationId() {
		t.Fatalf("unexpected provider keys %q and %q", firstKey, nextKey)
	}
	logs = env.Logs.String()
	if !strings.Contains(logs, `"resend_email_id":"invitation-email"`) || strings.Contains(logs, "undelivered@example.com") {
		t.Error("success should identify the provider email and omit the recipient")
	}
	if n := auditRecordCount(logs, api.AuditInvitationCreated); n != 2 {
		t.Fatalf("%d invitation_created audit records after a successful retry, want 2", n)
	}
	if !strings.Contains(logs, `"invitation_id":"`+inv.GetInvitationId()+`"`) {
		t.Errorf("no audit record carries invitation_id %s", inv.GetInvitationId())
	}
	if n := auditRowCount(t, env, accountID, api.AuditInvitationCreated); n != 2 {
		t.Errorf("%d invitation_created audit rows, want 2", n)
	}
}

// The email is sent after the invitation committed, a transient send failure is
// recovered by inviting again, each invitation ID gets one email, and the
// recipient of the delivered invitation can accept it.
func TestInvitationDeliveryAfterCommit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	guest := newPerson(env, "guest")
	env.Directory.Set(guest.ID, directoryUser("guest@example.com"))

	// At the time of the send, the invitation is committed and visible from
	// another connection, and its creation is audited already.
	type sendResult struct {
		called        bool
		invitations   []string
		creationCount int
		err           error
	}
	var hookMu sync.Mutex
	var hookResult sendResult
	env.Email.SetOnSend(func(email.Message) {
		result := sendResult{called: true}
		result.invitations, result.err = queryInvitationRows(env, accountID)
		if result.err == nil {
			result.creationCount, result.err = queryAuditRowCount(env, accountID, api.AuditInvitationCreated)
		}
		hookMu.Lock()
		hookResult = result
		hookMu.Unlock()
	})
	snapshot := func() sendResult {
		hookMu.Lock()
		defer hookMu.Unlock()
		return hookResult
	}
	env.Email.SetErr(errors.New("resend down"))
	_, err := owner.Client.CreateInvitation(ctx(), connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: accountID, Email: "guest@example.com", Role: roleViewer,
	}))
	wantCode(t, err, connect.CodeUnavailable)
	if snapshot().called {
		t.Fatal("the send hook ran during the forced send failure")
	}
	env.Email.SetErr(nil)

	// Transient failure, then recovery: the address can be invited again.
	invite(t, owner, accountID, "guest@example.com", roleViewer)
	result := snapshot()
	if result.err != nil {
		t.Fatalf("send hook: %v", result.err)
	}
	if !result.called {
		t.Fatal("the send hook did not run during the retry")
	}
	if got := strings.Join(result.invitations, ","); got != "guest@example.com=revoked,guest@example.com=pending" {
		t.Errorf("invitations visible at the send = %v, want the revoked one and the committed pending one", result.invitations)
	}
	// The revoked invitation and the pending one each have a creation event.
	if result.creationCount != 2 {
		t.Errorf("%d invitation_created rows at the send, want 2", result.creationCount)
	}
	if n := auditRowCount(t, env, accountID, api.AuditInvitationCreated); n != 2 {
		t.Errorf("%d invitation_created rows after the send, want 2", n)
	}

	// One email for one invitation ID, with that ID in the idempotency key.
	msgs := env.Email.Messages()
	if len(msgs) != 1 {
		t.Fatalf("%d emails, want 1", len(msgs))
	}
	var pendingID string
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT invitation_id::text FROM billing_account_invitations
		WHERE billing_account_id = $1 AND revoke_time IS NULL`, accountID).Scan(&pendingID); err != nil {
		t.Fatalf("read the pending invitation: %v", err)
	}
	if msgs[0].IdempotencyKey != "invitation/"+pendingID {
		t.Errorf("idempotency key = %q, want invitation/%s", msgs[0].IdempotencyKey, pendingID)
	}

	// The recipient accepts the delivered invitation.
	if _, err := accept(guest, env.InvitationToken("guest@example.com")); err != nil {
		t.Fatalf("AcceptInvitation of the delivered invitation: %v", err)
	}
	if got := invitationRows(t, env, accountID); strings.Join(got, ",") != "guest@example.com=revoked,guest@example.com=accepted" {
		t.Errorf("invitations = %v, want the revoked one and the accepted one", got)
	}
}

// A transaction that fails to commit the invitation sends no email and creates
// nothing.
func TestInvitationCommitFailureSendsNoEmail(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()

	// A constraint trigger that fires at commit fails the transaction after
	// every statement of the handler succeeded, like a failed commit.
	for _, stmt := range []string{
		`CREATE FUNCTION fail_invitation_commit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'forced commit failure'; END $$`,
		`CREATE CONSTRAINT TRIGGER fail_invitation_commit AFTER INSERT ON billing_account_invitations
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_invitation_commit()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx(), stmt); err != nil {
			t.Fatalf("install the failing trigger: %v", err)
		}
	}
	offset := len(env.Logs.String())
	_, err := owner.Client.CreateInvitation(ctx(), connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: accountID, Email: "rolledback@example.com", Role: roleViewer,
	}))
	wantCode(t, err, connect.CodeInternal)
	// Internal also results from an earlier failing statement, so require the
	// logged cause to be the trigger that only fires at commit.
	if logs := env.Logs.String()[offset:]; !internalFailureLogged(logs, "create_invitation", "forced commit failure") {
		t.Fatalf("the call did not fail on the forced commit failure: %s", logs)
	}
	if n := len(env.Email.Messages()); n != 0 {
		t.Errorf("%d emails after a failed commit, want 0", n)
	}
	if got := invitationRows(t, env, accountID); len(got) != 0 {
		t.Errorf("invitations after a failed commit = %v, want none", got)
	}
	if n := auditRowCount(t, env, accountID, api.AuditInvitationCreated); n != 0 {
		t.Errorf("%d invitation_created rows after a failed commit, want 0", n)
	}
	// The handler logs the audit event only after the commit succeeds.
	if n := auditRecordCount(env.Logs.String(), api.AuditInvitationCreated); n != 0 {
		t.Errorf("%d invitation_created audit log records after a failed commit, want 0", n)
	}
}

// internalFailureLogged reports whether logs hold an rpc_internal_error record
// of operation whose error text contains marker.
func internalFailureLogged(logs, operation, marker string) bool {
	for line := range strings.SplitSeq(logs, "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) != nil {
			continue
		}
		errText, _ := record["error"].(string)
		if record["msg"] == "rpc_internal_error" && record["operation"] == operation && strings.Contains(errText, marker) {
			return true
		}
	}
	return false
}

// A failure before the commit must not satisfy the commit-phase assertion.
func TestInternalFailureLogged(t *testing.T) {
	t.Parallel()
	record := func(msg, op, errText string) string {
		b, _ := json.Marshal(map[string]any{"msg": msg, "operation": op, "error": errText})
		return string(b) + "\n"
	}
	const marker = "forced commit failure"
	for _, tc := range []struct {
		name string
		logs string
		want bool
	}{
		{"matching record", "not json\n" + record("rpc_internal_error", "create_invitation", "ERROR: "+marker), true},
		{"earlier statement failure", record("rpc_internal_error", "create_invitation", "insert invitation: connection reset"), false},
		{"other operation", record("rpc_internal_error", "revoke_invitation", marker), false},
		{"other message", record("billing_audit_event", "create_invitation", marker), false},
		{"no record", "", false},
	} {
		if got := internalFailureLogged(tc.logs, "create_invitation", marker); got != tc.want {
			t.Errorf("%s: internalFailureLogged = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// failCommitOfAudit makes every transaction that inserts an audit event of kind
// fail at commit, after the event is staged, and returns a function that
// removes the fault.
func failCommitOfAudit(t *testing.T, env *testenv.Env, kind api.AuditKind) (restore func()) {
	t.Helper()
	exec := func(stmt string) {
		t.Helper()
		if _, err := env.DB.Pool.Exec(ctx(), stmt); err != nil {
			t.Fatalf("change the failing trigger: %v", err)
		}
	}
	exec(`CREATE OR REPLACE FUNCTION fail_audit_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'forced audit commit failure'; END $$`)
	exec(fmt.Sprintf(`CREATE CONSTRAINT TRIGGER fail_audit_commit AFTER INSERT ON billing_audit_events
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.kind = '%s') EXECUTE FUNCTION fail_audit_commit()`, kind))
	return func() {
		t.Helper()
		exec(`DROP TRIGGER fail_audit_commit ON billing_audit_events`)
	}
}

// Handlers that commit write one billing_audit_event record per change, and
// none for a call that changes nothing, is denied or fails to commit.
func TestAuditEventsLoggedAfterCommit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	rename := func(c person, name string) error {
		_, err := c.Client.UpdateBillingAccount(ctx(), connect.NewRequest(&accountsv1.UpdateBillingAccountRequest{BillingAccountId: f.AccountID, Name: name}))
		return err
	}
	setRole := func(c person, role accountsv1.BillingAccountRole) error {
		_, err := c.Client.UpdateMemberRole(ctx(), connect.NewRequest(&accountsv1.UpdateMemberRoleRequest{BillingAccountId: f.AccountID, UserId: f.Viewer2.ID, Role: role}))
		return err
	}
	count := func(kind api.AuditKind) int { return auditRecordCount(env.Logs.String(), kind) }
	// failedCommit runs call with its commit failing and requires that it
	// leaves no audit row and no audit log record of kind.
	failedCommit := func(kind api.AuditKind, call func() error) {
		t.Helper()
		restore := failCommitOfAudit(t, env, kind)
		offset := len(env.Logs.String())
		wantCode(t, call(), connect.CodeInternal)
		logs := env.Logs.String()[offset:]
		if !strings.Contains(logs, "forced audit commit failure") {
			t.Fatalf("the call did not fail on the forced commit failure: %s", logs)
		}
		if n := count(kind); n != 0 {
			t.Fatalf("%d %s records after a failed commit, want 0", n, kind)
		}
		if n := auditRowCount(t, env, f.AccountID, kind); n != 0 {
			t.Fatalf("%d %s rows after a failed commit, want 0", n, kind)
		}
		restore()
	}
	accountName := func() string {
		t.Helper()
		var name string
		if err := env.DB.Pool.QueryRow(ctx(), `SELECT name FROM billing_accounts WHERE billing_account_id = $1`, f.AccountID).Scan(&name); err != nil {
			t.Fatalf("read the account name: %v", err)
		}
		return name
	}
	memberRole := func() string {
		t.Helper()
		var role string
		if err := env.DB.Pool.QueryRow(ctx(), `SELECT role FROM billing_account_members WHERE billing_account_id = $1 AND user_id = $2`,
			f.AccountID, f.Viewer2.ID).Scan(&role); err != nil {
			t.Fatalf("read the member role: %v", err)
		}
		return role
	}

	failedCommit(api.AuditBillingAccountRenamed, func() error { return rename(f.Owner, "Renamed") })
	if got := accountName(); got != "Fixture" {
		t.Fatalf("account name after a failed commit = %q, want %q", got, "Fixture")
	}
	if err := rename(f.Owner, "Renamed"); err != nil {
		t.Fatalf("UpdateBillingAccount: %v", err)
	}
	if n := count(api.AuditBillingAccountRenamed); n != 1 {
		t.Fatalf("%d billing_account_renamed records after a rename, want 1", n)
	}
	// The same name changes nothing and logs nothing.
	if err := rename(f.Owner, "Renamed"); err != nil {
		t.Fatalf("UpdateBillingAccount: %v", err)
	}
	// A viewer is denied before any change.
	wantCode(t, rename(f.Viewer, "Denied"), connect.CodePermissionDenied)
	if n := count(api.AuditBillingAccountRenamed); n != 1 {
		t.Fatalf("%d billing_account_renamed records after a no-op and a denied call, want 1", n)
	}
	if n := auditRowCount(t, env, f.AccountID, api.AuditBillingAccountRenamed); n != 1 {
		t.Fatalf("%d billing_account_renamed rows, want 1", n)
	}

	failedCommit(api.AuditMemberRoleChanged, func() error { return setRole(f.Owner, roleAdmin) })
	if got := memberRole(); got != "viewer" {
		t.Fatalf("member role after a failed commit = %q, want %q", got, "viewer")
	}
	if err := setRole(f.Owner, roleAdmin); err != nil {
		t.Fatalf("UpdateMemberRole: %v", err)
	}
	if n := count(api.AuditMemberRoleChanged); n != 1 {
		t.Fatalf("%d member_role_changed records after a role change, want 1", n)
	}
	if err := setRole(f.Owner, roleAdmin); err != nil {
		t.Fatalf("UpdateMemberRole: %v", err)
	}
	wantCode(t, setRole(f.Viewer, roleViewer), connect.CodePermissionDenied)
	if n := count(api.AuditMemberRoleChanged); n != 1 {
		t.Fatalf("%d member_role_changed records, want 1", n)
	}
	if n := auditRowCount(t, env, f.AccountID, api.AuditMemberRoleChanged); n != 1 {
		t.Fatalf("%d member_role_changed rows, want 1", n)
	}
}

func TestMembers(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)

	resp, err := f.Viewer.Client.ListMembers(ctx(), connect.NewRequest(&accountsv1.ListMembersRequest{BillingAccountId: f.AccountID}))
	if err != nil {
		t.Fatalf("ListMembers: %v", err)
	}
	var got []string
	for _, m := range resp.Msg.GetMembers() {
		got = append(got, m.GetUserId()+"="+m.GetRole().String())
		if m.GetDisplayName() != "Name of "+m.GetUserId() {
			t.Fatalf("display_name = %q", m.GetDisplayName())
		}
	}
	want := []string{f.Owner.ID + "=" + roleOwner.String(), f.Admin.ID + "=" + roleAdmin.String(), f.Viewer.ID + "=" + roleViewer.String(), f.Viewer2.ID + "=" + roleViewer.String()}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("members = %v, want %v (join order)", got, want)
	}
	// Pages of one return the same order.
	var paged []string
	token := ""
	seenTokens := make(map[string]struct{})
	for page := 1; page <= len(want); page++ {
		resp, err := f.Owner.Client.ListMembers(ctx(), connect.NewRequest(&accountsv1.ListMembersRequest{BillingAccountId: f.AccountID, PageSize: 1, PageToken: token}))
		if err != nil {
			t.Fatalf("ListMembers page %d: %v", page, err)
		}
		members := resp.Msg.GetMembers()
		if len(members) != 1 {
			t.Fatalf("ListMembers page %d has %d members, want 1", len(paged)+1, len(members))
		}
		paged = append(paged, members[0].GetUserId())
		if token = resp.Msg.GetNextPageToken(); token == "" {
			break
		}
		if _, seen := seenTokens[token]; seen {
			t.Fatalf("ListMembers page %d returned a repeated continuation token", page)
		}
		if page == len(want) {
			t.Fatalf("ListMembers page %d returned a continuation token at the page limit", page)
		}
		seenTokens[token] = struct{}{}
		// The token belongs to this billing account and this RPC.
		_, err = f.Owner.Client.ListInvitations(ctx(), connect.NewRequest(&accountsv1.ListInvitationsRequest{BillingAccountId: f.AccountID, PageToken: token}))
		wantCode(t, err, connect.CodeInvalidArgument)
	}
	wantPaged := []string{f.Owner.ID, f.Admin.ID, f.Viewer.ID, f.Viewer2.ID}
	if !slices.Equal(paged, wantPaged) {
		t.Fatalf("paged member IDs = %v, want %v (join order)", paged, wantPaged)
	}

	// Display names are empty while Logto is unavailable.
	env.Directory.SetErr(errors.New("logto down"))
	resp, err = f.Owner.Client.ListMembers(ctx(), connect.NewRequest(&accountsv1.ListMembersRequest{BillingAccountId: f.AccountID}))
	if err != nil {
		t.Fatalf("ListMembers without Logto: %v", err)
	}
	var outage []string
	for _, m := range resp.Msg.GetMembers() {
		outage = append(outage, m.GetUserId()+"="+m.GetRole().String())
		if m.GetDisplayName() != "" {
			t.Fatalf("display_name of %s = %q without Logto, want empty", m.GetUserId(), m.GetDisplayName())
		}
	}
	if !slices.Equal(outage, want) {
		t.Fatalf("members without Logto = %v, want %v (join order)", outage, want)
	}
	env.Directory.SetErr(nil)

	// Role changes.
	updated, err := f.Admin.Client.UpdateMemberRole(ctx(), connect.NewRequest(&accountsv1.UpdateMemberRoleRequest{BillingAccountId: f.AccountID, UserId: f.Viewer.ID, Role: roleAdmin}))
	if err != nil || updated.Msg.GetMember().GetRole() != roleAdmin {
		t.Fatalf("UpdateMemberRole = %v, %v", updated, err)
	}
	_, err = f.Admin.Client.UpdateMemberRole(ctx(), connect.NewRequest(&accountsv1.UpdateMemberRoleRequest{BillingAccountId: f.AccountID, UserId: f.Owner.ID, Role: roleAdmin}))
	wantCode(t, err, connect.CodeFailedPrecondition)
	_, err = f.Owner.Client.UpdateMemberRole(ctx(), connect.NewRequest(&accountsv1.UpdateMemberRoleRequest{BillingAccountId: f.AccountID, UserId: f.Viewer.ID, Role: roleOwner}))
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = f.Owner.Client.UpdateMemberRole(ctx(), connect.NewRequest(&accountsv1.UpdateMemberRoleRequest{BillingAccountId: f.AccountID, UserId: f.Outsider.ID, Role: roleViewer}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = f.Owner.Client.UpdateMemberRole(ctx(), connect.NewRequest(&accountsv1.UpdateMemberRoleRequest{BillingAccountId: f.AccountID, UserId: "", Role: roleViewer}))
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = f.Owner.Client.RemoveMember(ctx(), connect.NewRequest(&accountsv1.RemoveMemberRequest{BillingAccountId: f.AccountID, UserId: f.Outsider.ID}))
	wantCode(t, err, connect.CodeNotFound)
}

func TestTransferOwnership(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)

	memberRoles := func() map[string]accountsv1.BillingAccountRole {
		t.Helper()
		list, err := f.Owner.Client.ListMembers(ctx(), connect.NewRequest(&accountsv1.ListMembersRequest{BillingAccountId: f.AccountID}))
		if err != nil {
			t.Fatalf("ListMembers: %v", err)
		}
		roles := map[string]accountsv1.BillingAccountRole{}
		for _, m := range list.Msg.GetMembers() {
			roles[m.GetUserId()] = m.GetRole()
		}
		return roles
	}
	wantRoles := memberRoles()
	if wantRoles[f.Owner.ID] != roleOwner || wantRoles[f.Admin.ID] != roleAdmin || wantRoles[f.Viewer.ID] != roleViewer {
		t.Fatalf("initial roles = %v", wantRoles)
	}
	wantUnchanged := func(step string) {
		t.Helper()
		if got := memberRoles(); !maps.Equal(got, wantRoles) {
			t.Fatalf("roles after %s = %v, want %v", step, got, wantRoles)
		}
	}

	// The owner naming themselves is a request field error.
	_, err := f.Owner.Client.TransferOwnership(ctx(), connect.NewRequest(&accountsv1.TransferOwnershipRequest{BillingAccountId: f.AccountID, UserId: f.Owner.ID}))
	wantCode(t, err, connect.CodeInvalidArgument)
	wantUnchanged("owner self-transfer")
	// A self-target fails before the role check, so an admin and a viewer
	// naming themselves get invalid_argument and not permission_denied.
	_, err = f.Admin.Client.TransferOwnership(ctx(), connect.NewRequest(&accountsv1.TransferOwnershipRequest{BillingAccountId: f.AccountID, UserId: f.Admin.ID}))
	wantCode(t, err, connect.CodeInvalidArgument)
	wantUnchanged("admin self-transfer")
	_, err = f.Viewer.Client.TransferOwnership(ctx(), connect.NewRequest(&accountsv1.TransferOwnershipRequest{BillingAccountId: f.AccountID, UserId: f.Viewer.ID}))
	wantCode(t, err, connect.CodeInvalidArgument)
	wantUnchanged("viewer self-transfer")
	// A request that names another member keeps the role check.
	_, err = f.Admin.Client.TransferOwnership(ctx(), connect.NewRequest(&accountsv1.TransferOwnershipRequest{BillingAccountId: f.AccountID, UserId: f.Viewer.ID}))
	wantCode(t, err, connect.CodePermissionDenied)
	wantUnchanged("admin naming another member")
	_, err = f.Owner.Client.TransferOwnership(ctx(), connect.NewRequest(&accountsv1.TransferOwnershipRequest{BillingAccountId: f.AccountID, UserId: f.Outsider.ID}))
	wantCode(t, err, connect.CodeNotFound)
	wantUnchanged("owner naming a non-member")

	resp, err := f.Owner.Client.TransferOwnership(ctx(), connect.NewRequest(&accountsv1.TransferOwnershipRequest{BillingAccountId: f.AccountID, UserId: f.Viewer.ID}))
	if err != nil || resp.Msg.GetBillingAccount().GetCallerRole() != roleAdmin {
		t.Fatalf("TransferOwnership = %v, %v", resp, err)
	}
	roles := map[string]accountsv1.BillingAccountRole{}
	list, err := f.Viewer.Client.ListMembers(ctx(), connect.NewRequest(&accountsv1.ListMembersRequest{BillingAccountId: f.AccountID}))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range list.Msg.GetMembers() {
		roles[m.GetUserId()] = m.GetRole()
	}
	if roles[f.Viewer.ID] != roleOwner || roles[f.Owner.ID] != roleAdmin {
		t.Fatalf("roles after transfer = %v", roles)
	}
	// The previous owner is an admin now and cannot delete or transfer.
	_, err = f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, connect.CodePermissionDenied)
	_, err = f.Owner.Client.TransferOwnership(ctx(), connect.NewRequest(&accountsv1.TransferOwnershipRequest{BillingAccountId: f.AccountID, UserId: f.Admin.ID}))
	wantCode(t, err, connect.CodePermissionDenied)
	// The new owner cannot leave.
	_, err = f.Viewer.Client.RemoveMember(ctx(), connect.NewRequest(&accountsv1.RemoveMemberRequest{BillingAccountId: f.AccountID, UserId: f.Viewer.ID}))
	wantCode(t, err, connect.CodeFailedPrecondition)
}

func TestDeleteBillingAccount(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	del := func() error {
		_, err := f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
		return err
	}

	// A negative balance blocks the deletion.
	if _, err := env.DB.Pool.Exec(ctx(), `UPDATE billing_accounts SET balance_usd_micros = -1 WHERE billing_account_id = $1`, f.AccountID); err != nil {
		t.Fatal(err)
	}
	wantCode(t, del(), connect.CodeFailedPrecondition)
	if _, err := env.DB.Pool.Exec(ctx(), `UPDATE billing_accounts SET balance_usd_micros = 25000000 WHERE billing_account_id = $1`, f.AccountID); err != nil {
		t.Fatal(err)
	}

	// A linked organization blocks the deletion; an unlinked one does not.
	if _, err := env.DB.Pool.Exec(ctx(), `INSERT INTO organization_links
		(organization_link_id, service, organization_id, billing_account_id, link_time)
		VALUES ('01900000-0000-7000-8000-0000000000a1', 'ownsand', 'org-1', $1, now())`, f.AccountID); err != nil {
		t.Fatal(err)
	}
	wantCode(t, del(), connect.CodeFailedPrecondition)
	if _, err := env.DB.Pool.Exec(ctx(), `UPDATE organization_links SET unlink_time = now() WHERE billing_account_id = $1`, f.AccountID); err != nil {
		t.Fatal(err)
	}

	// Capture the audit events that exist before the deletion, so the retention
	// check below can tell the earlier events from the deletion event.
	auditBefore := auditEvents(t, env, f.AccountID)
	if len(auditBefore) == 0 {
		t.Fatal("no audit events before the deletion")
	}

	wantCode(t, del(), 0)

	// The deleted billing account is not found for every RPC and member.
	for _, p := range []person{f.Owner, f.Admin, f.Viewer} {
		_, err := p.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: f.AccountID}))
		wantCode(t, err, connect.CodeNotFound)
		list, err := p.Client.ListBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListBillingAccountsRequest{}))
		if err != nil || len(list.Msg.GetBillingAccounts()) != 0 {
			t.Fatalf("ListBillingAccounts after delete = %v, %v", list, err)
		}
	}
	wantCode(t, del(), connect.CodeNotFound)
	_, err := f.Owner.Client.ListMembers(ctx(), connect.NewRequest(&accountsv1.ListMembersRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, connect.CodeNotFound)

	// The pending invitation is revoked.
	var pending int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_account_invitations
		WHERE billing_account_id = $1 AND accept_time IS NULL AND revoke_time IS NULL`, f.AccountID).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("%d pending invitations after delete", pending)
	}

	// The records stay: the soft-deleted row, the link history and the audit
	// events.
	var deleted bool
	var links int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT delete_time IS NOT NULL FROM billing_accounts WHERE billing_account_id = $1`, f.AccountID).Scan(&deleted); err != nil || !deleted {
		t.Fatalf("billing account row: deleted=%v err=%v", deleted, err)
	}
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM organization_links WHERE billing_account_id = $1`, f.AccountID).Scan(&links); err != nil || links != 1 {
		t.Fatalf("link history rows = %d, %v", links, err)
	}
	// Every earlier audit event stays, and the deletion adds exactly one
	// billing_account_deleted event. A count that is not zero is not enough:
	// the deletion event alone would satisfy it.
	if problem := auditRetentionProblem(auditBefore, auditEvents(t, env, f.AccountID)); problem != "" {
		t.Fatal(problem)
	}
}

// auditEvent is one billing audit event of a billing account.
type auditEvent struct {
	ID   string
	Kind string
}

// auditEvents returns the audit events of a billing account in ID order.
func auditEvents(t *testing.T, env *testenv.Env, accountID string) []auditEvent {
	t.Helper()
	rows, err := env.DB.Pool.Query(ctx(), `SELECT audit_event_id::text, kind FROM billing_audit_events
		WHERE billing_account_id = $1 ORDER BY audit_event_id`, accountID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var events []auditEvent
	for rows.Next() {
		var e auditEvent
		if err := rows.Scan(&e.ID, &e.Kind); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return events
}

// auditRetentionProblem checks the audit events of an account after a
// deletion against the events captured before it. It returns an empty string
// when every earlier event is still present with its kind and the only new event is one
// billing_account_deleted event.
func auditRetentionProblem(before, after []auditEvent) string {
	afterByID := make(map[string]auditEvent, len(after))
	for _, e := range after {
		afterByID[e.ID] = e
	}
	for _, e := range before {
		kept, ok := afterByID[e.ID]
		if !ok {
			return fmt.Sprintf("audit event %s (%s) is missing after the deletion", e.ID, e.Kind)
		}
		if kept.Kind != e.Kind {
			return fmt.Sprintf("audit event %s changed kind from %q to %q after the deletion", e.ID, e.Kind, kept.Kind)
		}
		delete(afterByID, e.ID)
	}
	if len(afterByID) != 1 {
		return fmt.Sprintf("%d new audit events after the deletion, want exactly 1: %v", len(afterByID), afterByID)
	}
	for _, e := range afterByID {
		if e.Kind != "billing_account_deleted" {
			return fmt.Sprintf("the new audit event is %q, want billing_account_deleted", e.Kind)
		}
	}
	return ""
}

func TestAuditRetentionProblem(t *testing.T) {
	t.Parallel()
	created := auditEvent{ID: "01900000-0000-7000-8000-0000000000b1", Kind: "billing_account_created"}
	renamed := auditEvent{ID: "01900000-0000-7000-8000-0000000000b2", Kind: "billing_account_renamed"}
	deleted := auditEvent{ID: "01900000-0000-7000-8000-0000000000b3", Kind: "billing_account_deleted"}
	extra := auditEvent{ID: "01900000-0000-7000-8000-0000000000b4", Kind: "invitation_created"}
	before := []auditEvent{created, renamed}
	tests := []struct {
		name  string
		after []auditEvent
		ok    bool
	}{
		{"all kept and one deletion event", []auditEvent{created, renamed, deleted}, true},
		{"only the deletion event remains", []auditEvent{deleted}, false},
		{"an earlier event is omitted", []auditEvent{created, deleted}, false},
		{"no deletion event is added", []auditEvent{created, renamed}, false},
		{"an earlier event keeps its ID with another kind", []auditEvent{created, {ID: renamed.ID, Kind: "billing_account_created"}, deleted}, false},
		{"the new event is not a deletion", []auditEvent{created, renamed, extra}, false},
		{"two new events", []auditEvent{created, renamed, deleted, extra}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := auditRetentionProblem(before, tt.after); (got == "") != tt.ok {
				t.Fatalf("auditRetentionProblem = %q, want ok=%v", got, tt.ok)
			}
		})
	}
}

// invitationStage holds the recipient lock of one invitation address, so a
// valid CreateInvitation takes the billing account lock and then waits for the
// recipient lock. A later request for the same account waits behind it.
type invitationStage struct {
	ctx       context.Context
	env       *testenv.Env
	tx        pgx.Tx
	holderPID int
	invited   chan error
}

func stageInvitation(t *testing.T, env *testenv.Env, owner person, accountID, addr string) *invitationStage {
	t.Helper()
	rpcCtx, cancel := context.WithTimeout(t.Context(), 3*lockObservationTimeout)
	t.Cleanup(cancel)
	// Keep the holder off the application pool so the invitation and the
	// request behind it can both reach PostgreSQL. The caller's environment
	// must have opted in with testenv.WithMinPoolConns(stagedRequestConns).
	tx := beginDedicatedHolder(t, env)
	stage := &invitationStage{ctx: rpcCtx, env: env, tx: tx, invited: make(chan error, 1)}
	if err := tx.QueryRow(rpcCtx, `SELECT pg_backend_pid()`).Scan(&stage.holderPID); err != nil {
		t.Fatal(err)
	}
	execTx(t, tx, `SELECT pg_advisory_xact_lock(hashtextextended('invitation_rate_email:' || $1::text, 0))`, addr)

	go func() {
		_, err := owner.Client.CreateInvitation(rpcCtx, connect.NewRequest(&accountsv1.CreateInvitationRequest{
			BillingAccountId: accountID, Email: addr, Role: roleViewer,
		}))
		stage.invited <- err
	}()
	// CreateInvitation takes the account row lock before the recipient lock.
	stage.waitFor(t, "observed CreateInvitation waiting for the recipient lock", `SELECT count(*)
		FROM pg_stat_activity inviter
		WHERE inviter.datname = current_database() AND inviter.wait_event = 'advisory'
		AND $1 = ANY(pg_blocking_pids(inviter.pid))`, stage.invited)
	return stage
}

// waitFor observes that done is blocked in the lock wait that query counts.
func (s *invitationStage) waitFor(t *testing.T, observation, query string, done <-chan error) {
	t.Helper()
	err := observeLockWaiters(s.env.DB.Pool, lockObservationTimeout, observation, query, func(waiting int) (bool, error) {
		select {
		case err := <-done:
			return false, fmt.Errorf("RPC returned (%v) before its lock wait was observed", err)
		default:
			return waiting == 1, nil
		}
	}, s.holderPID)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(observation)
}

// waitForBlockedBehindInvitation observes that done waits for the account lock
// that CreateInvitation holds.
func (s *invitationStage) waitForBlockedBehindInvitation(t *testing.T, observation string, done <-chan error) {
	t.Helper()
	s.waitFor(t, observation, `SELECT count(*)
		FROM pg_stat_activity inviter JOIN pg_stat_activity waiter
		ON inviter.pid = ANY(pg_blocking_pids(waiter.pid))
		WHERE inviter.datname = current_database() AND inviter.wait_event = 'advisory'
		AND $1 = ANY(pg_blocking_pids(inviter.pid)) AND waiter.wait_event_type = 'Lock'`, done)
}

// release advances the clock, releases the recipient lock and waits for every
// staged RPC to succeed.
func (s *invitationStage) release(t *testing.T, others ...<-chan error) {
	t.Helper()
	s.env.Clock.Advance(time.Minute)
	if err := s.tx.Commit(s.ctx); err != nil {
		t.Fatal(err)
	}
	for _, done := range append([]<-chan error{s.invited}, others...) {
		select {
		case err := <-done:
			wantCode(t, err, 0)
		case <-s.ctx.Done():
			t.Fatalf("RPC did not finish after releasing the recipient lock: %v", s.ctx.Err())
		}
	}
}

func TestDeleteBillingAccountTimestampsAfterInvitation(t *testing.T) {
	t.Parallel()
	// The invitation and the request behind it each hold a pooled connection.
	env := testenv.New(t, testenv.WithMinPoolConns(stagedRequestConns))
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	const addr = "guest@example.com"

	stage := stageInvitation(t, env, owner, accountID, addr)
	rpcCtx := stage.ctx
	deleted := make(chan error, 1)
	go func() {
		_, err := owner.Client.DeleteBillingAccount(rpcCtx, connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{
			BillingAccountId: accountID,
		}))
		deleted <- err
	}()
	stage.waitForBlockedBehindInvitation(t, "observed DeleteBillingAccount waiting for CreateInvitation", deleted)
	stage.release(t, deleted)

	var createTime, revokeTime, deleteTime, updateTime, auditTime time.Time
	if err := env.DB.Pool.QueryRow(rpcCtx, `SELECT i.create_time, i.revoke_time, b.delete_time, b.update_time, a.create_time
		FROM billing_accounts b JOIN billing_account_invitations i USING (billing_account_id)
		JOIN billing_audit_events a USING (billing_account_id)
		WHERE b.billing_account_id = $1 AND i.email_key = $2 AND a.kind = $3`,
		accountID, addr, string(api.AuditBillingAccountDeleted)).Scan(&createTime, &revokeTime, &deleteTime, &updateTime, &auditTime); err != nil {
		t.Fatal(err)
	}
	if !revokeTime.After(createTime) {
		t.Errorf("invitation revoked at %v, want a time after creation at %v", revokeTime, createTime)
	}
	if !deleteTime.Equal(revokeTime) || !updateTime.Equal(revokeTime) || !auditTime.Equal(revokeTime) {
		t.Errorf("account deletion at %v, account update at %v, and audit at %v must match invitation revocation at %v",
			deleteTime, updateTime, auditTime, revokeTime)
	}
	t.Logf("persisted times: invitation created=%s revoked=%s account deleted=%s updated=%s deletion audit=%s",
		createTime, revokeTime, deleteTime, updateTime, auditTime)

	var members int
	if err := env.DB.Pool.QueryRow(rpcCtx, `SELECT count(*) FROM billing_account_members WHERE billing_account_id = $1`, accountID).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if members != 0 {
		t.Errorf("%d memberships remain after deletion", members)
	}
}

// renameAuditTimes returns the stored times of the account's rename audit events.
func renameAuditTimes(t *testing.T, env *testenv.Env, accountID string) []time.Time {
	t.Helper()
	rows, err := env.DB.Pool.Query(ctx(), `SELECT create_time FROM billing_audit_events
		WHERE billing_account_id = $1 AND kind = $2 ORDER BY create_time`, accountID, string(api.AuditBillingAccountRenamed))
	if err != nil {
		t.Fatal(err)
	}
	times, err := pgx.CollectRows(rows, pgx.RowTo[time.Time])
	if err != nil {
		t.Fatal(err)
	}
	return times
}

func accountUpdateTime(t *testing.T, env *testenv.Env, accountID string) time.Time {
	t.Helper()
	var updateTime time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT update_time FROM billing_accounts WHERE billing_account_id = $1`,
		accountID).Scan(&updateTime); err != nil {
		t.Fatal(err)
	}
	return updateTime
}

func TestUpdateBillingAccountTimestampsAfterInvitation(t *testing.T) {
	t.Parallel()
	// The invitation and the request behind it each hold a pooled connection.
	env := testenv.New(t, testenv.WithMinPoolConns(stagedRequestConns))
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	const addr = "guest@example.com"

	stage := stageInvitation(t, env, owner, accountID, addr)
	rpcCtx := stage.ctx
	renamed := make(chan error, 1)
	go func() {
		_, err := owner.Client.UpdateBillingAccount(rpcCtx, connect.NewRequest(&accountsv1.UpdateBillingAccountRequest{
			BillingAccountId: accountID, Name: "Renamed",
		}))
		renamed <- err
	}()
	stage.waitForBlockedBehindInvitation(t, "observed UpdateBillingAccount waiting for CreateInvitation", renamed)
	stage.release(t, renamed)

	var createTime time.Time
	if err := env.DB.Pool.QueryRow(rpcCtx, `SELECT create_time FROM billing_account_invitations
		WHERE billing_account_id = $1 AND email_key = $2`, accountID, addr).Scan(&createTime); err != nil {
		t.Fatal(err)
	}
	auditTimes := renameAuditTimes(t, env, accountID)
	if len(auditTimes) != 1 {
		t.Fatalf("%d rename audit events, want 1", len(auditTimes))
	}
	updateTime := accountUpdateTime(t, env, accountID)
	if !auditTimes[0].After(createTime) {
		t.Errorf("rename audited at %v, want a time after the invitation created at %v", auditTimes[0], createTime)
	}
	if !updateTime.Equal(auditTimes[0]) {
		t.Errorf("account updated at %v, want the rename audit time %v", updateTime, auditTimes[0])
	}
	t.Logf("persisted times: invitation created=%s rename audit=%s account updated=%s", createTime, auditTimes[0], updateTime)
}

func TestUpdateBillingAccountTimestamps(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	rename := func(c person, name string) error {
		_, err := c.Client.UpdateBillingAccount(ctx(), connect.NewRequest(&accountsv1.UpdateBillingAccountRequest{BillingAccountId: f.AccountID, Name: name}))
		return err
	}
	createUpdateTime := accountUpdateTime(t, env, f.AccountID)

	t.Run("uncontended rename uses one time", func(t *testing.T) {
		env.Clock.Advance(time.Minute)
		wantCode(t, rename(f.Owner, "Renamed"), 0)
		times := renameAuditTimes(t, env, f.AccountID)
		if len(times) != 1 {
			t.Fatalf("%d rename audit events, want 1", len(times))
		}
		updateTime := accountUpdateTime(t, env, f.AccountID)
		if !updateTime.Equal(times[0]) || !updateTime.After(createUpdateTime) {
			t.Fatalf("account updated at %v and rename audited at %v, want equal times after %v", updateTime, times[0], createUpdateTime)
		}
	})

	renamedUpdateTime := accountUpdateTime(t, env, f.AccountID)
	t.Run("same name changes nothing", func(t *testing.T) {
		env.Clock.Advance(time.Minute)
		wantCode(t, rename(f.Owner, "Renamed"), 0)
		if n := len(renameAuditTimes(t, env, f.AccountID)); n != 1 {
			t.Fatalf("%d rename audit events after a same-name request, want 1", n)
		}
		if got := accountUpdateTime(t, env, f.AccountID); !got.Equal(renamedUpdateTime) {
			t.Fatalf("account updated at %v after a same-name request, want %v", got, renamedUpdateTime)
		}
	})

	t.Run("denied requests change nothing", func(t *testing.T) {
		env.Clock.Advance(time.Minute)
		wantCode(t, rename(f.Viewer, "Denied"), connect.CodePermissionDenied)
		wantCode(t, rename(f.Outsider, "Denied"), connect.CodeNotFound)
		if n := len(renameAuditTimes(t, env, f.AccountID)); n != 1 {
			t.Fatalf("%d rename audit events after denied requests, want 1", n)
		}
		if got := accountUpdateTime(t, env, f.AccountID); !got.Equal(renamedUpdateTime) {
			t.Fatalf("account updated at %v after denied requests, want %v", got, renamedUpdateTime)
		}
	})
}

func TestAuditEvents(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	if _, err := f.Owner.Client.UpdateBillingAccount(ctx(), connect.NewRequest(&accountsv1.UpdateBillingAccountRequest{BillingAccountId: f.AccountID, Name: "Renamed"})); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Owner.Client.UpdateMemberRole(ctx(), connect.NewRequest(&accountsv1.UpdateMemberRoleRequest{BillingAccountId: f.AccountID, UserId: f.Viewer.ID, Role: roleAdmin})); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Owner.Client.RevokeInvitation(ctx(), connect.NewRequest(&accountsv1.RevokeInvitationRequest{BillingAccountId: f.AccountID, InvitationId: f.InvitationID})); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Admin.Client.RemoveMember(ctx(), connect.NewRequest(&accountsv1.RemoveMemberRequest{BillingAccountId: f.AccountID, UserId: f.Viewer2.ID})); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Owner.Client.TransferOwnership(ctx(), connect.NewRequest(&accountsv1.TransferOwnershipRequest{BillingAccountId: f.AccountID, UserId: f.Admin.ID})); err != nil {
		t.Fatal(err)
	}
	rows, err := env.DB.Pool.Query(ctx(), `SELECT kind, actor_user_id, coalesce(target_user_id, ''), details::text
		FROM billing_audit_events WHERE billing_account_id = $1 ORDER BY audit_event_id`, f.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var kind, actor, target, details string
		if err := rows.Scan(&kind, &actor, &target, &details); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(details, "@") {
			t.Fatalf("audit details contain an email address: %s", details)
		}
		got = append(got, kind+":"+actor+":"+target)
	}
	// Next returns false for both exhaustion and failure; Err tells them apart.
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		string(api.AuditBillingAccountCreated) + ":" + f.Owner.ID + ":",
		string(api.AuditInvitationCreated) + ":" + f.Owner.ID + ":",
		string(api.AuditInvitationAccepted) + ":" + f.Admin.ID + ":" + f.Admin.ID,
		string(api.AuditInvitationCreated) + ":" + f.Owner.ID + ":",
		string(api.AuditInvitationAccepted) + ":" + f.Viewer.ID + ":" + f.Viewer.ID,
		string(api.AuditInvitationCreated) + ":" + f.Admin.ID + ":",
		string(api.AuditInvitationAccepted) + ":" + f.Viewer2.ID + ":" + f.Viewer2.ID,
		string(api.AuditInvitationCreated) + ":" + f.Owner.ID + ":",
		string(api.AuditBillingAccountRenamed) + ":" + f.Owner.ID + ":",
		string(api.AuditMemberRoleChanged) + ":" + f.Owner.ID + ":" + f.Viewer.ID,
		string(api.AuditInvitationRevoked) + ":" + f.Owner.ID + ":",
		string(api.AuditMemberRemoved) + ":" + f.Admin.ID + ":" + f.Viewer2.ID,
		string(api.AuditOwnershipTransferred) + ":" + f.Owner.ID + ":" + f.Admin.ID,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("audit events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestAuthentication(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	call := func(c accountsv1connect.BillingAccountServiceClient) error {
		_, err := c.ListBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListBillingAccountsRequest{}))
		return err
	}
	wantCode(t, call(env.Client("")), connect.CodeUnauthenticated)
	wantCode(t, call(env.Client("not-a-token")), connect.CodeUnauthenticated)
	wantCode(t, call(env.Client(env.Issuer.IDToken(t, "user-1"))), connect.CodeUnauthenticated)
	wantCode(t, call(env.Client(env.Issuer.Sign(t, authtest.Claims{Subject: "user-1", Scopes: []string{auth.ScopeBilling}, Expiry: time.Now().Add(-time.Hour)}))), connect.CodeUnauthenticated)
	wantCode(t, call(env.Client(env.Issuer.Sign(t, authtest.Claims{Subject: "user-1", Audience: "https://ownsand.api.delino.io", Scopes: []string{auth.ScopeBilling}}))), connect.CodeUnauthenticated)
	// A valid token without the scope, and a machine-to-machine token, are
	// permission_denied.
	wantCode(t, call(env.Client(env.Issuer.Sign(t, authtest.Claims{Subject: "user-1", ClientID: "web-app", Scopes: []string{"openid"}}))), connect.CodePermissionDenied)
	wantCode(t, call(env.Client(env.Issuer.MachineToken(t, "app-1", auth.ScopeBilling, auth.ScopeReportUsage))), connect.CodePermissionDenied)
	wantCode(t, call(env.Client(env.Issuer.UserToken(t, "user-1"))), 0)

	logs := env.Logs.String()
	for _, reason := range []string{"missing_token", "malformed", "token_type", "claims", "missing_scope", "token_kind"} {
		if !strings.Contains(logs, `"reason":"`+string(reason)+`"`) {
			t.Errorf("no auth_rejected record with reason %s", reason)
		}
	}
	if !strings.Contains(logs, `"api_resource":"`+authtest.Audience+`"`) {
		t.Error("auth_rejected records miss the API resource")
	}
	if !rpcLogRecordMatches(logs, "/delino.accounts.v1.BillingAccountService/ListBillingAccounts", "ok", "user-1") {
		t.Errorf("no rpc record for the successful call:\n%s", logs)
	}
}

// rpcLogRecordMatches reports whether logs hold an rpc record with the given
// procedure, code and user_id. It matches the decoded attributes, so the
// result does not depend on the order of the JSON fields or on extra fields.
// Lines that are not JSON objects are skipped.
func rpcLogRecordMatches(logs, procedure, code, userID string) bool {
	for line := range strings.SplitSeq(logs, "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		if record["msg"] == "rpc" && record["procedure"] == procedure &&
			record["code"] == code && record["user_id"] == userID {
			return true
		}
	}
	return false
}

func TestRPCLogRecordMatches(t *testing.T) {
	t.Parallel()
	const procedure = "/delino.accounts.v1.BillingAccountService/ListBillingAccounts"
	tests := []struct {
		name string
		logs string
		want bool
	}{
		{"fixed order", `{"msg":"rpc","procedure":"` + procedure + `","code":"ok","user_id":"user-1"}`, true},
		{"reordered keys", `{"user_id":"user-1","code":"ok","procedure":"` + procedure + `","msg":"rpc"}`, true},
		{"extra field", `{"time":"t","level":"INFO","msg":"rpc","procedure":"` + procedure + `","code":"ok","user_id":"user-1","duration_ms":3,"extra":"x"}`, true},
		{"among other lines", "not json\n{\"msg\":\"other\"}\n" + `{"msg":"rpc","procedure":"` + procedure + `","code":"ok","user_id":"user-1"}` + "\n", true},
		{"missing record", "", false},
		{"unrelated procedure", `{"msg":"rpc","procedure":"/delino.accounts.v1.BillingAccountService/GetBillingAccount","code":"ok","user_id":"user-1"}`, false},
		{"wrong code", `{"msg":"rpc","procedure":"` + procedure + `","code":"unauthenticated","user_id":"user-1"}`, false},
		{"wrong user", `{"msg":"rpc","procedure":"` + procedure + `","code":"ok","user_id":"user-2"}`, false},
		{"wrong message", `{"msg":"auth_rejected","procedure":"` + procedure + `","code":"ok","user_id":"user-1"}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := rpcLogRecordMatches(tt.logs, procedure, "ok", "user-1"); got != tt.want {
				t.Fatalf("rpcLogRecordMatches = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLogsHoldNoSecrets(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	addr := "secret-person@example.com"
	invite(t, f.Owner, f.AccountID, addr, roleViewer)
	token := env.InvitationToken(addr)
	p := person{ID: "secret-person", Email: addr, Client: env.User("secret-person", addr, "")}
	if _, err := accept(p, token); err != nil {
		t.Fatal(err)
	}
	logs := env.Logs.String()
	for _, secret := range []string{token, addr, f.Owner.Email, "Bearer "} {
		if strings.Contains(logs, secret) {
			t.Fatalf("logs contain %q", secret)
		}
	}
}

func TestCORSPreflight(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	req, err := newPreflight(env.URL+accountsv1connect.BillingAccountServiceListBillingAccountsProcedure, testenv.WebOrigin)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := httpDo(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 204 || resp.Header.Get("Access-Control-Allow-Origin") != testenv.WebOrigin {
		t.Fatalf("preflight = %d %v", resp.StatusCode, resp.Header)
	}
	allowList := resp.Header.Get("Access-Control-Allow-Headers")
	allowedHeaders := strings.Split(allowList, ",")
	for requestedHeader := range strings.SplitSeq(req.Header.Get("Access-Control-Request-Headers"), ",") {
		if !slices.ContainsFunc(allowedHeaders, func(header string) bool {
			return strings.EqualFold(strings.TrimSpace(header), requestedHeader)
		}) {
			t.Errorf("preflight: missing %q in Access-Control-Allow-Headers %q", requestedHeader, allowList)
		}
	}
}

// acceptanceRows counts the rows an acceptance writes for one billing account,
// and reports whether the invitation is still unaccepted.
func acceptanceRows(t *testing.T, env *testenv.Env, accountID string) (members, accepted, audits int) {
	t.Helper()
	pool := env.DB.Pool
	if err := pool.QueryRow(ctx(), `SELECT count(*) FROM billing_account_members WHERE billing_account_id = $1`, accountID).Scan(&members); err != nil {
		t.Fatalf("count members: %v", err)
	}
	if err := pool.QueryRow(ctx(), `SELECT count(*) FROM billing_account_invitations
		WHERE billing_account_id = $1 AND accept_time IS NOT NULL`, accountID).Scan(&accepted); err != nil {
		t.Fatalf("count accepted invitations: %v", err)
	}
	if err := pool.QueryRow(ctx(), `SELECT count(*) FROM billing_audit_events
		WHERE billing_account_id = $1 AND kind = $2`, accountID, string(api.AuditInvitationAccepted)).Scan(&audits); err != nil {
		t.Fatalf("count audit events: %v", err)
	}
	return members, accepted, audits
}

// invitationRow is the stored state of one invitation, with every column
// rendered as a string so that two snapshots compare with ==. A null column
// renders as "<null>".
type invitationRow struct {
	InvitationID     string
	BillingAccountID string
	TokenSHA256      string
	Email            string
	EmailKey         string
	Role             string
	InviterUserID    string
	CreateTime       string
	ExpireTime       string
	AcceptTime       string
	AcceptedUserID   string
	RevokeTime       string
}

// invitationRowSnapshot reads every column of the invitation with the ID, so a
// change to any stored field, such as revoke_time, shows in a comparison.
func invitationRowSnapshot(t *testing.T, env *testenv.Env, invitationID string) invitationRow {
	t.Helper()
	const null = "<null>"
	var (
		row                    invitationRow
		createTime, expireTime time.Time
		acceptTime, revokeTime *time.Time
		acceptedUserID         *string
		tokenSHA256            []byte
	)
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT invitation_id::text, billing_account_id::text, token_sha256,
			email, email_key, role, inviter_user_id, create_time, expire_time, accept_time, accepted_user_id, revoke_time
		FROM billing_account_invitations WHERE invitation_id = $1`, invitationID).Scan(
		&row.InvitationID, &row.BillingAccountID, &tokenSHA256,
		&row.Email, &row.EmailKey, &row.Role, &row.InviterUserID, &createTime, &expireTime, &acceptTime, &acceptedUserID, &revokeTime,
	); err != nil {
		t.Fatalf("read invitation %s: %v", invitationID, err)
	}
	formatTime := func(v *time.Time) string {
		if v == nil {
			return null
		}
		return v.UTC().Format(time.RFC3339Nano)
	}
	row.TokenSHA256 = fmt.Sprintf("%x", tokenSHA256)
	row.CreateTime = formatTime(&createTime)
	row.ExpireTime = formatTime(&expireTime)
	row.AcceptTime = formatTime(acceptTime)
	row.RevokeTime = formatTime(revokeTime)
	row.AcceptedUserID = null
	if acceptedUserID != nil {
		row.AcceptedUserID = *acceptedUserID
	}
	return row
}

// invitationRowChange describes how the stored invitation differs from the
// snapshot taken before a rejected request. It is empty when the row is
// unchanged.
func invitationRowChange(before, after invitationRow) string {
	if before == after {
		return ""
	}
	return fmt.Sprintf("invitation row changed:\n before %+v\n after  %+v", before, after)
}

// requireInvitationRowUnchanged fails the test when the stored invitation
// differs from the snapshot taken before the rejected request.
func requireInvitationRowUnchanged(t *testing.T, env *testenv.Env, before invitationRow) {
	t.Helper()
	after := invitationRowSnapshot(t, env, before.InvitationID)
	if change := invitationRowChange(before, after); change != "" {
		t.Fatal(change)
	}
}

// An invitation that expires after the early check, while the Logto lookup is
// in flight, must be rejected by the check inside the transaction.
func TestAcceptInvitationExpiresDuringDirectoryLookup(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	invitee := newPerson(env, "invitee")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	inv := invite(t, owner, accountID, invitee.Email, roleViewer)
	token := env.InvitationToken(invitee.Email)
	members, accepted, audits := acceptanceRows(t, env, accountID)
	invitationBefore := invitationRowSnapshot(t, env, inv.GetInvitationId())

	// The invitation is still pending at the early check. The clock then
	// passes the expiry during the lookup.
	// The hook count proves the rejection came after the lookup: the early
	// pending check rejects with the same status without calling the hook.
	expiry := env.Clock.Now().Add(api.InvitationLifetime)
	var lookups atomic.Int32
	env.Directory.SetOnUser(func() {
		lookups.Add(1)
		env.Clock.Advance(api.InvitationLifetime + time.Second)
	})
	_, err := accept(invitee, token)
	env.Directory.SetOnUser(nil)
	if got := lookups.Load(); got != 1 {
		t.Fatalf("directory lookups = %d, want 1: the accept was rejected before the lookup or looked up more than once", got)
	}
	if !env.Clock.Now().After(expiry) {
		t.Fatalf("clock %v did not pass the invitation expiry %v", env.Clock.Now(), expiry)
	}
	wantCode(t, err, connect.CodeFailedPrecondition)

	gotMembers, gotAccepted, gotAudits := acceptanceRows(t, env, accountID)
	if gotMembers != members || gotAccepted != accepted || gotAudits != audits {
		t.Fatalf("rows after the rejected accept = members %d accepted %d audits %d, want %d %d %d",
			gotMembers, gotAccepted, gotAudits, members, accepted, audits)
	}
	requireInvitationRowUnchanged(t, env, invitationBefore)
}

// An invitation that expires while the acceptance waits for the billing
// account lock held by another transaction must be rejected as well.
func TestAcceptInvitationExpiresWhileWaitingForAccountLock(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	invitee := newPerson(env, "invitee")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	inv := invite(t, owner, accountID, invitee.Email, roleViewer)
	token := env.InvitationToken(invitee.Email)
	members, accepted, audits := acceptanceRows(t, env, accountID)
	invitationBefore := invitationRowSnapshot(t, env, inv.GetInvitationId())

	// During the lookup, a second transaction takes the account lock. Once
	// the fixture has observed the acceptance statement blocked by that
	// transaction, the clock passes the expiry and the transaction commits.
	// When the fixture cannot observe the wait, it rolls the transaction back
	// without moving the clock, and the test fails below.
	var holder <-chan lockHolderResult
	env.Directory.SetOnUser(func() {
		env.Directory.SetOnUser(nil)
		holder = holdAccountLock(env, accountID, func() { env.Clock.Advance(api.InvitationLifetime + time.Second) })
	})
	_, err := accept(invitee, token)
	env.Directory.SetOnUser(nil)
	if holder == nil {
		t.Fatal("the directory hook did not run, so no lock was held")
	}
	if res := <-holder; res.waitErr != nil || res.commitErr != nil {
		t.Fatalf("lock holder: wait error %v, release error %v", res.waitErr, res.commitErr)
	}
	wantCode(t, err, connect.CodeFailedPrecondition)

	gotMembers, gotAccepted, gotAudits := acceptanceRows(t, env, accountID)
	if gotMembers != members || gotAccepted != accepted || gotAudits != audits {
		t.Fatalf("rows after the rejected accept = members %d accepted %d audits %d, want %d %d %d",
			gotMembers, gotAccepted, gotAudits, members, accepted, audits)
	}
	requireInvitationRowUnchanged(t, env, invitationBefore)
}

// The invitation row comparison must catch a change that the row counts miss:
// a revoke_time written on the invitation leaves the member, accepted
// invitation and acceptance audit counts equal.
func TestInvitationRowSnapshotDetectsRevokeTimeChange(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	invitee := newPerson(env, "invitee")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	inv := invite(t, owner, accountID, invitee.Email, roleViewer)
	members, accepted, audits := acceptanceRows(t, env, accountID)
	before := invitationRowSnapshot(t, env, inv.GetInvitationId())
	if change := invitationRowChange(before, invitationRowSnapshot(t, env, inv.GetInvitationId())); change != "" {
		t.Fatalf("an untouched invitation reported a change: %s", change)
	}

	if _, err := env.DB.Pool.Exec(ctx(), `UPDATE billing_account_invitations SET revoke_time = $2 WHERE invitation_id = $1`,
		inv.GetInvitationId(), env.Clock.Now()); err != nil {
		t.Fatalf("revoke invitation: %v", err)
	}
	gotMembers, gotAccepted, gotAudits := acceptanceRows(t, env, accountID)
	if gotMembers != members || gotAccepted != accepted || gotAudits != audits {
		t.Fatalf("rows after the revoke = members %d accepted %d audits %d, want %d %d %d",
			gotMembers, gotAccepted, gotAudits, members, accepted, audits)
	}
	after := invitationRowSnapshot(t, env, inv.GetInvitationId())
	if after.RevokeTime == before.RevokeTime {
		t.Fatalf("revoke_time = %s, want a changed value", after.RevokeTime)
	}
	if change := invitationRowChange(before, after); change == "" {
		t.Fatal("a changed revoke_time was not reported as a change")
	}
}

// A valid invitation is still accepted when the lookup and the lock wait take
// time, and the response and rows carry the acceptance time.
func TestAcceptInvitationBeforeExpiryRecordsAcceptanceTime(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	invitee := newPerson(env, "invitee")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	inv := invite(t, owner, accountID, invitee.Email, roleViewer)
	token := env.InvitationToken(invitee.Email)

	var holder <-chan lockHolderResult
	env.Directory.SetOnUser(func() {
		env.Directory.SetOnUser(nil)
		holder = holdAccountLock(env, accountID, func() { env.Clock.Advance(time.Hour) })
	})
	resp, err := accept(invitee, token)
	env.Directory.SetOnUser(nil)
	if holder == nil {
		t.Fatal("the directory hook did not run, so no lock was held")
	}
	if res := <-holder; res.waitErr != nil || res.commitErr != nil {
		t.Fatalf("lock holder: wait error %v, release error %v", res.waitErr, res.commitErr)
	}
	if err != nil {
		t.Fatalf("AcceptInvitation: %v", err)
	}
	if !resp.Msg.GetMember().GetCreateTime().AsTime().After(inv.GetCreateTime().AsTime().Add(time.Hour)) {
		t.Fatalf("member create time %v does not include the lock wait after %v",
			resp.Msg.GetMember().GetCreateTime().AsTime(), inv.GetCreateTime().AsTime())
	}
	var memberTime, acceptTime time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT m.create_time, i.accept_time
		FROM billing_account_members m, billing_account_invitations i
		WHERE m.billing_account_id = $1 AND m.user_id = $2 AND i.invitation_id = $3::uuid`,
		accountID, invitee.ID, inv.GetInvitationId()).Scan(&memberTime, &acceptTime); err != nil {
		t.Fatalf("read acceptance rows: %v", err)
	}
	if !memberTime.Equal(acceptTime) || !memberTime.Equal(resp.Msg.GetMember().GetCreateTime().AsTime()) {
		t.Fatalf("member %v, accept %v and response %v times differ", memberTime, acceptTime, resp.Msg.GetMember().GetCreateTime().AsTime())
	}
}

// Deleting a billing account revokes only the invitations that are still
// pending at the deletion time. Expired, accepted and already revoked
// invitations keep their times and derived state, including an invitation that
// expires exactly at the deletion time.
func TestDeleteBillingAccountPreservesInvitationHistory(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	base := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	deleteAccount := func(accountID string) {
		t.Helper()
		env.Clock.Set(base)
		if _, err := owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: accountID})); err != nil {
			t.Fatalf("DeleteBillingAccount: %v", err)
		}
	}
	deleteTime := func(accountID string) time.Time {
		t.Helper()
		var at time.Time
		if err := env.DB.Pool.QueryRow(ctx(), `SELECT delete_time FROM billing_accounts WHERE billing_account_id = $1`, accountID).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at.UTC()
	}

	// Calibrate: a deletion that starts from the pinned clock stores a fixed
	// deletion time, so the second account can seed an invitation that expires
	// exactly at its own deletion time.
	calibration := createAccount(t, owner, "Calibration").GetBillingAccountId()
	deleteAccount(calibration)
	deletedAt := deleteTime(calibration)
	if !deletedAt.After(base.Add(-time.Nanosecond)) {
		t.Fatalf("calibration delete_time = %v, want at or after %v", deletedAt, base)
	}

	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	type seeded struct {
		id      string
		expire  time.Time
		accept  *time.Time
		revoke  *time.Time
		revoked bool // true when the deletion must set revoke_time to the deletion time
	}
	acceptedAt := base.Add(-2 * time.Hour)
	revokedAt := base.Add(-3 * time.Hour)
	cases := []seeded{
		{id: "pending", expire: deletedAt.Add(time.Hour), revoked: true},
		{id: "expires-after", expire: deletedAt.Add(time.Microsecond), revoked: true},
		{id: "expires-at", expire: deletedAt},
		{id: "expired", expire: deletedAt.Add(-time.Hour)},
		{id: "accepted", expire: deletedAt.Add(time.Hour), accept: &acceptedAt},
		{id: "already-revoked", expire: deletedAt.Add(time.Hour), revoke: &revokedAt},
	}
	for i, c := range cases {
		if _, err := env.DB.Pool.Exec(ctx(), `INSERT INTO billing_account_invitations
			(invitation_id, billing_account_id, token_sha256, email, email_key, role,
				inviter_user_id, create_time, expire_time, accept_time, accepted_user_id, revoke_time)
			VALUES ($1::uuid, $2, sha256(convert_to($3, 'UTF8')), $3, $3, 'viewer', $4, $5, $6, $7,
				CASE WHEN $7::timestamptz IS NULL THEN NULL ELSE $4 END, $8)`,
			fmt.Sprintf("018d0000-0000-7000-8000-%012d", i+1), accountID, c.id+"@example.com", owner.ID,
			base.Add(-24*time.Hour), c.expire, c.accept, c.revoke); err != nil {
			t.Fatal(err)
		}
	}
	deleteAccount(accountID)
	if got := deleteTime(accountID); !got.Equal(deletedAt) {
		t.Fatalf("delete_time = %v, want the calibrated %v for the equality case", got, deletedAt)
	}

	for i, c := range cases {
		var accept, revoke *time.Time
		var expire time.Time
		if err := env.DB.Pool.QueryRow(ctx(), `SELECT expire_time, accept_time, revoke_time FROM billing_account_invitations
			WHERE invitation_id = $1::uuid`, fmt.Sprintf("018d0000-0000-7000-8000-%012d", i+1)).Scan(&expire, &accept, &revoke); err != nil {
			t.Fatal(err)
		}
		if !expire.Equal(c.expire) {
			t.Errorf("%s: expire_time = %v, want %v", c.id, expire, c.expire)
		}
		if (accept == nil) != (c.accept == nil) || (accept != nil && !accept.Equal(*c.accept)) {
			t.Errorf("%s: accept_time = %v, want %v", c.id, accept, c.accept)
		}
		switch {
		case c.revoked:
			if revoke == nil || !revoke.Equal(deletedAt) {
				t.Errorf("%s: revoke_time = %v, want the deletion time %v", c.id, revoke, deletedAt)
			}
		case c.revoke != nil:
			if revoke == nil || !revoke.Equal(*c.revoke) {
				t.Errorf("%s: revoke_time = %v, want the earlier %v", c.id, revoke, *c.revoke)
			}
		default:
			if revoke != nil {
				t.Errorf("%s: revoke_time = %v, want none", c.id, revoke)
			}
		}
	}
}
