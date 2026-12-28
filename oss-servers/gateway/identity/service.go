// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto/rand"
	"maps"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

// ServiceTokenPrefix marks the bearer token of a service account.
const ServiceTokenPrefix = "dgsa_"

// MaxServiceLifetime bounds an explicit service expiry. A service without an
// expiry stays valid until someone revokes it or its owner loses access.
const MaxServiceLifetime = 365 * 24 * time.Hour

// ErrPersonRequired refuses an identity action to an authenticated service. It
// describes only the caller, so it says the same for each input.
var ErrPersonRequired = schema.New(ErrDenied, "", "A service account cannot use this action.", "Sign in as a person to manage people, service accounts, teams and workspaces.")

// Service is a program identity. Scope is a team or organization. Workspace
// optionally narrows the service to one workspace of that team.
type Service struct {
	ID, Name, Owner, Scope string
	Permissions            []Permission
	Workspace              string    `json:",omitempty"`
	ExpiresAt              time.Time `json:",omitzero"`
}

func (s Service) expired(now time.Time) bool {
	return !s.ExpiresAt.IsZero() && !now.Before(s.ExpiresAt)
}

type IssuedService struct {
	Service
	Token string
}

// AuthenticateService accepts only a live service token. It never accepts a
// personal session, so an embedding server can offer service access alone.
func (s *State) AuthenticateService(token string, now time.Time) (string, error) {
	svc, ok := s.Services[s.ServiceTokens[digest(token)]]
	if !ok || svc.expired(now) {
		return "", ErrUnauthenticated
	}
	return svc.ID, nil
}

func (s *State) createService(actor string, in input, now time.Time) (IssuedService, error) {
	svc := Service{Name: in.Name, Owner: actor, Scope: in.Scope, Permissions: in.Permissions, ExpiresAt: in.ExpiresAt}
	if w, ok := s.Workspaces[in.Scope]; ok {
		svc.Scope, svc.Workspace = w.Team, w.ID
	}
	// An account ID passes canGrant for its own person (role treats the account
	// as the owner of its personal scope), but a service of that scope would
	// match no team, organization or workspace and reach nothing. Personal
	// scopes stay valid for role.bind, so refuse them only here.
	if _, personal := s.Accounts[svc.Scope]; personal {
		return IssuedService{}, schema.New(ErrInvalid, "/Scope", "A service account needs a team, an organization or a workspace as its scope.", "Call identity.list to find the ID of a team, an organization or a workspace.")
	}
	if !s.canGrant(actor, svc.Scope, in.Role) {
		return IssuedService{}, ErrDenied
	}
	if len(in.Permissions) == 0 {
		return IssuedService{}, schema.New(ErrInvalid, "/Permissions", "A service account needs at least one permission.", "Use view, use, manage or manage_keys.")
	}
	if svc.expired(now) || svc.ExpiresAt.After(now.Add(MaxServiceLifetime)) {
		return IssuedService{}, schema.New(ErrInvalid, "/ExpiresAt", "The expiry must be in the future and at most 365 days away.", "Omit ExpiresAt for a service account that lasts until someone revokes it.")
	}
	for _, p := range in.Permissions {
		if !in.Role.allows(p) || !s.AuthorizeScope(actor, svc.Scope, p) || p == ManageRoles {
			return IssuedService{}, ErrDenied
		}
	}
	svc.ID = id(now)
	// A managed installation starts without service records.
	if s.Services == nil {
		s.Services = map[string]Service{}
	}
	if s.ServiceTokens == nil {
		s.ServiceTokens = map[string]string{}
	}
	s.Services[svc.ID] = svc
	s.bind(svc.ID, svc.Scope, in.Role)
	token := ServiceTokenPrefix + rand.Text()
	s.ServiceTokens[digest(token)] = svc.ID
	return IssuedService{svc, token}, nil
}

func (s *State) revokeService(actor, user string) error {
	svc, ok := s.Services[user]
	if !ok || (actor != svc.Owner && !s.canGrant(actor, svc.Scope, s.Bindings[user][svc.Scope])) {
		return ErrDenied
	}
	s.dropService(user)
	return nil
}

func (s *State) dropService(id string) {
	delete(s.Services, id)
	delete(s.Bindings, id)
	maps.DeleteFunc(s.ServiceTokens, func(_, v string) bool { return v == id })
}

func (s *State) purgeServices(now time.Time) {
	for id, svc := range s.Services {
		if svc.expired(now) {
			s.dropService(id)
		}
	}
}
