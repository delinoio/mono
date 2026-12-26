// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Personal API keys.

func (a *app) apiKeyCreate(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	keyName := fs.String("name", "", "key name (1 to 64 characters)")
	var expiresIn stringFlag
	fs.Var(&expiresIn, "expires-in", "positive duration, for example 30d (omit for no expiry)")
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	if *keyName == "" {
		return usageErr("--name is required")
	}
	var duration time.Duration
	if expiresIn.set {
		var err error
		duration, err = parseDuration("expires-in", expiresIn.v)
		if err != nil {
			return err
		}
		if duration == 0 {
			return usageErr("--expires-in: duration must be positive")
		}
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	req := &sandrunv1.CreateApiKeyRequest{OrganizationId: org, Name: *keyName}
	if expiresIn.set {
		req.ExpiresAt = timestamppb.New(time.Now().Add(duration))
	}
	res, err := c.APIKeys().CreateApiKey(ctx, connect.NewRequest(req))
	if err != nil {
		return err
	}
	return a.printSecret(res.Msg.GetApiKey(), "secret", res.Msg.GetSecret())
}

func (a *app) apiKeyList(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	items, err := sandrun.Collect(c.AllAPIKeys(ctx, &sandrunv1.ListApiKeysRequest{OrganizationId: org, PageSize: 200}))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, k := range items {
		rows = append(rows, []string{k.GetApiKeyId(), k.GetName(), k.GetDisplayPrefix(), protoview.EnumName(k.GetState()), protoview.Time(k.GetExpiresAt()), protoview.Time(k.GetLastUsedAt())})
	}
	return a.printList(&sandrunv1.ListApiKeysResponse{ApiKeys: items}, []string{"id", "name", "prefix", "state", "expires", "last used"}, rows)
}

func (a *app) apiKeyRevoke(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.APIKeys().RevokeApiKey(ctx, connect.NewRequest(&sandrunv1.RevokeApiKeyRequest{OrganizationId: org, ApiKeyId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetApiKey())
}
