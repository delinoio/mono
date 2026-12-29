// SPDX-License-Identifier: FSL-1.1-ALv2

// Package logtojwt validates Logto access tokens and caches the issuer's
// signing keys. See docs/repository-auth-contract.md and the authentication
// sections of docs/servers-accounts-api-foundation.md,
// docs/servers-ownsand-api-foundation.md and docs/servers-sandrun-api-foundation.md.
package logtojwt

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"golang.org/x/sync/singleflight"
)

// signatureAlgorithms are the JWS algorithms that the validator accepts.
// Logto signs with EC keys (ES384 by default) or RSA keys.
var signatureAlgorithms = []jose.SignatureAlgorithm{
	jose.ES256, jose.ES384, jose.ES512,
	jose.RS256, jose.RS384, jose.RS512,
	jose.PS256, jose.PS384, jose.PS512,
	jose.EdDSA,
}

// clockLeeway tolerates small clock differences in exp and nbf checks.
const clockLeeway = 30 * time.Second

// RejectReason says why a token failed validation. It goes into the
// `auth_rejected` log record; clients get only unauthenticated.
type RejectReason string

const (
	RejectMalformed  RejectReason = "malformed"
	RejectTokenType  RejectReason = "token_type"
	RejectUnknownKey RejectReason = "unknown_key"
	RejectSignature  RejectReason = "signature"
	RejectClaims     RejectReason = "claims"
)

// InvalidTokenError is returned for every token that fails validation.
type InvalidTokenError struct {
	Reason RejectReason
	cause  error
}

func (e *InvalidTokenError) Error() string { return "invalid access token: " + string(e.Reason) }

// Unwrap returns the cause of a failed key lookup when available.
func (e *InvalidTokenError) Unwrap() error { return e.cause }

// KeySetLoadFailed reports whether validation failed to load the key set.
// A missing key or a caller that stopped waiting is a different failure.
func (e *InvalidTokenError) KeySetLoadFailed(ctx context.Context) bool {
	return e.Reason == RejectUnknownKey && e.cause != nil &&
		!errors.Is(e.cause, errUnknownKeyID) && !errors.Is(e.cause, ctx.Err())
}

func invalid(reason RejectReason) error { return &InvalidTokenError{Reason: reason} }

// Token is a validated Logto access token.
type Token struct {
	// Type is the signed typ header, preserved for services that require a specific spelling.
	Type string
	// Subject is the Logto `sub`: the user ID for a user token and the
	// application ID for a machine-to-machine token.
	Subject string
	// ClientID is the `client_id` claim.
	ClientID string
	// Scopes are the space-separated values of the `scope` claim.
	Scopes []string
}

// MachineToMachine reports whether the token comes from the Logto client
// credentials grant: Logto sets `sub` to the application ID, equal to
// `client_id`, in such tokens.
func (t Token) MachineToMachine() bool {
	return t.ClientID != "" && t.Subject == t.ClientID
}

// HasScope reports whether the token carries scope.
func (t Token) HasScope(scope string) bool { return slices.Contains(t.Scopes, scope) }

// Config configures the Logto access token validator.
type Config struct {
	// Issuer is the expected `iss`, `<tenant endpoint>/oidc`.
	Issuer string
	// Audience is the expected `aud`, the API resource indicator.
	Audience string
	// JWKSURL is the key set URL. JWKSFile overrides it when set.
	JWKSURL  string
	JWKSFile string
	Client   *http.Client
	Now      func() time.Time
	Logger   *slog.Logger
}

// Validator validates Logto access tokens: signature, issuer, expiry,
// audience and the RFC 9068 token type, which rejects ID tokens.
type Validator struct {
	cfg Config

	// mu guards the key set and refresh state. Loads run outside the lock.
	mu          sync.Mutex
	keys        jose.JSONWebKeySet
	fetchedAt   time.Time
	attemptedAt time.Time
	fetching    bool

	refreshes singleflight.Group

	// Tests can shorten the HTTP fetch timeout.
	fetchTimeout time.Duration
}

// NewValidator returns a validator. It does not fetch keys until the
// first token arrives.
func NewValidator(cfg Config) *Validator {
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: fetchTimeout}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Validator{cfg: cfg, fetchTimeout: fetchTimeout}
}

type logtoClaims struct {
	jwt.Claims
	Scope    string `json:"scope"`
	ClientID string `json:"client_id"`
}

// Validate checks a bearer token. Every failure is an *InvalidTokenError.
func (v *Validator) Validate(ctx context.Context, raw string) (Token, error) {
	tok, err := jwt.ParseSigned(raw, signatureAlgorithms)
	if err != nil || len(tok.Headers) != 1 {
		return Token{}, invalid(RejectMalformed)
	}
	header := tok.Headers[0]
	// Logto access tokens are RFC 9068 JWTs with typ `at+jwt`. ID tokens
	// have another type, and their audience is the client ID; both checks
	// reject them.
	typ, _ := header.ExtraHeaders[jose.HeaderType].(string)
	if t := strings.ToLower(typ); t != "at+jwt" && t != "application/at+jwt" {
		return Token{}, invalid(RejectTokenType)
	}
	key, err := v.key(ctx, header.KeyID)
	if err != nil {
		return Token{}, &InvalidTokenError{Reason: RejectUnknownKey, cause: err}
	}
	var claims logtoClaims
	if err := tok.Claims(key, &claims); err != nil {
		return Token{}, invalid(RejectSignature)
	}
	if claims.Expiry == nil || claims.Subject == "" {
		return Token{}, invalid(RejectClaims)
	}
	expected := jwt.Expected{Issuer: v.cfg.Issuer, AnyAudience: jwt.Audience{v.cfg.Audience}, Time: v.cfg.Now()}
	if err := claims.ValidateWithLeeway(expected, clockLeeway); err != nil {
		return Token{}, invalid(RejectClaims)
	}
	return Token{Type: typ, Subject: claims.Subject, ClientID: claims.ClientID, Scopes: strings.Fields(claims.Scope)}, nil
}
