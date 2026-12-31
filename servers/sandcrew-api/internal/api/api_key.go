// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/auth"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
)

type apiKeys struct{ *Service }

const keyPrefix = "sandcrew_"
const activeKey = "revoked_at IS NULL AND (expires_at IS NULL OR expires_at > clock_timestamp())"
const keyFields = "api_key_id::text,name,display_prefix,created_at,expires_at,last_used_at,revoked_at"

func scanKey(row pgx.Row, org string) (*pb.ApiKey, error) {
	k := &pb.ApiKey{OrganizationId: org, State: pb.ApiKeyState_API_KEY_STATE_ACTIVE}
	var created time.Time
	var expires, used, revoked *time.Time
	if err := row.Scan(&k.ApiKeyId, &k.Name, &k.DisplayPrefix, &created, &expires, &used, &revoked); err != nil {
		return nil, err
	}
	k.CreatedAt = timestamppb.New(created)
	if expires != nil {
		k.ExpiresAt = timestamppb.New(*expires)
	}
	if used != nil {
		k.LastUsedAt = timestamppb.New(*used)
	}
	if revoked != nil {
		k.RevokedAt = timestamppb.New(*revoked)
		k.State = pb.ApiKeyState_API_KEY_STATE_REVOKED
	}
	return k, nil
}

func (s apiKeys) CreateApiKey(ctx context.Context, r *connect.Request[pb.CreateApiKeyRequest]) (*connect.Response[pb.CreateApiKeyResponse], error) {
	_, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(r.Msg.Name)
	if name == "" || !sessions.ValidText(r.Msg.Name, 64) {
		return nil, invalidf("invalid name")
	}
	var expires *time.Time
	if ts := r.Msg.ExpiresAt; ts != nil {
		v := ts.AsTime()
		if !ts.IsValid() || !v.After(time.Now()) {
			return nil, invalidf("expires_at must be in the future")
		}
		expires = &v
	}
	id, err := uuidv7.NewString()
	if err != nil {
		return nil, err
	}
	var random [32]byte
	rand.Read(random[:])
	secret := keyPrefix + base64.RawURLEncoding.EncodeToString(random[:])
	digest := sha256.Sum256([]byte(secret))
	member := from(ctx).memberID
	var k *pb.ApiKey
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := membership.Lock(ctx, tx, member); err != nil {
			return err
		}
		var err error
		k, err = scanKey(tx.QueryRow(ctx, `INSERT INTO personal_api_keys(api_key_id,membership_id,name,display_prefix,secret_hash,expires_at)
 VALUES($1,$2,$3,$4,$5,$6) RETURNING `+keyFields, id, member, name, secret[:len(keyPrefix)+6], digest[:], expires), org)
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.CreateApiKeyResponse{ApiKey: k, Secret: secret}), nil
}

func (s apiKeys) ListApiKeys(ctx context.Context, r *connect.Request[pb.ListApiKeysRequest]) (*connect.Response[pb.ListApiKeysResponse], error) {
	_, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	limit, after, err := idPage(r.Msg.PageSize, r.Msg.PageToken)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Pool.Query(ctx, "SELECT "+keyFields+" FROM personal_api_keys WHERE membership_id=$1 AND api_key_id>$2 ORDER BY api_key_id LIMIT $3", from(ctx).memberID, after, limit+1)
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*pb.ApiKey, error) { return scanKey(row, org) })
	if err != nil {
		return nil, err
	}
	page, next := cut(keys, limit, func(k *pb.ApiKey) string { return k.ApiKeyId })
	return connect.NewResponse(&pb.ListApiKeysResponse{ApiKeys: page, NextPageToken: next}), nil
}

func (s apiKeys) RevokeApiKey(ctx context.Context, r *connect.Request[pb.RevokeApiKeyRequest]) (*connect.Response[pb.RevokeApiKeyResponse], error) {
	_, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	id, err := canonical("api_key_id", r.Msg.ApiKeyId)
	if err != nil {
		return nil, err
	}
	k, err := scanKey(s.DB.Pool.QueryRow(ctx, "UPDATE personal_api_keys SET revoked_at=coalesce(revoked_at,now()) WHERE membership_id=$1 AND api_key_id=$2 RETURNING "+keyFields, from(ctx).memberID, id), org)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("API key")
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.RevokeApiKeyResponse{ApiKey: k}), nil
}

func (s *Service) bindKey(ctx context.Context, c *caller, token string) error {
	digest := sha256.Sum256([]byte(token))
	err := s.DB.Pool.QueryRow(ctx, `SELECT api_key_id::text,user_id,organization_id::text,membership_id::text
 FROM personal_api_keys JOIN directory_members USING(membership_id)
 WHERE secret_hash=$1 AND NOT retiring AND `+activeKey, digest[:]).Scan(&c.keyID, &c.user, &c.org, &c.memberID)
	if errors.Is(err, pgx.ErrNoRows) {
		return connect.NewError(connect.CodeUnauthenticated, auth.ErrInvalidToken)
	}
	if err != nil {
		return err
	}
	if strings.HasPrefix(c.procedure, "/"+rpc.SessionServiceName+"/") {
		return nil
	}
	switch c.procedure {
	case rpc.OrganizationServiceListOrganizationsProcedure, rpc.OrganizationServiceGetOrganizationSettingsProcedure, rpc.OrganizationServiceListRunnerProfilesProcedure,
		rpc.CredentialServiceListVendorCredentialsProcedure, rpc.CredentialServiceListSessionSecretsProcedure:
		return nil
	}
	return connect.NewError(connect.CodePermissionDenied, errors.New("this RPC does not accept personal API keys"))
}

// Recheck revocation and expiry on open watches as well as unary calls.
func (s *Service) touchKey(ctx context.Context, c *caller) error {
	tag, err := s.DB.Pool.Exec(ctx, "UPDATE personal_api_keys SET last_used_at=now() WHERE api_key_id=$1 AND membership_id=$2 AND "+activeKey, c.keyID, c.memberID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return connect.NewError(connect.CodeUnauthenticated, auth.ErrInvalidToken)
	}
	return nil
}
