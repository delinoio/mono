// SPDX-License-Identifier: FSL-1.1-ALv2

package auth

import (
	"context"
	"errors"

	"github.com/delinoio/mono/servers/internal/logtojwt"
)

// RequiredScope is the scope that every SandRun RPC requires in the
// Logto access token. Roles inside an organization come from SandRun's own
// membership table, not from token scopes. The Logto API resource
// `https://sandrun.api.delino.io` defines it (recorded in
// docs/servers-sandrun-api-foundation.md, Authentication).
const RequiredScope = "sandrun:use"

// ErrInvalidToken is returned for every token that fails validation. The
// caller turns it into unauthenticated without the detail.
var ErrInvalidToken = errors.New("invalid access token")

type LogtoConfig = logtojwt.Config

// LogtoValidator accepts user access tokens with the service's required scope.
type LogtoValidator struct {
	validator *logtojwt.Validator
}

// NewLogtoValidator returns a validator. Keys load on demand.
func NewLogtoValidator(cfg LogtoConfig) *LogtoValidator {
	return &LogtoValidator{validator: logtojwt.NewValidator(cfg)}
}

// Validate checks a bearer token and returns the Logto user ID (`sub`).
// When the caller's own context ends while the validator waits for signing
// keys, it returns that context error, so the caller can tell a canceled or
// expired request from a rejected token. A context error from the shared key
// fetch while the caller's context is still live (its own 10-second timeout)
// is an ordinary rejection.
func (v *LogtoValidator) Validate(ctx context.Context, raw string) (string, error) {
	token, err := v.validator.Validate(ctx, raw)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			return "", ctxErr
		}
		return "", ErrInvalidToken
	}
	if token.MachineToMachine() || !token.HasScope(RequiredScope) {
		return "", ErrInvalidToken
	}
	return token.Subject, nil
}
