// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestServiceExpiry(t *testing.T) {
	s, owner := setup(t)
	team := s.Workspaces[owner.Workspace].Team
	in := input{Scope: team, Name: "agent", Role: Admin, Permissions: []Permission{View, Use, Manage}}
	for _, expires := range []time.Time{now, now.Add(-time.Second), now.Add(MaxServiceLifetime + time.Second)} {
		in.ExpiresAt = expires
		run(t, s, owner.Actor, "service.create", in, ErrInvalid)
	}
	in.ExpiresAt = now.Add(MaxServiceLifetime)
	run(t, s, owner.Actor, "service.create", in, nil)
	in.ExpiresAt = now.Add(time.Hour)
	issued := run(t, s, owner.Actor, "service.create", in, nil).(IssuedService)
	in.ExpiresAt = time.Time{}
	lasting := run(t, s, owner.Actor, "service.create", in, nil).(IssuedService)

	directory := run(t, s, owner.Actor, "identity.list", input{}, nil).(Directory)
	listed := slices.IndexFunc(directory.Services, func(v Service) bool { return v.ID == issued.ID })
	if listed < 0 || !directory.Services[listed].ExpiresAt.Equal(issued.ExpiresAt) {
		t.Fatal("expiry missing from the directory")
	}
	for _, authenticate := range []func(string, time.Time) (string, error){s.Authenticate, s.AuthenticateService} {
		if actor, err := authenticate(issued.Token, issued.ExpiresAt.Add(-time.Nanosecond)); err != nil || actor != issued.ID {
			t.Fatal("live service rejected")
		}
		if _, err := authenticate(issued.Token, issued.ExpiresAt); !errors.Is(err, ErrUnauthenticated) {
			t.Fatal("expired service accepted")
		}
		if actor, err := authenticate(lasting.Token, now.AddDate(10, 0, 0)); err != nil || actor != lasting.ID {
			t.Fatal("service without expiry rejected")
		}
	}
	if _, err := s.AuthenticateService(owner.Token, now); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("personal session accepted as a service token")
	}
	s.Purge(issued.ExpiresAt)
	if s.Services[issued.ID].ID != "" || s.Bindings[issued.ID] != nil || len(s.ServiceTokens) != 2 || s.Services[lasting.ID].ID == "" {
		t.Fatal("purge kept an expired service or removed a live one")
	}
	if s.Authorize(issued.ID, owner.Workspace, Use) {
		t.Fatal("expired service kept workspace access")
	}
}

func TestServiceLimitedToWorkspace(t *testing.T) {
	s, owner := setup(t)
	team := s.Workspaces[owner.Workspace].Team
	next := run(t, s, owner.Actor, "workspace.create", input{Team: team, Name: "Next"}, nil).(Workspace)
	in := input{Scope: owner.Workspace, Name: "agent", Role: Admin, Permissions: []Permission{View, Use, Manage, ManageKeys}}
	issued := run(t, s, owner.Actor, "service.create", in, nil).(IssuedService)
	if issued.Scope != team || issued.Workspace != owner.Workspace {
		t.Fatalf("unexpected scope %+v", issued.Service)
	}
	if !s.Authorize(issued.ID, owner.Workspace, ManageKeys) || s.Authorize(issued.ID, owner.Workspace, ManageRoles) || s.Authorize(issued.ID, next.ID, View) {
		t.Fatal("service escaped its workspace")
	}
	directory := run(t, s, issued.ID, "identity.list", input{}, nil).(Directory)
	if len(directory.Workspaces) != 1 || directory.Workspaces[0].ID != owner.Workspace || len(directory.Permissions[next.ID]) != 0 {
		t.Fatal("directory disclosed another workspace")
	}
	run(t, s, owner.Actor, "role.bind", input{User: issued.ID, Scope: team, Role: Owner}, ErrDenied)
}

// A service reaches only a team, an organization or one workspace, so a
// person's own account ID is not a valid scope even though it passes the
// grant check for that person.
func TestServiceRejectsPersonalScope(t *testing.T) {
	s, owner := setup(t)
	team := s.Workspaces[owner.Workspace].Team
	org := s.Teams[team].Organization
	ticket := run(t, s, owner.Actor, "invite", input{Scope: team, Role: Viewer, Email: "viewer@example.test"}, nil).(Ticket)
	viewer := run(t, s, "", "accept", input{Token: ticket.Token, Password: password}, nil).(Session)
	services, tokens := len(s.Services), len(s.ServiceTokens)
	for _, actor := range []string{owner.Actor, viewer.Actor} {
		run(t, s, actor, "service.create", input{Scope: actor, Name: "agent", Role: Viewer, Permissions: []Permission{View}}, ErrInvalid)
	}
	if len(s.Services) != services || len(s.ServiceTokens) != tokens {
		t.Fatal("a refused service left a record or a token")
	}
	for scope, want := range map[string]string{team: team, org: org} {
		in := input{Scope: scope, Name: "agent", Role: Viewer, Permissions: []Permission{View}}
		issued := run(t, s, owner.Actor, "service.create", in, nil).(IssuedService)
		if issued.Scope != want || issued.Workspace != "" {
			t.Fatalf("scope %s stored as %+v", scope, issued.Service)
		}
	}
}

// A service never manages an identity, whatever its role and permissions are.
func TestServiceCannotManageIdentities(t *testing.T) {
	s, owner := setup(t)
	team := s.Workspaces[owner.Workspace].Team
	org := s.Teams[team].Organization
	ticket := run(t, s, owner.Actor, "invite", input{Scope: team, Role: Member, Email: "user@example.test"}, nil).(Ticket)
	user := run(t, s, "", "accept", input{Token: ticket.Token, Password: password}, nil).(Session)
	in := input{Scope: org, Name: "agent", Role: Admin, Permissions: []Permission{View, Use, Manage, ManageKeys}}
	other := run(t, s, owner.Actor, "service.create", in, nil).(IssuedService)
	in.Permissions = append(in.Permissions, ManageRoles)
	run(t, s, owner.Actor, "service.create", in, ErrDenied)
	for action, in := range map[string]input{
		"service.create":      {Scope: team, Name: "child", Role: Viewer, Permissions: []Permission{View}},
		"service.revoke":      {ID: other.ID},
		"organization.create": {Name: "No"},
		"team.create":         {Name: "No", Organization: org},
		"workspace.create":    {Name: "No", Team: team},
		"invite":              {Scope: team, Role: Viewer, Email: "no@example.test"},
		"recover":             {User: user.Actor},
		"role.bind":           {Scope: team, User: user.Actor, Role: Viewer},
		"role.remove":         {Scope: team, User: user.Actor},
		"team.transfer":       {Scope: team, User: user.Actor, Team: team, Role: Viewer},
		"session.list":        {},
		"session.revoke":      {ID: owner.ID},
	} {
		run(t, s, other.ID, action, in, ErrDenied)
	}
	if _, err := s.OIDC(other.ID, Verified{"https://issuer.example", "subject", email, now.Add(time.Hour)}, now); !errors.Is(err, ErrDenied) {
		t.Fatal("service linked a person's login")
	}
}

// State from before expiries and hosted services has neither field nor map.
func TestServiceStateCompatibility(t *testing.T) {
	var s State
	if err := json.Unmarshal([]byte(`{"Owner":"","Services":null,"ServiceTokens":null}`), &s); err != nil {
		t.Fatal(err)
	}
	actor, err := s.ExternalActor("alice", true, now)
	if err != nil {
		t.Fatal(err)
	}
	var workspace string
	for id := range s.Workspaces {
		workspace = id
	}
	issued := run(t, &s, actor, "service.create", input{Scope: workspace, Name: "agent", Role: Viewer, Permissions: []Permission{View}}, nil).(IssuedService)
	raw, err := json.Marshal(issued.Service)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil || fields["ExpiresAt"] != nil {
		t.Fatalf("service without expiry reports one: %s", raw)
	}
	stored := Service{}
	if json.Unmarshal([]byte(`{"ID":"a","Name":"n","Owner":"o","Scope":"t","Permissions":["view"]}`), &stored) != nil || stored.expired(now) {
		t.Fatal("stored service expired after an upgrade")
	}
	delete(s.Accounts, actor)
	if s.Authorize(issued.ID, workspace, View) {
		t.Fatal("service outlived its owner")
	}
}
