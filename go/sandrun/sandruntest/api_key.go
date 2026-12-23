// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

type apiKeyService struct {
	sandrunv1connect.UnimplementedApiKeyServiceHandler
	s *Server
}

func (a *apiKeyService) CreateApiKey(_ context.Context, req *connect.Request[sandrunv1.CreateApiKeyRequest]) (*connect.Response[sandrunv1.CreateApiKeyResponse], error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	if _, err := a.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	name := req.Msg.GetName()
	if err := validateDisplayName("name", name, maxAPIKeyNameLength); err != nil {
		return nil, err
	}
	now := time.Now()
	expiresAt := req.Msg.GetExpiresAt()
	if expiresAt != nil {
		if err := expiresAt.CheckValid(); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid expires_at: %w", err))
		}
		// sandrun-api stores the expiry with microsecond precision and checks the
		// stored value, so a sub-microsecond expiry just after now is rejected. The
		// response and later lists carry the same truncated value.
		normalized := expiresAt.AsTime().UTC().Truncate(time.Microsecond)
		if !normalized.After(now) {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid expires_at: must be in the future"))
		}
		expiresAt = timestamppb.New(normalized)
	}
	k := &sandrunv1.ApiKey{
		ApiKeyId: a.s.newID(), OrganizationId: req.Msg.GetOrganizationId(), Name: name,
		DisplayPrefix: "sandrun_abcd", State: sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE,
		CreatedAt: timestamppb.New(now), ExpiresAt: expiresAt,
	}
	a.s.apiKeys = append(a.s.apiKeys, k)
	return connect.NewResponse(&sandrunv1.CreateApiKeyResponse{ApiKey: proto.CloneOf(k), Secret: issuedAPIKeyPrefix + k.GetApiKeyId()}), nil
}

func (a *apiKeyService) ListApiKeys(_ context.Context, req *connect.Request[sandrunv1.ListApiKeysRequest]) (*connect.Response[sandrunv1.ListApiKeysResponse], error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	if _, err := a.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	var mine []*sandrunv1.ApiKey
	for _, k := range a.s.apiKeys {
		if k.GetOrganizationId() == req.Msg.GetOrganizationId() {
			mine = append(mine, k)
		}
	}
	items, next, err := page(mine, req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	res := &sandrunv1.ListApiKeysResponse{NextPageToken: next}
	now := time.Now()
	for _, it := range items {
		key := proto.CloneOf(it)
		if expiresAt := key.GetExpiresAt(); key.GetState() == sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE &&
			expiresAt != nil && !now.Before(expiresAt.AsTime()) {
			key.State = sandrunv1.ApiKeyState_API_KEY_STATE_EXPIRED
		}
		res.ApiKeys = append(res.ApiKeys, key)
	}
	return connect.NewResponse(res), nil
}

func (a *apiKeyService) RevokeApiKey(_ context.Context, req *connect.Request[sandrunv1.RevokeApiKeyRequest]) (*connect.Response[sandrunv1.RevokeApiKeyResponse], error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	if _, err := a.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	// sandrun-api checks the key ID after the organization and matches its
	// canonical form, so any letter case names the same key.
	keyID, err := normalizeAPIKeyID(req.Msg.GetApiKeyId())
	if err != nil {
		return nil, err
	}
	for _, k := range a.s.apiKeys {
		if k.GetOrganizationId() == req.Msg.GetOrganizationId() && k.GetApiKeyId() == keyID {
			if k.GetState() != sandrunv1.ApiKeyState_API_KEY_STATE_REVOKED {
				k.State = sandrunv1.ApiKeyState_API_KEY_STATE_REVOKED
				k.RevokedAt = timestamppb.Now()
			}
			return connect.NewResponse(&sandrunv1.RevokeApiKeyResponse{ApiKey: proto.CloneOf(k)}), nil
		}
	}
	return nil, notFound("api key")
}

// normalizeAPIKeyID validates a client-supplied api_key_id and returns its
// canonical lowercase form, as sandrun-api does.
func normalizeAPIKeyID(value string) (string, error) {
	if value == "" {
		return "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid api_key_id: is required"))
	}
	id, err := uuidv7.Parse(value)
	if err != nil {
		return "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid api_key_id: must be a UUID v7"))
	}
	return id.String(), nil
}
