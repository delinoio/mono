// SPDX-License-Identifier: Apache-2.0

package sandcmd

import (
	"context"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/delino/internal/sandapi"
	"github.com/delinoio/mono/cmds/delino/internal/signin"
	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	crewapi "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	flow "github.com/delinoio/mono/protos/delino/sandflow/v1"
	flowapi "github.com/delinoio/mono/protos/delino/sandflow/v1/sandflowv1connect"
)

func (a *App) keys() {
	create := a.Command("api-key create", "")
	name := create.String("name", "", "key name")
	expiry := create.OptionalString("expires-in", "positive duration, for example 30d")
	create.Run = func(ctx context.Context, _ string) (proto.Message, error) {
		if strings.TrimSpace(*name) == "" {
			return nil, Usage("--name is required")
		}
		var expires *timestamppb.Timestamp
		if *expiry != "" {
			d, err := duration(*expiry)
			if err != nil {
				return nil, err
			}
			expires = timestamppb.New(time.Now().Add(d))
		}
		if a.Service == signin.SandCrew {
			r, err := sandapi.Unary(ctx, crewapi.NewApiKeyServiceClient(a.Config, a.Origin).CreateApiKey, &crew.CreateApiKeyRequest{OrganizationId: a.Org, Name: *name, ExpiresAt: expires})
			if err != nil {
				return nil, err
			}
			return nil, a.secret(r.ApiKey, r.Secret)
		}
		r, err := sandapi.Unary(ctx, flowapi.NewApiKeyServiceClient(a.Config, a.Origin).CreateApiKey, &flow.CreateApiKeyRequest{OrganizationId: a.Org, Name: *name, ExpiresAt: expires})
		if err != nil {
			return nil, err
		}
		return nil, a.secret(r.ApiKey, r.Secret)
	}
	list := a.Command("api-key list", "")
	size, token := list.Page()
	list.Columns = []string{"api_key_id", "name", "display_prefix", "state", "expires_at"}
	list.Run = func(ctx context.Context, _ string) (proto.Message, error) {
		n, err := PageSize(*size)
		if err != nil || n > 100 {
			return nil, Usage("--page-size must be between 0 and 100")
		}
		if a.Service == signin.SandCrew {
			return sandapi.Unary(ctx, crewapi.NewApiKeyServiceClient(a.Config, a.Origin).ListApiKeys, &crew.ListApiKeysRequest{OrganizationId: a.Org, PageSize: n, PageToken: *token})
		}
		return sandapi.Unary(ctx, flowapi.NewApiKeyServiceClient(a.Config, a.Origin).ListApiKeys, &flow.ListApiKeysRequest{OrganizationId: a.Org, PageSize: n, PageToken: *token})
	}
	a.Command("api-key revoke", "<api-key-id>").Run = func(ctx context.Context, id string) (proto.Message, error) {
		if a.Service == signin.SandCrew {
			return sandapi.Unary(ctx, crewapi.NewApiKeyServiceClient(a.Config, a.Origin).RevokeApiKey, &crew.RevokeApiKeyRequest{OrganizationId: a.Org, ApiKeyId: id})
		}
		return sandapi.Unary(ctx, flowapi.NewApiKeyServiceClient(a.Config, a.Origin).RevokeApiKey, &flow.RevokeApiKeyRequest{OrganizationId: a.Org, ApiKeyId: id})
	}
}
