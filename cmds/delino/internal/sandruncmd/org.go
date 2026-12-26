// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/cmds/delino/internal/term"
	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Organizations.

func (a *app) orgList(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	c, err := a.sdk()
	if err != nil {
		return err
	}
	orgs, err := sandrun.Collect(c.AllOrganizations(ctx, &sandrunv1.ListOrganizationsRequest{PageSize: 200}))
	if err != nil {
		return err
	}
	selected, _ := a.orgID()
	rows := make([][]string, 0, len(orgs))
	for _, o := range orgs {
		mark := ""
		if strings.EqualFold(o.GetOrganizationId(), selected) {
			mark = "*"
		}
		rows = append(rows, []string{mark, o.GetOrganizationId(), o.GetName(), protoview.EnumName(o.GetCallerRole())})
	}
	return a.printList(&sandrunv1.ListOrganizationsResponse{Organizations: orgs}, []string{"", "id", "name", "role"}, rows)
}

func (a *app) orgCreate(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	c, err := a.sdk()
	if err != nil {
		return err
	}
	res, err := c.Organizations().CreateOrganization(ctx, connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetOrganization())
}

func (a *app) orgUse(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	// Reject an empty ID before any lookup or settings write: saving it would
	// clear the selected organization while reporting success.
	if rest[0] == "" {
		return usageErr("organization-id must not be empty")
	}
	// With Logto tokens, check that the organization exists for the user.
	// A personal API key cannot read organizations.
	checkDeparture := func(string) error { return nil }
	if a.getenv(EnvAPIKey) == "" {
		c, err := a.sdk()
		if err != nil {
			return err
		}
		// A delete or leave of this organization can finish while the lookup
		// runs, which holds no lock. Read its record before the lookup and
		// compare it again when saving.
		before, err := a.departureOf(rest[0])
		if err != nil {
			return err
		}
		checkDeparture = func(dir string) error {
			d, err := loadDepartures(dir)
			if err != nil {
				return err
			}
			if d.Organizations[strings.ToLower(rest[0])] != before {
				a.logger.Debug("delino sandrun org use discarded a lookup older than a departure", "organization_id", rest[0])
				return errDeparted
			}
			return nil
		}
		if _, err := c.Organizations().GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: rest[0]})); err != nil {
			return err
		}
	}
	if err := a.saveSelection(rest[0], checkDeparture); err != nil {
		return err
	}
	fmt.Fprintf(a.env.Stderr, "Saved the organization %s as the default.\n", rest[0])
	// SANDRUN_ORG outranks the saved ID, so name the organization that later
	// commands without --org really use. IDs are UUIDs: ignore letter case.
	if override := a.getenv(EnvOrganization); override != "" && !strings.EqualFold(override, rest[0]) {
		fmt.Fprintf(a.env.Stderr, "%s is set, so commands without --org use the organization %s.\n", EnvOrganization, override)
	}
	return nil
}

func (a *app) orgDelete(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	c, err := a.sdk()
	if err != nil {
		return err
	}
	if _, err := c.Organizations().DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: rest[0]})); err != nil {
		return err
	}
	fmt.Fprintf(a.env.Stderr, "Deleted the organization %s.\n", rest[0])
	a.forgetOrganization(rest[0])
	return nil
}

// Organization settings.

func (a *app) orgSettingsGet(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Organizations().GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: org}))
	if err != nil {
		return err
	}
	// A reply without an organization is malformed. A reply without settings
	// means no setting is configured, so it prints like an empty settings message.
	if res.Msg.GetOrganization() == nil {
		return errors.New("the API reply has no organization")
	}
	st := res.Msg.GetOrganization().GetSettings()
	if a.fmt == FormatJSON {
		return a.printMessage(st)
	}
	limit := "none"
	if st != nil && st.MaxDevSessionsPerUser != nil {
		limit = strconv.Itoa(int(st.GetMaxDevSessionsPerUser()))
	}
	_, err = fmt.Fprintf(a.env.Stdout, "%s: %s\n", a.paint(term.Cyan, "max_dev_sessions_per_user"), limit)
	return err
}

func (a *app) updateDevSessionLimit(ctx context.Context, limit *int32) error {
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Organizations().UpdateOrganizationSettings(ctx, connect.NewRequest(&sandrunv1.UpdateOrganizationSettingsRequest{
		OrganizationId: org,
		Settings:       &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: limit},
		UpdateMask:     &fieldmaskpb.FieldMask{Paths: []string{"max_dev_sessions_per_user"}},
	}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetOrganization().GetSettings())
}

func (a *app) orgSettingsSetLimit(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	n, err := strconv.ParseInt(rest[0], 10, 32)
	if err != nil || n <= 0 {
		return usageErr("limit must be a positive integer")
	}
	v := int32(n)
	return a.updateDevSessionLimit(ctx, &v)
}

func (a *app) orgSettingsClearLimit(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	return a.updateDevSessionLimit(ctx, nil)
}
