// SPDX-License-Identifier: FSL-1.1-ALv2

package auth

import "context"

// PrincipalKind is the kind of credential that authenticated a caller.
type PrincipalKind int

const (
	PrincipalUnspecified PrincipalKind = iota
	// PrincipalUser authenticated with a Logto access token.
	PrincipalUser
	// PrincipalAPIKey authenticated with a personal API key. It acts as the
	// key's user in the key's organization only.
	PrincipalAPIKey
	// PrincipalDelegated is a machine-to-machine client acting for a user.
	PrincipalDelegated
)

// String returns the stable log value of the kind.
func (k PrincipalKind) String() string {
	switch k {
	case PrincipalUser:
		return "user"
	case PrincipalAPIKey:
		return "api_key"
	case PrincipalDelegated:
		return "delegated"
	}
	return "unspecified"
}

// Principal identifies both the acting user and the credential used.
type Principal struct {
	OriginClientID  string
	KeyMembershipID string
	Kind            PrincipalKind
	// UserID is the acting user's Logto ID for every credential kind.
	UserID string
	// ClientID is the Logto application ID only for delegated calls.
	ClientID string
	// APIKeyID and OrganizationID are set only for a personal API key.
	APIKeyID       string
	OrganizationID string
}

// IsUser reports whether the principal used a Logto user access token.
func (p Principal) IsUser() bool { return p.Kind == PrincipalUser }

// IsAPIKey reports whether the principal used a personal API key.
func (p Principal) IsAPIKey() bool { return p.Kind == PrincipalAPIKey }

type principalKey struct{}

// WithPrincipal stores the principal in ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the principal of ctx.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}
