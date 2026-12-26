// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"fmt"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// OwnSand link.

func (a *app) ownsandLink(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	osOrg := fs.String("ownsand-org", "", "OwnSand organization ID")
	var keyFile stringFlag
	fs.Var(&keyFile, "api-key-file", "file with the OwnSand organization API key (default: standard input)")
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	if *osOrg == "" {
		return usageErr("--ownsand-org is required")
	}
	// An explicitly empty --api-key-file would otherwise look omitted, so the
	// command would read the key from standard input instead of failing.
	if keyFile.set && keyFile.v == "" {
		return usageErr("--api-key-file requires a nonempty path")
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	key, err := a.readSecret(keyFile.v, "OwnSand API key")
	if err != nil {
		return err
	}
	res, err := c.OwnSandLinks().SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{OrganizationId: org, OwnsandOrganizationId: *osOrg, OwnsandApiKey: key}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetLink())
}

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

func (a *app) ownsandUnlink(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	if _, err := c.OwnSandLinks().RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: org})); err != nil {
		return err
	}
	fmt.Fprintln(a.env.Stderr, "Removed the OwnSand link.")
	return nil
}
