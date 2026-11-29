// SPDX-License-Identifier: FSL-1.1-ALv2

// Package auth validates Logto access tokens and applies the scope and token
// kind of each Connect service. The owning contracts are
// docs/repository-auth-contract.md (Token validation) and
// docs/servers-accounts-api-foundation.md (Authentication).
package auth

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/delinoio/mono/servers/internal/logtojwt"
)

type (
	Token             = logtojwt.Token
	RejectReason      = logtojwt.RejectReason
	InvalidTokenError = logtojwt.InvalidTokenError
	LogtoValidator    = logtojwt.Validator
)

const (
	RejectMalformed                 = logtojwt.RejectMalformed
	RejectTokenType                 = logtojwt.RejectTokenType
	RejectUnknownKey                = logtojwt.RejectUnknownKey
	RejectSignature                 = logtojwt.RejectSignature
	RejectClaims                    = logtojwt.RejectClaims
	RejectMissingToken RejectReason = "missing_token"
)

// LogtoConfig configures the Logto access token validator.
type LogtoConfig struct {
	// Issuer is the expected `iss`, `<tenant endpoint>/oidc`.
	Issuer string
	// Audience is the expected `aud`, the API resource indicator.
	Audience string
	// JWKSURL is the key set URL; empty selects `<Issuer>/jwks`.
	JWKSURL string
	Client  *http.Client
	Now     func() time.Time
	Logger  *slog.Logger
}

// NewLogtoValidator returns a validator. Keys load on demand.
func NewLogtoValidator(cfg LogtoConfig) *LogtoValidator {
	if cfg.JWKSURL == "" {
		cfg.JWKSURL = strings.TrimRight(cfg.Issuer, "/") + "/jwks"
	}
	return logtojwt.NewValidator(logtojwt.Config{
		Issuer: cfg.Issuer, Audience: cfg.Audience, JWKSURL: cfg.JWKSURL,
		Client: cfg.Client, Now: cfg.Now, Logger: cfg.Logger,
	})
}
