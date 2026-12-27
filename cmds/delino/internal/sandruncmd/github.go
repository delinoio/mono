// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"fmt"
	"strconv"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// GitHub.

const githubInstallBrowserSignIn = "Before you open the URL, sign in to Delino Console at https://console.delino.io in the same browser. Use the Delino account and organization that generated the URL."

func (a *app) githubInstallURL(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.GitHub().CreateGitHubInstallUrl(ctx, connect.NewRequest(&sandrunv1.CreateGitHubInstallUrlRequest{OrganizationId: org}))
	if err != nil {
		return err
	}
	if a.fmt == FormatJSON {
		return a.printMessage(res.Msg)
	}
	if _, err := fmt.Fprintln(a.env.Stdout, res.Msg.GetUrl()); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(a.env.Stderr, githubInstallBrowserSignIn); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(a.env.Stderr, "Open the URL before %s. Delino Console completes the link.\n", protoview.Time(res.Msg.GetExpireTime())); err != nil {
		return err
	}
	return nil
}

func (a *app) githubList(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	items, err := sandrun.Collect(c.AllGitHubInstallations(ctx, &sandrunv1.ListGitHubInstallationsRequest{OrganizationId: org, PageSize: 200}))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, i := range items {
		rows = append(rows, []string{i.GetInstallationId(), i.GetGithubAccountLogin(), protoview.EnumName(i.GetState()), i.GetRunnerGroupName()})
	}
	return a.printList(&sandrunv1.ListGitHubInstallationsResponse{Installations: items}, []string{"id", "account", "state", "runner group"}, rows)
}

func (a *app) githubRunnerGroups(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.GitHub().ListGitHubRunnerGroups(ctx, connect.NewRequest(&sandrunv1.ListGitHubRunnerGroupsRequest{OrganizationId: org, InstallationId: rest[0]}))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(res.Msg.GetRunnerGroups()))
	for _, g := range res.Msg.GetRunnerGroups() {
		rows = append(rows, []string{strconv.FormatInt(g.GetGithubRunnerGroupId(), 10), g.GetName(), g.GetVisibility(), strconv.FormatBool(g.GetIsDefault())})
	}
	return a.printList(res.Msg, []string{"id", "name", "visibility", "default"}, rows)
}

func (a *app) githubSetRunnerGroup(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	group, err := strconv.ParseInt(rest[1], 10, 64)
	if err != nil {
		return usageErr("github-runner-group-id must be a number")
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.GitHub().UpdateGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UpdateGitHubInstallationRequest{OrganizationId: org, InstallationId: rest[0], GithubRunnerGroupId: group}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetInstallation())
}

func (a *app) githubUnlink(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	if _, err := c.GitHub().UnlinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UnlinkGitHubInstallationRequest{OrganizationId: org, InstallationId: rest[0]})); err != nil {
		return err
	}
	fmt.Fprintf(a.env.Stderr, "Unlinked the installation %s.\n", rest[0])
	return nil
}
