// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/url"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

type Verifier struct{ provider *oidc.IDTokenVerifier }
type Verified struct {
	issuer, subject, email string
	expiry                 time.Time
}

// NewVerifier accepts only an installation-configured issuer and client ID.
// Both discovery and Verify may use the network, outside the state transaction.
func NewVerifier(ctx context.Context, issuer, clientID string) (*Verifier, error) {
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || clientID == "" {
		return nil, ErrInvalid
	}
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, ErrUnauthenticated
	}
	return &Verifier{provider.VerifierContext(ctx, &oidc.Config{ClientID: clientID})}, nil
}

func (v *Verifier) Verify(ctx context.Context, token string) (Verified, error) {
	if v == nil || v.provider == nil {
		return Verified{}, ErrDenied
	}
	id, err := v.provider.Verify(ctx, token)
	if err != nil || id.Subject == "" || id.Issuer == "" || len(id.Audience) != 1 {
		return Verified{}, ErrUnauthenticated
	}
	var claims struct {
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
	}
	if id.Claims(&claims) != nil || !claims.Verified || NormalizeEmail(claims.Email) == "" {
		return Verified{}, ErrUnauthenticated
	}
	return Verified{id.Issuer, id.Subject, NormalizeEmail(claims.Email), id.Expiry}, nil
}

// OIDC binds an existing local account while authenticated. A new login
// matches issuer and stable subject. An email address alone cannot grant access.
func (s *State) OIDC(actor string, v Verified, now time.Time) (Session, error) {
	if v.issuer == "" || v.subject == "" || !now.Before(v.expiry) {
		return Session{}, ErrUnauthenticated
	}
	for _, a := range s.Accounts {
		if a.Issuer == v.issuer && a.Subject == v.subject {
			if actor != "" && actor != a.ID {
				return Session{}, ErrDenied
			}
			return s.session(a.ID, now), nil
		}
	}
	if actor == "" {
		return Session{}, ErrUnauthenticated
	}
	a, ok := s.Accounts[actor]
	if !ok || a.Email != v.email || a.Issuer != "" {
		return Session{}, ErrDenied
	}
	a.Issuer, a.Subject = v.issuer, v.subject
	s.Accounts[actor] = a
	return s.session(actor, now), nil
}
