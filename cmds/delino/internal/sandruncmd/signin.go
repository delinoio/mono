// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"errors"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/go/sandrun"
)

// errNoCredential tells the user how to get a credential.
var errNoCredential = errors.New(signin.ErrNotSignedIn.Error() + " or set " + EnvAPIKey)

func (a *app) signIn() *signin.Client {
	if a.signin == nil {
		a.signin = signin.New(signin.Options{LookupEnv: a.env.LookupEnv, HTTPClient: a.env.HTTPClient, Logger: a.logger, PublicationWaitLimit: a.env.SignInPublicationWaitLimit})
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
