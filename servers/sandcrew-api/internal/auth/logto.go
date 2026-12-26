// SPDX-License-Identifier: FSL-1.1-ALv2

package auth

import (
	"context"
	"errors"

	"github.com/delinoio/mono/servers/internal/logtojwt"
)

// The API resource defines separate scopes for user and delegated calls.
// Membership and role checks always use the acting user.
const (
	RequiredScope  = "sandcrew:use"
	DelegatedScope = "sandcrew:act-for-user"
	ReadOnlyScope  = "sandcrew:act-for-user-read-only"
)

// ErrInvalidToken is returned for every token that fails validation. The
// caller turns it into unauthenticated without the detail.
var ErrInvalidToken = errors.New("invalid access token")

type LogtoConfig = logtojwt.Config

// LogtoValidator checks the scopes of user and delegated machine tokens.
type LogtoValidator struct {
	validator *logtojwt.Validator
}

// NewLogtoValidator returns a validator. Keys load on demand.
func NewLogtoValidator(cfg LogtoConfig) *LogtoValidator {
	return &LogtoValidator{validator: logtojwt.NewValidator(cfg)}
}

// Validate checks a bearer token and returns the verified claims.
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
		// Reject ambiguous grants so a read-only client cannot use a broader role.
		if token.Type != "at+jwt" || token.HasScope(DelegatedScope) == token.HasScope(ReadOnlyScope) {
			return logtojwt.Token{}, ErrInvalidToken
		}
	} else if !token.HasScope(RequiredScope) {
		return logtojwt.Token{}, ErrInvalidToken
	}
	return token, nil
}
