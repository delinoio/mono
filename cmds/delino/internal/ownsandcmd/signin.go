// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"errors"
	"fmt"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	ownsand "github.com/delinoio/mono/go/ownsand"
)

func (a *app) signIn() *signin.Client {
	if a.signin == nil {
		a.signin = signin.New(signin.Options{LookupEnv: a.env.LookupEnv, HTTPClient: a.env.HTTPClient, Logger: a.logger})
	}
	return a.signin
}

// tokenSource returns the access tokens of the shared sign-in. The read of
// the stored sign-in ends at the cancellation or the deadline of the
// invocation context, so an interrupt does not wait for a store lock that
// another process holds.
func (a *app) tokenSource() (ownsand.TokenSource, error) {
	src, err := a.signIn().Source(a.invocationContext(), signin.OwnSand)
	if errors.Is(err, signin.ErrNotSignedIn) {
		return nil, fmt.Errorf("%w or set %s", err, ownsand.EnvAPIKey)
	}
	if err != nil {
		return nil, err
	}
	return src.Token, nil
}
