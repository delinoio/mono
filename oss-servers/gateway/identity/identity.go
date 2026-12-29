// SPDX-License-Identifier: Apache-2.0

// Package identity owns management identities. Callers serialize mutations in
// the installation transaction and audit the action, never the input or State.
package identity

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

var (
	ErrUnauthenticated = errors.New("authentication required")
	ErrDenied          = errors.New("permission denied")
	ErrInvalid         = errors.New("invalid identity settings")
	ErrConflict        = errors.New("identity conflict")
)

type Role string

const (
	Owner  Role = "owner"
	Admin  Role = "admin"
	Member Role = "member"
	Viewer Role = "viewer"
)

func (Role) EnumValues() []string { return schema.Names(Owner, Admin, Member, Viewer) }

type Permission string

const (
	View        Permission = "view"
	Use         Permission = "use"
	Manage      Permission = "manage"
	ManageKeys  Permission = "manage_keys"
	ManageRoles Permission = "manage_roles"
)

// EnumValues lists the permissions that a service account can receive. Only a
// person can hold ManageRoles.
func (Permission) EnumValues() []string { return schema.Names(View, Use, Manage, ManageKeys) }

func (r Role) allows(p Permission) bool {
	switch r {
	case Owner, Admin:
		return p == View || p == Use || p == Manage || p == ManageKeys || p == ManageRoles
	case Member:
		return p == View || p == Use
	case Viewer:
		return p == View
	}
	return false
}

type Organization struct{ ID, Name string }
type Team struct{ ID, Name, Organization string }
type Workspace struct{ ID, Name, Team string }
type User struct{ ID, Email string }
type Binding struct {
	User, Scope string
	Role        Role
}

type Session struct {
	Actor, ID, Workspace string
	Token                string `json:",omitempty"`
	Expires              time.Time
}

type account struct {
	User
	DirectoryOrganization string `json:",omitempty"`
	Salt                  string
	Digest                []byte
	Issuer, Subject       string
	// Recovered is the time of the last password reset with a recovery ticket.
	Recovered time.Time `json:",omitzero"`
}

type invitation struct {
	Email, Issuer, Scope string
	Role                 Role
	Expires              time.Time
}
type recovery struct {
	User    string
	Expires time.Time
}

// State is private installation data. Only return filtered projections to clients.
// Credentials and one-time tokens are indexed by digest, never by bearer value.
type State struct {
	Owner         string
	Organizations map[string]Organization
	Teams         map[string]Team
	Workspaces    map[string]Workspace
	Accounts      map[string]account
	Services      map[string]Service
	Bindings      map[string]map[string]Role
	Sessions      map[string]Session
	ServiceTokens map[string]string
	Invitations   map[string]invitation
	Recoveries    map[string]recovery
}

func id(now time.Time) string {
	var b [16]byte
	rand.Read(b[:])
	for i, t := 5, now.UnixMilli(); i >= 0; i, t = i-1, t>>8 {
		b[i] = byte(t)
	}
	b[6] = 0x70 | b[6]&0xf
	b[8] = 0x80 | b[8]&0x3f
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func digest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NormalizeEmail returns the account lookup key or an empty string for invalid email.
func NormalizeEmail(email string) string {
	email = strings.ToLower(strings.TrimSpace(email))
	a, err := mail.ParseAddress(email)
	if err != nil || a.Address != email || len(email) > 254 {
		return ""
	}
	return email
}

func (s *State) find(email string) account {
	if email != "" {
		for _, a := range s.Accounts {
			if a.Email == email {
				return a
			}
		}
	}
	return account{}
}

func derive(password, salt string) ([]byte, error) {
	if len(password) < 12 || len(password) > 1024 {
		return nil, schema.New(ErrInvalid, "/Password", "The password must have 12 to 1024 bytes.", "")
	}
	return pbkdf2.Key(sha256.New, password, []byte(salt), 600000, 32)
}

func newAccount(email, password string, now time.Time) (account, error) {
	if email == "" {
		return account{}, ErrInvalid
	}
	a := account{User: User{id(now), email}, Salt: rand.Text()}
	hash, err := derive(password, a.Salt)
	if err != nil {
		return account{}, err
	}
	a.Digest = hash
	return a, nil
}

// Bootstrap is a local-only operation. Checking and writing the installation
// owner must happen under the same database lock, even across replicas.
func (s *State) Bootstrap(email, password string, now time.Time) (Session, error) {
	if s.Owner != "" || len(s.Accounts) != 0 {
		return Session{}, ErrConflict
	}
	a, err := newAccount(NormalizeEmail(email), password, now)
	if err != nil {
		return Session{}, err
	}
	*s = State{
		Owner:         a.ID,
		Organizations: map[string]Organization{},
		Teams:         map[string]Team{},
		Workspaces:    map[string]Workspace{},
		Accounts:      map[string]account{a.ID: a},
		Services:      map[string]Service{},
		Bindings:      map[string]map[string]Role{},
		Sessions:      map[string]Session{},
		ServiceTokens: map[string]string{},
		Invitations:   map[string]invitation{},
		Recoveries:    map[string]recovery{},
	}
	org := s.organization(a.ID, "Default", now)
	s.team(org.ID, "Default", now)
	return s.session(a.ID, now), nil
}

func (s *State) organization(actor, name string, now time.Time) Organization {
	org := Organization{id(now), name}
	s.Organizations[org.ID] = org
	s.bind(actor, org.ID, Owner)
	return org
}

func (s *State) team(org, name string, now time.Time) Team {
	t := Team{id(now), name, org}
	s.Teams[t.ID] = t
	s.workspace(t.ID, "Default", now)
	return t
}

func (s *State) workspace(team, name string, now time.Time) Workspace {
	w := Workspace{id(now), name, team}
	s.Workspaces[w.ID] = w
	return w
}

func (s *State) bind(user, scope string, role Role) {
	if s.Bindings[user] == nil {
		s.Bindings[user] = map[string]Role{}
	}
	s.Bindings[user][scope] = role
}

func (s *State) role(actor, scope string) Role {
	if actor == "" || scope == "" {
		return ""
	}
	if _, ok := s.Accounts[actor]; !ok {
		service, found := s.Services[actor]
		if !found || (service.Scope != scope && service.Scope != s.Teams[scope].Organization) {
			return ""
		}
	}
	if actor == scope && s.Accounts[actor].ID != "" {
		return Owner
	}
	if s.Organizations[scope].ID != "" || s.Accounts[scope].ID != "" {
		return s.Bindings[actor][scope]
	}
	if t, ok := s.Teams[scope]; ok {
		if r := s.Bindings[actor][scope]; r != "" {
			return r
		}
		return s.Bindings[actor][t.Organization]
	}
	return ""
}

// AuthorizeScope checks a resource's AuthScope independently from its workspace.
// A service is bounded by both its explicit grants and its owner's current role.
func (s *State) AuthorizeScope(actor, scope string, p Permission) bool {
	if !s.role(actor, scope).allows(p) {
		return false
	}
	if svc, ok := s.Services[actor]; ok {
		return slices.Contains(svc.Permissions, p) && s.Accounts[svc.Owner].ID != "" && s.role(svc.Owner, scope).allows(p)
	}
	return true
}

func (s *State) Authorize(actor, workspace string, p Permission) bool {
	w, ok := s.Workspaces[workspace]
	if limit := s.Services[actor].Workspace; limit != "" && limit != workspace {
		return false
	}
	return ok && s.AuthorizeScope(actor, w.Team, p)
}

func (s *State) personalSession(hash string, now time.Time) (Session, bool) {
	session, ok := s.Sessions[hash]
	return session, ok && now.Before(session.Expires) && s.Accounts[session.Actor].ID != ""
}

// AuthenticateSession binds a console tab to one personal session. A service
// token or a cookie for a different session cannot select its actor.
func (s *State) AuthenticateSession(id, token string, now time.Time) (string, error) {
	session, ok := s.personalSession(digest(token), now)
	if !ok || session.ID != id {
		return "", ErrUnauthenticated
	}
	return session.Actor, nil
}

func (s *State) Authenticate(token string, now time.Time) (string, error) {
	hash := digest(token)
	if session, ok := s.personalSession(hash, now); ok {
		return session.Actor, nil
	}
	return s.AuthenticateService(token, now)
}

func (s *State) session(actor string, now time.Time) Session {
	session := Session{Actor: actor, ID: id(now), Expires: now.Add(12 * time.Hour)}
	for _, w := range slices.Sorted(maps.Keys(s.Workspaces)) {
		if s.Authorize(actor, w, View) {
			session.Workspace = w
			break
		}
	}
	token := "dgs_" + rand.Text()
	s.Sessions[digest(token)] = session
	session.Token = token
	return session
}

// PasswordWork is the slow key derivation of login, accept or reset, apart from
// the state change that uses it. A caller that serializes State changes can
// derive without that lock: PreparePassword on a snapshot, then Derive, then
// ExecutePrepared on the current State.
type PasswordWork struct {
	password, salt string
	// observed is the account that login compares the password with. It is
	// empty for an unknown email address.
	observed account
	hash     []byte
	err      error
}

// PreparePassword reads what the derivation of an action needs and changes
// nothing. It returns nil when there is nothing to derive: another action,
// input that does not decode or a ticket that cannot be redeemed.
// ExecutePrepared then reports the reason.
func (s *State) PreparePassword(action string, raw json.RawMessage, now time.Time) *PasswordWork {
	var in input
	if schema.DecodeLoose(raw, &in, ErrInvalid) != nil {
		return nil
	}
	work := &PasswordWork{password: in.Password}
	switch action {
	case "login":
		work.observed = s.find(NormalizeEmail(in.Email))
		// Derive even for an unknown account to avoid an account existence oracle.
		work.salt = work.observed.Salt
		if work.salt == "" {
			work.salt = rand.Text()
		}
	case "accept":
		if _, ok := s.redeemableInvitation(in.Token, now); !ok {
			return nil
		}
		work.salt = rand.Text()
	case "reset":
		if _, ok := s.redeemableRecovery(in.Token, now); !ok {
			return nil
		}
		work.salt = rand.Text()
	default:
		return nil
	}
	return work
}

// Derive runs the key derivation. It reads no State.
func (w *PasswordWork) Derive() {
	if w != nil {
		w.hash, w.err = derive(w.password, w.salt)
	}
}

func (s *State) login(email string, work *PasswordWork, now time.Time) (Session, error) {
	if work == nil || work.err != nil || subtle.ConstantTimeCompare(work.hash, work.observed.Digest) != 1 {
		return Session{}, ErrUnauthenticated
	}
	// The derivation can be older than this State. Sign in only if the account
	// still has the email address and the password that it was compared with.
	a, seen := s.Accounts[work.observed.ID], work.observed
	if a.ID == "" || a.Email != NormalizeEmail(email) || a.Salt != seen.Salt || !bytes.Equal(a.Digest, seen.Digest) {
		return Session{}, ErrUnauthenticated
	}
	return s.session(a.ID, now), nil
}

func (s *State) Purge(now time.Time) {
	maps.DeleteFunc(s.Sessions, func(_ string, x Session) bool { return !now.Before(x.Expires) })
	maps.DeleteFunc(s.Recoveries, func(_ string, x recovery) bool { return !now.Before(x.Expires) })
	maps.DeleteFunc(s.Invitations, func(_ string, x invitation) bool { return !now.Before(x.Expires) })
	s.purgeServices(now)
}

// ExternalActor resolves a subject authenticated by the embedding server.
// Call only in a managed installation, under the installation write lock.
func (s *State) ExternalActor(subject string, create bool, now time.Time) (string, error) {
	if subject == "" || s.Owner != "" {
		return "", ErrUnauthenticated
	}
	for _, a := range s.Accounts {
		if a.DirectoryOrganization == "" && a.Subject == subject {
			return a.ID, nil
		}
	}
	if !create {
		return "", schema.New(ErrDenied, "", "This account has no workspace yet.", "Call identity.list once to create it.")
	}
	if s.Accounts == nil {
		s.Accounts = map[string]account{}
		s.Organizations = map[string]Organization{}
		s.Teams = map[string]Team{}
		s.Workspaces = map[string]Workspace{}
		s.Bindings = map[string]map[string]Role{}
	}
	actor := id(now)
	s.Accounts[actor] = account{User: User{ID: actor}, Subject: subject}
	org := s.organization(actor, "Default", now)
	s.team(org.ID, "Default", now)
	return actor, nil
}

type DirectoryMember struct {
	Organization, Membership, Subject string
	Role                              Role
}

func (s *State) DirectoryActor(member DirectoryMember) (string, error) {
	if s.Owner != "" || member.Subject == "" || member.Membership == "" || member.Organization == "" || (member.Role != Admin && member.Role != Member) {
		return "", ErrDenied
	}
	if s.Accounts == nil {
		s.Accounts = map[string]account{}
		s.Organizations = map[string]Organization{}
		s.Teams = map[string]Team{}
		s.Workspaces = map[string]Workspace{}
		s.Bindings = map[string]map[string]Role{}
	}
	actor, org := member.Membership, member.Organization
	if previous, exists := s.Accounts[actor]; exists && (previous.Subject != member.Subject || previous.DirectoryOrganization != org) {
		return "", ErrDenied
	}
	s.Accounts[actor] = account{User: User{ID: actor}, Subject: member.Subject, DirectoryOrganization: org}
	s.Organizations[org] = Organization{ID: org, Name: org}
	s.bind(actor, org, member.Role)
	return actor, nil
}

func (s *State) ServiceMember(token string, now time.Time) (DirectoryMember, error) {
	actor, err := s.AuthenticateService(token, now)
	if err != nil {
		return DirectoryMember{}, err
	}
	return s.KeyMember(s.Services[actor].Owner)
}

func (s *State) KeyMember(actor string) (DirectoryMember, error) {
	if service, ok := s.Services[actor]; ok {
		actor = service.Owner
	}
	owner := s.Accounts[actor]
	if owner.DirectoryOrganization == "" {
		return DirectoryMember{}, ErrDenied
	}
	return DirectoryMember{Membership: owner.ID, Organization: owner.DirectoryOrganization, Subject: owner.Subject}, nil
}
