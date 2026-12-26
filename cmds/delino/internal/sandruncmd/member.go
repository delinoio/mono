// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"fmt"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Members.

func (a *app) memberList(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	ms, err := sandrun.Collect(c.AllMembers(ctx, &sandrunv1.ListMembersRequest{OrganizationId: org, PageSize: 200}))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(ms))
	for _, m := range ms {
		rows = append(rows, []string{m.GetUserId(), m.GetDisplayName(), protoview.EnumName(m.GetRole()), protoview.Time(m.GetJoinTime())})
	}
	return a.printList(&sandrunv1.ListMembersResponse{Members: ms}, []string{"user", "name", "role", "joined"}, rows)
}

func (a *app) memberInvite(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	role := fs.String("role", "member", "role: admin or member")
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	r, err := parseEnum("role", *role, roleValues)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Members().CreateInvitation(ctx, connect.NewRequest(&sandrunv1.CreateInvitationRequest{OrganizationId: org, Role: r}))
	if err != nil {
		return err
	}
	return a.printSecret(res.Msg.GetInvitation(), "invitation_secret", res.Msg.GetInvitationSecret())
}

func (a *app) memberRevokeInvite(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Members().RevokeInvitation(ctx, connect.NewRequest(&sandrunv1.RevokeInvitationRequest{OrganizationId: org, InvitationId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetInvitation())
}

func (a *app) memberSetRole(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	role := fs.String("role", "", "role: admin or member")
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	r, err := parseEnum("role", *role, roleValues)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Members().UpdateMemberRole(ctx, connect.NewRequest(&sandrunv1.UpdateMemberRoleRequest{OrganizationId: org, UserId: rest[0], Role: r}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetMember())
}

func (a *app) memberRemove(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	if _, err := c.Members().RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: org, UserId: rest[0]})); err != nil {
		return err
	}
	fmt.Fprintf(a.env.Stderr, "Removed %s.\n", rest[0])
	return nil
}

func (a *app) memberLeave(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	me, err := a.callerUserID(ctx)
	if err != nil {
		return err
	}
	if _, err := c.Members().RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: org, UserId: me})); err != nil {
		return err
	}
	fmt.Fprintf(a.env.Stderr, "Left the organization %s.\n", org)
	a.forgetOrganization(org)
	return nil
}
