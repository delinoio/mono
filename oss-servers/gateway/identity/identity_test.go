// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

var now = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

const email = "first@example.test"
const password = "demo password for tests"

func setup(t *testing.T) (*State, Session) {
	t.Helper()
	s := &State{}
	session, err := s.Bootstrap(email, password, now)
	if err != nil || session.Workspace == "" || session.Actor == "" || session.Token == "" {
		t.Fatalf("invalid bootstrap: %v", err)
	}
	return s, session
}
func run(t *testing.T, s *State, actor, action string, in input, want error) any {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.Execute(actor, action, raw, now)
	if !errors.Is(err, want) {
		t.Fatalf("%s returned %v, expected %v", action, err, want)
	}
	return out
}

func TestBootstrapAndRecovery(t *testing.T) {
	t.Parallel()
	s, session := setup(t)
	if _, err := s.Bootstrap("another@example.test", password, now); !errors.Is(err, ErrConflict) {
		t.Fatal("second bootstrap accepted")
	}
	if !s.Authorize(session.Actor, session.Workspace, ManageKeys) || s.Authorize(session.Actor, "unknown", View) {
		t.Fatal("workspace grant")
	}
	for _, token := range []string{"", "other", session.ID, "dgv_inference"} {
		if _, err := s.Authenticate(token, now); !errors.Is(err, ErrUnauthenticated) {
			t.Fatal("accepted non-management token")
		}
	}
	if _, err := s.Authenticate(session.Token, session.Expires); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("expired token accepted")
	}
	login := input{Email: email, Password: password}
	second := run(t, s, "", "login", login, nil).(Session)
	list := run(t, s, session.Actor, "session.list", input{}, nil).([]Session)
	if len(list) != 2 || list[0].Token != "" || list[1].Token != "" {
		t.Fatal("session list must redact tokens")
	}
	run(t, s, session.Actor, "session.revoke", input{ID: second.ID}, nil)
	if _, err := s.Authenticate(second.Token, now); err == nil {
		t.Fatal("revoked token accepted")
	}
	ticket := run(t, s, session.Actor, "recover", input{User: session.Actor}, nil).(Ticket)
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{password, session.Token, ticket.Token} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("stored plaintext credential")
		}
	}
	s = &State{}
	if err := json.Unmarshal(raw, s); err != nil {
		t.Fatal(err)
	}
	reset := input{Token: ticket.Token, Password: "a new password"}
	fresh := run(t, s, "", "reset", reset, nil).(Session)
	run(t, s, "", "reset", reset, ErrUnauthenticated)
	run(t, s, "", "login", login, ErrUnauthenticated)
	if _, err := s.Authenticate(session.Token, now); err == nil {
		t.Fatal("old session survived recovery")
	}
	if actor, err := s.Authenticate(fresh.Token, now); err != nil || actor != session.Actor {
		t.Fatal("fresh session invalid")
	}
}

func TestTeamTransferAndAccessBoundaries(t *testing.T) {
	t.Parallel()
	s, owner := setup(t)
	old := s.Workspaces[owner.Workspace].Team
	org := s.Teams[old].Organization
	team := run(t, s, owner.Actor, "team.create", input{Name: "Next", Organization: org}, nil).(Team)
	var next string
	for _, w := range s.Workspaces {
		if w.Team == team.ID {
			next = w.ID
		}
	}
	if next == "" {
		t.Fatal("team without workspace")
	}
	ticket := run(t, s, owner.Actor, "invite", input{Scope: old, Role: Member, Email: "user@example.test"}, nil).(Ticket)
	accept := input{Token: ticket.Token, Password: password}
	user := run(t, s, "", "accept", accept, nil).(Session)
	run(t, s, "", "accept", accept, ErrUnauthenticated)
	if !s.Authorize(user.Actor, owner.Workspace, Use) || s.Authorize(user.Actor, owner.Workspace, ManageKeys) || s.Authorize(user.Actor, next, View) || s.AuthorizeScope(user.Actor, org, Use) {
		t.Fatal("membership escaped team")
	}
	run(t, s, user.Actor, "role.bind", input{Scope: old, User: user.Actor, Role: Owner}, ErrDenied)
	run(t, s, user.Actor, "recover", input{User: owner.Actor}, ErrDenied)
	run(t, s, user.Actor, "session.revoke", input{ID: owner.ID}, ErrDenied)
	transfer := input{Scope: old, User: user.Actor, Team: team.ID, Role: Viewer}
	run(t, s, owner.Actor, "team.transfer", transfer, nil)
	if s.Authorize(user.Actor, owner.Workspace, View) || !s.Authorize(user.Actor, next, View) || s.Authorize(user.Actor, next, Use) {
		t.Fatal("transfer retained wrong grants")
	}
	d := run(t, s, user.Actor, "identity.list", input{}, nil).(Directory)
	if len(d.Workspaces) != 1 || d.Workspaces[0].ID != next || len(d.Users) != 1 || d.Users[0].ID != user.Actor || len(d.Organizations) != 0 {
		t.Fatal("directory disclosed foreign records")
	}
	run(t, s, owner.Actor, "role.remove", input{User: user.Actor, Scope: team.ID}, nil)
	if s.Authorize(user.Actor, next, View) {
		t.Fatal("removed role retained grants")
	}
}

func TestServiceBoundToOwnerAndPermissions(t *testing.T) {
	t.Parallel()
	s, owner := setup(t)
	scope := s.Workspaces[owner.Workspace].Team
	ticket := run(t, s, owner.Actor, "invite", input{Email: "admin@example.test", Role: Admin, Scope: scope}, nil).(Ticket)
	admin := run(t, s, "", "accept", input{Token: ticket.Token, Password: password}, nil).(Session)
	run(t, s, admin.Actor, "role.bind", input{Scope: scope, Role: Viewer, User: owner.Actor}, ErrDenied)
	svc := input{Scope: scope, Name: "CI", Role: Member, Permissions: []Permission{ManageKeys}}
	run(t, s, admin.Actor, "service.create", svc, ErrDenied)
	svc.Permissions = []Permission{Use}
	issued := run(t, s, admin.Actor, "service.create", svc, nil).(IssuedService)
	actor, err := s.Authenticate(issued.Token, now)
	if err != nil || actor != issued.ID || issued.Owner != admin.Actor || !s.Authorize(actor, owner.Workspace, Use) || s.Authorize(actor, owner.Workspace, View) {
		t.Fatal("incorrect service grants")
	}
	raw, err := json.Marshal(s)
	if err != nil || bytes.Contains(raw, []byte(issued.Token)) {
		t.Fatal("plaintext service token")
	}
	run(t, s, actor, "invite", input{Scope: scope, Role: Member, Email: "denied@example.test"}, ErrDenied)
	pending := run(t, s, admin.Actor, "invite", input{Scope: scope, Role: Member, Email: "pending@example.test"}, nil).(Ticket)
	run(t, s, owner.Actor, "role.remove", input{User: admin.Actor, Scope: scope}, nil)
	if s.Authorize(actor, owner.Workspace, Use) {
		t.Fatal("removed service owner retained grants")
	}
	run(t, s, "", "accept", input{Token: pending.Token, Password: password}, ErrUnauthenticated)
	run(t, s, owner.Actor, "service.revoke", input{ID: issued.ID}, nil)
	if _, err := s.Authenticate(issued.Token, now); err == nil {
		t.Fatal("revoked service token accepted")
	}
}

// A direct team binding lowers the effective role of an organization owner, but
// only a team owner can change the team memberships of that person.
func TestInheritedOwnerProtectionWithTeamBinding(t *testing.T) {
	t.Parallel()
	s, owner := setup(t)
	team := s.Workspaces[owner.Workspace].Team
	org := s.Teams[team].Organization
	other := run(t, s, owner.Actor, "team.create", input{Organization: org, Name: "Other"}, nil).(Team)
	join := func(email, scope string, role Role) string {
		ticket := run(t, s, owner.Actor, "invite", input{Email: email, Scope: scope, Role: role}, nil).(Ticket)
		return run(t, s, "", "accept", input{Token: ticket.Token, Password: password}, nil).(Session).Actor
	}
	peer := join("peer@example.test", org, Owner)
	admin := join("admin@example.test", team, Admin)
	orgAdmin := join("organization-admin@example.test", org, Admin)
	run(t, s, owner.Actor, "role.bind", input{User: peer, Scope: team, Role: Member}, nil)
	for _, actor := range []string{admin, orgAdmin} {
		run(t, s, actor, "role.bind", input{User: peer, Scope: team, Role: Viewer}, ErrDenied)
		run(t, s, actor, "role.bind", input{User: peer, Scope: team, Role: Member}, ErrDenied)
		run(t, s, actor, "role.remove", input{User: peer, Scope: team}, ErrDenied)
		run(t, s, actor, "team.transfer", input{User: peer, Scope: team, Team: other.ID, Role: Viewer}, ErrDenied)
	}
	if s.Bindings[peer][team] != Member || s.role(peer, org) != Owner {
		t.Fatal("denied change altered grants")
	}

	// An organization admin role does not protect the team binding.
	run(t, s, owner.Actor, "role.bind", input{User: orgAdmin, Scope: team, Role: Member}, nil)
	run(t, s, admin, "role.bind", input{User: orgAdmin, Scope: team, Role: Viewer}, nil)
	run(t, s, admin, "role.remove", input{User: orgAdmin, Scope: team}, nil)

	run(t, s, owner.Actor, "role.bind", input{User: peer, Scope: team, Role: Viewer}, nil)
	run(t, s, owner.Actor, "role.remove", input{User: peer, Scope: team}, nil)
	if s.role(peer, team) != Owner {
		t.Fatal("organization owner role not restored")
	}
}

func TestInvalidAndExpired(t *testing.T) {
	t.Parallel()
	s, owner := setup(t)
	if _, err := s.Execute(owner.Actor, "invite", json.RawMessage("{"), now); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	run(t, s, "", "organization.create", input{Name: "No"}, ErrUnauthenticated)
	run(t, s, owner.Actor, "bootstrap", input{}, ErrInvalid)
	ticket := run(t, s, owner.Actor, "invite", input{Scope: s.Workspaces[owner.Workspace].Team, Role: Member, Email: "test@example.test"}, nil).(Ticket)
	s.Purge(ticket.Expires)
	if len(s.Invitations) != 0 || len(s.Sessions) != 0 {
		t.Fatal("stale credentials retained")
	}
	run(t, s, "", "accept", input{Token: ticket.Token, Password: password}, ErrUnauthenticated)
}

func TestPersonalGrantsAndWorkspaceRoleSeparation(t *testing.T) {
	t.Parallel()
	s, owner := setup(t)
	team := s.Workspaces[owner.Workspace].Team
	ticket := run(t, s, owner.Actor, "invite", input{Email: "viewer@example.test", Role: Viewer, Scope: team}, nil).(Ticket)
	user := run(t, s, "", "accept", input{Token: ticket.Token, Password: password}, nil).(Session)
	binding := input{Scope: owner.Actor, Role: Member, User: user.Actor}
	run(t, s, owner.Actor, "role.bind", binding, nil)
	if !s.AuthorizeScope(user.Actor, owner.Actor, Use) || s.Authorize(user.Actor, owner.Workspace, Use) {
		t.Fatal("personal grant altered workspace permissions")
	}
	run(t, s, owner.Actor, "role.remove", binding, nil)
	if s.AuthorizeScope(user.Actor, owner.Actor, View) {
		t.Fatal("personal grant survived removal")
	}
	run(t, s, user.Actor, "invite", input{Email: "new@example.test", Role: Owner, Scope: user.Actor}, ErrDenied)
}

func TestDirectoryWithoutWorkspace(t *testing.T) {
	t.Parallel()
	s, owner := setup(t)
	team := s.Workspaces[owner.Workspace].Team
	org := s.Teams[team].Organization
	ticket := run(t, s, owner.Actor, "invite", input{Scope: team, Role: Admin, Email: "admin@example.test"}, nil).(Ticket)
	admin := run(t, s, "", "accept", input{Token: ticket.Token, Password: password}, nil).(Session)
	delete(s.Workspaces, owner.Workspace)
	d := s.directory(admin.Actor)
	if d.InstallationOwner || len(d.Workspaces) != 0 || len(d.Teams) != 1 || len(d.Permissions[org]) != 0 || !slices.Contains(d.Permissions[team], Manage) {
		t.Fatal(d)
	}
	if d := s.directory(owner.Actor); !d.InstallationOwner || !slices.Contains(d.Permissions[org], Manage) {
		t.Fatal(d)
	}
	run(t, s, admin.Actor, "workspace.create", input{Team: team, Name: "First"}, nil)
}

// A caller derives without the lock on the State, so the credential that it
// compared with can be gone when it applies the result.
func TestPreparedPasswordNeedsTheSameCredential(t *testing.T) {
	t.Parallel()
	s, session := setup(t)
	raw, err := json.Marshal(input{Email: email, Password: password})
	if err != nil {
		t.Fatal(err)
	}
	work := s.PreparePassword("login", raw, now)
	work.Derive()
	if _, err := s.ExecutePrepared("", "login", raw, work, now); err != nil {
		t.Fatal(err)
	}
	ticket := run(t, s, session.Actor, "recover", input{User: session.Actor}, nil).(Ticket)
	run(t, s, "", "reset", input{Token: ticket.Token, Password: "another password for tests"}, nil)
	if _, err := s.ExecutePrepared("", "login", raw, work, now); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("signed in with a replaced password", err)
	}
	if s.PreparePassword("reset", []byte(`{"Token":"`+ticket.Token+`"}`), now) != nil {
		t.Fatal("derived for a spent ticket")
	}
}
