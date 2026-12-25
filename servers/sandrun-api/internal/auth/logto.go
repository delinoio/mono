// SPDX-License-Identifier: FSL-1.1-ALv2

package auth

import (
	"context"
	"errors"

	"github.com/delinoio/mono/servers/internal/logtojwt"
)

// The required scope depends on the credential. Organization roles always
// come from SandRun memberships.
const (
	RequiredScope  = "sandrun:use"
	DelegatedScope = "sandrun:act-for-user"
)

// ErrInvalidToken is returned for every token that fails validation. The
// caller turns it into unauthenticated without the detail.
var ErrInvalidToken = errors.New("invalid access token")

type LogtoConfig = logtojwt.Config

// LogtoValidator checks user and delegated machine access tokens.
type LogtoValidator struct {
	validator *logtojwt.Validator
}

// NewLogtoValidator returns a validator. Keys load on demand.
func NewLogtoValidator(cfg LogtoConfig) *LogtoValidator {
	return &LogtoValidator{validator: logtojwt.NewValidator(cfg)}
}

// Validate checks the access token before the interceptor binds an acting user.
// When the caller's own context ends while the validator waits for signing
// keys, it returns that context error, so the caller can tell a canceled or
// expired request from a rejected token. A context error from the shared key
// fetch while the caller's context is still live (its own 10-second timeout)
// is an ordinary rejection.
func (v *LogtoValidator) Validate(ctx context.Context, raw string) (logtojwt.Token, error) {
	token, err := v.validator.Validate(ctx, raw)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			return logtojwt.Token{}, ctxErr
		}
		return logtojwt.Token{}, ErrInvalidToken
	}
	if token.MachineToMachine() {
		if token.Type != "at+jwt" || !token.HasScope(DelegatedScope) {
			return logtojwt.Token{}, ErrInvalidToken
		}
	} else if !token.HasScope(RequiredScope) {
		return logtojwt.Token{}, ErrInvalidToken
	}
	return token, nil
}
