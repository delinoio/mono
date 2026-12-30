// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// OwnSand link.

func (a *app) ownsandShow(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.OwnSandLinks().GetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: org}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetLink())
}
