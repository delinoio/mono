// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto/rand"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

type Directory struct {
	InstallationOwner bool
	Actor             string
	Organizations     []Organization
	Teams             []Team
	Workspaces        []Workspace
	Users             []User
	Services          []Service
	Bindings          []Binding
	Permissions       map[string][]Permission
}

func (s *State) directory(actor string) Directory {
	d := Directory{
		InstallationOwner: actor == s.Owner,
		Actor:             actor,
		Organizations:     []Organization{},
		Teams:             []Team{},
		Workspaces:        []Workspace{},
		Users:             []User{},
		Services:          []Service{},
		Bindings:          []Binding{},
		Permissions:       map[string][]Permission{},
	}
	for _, key := range slices.Sorted(maps.Keys(s.Workspaces)) {
		if !s.Authorize(actor, key, View) {
			continue
		}
		d.Workspaces = append(d.Workspaces, s.Workspaces[key])
		for _, p := range []Permission{View, Use, Manage, ManageKeys, ManageRoles} {
			if s.Authorize(actor, key, p) {
				d.Permissions[key] = append(d.Permissions[key], p)
			}
		}
	}
	addScope := func(key string) {
		for _, p := range []Permission{View, Manage, ManageRoles} {
			if s.AuthorizeScope(actor, key, p) {
				d.Permissions[key] = append(d.Permissions[key], p)
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(s.Teams)) {
		if s.AuthorizeScope(actor, key, View) {
			addScope(key)
			d.Teams = append(d.Teams, s.Teams[key])
		}
	}
	for _, key := range slices.Sorted(maps.Keys(s.Organizations)) {
		if s.AuthorizeScope(actor, key, View) {
			addScope(key)
			d.Organizations = append(d.Organizations, s.Organizations[key])
		}
	}
	for _, user := range slices.Sorted(maps.Keys(s.Bindings)) {
		visible := user == actor
		for _, scope := range slices.Sorted(maps.Keys(s.Bindings[user])) {
			if user == actor || s.AuthorizeScope(actor, scope, ManageRoles) {
				d.Bindings = append(d.Bindings, Binding{user, scope, s.Bindings[user][scope]})
				visible = true
			}
		}
		if !visible {
			continue
		}
		if a, ok := s.Accounts[user]; ok {
			d.Users = append(d.Users, a.User)
		}
		if svc, ok := s.Services[user]; ok {
			d.Services = append(d.Services, svc)
		}
	}
	return d
}

type input struct {
	ID, Name, Email, Password, Token, User, Scope, Organization, Team string
	Role                                                              Role
	Permissions                                                       []Permission
	ExpiresAt                                                         time.Time
}

// Input is the decoder type of all identity actions. Each action reads a subset.
type Input = input

type Ticket struct {
	Token   string
	Expires time.Time
}

func (s *State) canGrant(actor, scope string, role Role) bool {
	if !role.allows(View) || s.Accounts[actor].ID == "" || !s.AuthorizeScope(actor, scope, ManageRoles) {
		return false
	}
	// An admin can administer ordinary members. Only owners delegate administration.
	return s.role(actor, scope) == Owner || !role.allows(ManageRoles)
}

func (s *State) invite(actor string, in input, now time.Time) (Ticket, error) {
	if s.Accounts[in.Scope].ID != "" || !s.canGrant(actor, in.Scope, in.Role) {
		return Ticket{}, ErrDenied
	}
	email := NormalizeEmail(in.Email)
	if email == "" {
		return Ticket{}, schema.New(ErrInvalid, "/Email", "This value must be one plain email address.", "Use a value such as person@example.org.")
	}
	if s.find(email).ID != "" {
		return Ticket{}, ErrConflict
	}
	ticket := Ticket{"dgi_" + rand.Text(), now.Add(24 * time.Hour)}
	s.Invitations[digest(ticket.Token)] = invitation{email, actor, in.Scope, in.Role, ticket.Expires}
	return ticket, nil
}

func (s *State) redeemableInvitation(token string, now time.Time) (invitation, bool) {
	i, ok := s.Invitations[digest(token)]
	return i, ok && now.Before(i.Expires) && s.canGrant(i.Issuer, i.Scope, i.Role) && s.find(i.Email).ID == ""
}

func (s *State) accept(token string, work *PasswordWork, now time.Time) (Session, error) {
	i, ok := s.redeemableInvitation(token, now)
	if !ok || work == nil {
		return Session{}, ErrUnauthenticated
	}
	if i.Email == "" {
		return Session{}, ErrInvalid
	}
	if work.err != nil {
		return Session{}, work.err
	}
	a := account{User: User{id(now), i.Email}, Salt: work.salt, Digest: work.hash}
	s.Accounts[a.ID] = a
	s.bind(a.ID, i.Scope, i.Role)
	delete(s.Invitations, digest(token))
	return s.session(a.ID, now), nil
}

// Password resets affect every membership, so a team or organization admin
// must never be able to reset an account on the strength of a local role.
func (s *State) recover(actor, user string, now time.Time) (Ticket, error) {
	if actor != s.Owner || s.Accounts[user].ID == "" {
		return Ticket{}, ErrDenied
	}
	maps.DeleteFunc(s.Recoveries, func(_ string, r recovery) bool { return r.User == user })
	ticket := Ticket{"dgr_" + rand.Text(), now.Add(15 * time.Minute)}
	s.Recoveries[digest(ticket.Token)] = recovery{user, ticket.Expires}
	return ticket, nil
}

func (s *State) redeemableRecovery(token string, now time.Time) (account, bool) {
	r, ok := s.Recoveries[digest(token)]
	a := s.Accounts[r.User]
	return a, ok && now.Before(r.Expires) && a.ID != ""
}

func (s *State) reset(token string, work *PasswordWork, now time.Time) (Session, error) {
	a, ok := s.redeemableRecovery(token, now)
	if !ok || work == nil {
		return Session{}, ErrUnauthenticated
	}
	if work.err != nil {
		return Session{}, work.err
	}
	a.Salt, a.Digest = work.salt, work.hash
	a.Issuer, a.Subject = "", ""
	a.Recovered = now
	s.Accounts[a.ID] = a
	delete(s.Recoveries, digest(token))
	maps.DeleteFunc(s.Sessions, func(_ string, session Session) bool { return session.Actor == a.ID })
	return s.session(a.ID, now), nil
}

func (s *State) changeRole(actor, action string, in input) (any, error) {
	if in.User == actor || in.User == in.Scope || s.Accounts[in.User].ID == "" || !s.canGrant(actor, in.Scope, Member) {
		return nil, ErrDenied
	}
	old := s.Bindings[in.User][in.Scope]
	if current := s.role(in.User, in.Scope); current != "" && !s.canGrant(actor, in.Scope, current) {
		return nil, ErrDenied
	}
	// A direct team binding hides the organization role from s.role. An
	// organization owner keeps owner protection, so check that role separately.
	if s.Bindings[in.User][s.Teams[in.Scope].Organization] == Owner && !s.canGrant(actor, in.Scope, Owner) {
		return nil, ErrDenied
	}
	if old == Owner && s.Organizations[in.Scope].ID != "" && (action != "role.bind" || in.Role != Owner) {
		another := false
		for user, roles := range s.Bindings {
			if user != in.User && roles[in.Scope] == Owner && s.Accounts[user].ID != "" {
				another = true
				break
			}
		}
		if !another {
			return nil, ErrConflict
		}
	}
	switch action {
	case "role.bind":
		if !s.canGrant(actor, in.Scope, in.Role) {
			return nil, ErrDenied
		}
		s.bind(in.User, in.Scope, in.Role)
		return Binding{in.User, in.Scope, in.Role}, nil
	case "team.transfer":
		from := s.Teams[in.Scope]
		if old == "" || from.ID == "" || in.Scope == in.Team || s.Teams[in.Team].ID == "" || !s.canGrant(actor, in.Team, in.Role) {
			return nil, ErrDenied
		}
		// Transferring a team membership cannot silently strip a separate org
		// grant or replace an existing grant on the destination team.
		if s.Bindings[in.User][from.Organization] != "" || s.role(in.User, in.Team) != "" {
			return nil, ErrConflict
		}
		s.bind(in.User, in.Team, in.Role)
	case "role.remove":
		if old == "" {
			return nil, ErrConflict
		}
	}
	delete(s.Bindings[in.User], in.Scope)
	return struct{}{}, nil
}

// Execute never trusts the actor in the payload. Empty actor is valid only for
// signing in or redeeming a one-time ticket. Bootstrap has no RPC action.
// It derives passwords inline. A caller that holds a lock on the State must use
// PreparePassword and ExecutePrepared instead.
func (s *State) Execute(actor, action string, raw json.RawMessage, now time.Time) (any, error) {
	work := s.PreparePassword(action, raw, now)
	work.Derive()
	return s.ExecutePrepared(actor, action, raw, work, now)
}

// ExecutePrepared is Execute with the derivation that the caller already did.
// The work must come from the same action and input. It is nil for actions
// without a password.
func (s *State) ExecutePrepared(actor, action string, raw json.RawMessage, work *PasswordWork, now time.Time) (any, error) {
	var in input
	if err := schema.DecodeLoose(raw, &in, ErrInvalid); err != nil {
		return nil, err
	}
	s.Purge(now)
	switch action {
	case "login":
		return s.login(in.Email, work, now)
	case "accept":
		return s.accept(in.Token, work, now)
	case "reset":
		return s.reset(in.Token, work, now)
	}
	if actor == "" || (s.Accounts[actor].ID == "" && s.Services[actor].ID == "") {
		return nil, ErrUnauthenticated
	}
	if svc, ok := s.Services[actor]; ok && !s.AuthorizeScope(actor, svc.Scope, View) {
		return nil, ErrDenied
	}
	if action == "identity.list" {
		return s.directory(actor), nil
	}
	if s.Accounts[actor].ID == "" {
		return nil, ErrPersonRequired
	}
	if strings.HasSuffix(action, ".create") {
		in.Name = strings.TrimSpace(in.Name)
		if in.Name == "" || len(in.Name) > 128 {
			return nil, schema.New(ErrInvalid, "/Name", "The name must have 1 to 128 bytes.", "")
		}
	}
	switch action {
	case "organization.create":
		if actor != s.Owner {
			return nil, ErrDenied
		}
		return s.organization(actor, in.Name, now), nil
	case "team.create":
		if s.Organizations[in.Organization].ID == "" || !s.AuthorizeScope(actor, in.Organization, Manage) {
			return nil, ErrDenied
		}
		return s.team(in.Organization, in.Name, now), nil
	case "workspace.create":
		if s.Teams[in.Team].ID == "" || !s.AuthorizeScope(actor, in.Team, Manage) {
			return nil, ErrDenied
		}
		return s.workspace(in.Team, in.Name, now), nil
	case "invite":
		return s.invite(actor, in, now)
	case "recover":
		return s.recover(actor, in.User, now)
	case "role.bind", "role.remove", "team.transfer":
		result, err := s.changeRole(actor, action, in)
		if err == nil {
			// Once a grant is lost, restoring a role must not revive old invitations.
			maps.DeleteFunc(s.Invitations, func(_ string, i invitation) bool {
				return i.Issuer == in.User && !s.canGrant(i.Issuer, i.Scope, i.Role)
			})
		}
		return result, err
	case "service.create":
		return s.createService(actor, in, now)
	case "service.revoke":
		return struct{}{}, s.revokeService(actor, in.ID)
	case "session.list":
		sessions := []Session{}
		for _, key := range slices.Sorted(maps.Keys(s.Sessions)) {
			session := s.Sessions[key]
			if session.Actor == actor {
				sessions = append(sessions, session)
			}
		}
		return sessions, nil
	case "session.revoke":
		for key, session := range s.Sessions {
			if session.Actor == actor && session.ID == in.ID {
				delete(s.Sessions, key)
				return struct{}{}, nil
			}
		}
		return nil, ErrDenied
	}
	return nil, ErrInvalid
}

// BindForRestore checks the same personal authority as role.bind. The caller
// must supply a new destination team and a principal with no current grant.
func (s *State) BindForRestore(actor, user, team string, role Role) (any, error) {
	if s.Teams[team].ID == "" || s.role(user, team) != "" {
		return nil, ErrDenied
	}
	return s.changeRole(actor, "role.bind", input{User: user, Scope: team, Role: role})
}
