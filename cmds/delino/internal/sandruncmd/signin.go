// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/go/sandrun"
)

// errNoCredential tells the user how to get a credential.
var errNoCredential = errors.New(signin.ErrNotSignedIn.Error() + " or set " + EnvAPIKey)

func (a *app) signIn() *signin.Client {
	if a.signin == nil {
		a.signin = signin.New(signin.Options{LookupEnv: a.env.LookupEnv, HTTPClient: a.env.HTTPClient, Logger: a.logger})
	}
	return a.signin
}

// signInSource returns the access tokens of the shared sign-in. The read of
// the stored sign-in ends at the cancellation or the deadline of ctx, so an
// interrupt does not wait for a store lock that another process holds.
func (a *app) signInSource(ctx context.Context) (*signin.Source, error) {
	src, err := a.signIn().Source(ctx, signin.SandRun)
	if errors.Is(err, signin.ErrNotSignedIn) {
		return nil, errNoCredential
	}
	return src, err
}

func (a *app) tokenSource() (sandrun.TokenSource, error) {
	src, err := a.signInSource(a.invocationContext())
	if err != nil {
		return nil, err
	}
	return src.Token, nil
}

// callerUserID returns the Logto user ID (sub) of the current access token.
// It reads the token payload without verifying it: the server verifies the
// token, and the CLI only needs the ID to name itself in RemoveMember.
func (a *app) callerUserID(ctx context.Context) (string, error) {
	if a.getenv(EnvAPIKey) != "" {
		return "", errors.New("leaving an organization needs the sign-in from 'delino login'; a personal API key works only for 'delino sandrun session' and 'delino sandrun mcp'")
	}
	// Use the token source of the client, so that a refresh here is not
	// repeated by the client with the old refresh token.
	if _, err := a.sdk(); err != nil {
		return "", err
	}
	tok, err := a.tokens(ctx)
	if err != nil {
		return "", err
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return "", errors.New("the access token is not a JWT; cannot read the user ID")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", errors.New("the access token payload is not valid")
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Sub == "" {
		return "", errors.New("the access token has no user ID")
	}
	return claims.Sub, nil
}
