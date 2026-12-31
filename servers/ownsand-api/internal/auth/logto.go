// SPDX-License-Identifier: FSL-1.1-ALv2

package auth

import (
	"context"
	"errors"

	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/productaccess"
)

// RequiredScope is the scope that every OwnSand user RPC requires in the
// Logto access token. Roles inside an organization come from OwnSand's own
// membership table, not from token scopes.
const RequiredScope = "ownsand:use"

// ErrInvalidToken matches every token rejection.
var ErrInvalidToken = errors.New("invalid access token")

type RejectReason = logtojwt.RejectReason

const (
	rejectTokenKind    RejectReason = "token_kind"
	rejectMissingScope RejectReason = "missing_scope"
)

// InvalidTokenError carries a fixed reason for service logs.
type InvalidTokenError struct {
	reason RejectReason
}

func (e *InvalidTokenError) Error() string        { return ErrInvalidToken.Error() }
func (e *InvalidTokenError) Unwrap() error        { return ErrInvalidToken }
func (e *InvalidTokenError) Reason() RejectReason { return e.reason }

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
	token, err := v.validate(ctx, raw)
	if err != nil {
		return "", err
	}
	if token.MachineToMachine() {
		return "", &InvalidTokenError{reason: rejectTokenKind}
	}
	if !token.HasScope(RequiredScope) {
		return "", &InvalidTokenError{reason: rejectMissingScope}
	}
	return token.Subject, nil
}

// ErrUserToken distinguishes a signed user token mixed with delegation headers.
var ErrUserToken = errors.New("unexpected user token")

const DelegatedScope = "ownsand:act-for-user"

// ValidateDelegated checks the OwnSand audience and machine token before
// returning the client ID for the service allowlist.
func (v *LogtoValidator) ValidateDelegated(ctx context.Context, raw string) (string, error) {
	token, err := v.validate(ctx, raw)
	if err != nil {
		return "", err
	}
	if !token.MachineToMachine() {
		return "", ErrUserToken
	}
	if token.Type != "at+jwt" {
		return "", &InvalidTokenError{reason: rejectTokenKind}
	}
	if !token.HasScope(DelegatedScope) {
		return "", &InvalidTokenError{reason: rejectMissingScope}
	}
	return token.ClientID, nil
}

// ValidateManaged accepts only the configured machine on the OwnSand audience.
// It reports the caller's own context error as Validate does.
func (v *LogtoValidator) ValidateManaged(ctx context.Context, raw, client string) error {
	token, err := v.validate(ctx, raw)
	if err != nil {
		return err
	}
	if !token.MachineToMachine() || client == "" || token.ClientID != client {
		return &InvalidTokenError{reason: rejectTokenKind}
	}
	if !token.HasScope(productaccess.ManagedScope) {
		return &InvalidTokenError{reason: rejectMissingScope}
	}
	return nil
}

func (v *LogtoValidator) validate(ctx context.Context, raw string) (logtojwt.Token, error) {
	token, err := v.validator.Validate(ctx, raw)
	if err == nil {
		return token, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
		return logtojwt.Token{}, ctxErr
	}
	var invalid *logtojwt.InvalidTokenError
	if errors.As(err, &invalid) {
		return logtojwt.Token{}, &InvalidTokenError{reason: invalid.Reason}
	}
	return logtojwt.Token{}, ErrInvalidToken
}
