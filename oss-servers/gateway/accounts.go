// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

// attestation records the statement of a person that an upstream account is
// their own and that the provider's terms allow its use through a gateway.
type attestation struct {
	At time.Time
	// By is the actor of the call. It is the person or their service account.
	By string
}

// The reasons for which an owned account cannot serve a request.
const (
	reasonNotOwner    = "account_owner_denied"
	reasonKeyHolder   = "key_holder_denied"
	reasonOwnerAbsent = "account_owner_unavailable"
)

// providers lists every provider that accepts the credential. The registered
// provider comes first.
func (c credential) providers() []string {
	return append([]string{c.Provider}, c.Endpoints...)
}

func (c credential) serves(provider string) bool {
	return provider != "" && slices.Contains(c.providers(), provider)
}

// home is the routing scope of the shared state of an account. It contains the
// owner, so that another person cannot join the quota or the cooldown of an
// account by choosing the same Account or QuotaGroup name.
func (c credential) home() string {
	if c.Owner == "" {
		return c.Provider
	}
	return c.Owner + "/" + c.Provider
}

func (c credential) account() string { return c.Provider + "/" + cmp.Or(c.Account, c.Name) }

// ownerActive reports whether the owner of an account can still use the
// workspace. A password recovery stops the account until the person confirms it
// again, because somebody else started that recovery.
func (s *state) ownerActive(ws string, c credential) bool {
	return c.Owner != "" && c.Attestation != nil && s.Identity.Authorize(c.Owner, ws, identity.Use) &&
		!s.Identity.RecoveredSince(c.Owner, c.Attestation.At)
}

// ownerDenial returns the reason for which a virtual key cannot use a
// credential. An owned account serves only the keys of its owner whose token
// went to the owner. A service account counts as the person who created it.
func (s *state) ownerDenial(ws string, c credential, a keys.Access) string {
	switch {
	case c.Owner == "":
		return ""
	case s.Identity.Person(a.Owner) != c.Owner:
		return reasonNotOwner
	case a.Holder != c.Owner:
		return reasonKeyHolder
	case !s.ownerActive(ws, c):
		return reasonOwnerAbsent
	}
	return ""
}

// backgroundCredential reports whether a scheduled request can read a key.
func (s *state) backgroundCredential(ws string, c credential) bool {
	return len(c.Value.Ciphertext) > 0 && s.backgroundUse(ws, c)
}

// backgroundUse reports whether a scheduled request can use a credential. Never
// use a key that its owner restricted to people or virtual keys. An owned
// account is different: a request for its owner alone involves no other person.
func (s *state) backgroundUse(ws string, c credential) bool {
	if c.Owner != "" {
		return s.ownerActive(ws, c)
	}
	return c.Users == nil && c.Keys == nil
}

// claimOwner applies the ownership part of credential.set. Each call replaces
// the secret, so an owner can turn the credential into a shared one with it.
func (s *state) claimOwner(c *credential, exists bool, actor, owner string, own *bool, now time.Time) error {
	person := s.Identity.Person(actor)
	if exists && c.Owner != "" && c.Owner != person {
		return schema.New(errDenied, "/Name", "Only the owner of this account can change it.", "Use a new name. An administrator can remove the account with credential.revoke.")
	}
	if owner != "" && owner != person {
		return schema.New(errDenied, "/Owner", "You can register only your own account.", "Omit Owner. The account then belongs to you.")
	}
	switch {
	case own != nil && *own:
		if person == "" {
			return errDenied
		}
		c.Owner, c.Attestation = person, &attestation{At: now, By: actor}
	case owner != "" && c.Owner == "":
		return invalid("/OwnAccount", "Confirm that this is your own account.", "Set OwnAccount to true if the account belongs to you and the provider's terms allow this use.")
	case own != nil:
		if owner != "" {
			return invalid("/Owner", "A shared credential has no owner.", "Omit Owner, or set OwnAccount to true.")
		}
		c.Owner, c.Attestation = "", nil
	case c.Owner != "" && s.Identity.RecoveredSince(c.Owner, c.Attestation.At):
		return invalid("/OwnAccount", "Your password was reset with a recovery ticket. Confirm again that this is your own account.", "Set OwnAccount to true if the account belongs to you and the provider's terms allow this use.")
	}
	return nil
}

// canSync reports whether an actor can read a provider's model index with a
// credential. Only its owner can use an owned account.
func (s *state) canSync(ws string, c credential, actor string) bool {
	return c.Owner == "" || s.Identity.Person(actor) == c.Owner && s.ownerActive(ws, c)
}

func sameOrigin(a, b string) bool {
	left, err := url.Parse(a)
	if err != nil {
		return false
	}
	right, err := url.Parse(b)
	return err == nil && left.Host != "" && strings.EqualFold(left.Scheme, right.Scheme) && strings.EqualFold(left.Host, right.Host)
}

// validEndpoints keeps a key at the vendor for which a person entered it.
func validEndpoints(cfg settings, c credential) error {
	home := cfg.Providers[c.Provider]
	for i, name := range c.Endpoints {
		path := schema.Path("Endpoints", i)
		p, ok := cfg.Providers[name]
		switch {
		case !ok || p.Mock:
			return invalid(path, "This real provider does not exist in the workspace.", "Call provider.list to see the configured providers, or add one with provider.set.")
		case name == c.Provider || slices.Contains(c.Endpoints[:i], name):
			return invalid(path, "Each provider of a credential must be different.", "")
		case !sameOrigin(home.BaseURL, p.BaseURL):
			return invalid(path, "This provider has a different host than Provider, so it cannot receive the same key.", "Register a separate credential for this provider.")
		}
	}
	return nil
}

// usesFit reports whether the pools and routes that name a credential can keep
// it after a change of its owner or its providers.
func usesFit(cfg settings, c credential) bool {
	for _, p := range cfg.Pools {
		if p.Owner != c.Owner && slices.ContainsFunc(p.Members, func(m poolMember) bool { return m.Key == c.Name }) {
			return false
		}
	}
	for _, a := range cfg.Aliases {
		if slices.ContainsFunc(a.Routes, func(r route) bool { return r.Key == c.Name && !c.serves(r.Provider) }) {
			return false
		}
	}
	return true
}

// ownerCanUse checks only the ownership, for reports about potential use.
func (s *state) ownerCanUse(c credential, keyOwner string) bool {
	return c.Owner == "" || s.Identity.Person(keyOwner) == c.Owner
}

// unresolved reports a secret reference that recently failed. An external
// rotation may recover, so another resolution is allowed after the wait.
func (c credential) unresolved(now time.Time) bool {
	return !c.Status.Verified && !c.Status.LastAttempt.IsZero() && now.Before(c.Status.LastAttempt.Add(30*time.Second))
}

func (c credential) candidate(ws string) routing.Candidate {
	return routing.Candidate{Namespace: ws, Provider: c.Provider, Account: c.account(), Key: c.Name, QuotaGroup: c.QuotaGroup, Home: c.home()}
}
